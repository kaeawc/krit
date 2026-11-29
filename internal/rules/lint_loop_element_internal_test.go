package rules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

func parseLoopSource(t *testing.T, name, src string) *scanner.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	parse := scanner.ParseFile
	if strings.HasSuffix(name, ".java") {
		parse = scanner.ParseJavaFile
	}
	file, err := parse(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// typeOfUse returns lintDeclaredTypeText for the last use of name in the file: the `name.use()` receiver.
func typeOfUse(t *testing.T, file *scanner.File, name string) string {
	t.Helper()
	var use uint32
	file.FlatWalkAllNodes(0, func(n uint32) {
		switch file.FlatType(n) {
		case "simple_identifier", "identifier":
			if file.FlatNodeText(n) != name {
				return
			}
			if next, ok := file.FlatNextSibling(n); ok && (file.FlatType(next) == "navigation_suffix" || file.FlatType(next) == ".") {
				use = n
			}
		}
	})
	if use == 0 {
		t.Fatalf("no use of %s", name)
	}
	return lintDeclaredTypeText(file, use, name)
}

// A loop variable without a declared type takes its iterable's element type (#2034).
func TestLintDeclaredTypeOfUntypedLoopVariable(t *testing.T) {
	for _, tc := range []struct {
		name, file, src, want string
	}{
		{"list parameter", "A.kt", "fun f(views: List<WebView>) {\n  for (w in views) { w.use() }\n}\n", "WebView"},
		{"nullable elements", "A.kt", "fun f(views: List<WebView?>) {\n  for (w in views) { w.use() }\n}\n", "WebView"},
		{"array with variance", "A.kt", "fun f(views: Array<out WebView>) {\n  for (w in views) { w.use() }\n}\n", "WebView"},
		{"qualified collection", "A.kt", "fun f(views: kotlin.collections.Set<WebView>) {\n  for (w in views) { w.use() }\n}\n", "WebView"},
		{"map values", "A.kt", "fun f(m: Map<String, WebView>) {\n  for (w in m.values) { w.use() }\n}\n", "WebView"},
		{"map keys", "A.kt", "fun f(m: Map<WebView, Int>) {\n  for (w in m.keys) { w.use() }\n}\n", "WebView"},
		{"nested loops", "A.kt", "fun f(grid: List<List<WebView>>) {\n  for (row in grid) { for (w in row) { w.use() } }\n}\n", "WebView"},
		{"typed local", "A.kt", "fun f() {\n  val views: MutableList<WebView> = mutableListOf()\n  for (w in views) { w.use() }\n}\n", "WebView"},
		{"property", "A.kt", "class C(private val views: List<WebView>) {\n  fun f() { for (w in views) { w.use() } }\n}\n", "WebView"},
		{"declared type wins", "A.kt", "fun f(views: List<WebView>) {\n  for (w: Any in views) { w.use() }\n}\n", "Any"},
		{"loop variable hides an outer local", "A.kt", "fun f(views: List<WebView>) {\n  val w: Fake = Fake()\n  for (w in views) { w.use() }\n}\n", "WebView"},
		// Nothing is inferred where the element type is not written.
		{"star projection", "A.kt", "fun f(views: List<*>) {\n  for (w in views) { w.use() }\n}\n", ""},
		{"contravariant projection", "A.kt", "fun f(views: MutableList<in WebView>) {\n  for (w in views) { w.use() }\n}\n", ""},
		{"call iterable", "A.kt", "fun f() {\n  for (w in views()) { w.use() }\n}\n", ""},
		{"map entries", "A.kt", "fun f(m: Map<String, WebView>) {\n  for (w in m.entries) { w.use() }\n}\n", ""},
		{"destructured", "A.kt", "fun f(m: List<Pair<WebView, Int>>) {\n  for ((w, i) in m) { w.use() }\n}\n", ""},
		{"untyped iterable", "A.kt", "fun f() {\n  val views = listOf<WebView>()\n  for (w in views) { w.use() }\n}\n", ""},
		{"local List lookalike", "A.kt", "class List<T>(val first: Int)\n\nfun f(views: List<WebView>) {\n  for (w in views) { w.use() }\n}\n", ""},
		{"java var over a list", "A.java", "class A {\n  void f(java.util.List<WebView> views) {\n    for (var w : views) { w.use(); }\n  }\n}\n", "WebView"},
		{"java var over an array", "A.java", "class A {\n  void f(WebView[] views) {\n    for (var w : views) { w.use(); }\n  }\n}\n", "WebView"},
		{"java var over a bounded wildcard", "A.java", "class A {\n  void f(List<? extends WebView> views) {\n    for (var w : views) { w.use(); }\n  }\n}\n", "WebView"},
		{"java var over a lower-bounded wildcard", "A.java", "class A {\n  void f(List<? super WebView> views) {\n    for (var w : views) { w.use(); }\n  }\n}\n", ""},
		{"java declared type", "A.java", "class A {\n  void f(List<WebView> views) {\n    for (Object w : views) { w.use(); }\n  }\n}\n", "Object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := parseLoopSource(t, tc.file, tc.src)
			if got := typeOfUse(t, file, "w"); got != tc.want {
				t.Errorf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestLintSplitTypeArgs(t *testing.T) {
	name, args := lintSplitTypeArgs("kotlin.collections.Map<String, List<Pair<A, B>>>")
	if name != "Map" || len(args) != 2 || args[0] != "String" || args[1] != "List<Pair<A, B>>" {
		t.Errorf("got %q %q", name, args)
	}
	if name, args := lintSplitTypeArgs("WebView"); name != "" || args != nil {
		t.Errorf("a type without arguments: got %q %q", name, args)
	}
}
