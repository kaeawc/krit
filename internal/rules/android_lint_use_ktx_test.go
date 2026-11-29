package rules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// ktxParse parses a Kotlin source and returns the file and the argument of its first `probe(...)` call.
func ktxParse(t *testing.T, src string) (*scanner.File, uint32) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "K.kt")
	if err := os.WriteFile(path, []byte("package p\n\n"+src), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := scanner.ParseFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var arg uint32
	file.FlatWalkNodes(0, "call_expression", func(n uint32) {
		if arg != 0 || !strings.HasPrefix(file.FlatNodeText(n), "probe(") {
			return
		}
		if call, ok := lintCallAt(file, n); ok && len(call.Args) == 1 {
			arg = call.Args[0]
		}
	})
	if arg == 0 {
		t.Fatalf("no probe(...) call in:\n%s", src)
	}
	return file, arg
}

func TestKtxDefinitelyNonNull(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      bool
	}{
		{"literal", `fun f() = probe("x")`, true},
		{"template", `fun f(h: String) = probe("https://$h")`, true},
		{"non-null parameter", `fun f(s: String) = probe(s)`, true},
		{"nullable parameter", `fun f(n: String?) = probe(n)`, false},
		{"bang bang", `fun f(n: String?) = probe(n!!)`, true},
		{"elvis literal", `fun f(n: String?) = probe(n ?: "")`, true},
		{"elvis nullable", `fun f(n: String?, m: String?) = probe(n ?: m)`, false},
		{"cast", `fun f(o: Any) = probe(o as String)`, true},
		{"safe cast", `fun f(o: Any) = probe(o as? String)`, false},
		{"nullable cast", `fun f(o: Any) = probe(o as String?)`, false},
		{"toString", `fun f(o: Any) = probe(o.toString())`, true},
		{"safe toString", `fun f(o: Any?) = probe(o?.toString())`, false},
		{"stdlib on non-null", `fun f(s: String) = probe(s.trim())`, true},
		{"stdlib on nullable", `fun f(n: String?) = probe(n?.trim())`, false},
		{"concatenation", `fun f(s: String?) = probe(s + "/path")`, true},
		{"requireNotNull", `fun f(n: String?) = probe(requireNotNull(n))`, true},
		{"type parameter", `fun <T> f(t: T) = probe(t)`, false},
		{"java call", `fun f(i: android.content.Intent) = probe(i.getStringExtra("x"))`, false},
		{"local from literal", "fun f() {\n    val s = \"x\"\n    probe(s)\n}", true},
		{"local from java call", "fun f(i: android.content.Intent) {\n    val s = i.getStringExtra(\"x\")\n    probe(s)\n}", false},
		{"local from elvis return", "fun f(n: String?) {\n    val s = n ?: return\n    probe(s)\n}", true},
		{"smart cast", "fun f(n: String?) {\n    if (n != null) {\n        probe(n)\n    }\n}", true},
		{"early return", "fun f(n: String?) {\n    if (n == null) return\n    probe(n)\n}", true},
		{"typed property", "class C {\n    private val url: String = \"x\"\n    fun f() = probe(url)\n}", true},
		{"nullable property", "class C {\n    private val url: String? = null\n    fun f() = probe(url)\n}", false},
		{"this property", "class C {\n    private lateinit var url: String\n    fun f() = probe(this.url)\n}", true},
		{"other object property", "class C(val o: Other) {\n    fun f() = probe(o.url)\n}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, arg := ktxParse(t, tc.src)
			if got := ktxDefinitelyNonNull(&api.Context{File: file}, arg, 0); got != tc.want {
				t.Errorf("ktxDefinitelyNonNull = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKtxIsLongLiteral(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want bool
	}{
		{"1L", true}, {"0xFF00FF00L", true}, {"0xFF00FF00", true}, {"2147483648", true},
		{"0x7F", false}, {"10", false}, {"2147483647", false}, {"1.0", false},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			file, arg := ktxParse(t, "fun f() = probe("+tc.expr+")")
			if got := ktxIsLongLiteral(file, trimSkipParens(file, arg)); got != tc.want {
				t.Errorf("ktxIsLongLiteral(%s) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestKtxSameComparison(t *testing.T) {
	for _, tc := range []struct {
		expr, op, rhs, method string
		want                  bool
	}{
		{"m.size() == 0", "==", "0", "size", true},
		{"m.size() != 0", "==", "0", "size", false},
		{"m.size() > 0", "!=", "0", "size", true},
		{"m.size() > 0", "!=", "0", "getVisibility", false},
		{"g.childCount > 0", "!=", "0", "getChildCount", true},
		{"v.visibility == View.VISIBLE", "==", "android.view.View.VISIBLE", "getVisibility", true},
		{"v.visibility == VISIBLE", "==", "android.view.View.VISIBLE", "getVisibility", true},
		{"v.visibility == android.view.View.VISIBLE", "==", "android.view.View.VISIBLE", "getVisibility", true},
		{"v.visibility == XView.VISIBLE", "==", "android.view.View.VISIBLE", "getVisibility", false},
		{"v.visibility == 0", "==", "android.view.View.VISIBLE", "getVisibility", false},
		{"a.indexOfValue(x) != -1", ">=", "0", "indexOfValue", true},
		{"a.indexOfValue(x) != - 1", ">=", "0", "indexOfValue", true},
		{"g.indexOfChild(x) >= 0", "!=", "-1", "indexOfChild", true},
		{"g.indexOfChild(x) != -1", "!=", "-1", "indexOfChild", true},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			file, arg := ktxParse(t, "fun f() = probe("+tc.expr+")")
			cmp := trimSkipParens(file, arg)
			if got := ktxSameComparison(file, cmp, tc.op, tc.rhs, tc.method); got != tc.want {
				t.Errorf("ktxSameComparison(%q, %s %s) = %v, want %v", tc.expr, tc.op, tc.rhs, got, tc.want)
			}
		})
	}
}
