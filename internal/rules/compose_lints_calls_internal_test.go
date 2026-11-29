package rules

import "testing"

// TestComposeLintsNotNullOperandParserShape pins the tree-sitter shape composeLintsNotNullOperand relies on: `x!!`
// is a postfix_expression whose first child is the operand and whose `!!` follows it; `x++` is not unwrapped.
func TestComposeLintsNotNullOperandParserShape(t *testing.T) {
	file := parseInlineForInternalTest(t, `package demo

fun f(modifier: Any?, counter: Int) {
    modifier!!.toString()
    (modifier!!).hashCode()
    var c = counter
    c++
}
`)
	var operands, others []string
	file.FlatWalkNodes(0, "postfix_expression", func(n uint32) {
		if operand := composeLintsNotNullOperand(file, n); operand != 0 {
			operands = append(operands, file.FlatType(operand)+":"+file.FlatNodeText(operand))
		} else {
			others = append(others, file.FlatNodeText(n))
		}
	})
	if got, want := len(operands), 2; got != want {
		t.Fatalf("operands %q, want 2 `modifier!!` operands", operands)
	}
	for _, o := range operands {
		if o != "simple_identifier:modifier" {
			t.Errorf("operand %q, want simple_identifier:modifier", o)
		}
	}
	if len(others) != 1 || others[0] != "c++" {
		t.Errorf("non-!! postfix expressions %q, want [c++]", others)
	}
}
