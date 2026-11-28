package rules_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// NoNameShadowing looked up each declaration's next sibling by scanning its
// block's children by index (FlatNamedChild rescans the sibling list per
// index), so a block of k statements cost O(k^3): 16 s on a 7,000-line file
// and over 10 minutes at 28,000 lines (#1868). A 4,000-statement block now
// takes milliseconds; the bound only catches a return to per-declaration
// rescans of the block.
func TestNoNameShadowingLargeBlockIsNotSuperlinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("package gen\n\nfun huge(): Int {\n    var total = 0\n")
	for i := range 4000 {
		fmt.Fprintf(&b, "    val v%d = total + %d\n    total = v%d\n", i, i, i)
	}
	b.WriteString("    val total2 = total\n    fun inner(total: Int) = total\n    return inner(total2)\n}\n")
	code := b.String()

	done := make(chan int, 1)
	go func() { done <- len(runRuleByName(t, "NoNameShadowing", code)) }()
	select {
	case n := <-done:
		// inner's parameter shadows the local `total`.
		if n != 1 {
			t.Fatalf("findings = %d, want 1 (inner's parameter shadows total)", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("NoNameShadowing took over 10s on a 4,000-statement block")
	}
}
