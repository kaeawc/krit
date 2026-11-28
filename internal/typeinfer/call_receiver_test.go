package typeinfer

import (
	"fmt"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/scanner"
)

// A call on an explicit receiver resolves through that receiver. A project
// function that merely shares the name, declared on an unrelated class, must
// not type it: Calendar.getInstance() is not LocalStoreProvider.getInstance().
func TestCallOnLibraryReceiverIgnoresSameNamedProjectFunction(t *testing.T) {
	store := parseTestFile(t, `package store

class LocalStore

class LocalStoreProvider {
    fun getInstance(id: String): LocalStore = LocalStore()
}
`)
	use := parseTestFile(t, `package use

import java.util.Calendar

fun f() {
    val buildDate = Calendar.getInstance().apply { clear() }
}
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{store, use}, 1)

	call := flatFirstOfTypeWithText(use, "call_expression", "Calendar.getInstance()")
	if call == 0 {
		t.Fatal("missing Calendar.getInstance() call")
	}
	if got := r.ResolveFlatNode(call, use); got != nil && got.Name == "LocalStore" {
		t.Fatalf("Calendar.getInstance() typed as %+v, want not LocalStore", got)
	}
}

// Calls on project receivers keep their member typing, and a project
// extension declared on a supertype of a library receiver keeps its type.
func TestCallOnProjectReceiverKeepsMemberType(t *testing.T) {
	file := parseTestFile(t, `package store

class LocalStore

class LocalStoreProvider {
    fun getInstance(id: String): LocalStore = LocalStore()
}

object Registry {
    fun store(): LocalStore = LocalStore()
}

fun CharSequence.toStore(): LocalStore = LocalStore()

fun use(provider: LocalStoreProvider) {
    val a = provider.getInstance("x")
    val b = Registry.store()
    val c = "x".toStore()
}
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{file}, 1)

	for _, text := range []string{`provider.getInstance("x")`, `Registry.store()`, `"x".toStore()`} {
		call := flatFirstOfTypeWithText(file, "call_expression", text)
		if call == 0 {
			t.Fatalf("missing call %s", text)
		}
		if got := r.ResolveFlatNode(call, file); got == nil || got.Name != "LocalStore" {
			t.Errorf("%s typed as %+v, want LocalStore", text, got)
		}
	}
}

// Each level of a call or member chain resolves its receiver once.
// Resolving it again per check doubled the work per level, so a long chain
// the resolver cannot type took exponential time.
func TestLongUnresolvedChainsResolveInLinearTime(t *testing.T) {
	calls := "Calendar.getInstance()"
	members := "Calendar.getInstance()"
	for i := range 40 {
		calls += fmt.Sprintf(".step%d()", i)
		members += fmt.Sprintf(".field%d", i)
	}
	for name, chain := range map[string]string{"calls": calls, "members": members} {
		t.Run(name, func(t *testing.T) {
			file := parseTestFile(t, "package use\n\nimport java.util.Calendar\n\nfun f() {\n    val x = "+chain+"\n}\n")
			done := make(chan struct{})
			go func() {
				defer close(done)
				r := NewResolver()
				r.IndexFilesParallel([]*scanner.File{file}, 1)
				if node := flatFirstOfTypeWithText(file, "property_declaration", "val x = "+chain); node != 0 {
					r.ResolveFlatNode(file.FlatNamedChild(node, file.FlatNamedChildCount(node)-1), file)
				}
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("indexing and resolving a 40-level %s chain did not finish in 10s", name)
			}
		})
	}
}
