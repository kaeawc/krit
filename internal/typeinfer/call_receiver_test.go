package typeinfer

import (
	"testing"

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
