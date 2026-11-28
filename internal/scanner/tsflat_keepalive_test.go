package scanner

import (
	"context"
	"runtime"
	"testing"
	"weak"

	sitter "github.com/smacker/go-tree-sitter"
)

// flattenTree maps grammar symbols to type names through the C tree after
// krit_fill (krit_symbol_name reads ts_tree_language(root.tree)), so the Go
// tree, whose finalizer frees the C tree, must stay reachable until that
// mapping ends. It was kept alive only through krit_fill; under GC pressure
// the tree was freed mid-mapping and krit_symbol_name crashed with SIGSEGV
// (#2008). A weak pointer clears as soon as the tree becomes unreachable,
// before its finalizer runs, so this shows the bug without relying on the
// freed memory being unmapped.
func TestFlattenTreeKeepsTheTreeAliveWhileMappingSymbols(t *testing.T) {
	t.Cleanup(func() { flattenBeforeSymbolsHook = nil })
	for i := range 5 {
		if !flattenObservingTree(t) {
			t.Fatalf("flatten %d: the tree was unreachable while flattenTree still read the C tree", i)
		}
	}
}

// flattenObservingTree parses a small Kotlin file and flattens it holding
// only the root node, as NewParsedFile does, and reports whether the tree was
// still reachable when the symbol mapping started.
func flattenObservingTree(t *testing.T) (alive bool) {
	t.Helper()
	tree := parseKotlinForTest(t, "class A { val x = listOf(1, 2) }\n")
	w := weak.Make(tree)
	flattenBeforeSymbolsHook = func() {
		runtime.GC()
		runtime.GC()
		alive = w.Value() != nil
	}
	root := tree.RootNode()
	tree = nil
	_ = flattenTree(root)
	return alive
}

func parseKotlinForTest(t *testing.T, src string) *sitter.Tree {
	t.Helper()
	p := GetKotlinParser()
	defer PutKotlinParser(p)
	tree, err := p.ParseCtx(context.Background(), nil, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
