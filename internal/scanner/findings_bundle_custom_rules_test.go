package scanner

import "testing"

func TestFindingsBundleKey_CustomRules(t *testing.T) {
	base := RunFingerprint{Version: "v1", Rules: "r", Config: "c", SourceSet: "s", CrossFile: "x", XMLInputs: "xml"}
	withRules := base
	withRules.CustomRules = "custom-a"
	otherRules := base
	otherRules.CustomRules = "custom-b"
	if FindingsBundleKey(base) == FindingsBundleKey(withRules) {
		t.Error("CustomRules must participate in the bundle key")
	}
	if FindingsBundleKey(withRules) == FindingsBundleKey(otherRules) {
		t.Error("different CustomRules must give different bundle keys")
	}
	// A run without custom rule jars keeps the key it had before the field existed.
	const keyWithoutCustomRules = "6ef39589e24fcae4d210cb15c2dbe72210091dde09f9abc05260bcc884e501a4" // computed on main before CustomRules existed
	if got := FindingsBundleKey(base); got != keyWithoutCustomRules {
		t.Errorf("key without custom rules = %s, want %s", got, keyWithoutCustomRules)
	}
}

func TestConservativeDeltaPlanner_CustomRulesChangeDisablesDelta(t *testing.T) {
	prev := RunFingerprint{Version: "v1", Rules: "r", Config: "c", SourceSet: "old", CrossFile: "x", CustomRules: "custom-a"}
	cur := prev
	cur.SourceSet = "new"
	if plan := (ConservativeDeltaPlanner{}).Plan(prev, cur, []string{"/repo/A.kt"}); !plan.ReusePrevious {
		t.Fatal("control: stable CustomRules should allow delta reuse")
	}
	cur.CustomRules = "custom-b"
	if plan := (ConservativeDeltaPlanner{}).Plan(prev, cur, []string{"/repo/A.kt"}); plan.ReusePrevious {
		t.Error("a custom rule change must disable delta reuse of the prior bundle")
	}
}
