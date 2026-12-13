package scan

import (
	"flag"
	"reflect"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/perf"
)

// ruleHashInputs is the CLI's one source of the per-file cache key options
// (#2198). With every source set, every RuleHashInputs field must be set, so
// a field added to pipeline.RuleHashInputs without a line in ruleHashInputs
// fails here; projectInput must hand the struct over unchanged.
func TestRuleHashInputsSetsEveryField(t *testing.T) {
	f := registerScanFlags(flag.NewFlagSet("krit", flag.ContinueOnError))
	*f.EditorConfig = true
	*f.NoTypeOracle = true
	*f.ModuleGraphModel = "module-graph.json"
	r := &runner{f: f, sess: &Session{}, cfg: config.NewConfig(), tracker: perf.New(false)}

	got := r.ruleHashInputs()
	v := reflect.ValueOf(got)
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			t.Errorf("ruleHashInputs leaves RuleHashInputs.%s unset; read it from its flag", v.Type().Field(i).Name)
		}
	}
	if args := r.projectInput().Args; !reflect.DeepEqual(args.RuleHashInputs, got) {
		t.Errorf("projectInput RuleHashInputs = %+v, want %+v", args.RuleHashInputs, got)
	}
}
