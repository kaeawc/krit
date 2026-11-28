package oracle

import (
	"testing"

	"github.com/kaeawc/krit/internal/typeinfer"
)

// krit-fir's class facts don't record the `fun` modifier, so an oracle
// interface takes IsFunInterface from the source index of the same class:
// ObjectLiteralToLambda reports a literal of a fun interface declared in
// another file only through it (#2033). A plain interface stays plain, and
// the oracle's shared entry is not modified.
func TestCompositeClassHierarchyTakesFunInterfaceFromSource(t *testing.T) {
	fake := NewFakeOracle()
	fake.Classes["app.Callback"] = &typeinfer.ClassInfo{Name: "Callback", FQN: "app.Callback", Kind: "interface"}
	fake.Classes["app.Plain"] = &typeinfer.ClassInfo{Name: "Plain", FQN: "app.Plain", Kind: "interface"}
	source := hierarchyOnlyFallback{classes: map[string]*typeinfer.ClassInfo{
		"app.Callback": {Name: "Callback", FQN: "app.Callback", Kind: "interface", IsFunInterface: true},
		"app.Plain":    {Name: "Plain", FQN: "app.Plain", Kind: "interface"},
	}}
	c := NewCompositeResolver(fake, source)

	if got := c.ClassHierarchy("app.Callback"); got == nil || !got.IsFunInterface {
		t.Fatalf("app.Callback = %+v, want IsFunInterface from the source declaration", got)
	}
	if fake.Classes["app.Callback"].IsFunInterface {
		t.Error("the oracle's shared entry was modified")
	}
	if got := c.ClassHierarchy("app.Plain"); got == nil || got.IsFunInterface {
		t.Fatalf("app.Plain = %+v, want a plain interface", got)
	}
}
