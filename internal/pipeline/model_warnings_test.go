package pipeline

import (
	"bytes"
	"testing"

	"github.com/kaeawc/krit/internal/diag"
)

// A module-shard run reports the Gradle model's warnings only when no FIR preflight printed them (#2131).
func TestModelWarnfFollowsTheFIRPreflight(t *testing.T) {
	var out bytes.Buffer
	in := IndexInput{Reporter: &diag.Reporter{Warning: &out}}
	warnf := in.modelWarnf()
	if warnf == nil {
		t.Fatal("an oracle-only run must report the model's warnings")
	}
	warnf("warning: gradle model: %s\n", "x")
	if out.String() != "warning: gradle model: x\n" {
		t.Fatalf("out = %q", out.String())
	}
	in.ModelWarningsPrinted = true
	if in.modelWarnf() != nil {
		t.Fatal("a --fir scan's preflight printed the warnings; the module-shard run must not repeat them")
	}
}
