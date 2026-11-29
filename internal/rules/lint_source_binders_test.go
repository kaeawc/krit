package rules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// usesOf returns the simple_identifier nodes named name, in source order.
func usesOf(file *scanner.File, name string) []uint32 {
	var uses []uint32
	file.FlatWalkNodes(0, "simple_identifier", func(n uint32) {
		if file.FlatNodeText(n) == name {
			uses = append(uses, n)
		}
	})
	return uses
}

// A lambda parameter or for-loop variable is the nearest declaration of its name: it hides a local declared before
// its lambda or loop and a typed property, while the loop's own iterable still reads the outer variable.
func TestLintHelpersHonorLambdaAndLoopBinders(t *testing.T) {
	file := parseInlineForInternalTest(t, `package a

class Manager
class Fake

class C(private val m: Manager) {
    fun f(fakes: List<Fake>) {
        val m = Manager()
        fakes.forEach { m -> println(m) }
        for (m in fakes) {
            println(m)
        }
        println(m)
    }
}
`)
	uses := usesOf(file, "m")
	// m's simple identifiers in order: the property, the local, the lambda parameter, the use in the lambda, the loop
	// variable, the use in the loop, the use after the loop.
	if len(uses) != 7 {
		t.Fatalf("found %d uses of m, want 7", len(uses))
	}
	inLambda, inLoop, after := uses[3], uses[5], uses[6]
	for _, c := range []struct {
		name string
		use  uint32
		hide bool
		// typ is the binder's type: none for the untyped lambda parameter, and the element type of fakes for the
		// untyped loop variable (#2034). Neither is the hidden local's Manager.
		typ string
	}{{"lambda", inLambda, true, ""}, {"loop", inLoop, true, "Fake"}, {"after the loop", after, false, ""}} {
		init := lintInitializerOf(file, c.use, "m", true)
		if c.hide && init != 0 {
			t.Errorf("%s: lintInitializerOf resolved the hidden local (%q)", c.name, file.FlatNodeText(init))
		}
		if !c.hide && (init == 0 || !strings.Contains(file.FlatNodeText(init), "Manager()")) {
			t.Errorf("%s: lintInitializerOf = %q, want the local's Manager()", c.name, file.FlatNodeText(init))
		}
		if typ := lintDeclaredTypeText(file, c.use, "m"); c.hide && typ != c.typ {
			t.Errorf("%s: lintDeclaredTypeText = %q, want %q for the binder", c.name, typ, c.typ)
		}
	}
	if !lintNameIsParameterAt(file, inLoop, "m") || lintNameIsParameterAt(file, after, "m") {
		t.Error("the loop variable binds in the loop body only")
	}
}

// A parameter or loop variable of another function says nothing about a same-named property or field: in go(),
// `manager` is the Fake property, though other() has a WorkManager parameter of that name, and a Java field keeps its
// type though another method loops over a variable of that name.
func TestLintDeclaredTypeTextIgnoresOtherFunctionsDeclarations(t *testing.T) {
	kt := parseInlineForInternalTest(t, `package a

class Fake
class WorkManager

class R(private val manager: Fake) {
    fun other(manager: WorkManager) {}

    fun go() {
        println(manager)
    }
}
`)
	uses := usesOf(kt, "manager")
	if got := lintDeclaredTypeText(kt, uses[len(uses)-1], "manager"); got != "Fake" {
		t.Errorf("Kotlin: lintDeclaredTypeText = %q, want the property's Fake", got)
	}
	java := parseJavaInlineForInternalTest(t, `package a;

class J {
    WebView webView;

    void loop(java.util.List<Fake> fakes) {
        for (Fake webView : fakes) {
            webView.toString();
        }
    }

    void use() {
        webView.toString();
    }
}
`)
	var last uint32
	java.FlatWalkNodes(0, "identifier", func(n uint32) {
		if java.FlatNodeText(n) == "webView" {
			last = n
		}
	})
	if got := lintDeclaredTypeText(java, last, "webView"); got != "WebView" {
		t.Errorf("Java: lintDeclaredTypeText = %q, want the field's WebView", got)
	}
}

// parseJavaInlineForInternalTest parses Java source from a temporary .java file.
func parseJavaInlineForInternalTest(t *testing.T, code string) *scanner.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "J.java")
	if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := scanner.ParseJavaFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// A local declared in one branch or block is not in scope in a sibling one, so lintInitializerOf resolves a use
// there to the outer declaration: a Kotlin if/else and when, a Java if/else block and switch group (#1840 review).
func TestLintInitializerOfIgnoresSiblingBlockLocals(t *testing.T) {
	kt := parseInlineForInternalTest(t, `package a

const val K = "top"

fun f(flag: Boolean, n: Int) {
    if (flag) {
        val K = "branch"
        println(K)
    } else {
        println(K)
    }
    when (n) {
        1 -> {
            val K = "one"
            println(K)
        }
        else -> println(K)
    }
    println(K)
}
`)
	// K's simple identifiers in order: the constant, the if-branch local, its use, the else use, the when-branch
	// local, its use, the else-branch use, the use after both.
	ktUses := usesOf(kt, "K")
	if len(ktUses) != 8 {
		t.Fatalf("Kotlin: found %d uses of K, want 8", len(ktUses))
	}
	for _, c := range []struct {
		name string
		use  uint32
		want string
	}{
		{"if branch", ktUses[2], `"branch"`},
		{"else branch", ktUses[3], `"top"`},
		{"when branch", ktUses[5], `"one"`},
		{"when else", ktUses[6], `"top"`},
		{"after", ktUses[7], `"top"`},
	} {
		if init := lintInitializerOf(kt, c.use, "K", false); init == 0 || kt.FlatNodeText(init) != c.want {
			t.Errorf("Kotlin %s: lintInitializerOf = %q, want %s", c.name, kt.FlatNodeText(init), c.want)
		}
	}

	java := parseJavaInlineForInternalTest(t, `package a;

class J {
    static final String K = "top";

    void f(boolean flag, int n) {
        if (flag) {
            String K = "block";
            System.out.println(K);
        } else {
            System.out.println(K);
        }
        switch (n) {
            case 1:
                String K = "one";
                System.out.println(K);
                break;
            default:
                break;
        }
        System.out.println(K);
    }
}
`)
	var javaUses []uint32
	java.FlatWalkNodes(0, "identifier", func(n uint32) {
		if java.FlatNodeText(n) == "K" {
			javaUses = append(javaUses, n)
		}
	})
	// The field, the block local, its use, the else use, the case local, its use, the use after the switch.
	if len(javaUses) != 7 {
		t.Fatalf("Java: found %d uses of K, want 7", len(javaUses))
	}
	for _, c := range []struct {
		name string
		use  uint32
		want string
	}{
		{"if block", javaUses[2], `"block"`},
		{"else block", javaUses[3], `"top"`},
		{"switch group", javaUses[5], `"one"`},
		{"after the switch", javaUses[6], `"top"`},
	} {
		if init := lintInitializerOf(java, c.use, "K", false); init == 0 || java.FlatNodeText(init) != c.want {
			t.Errorf("Java %s: lintInitializerOf = %q, want %s", c.name, java.FlatNodeText(init), c.want)
		}
	}
}
