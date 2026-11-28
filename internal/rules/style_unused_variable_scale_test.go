package rules_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// UnusedVariable walked a declaration's whole lookup scope several times per
// declaration (each reference type, the nearest-declaration search, the
// soft-keyword and mis-lexed checks): O(declarations × scope size), 72 s on
// a 28,000-line generated block (#2030). The scope is now indexed by name
// once. An 8,000-pair block takes milliseconds; the bound only catches a
// return to per-declaration scope walks.
func TestUnusedVariableLargeBlockIsNotSuperlinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("package gen\n\nfun huge(): Int {\n    var total = 0\n")
	for i := range 8000 {
		fmt.Fprintf(&b, "    val v%d = total + %d\n    total = v%d\n", i, i, i)
	}
	b.WriteString("    val unused = total\n    return total\n}\n")
	code := b.String()

	done := make(chan int, 1)
	go func() { done <- len(runRuleByName(t, "UnusedVariable", code)) }()
	select {
	case n := <-done:
		if n != 1 {
			t.Fatalf("findings = %d, want 1 (only `unused` is never read)", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("UnusedVariable took over 10s on an 8,000-pair block")
	}
}
