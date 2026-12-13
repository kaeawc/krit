package serve

import (
	"reflect"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
)

// ruleHashInputs is the daemon's one source of the per-file cache key options
// for both buildProjectInput and the strict-verify baseline (#2198). A field
// added to pipeline.RuleHashInputs must either be read from the request or
// be listed here as one the daemon deliberately leaves unset.
func TestServeRuleHashInputsSetsEveryField(t *testing.T) {
	unsetByDaemon := map[string]bool{
		// false keeps the daemon's existing hash contract.
		"EditorConfigEnabled": true,
		// --module-graph-model scans run in-process.
		"ModuleGraphModel": true,
	}
	got := ruleHashInputs(daemon.AnalyzeProjectArgs{NoTypeOracle: true}, config.NewConfig())
	v := reflect.ValueOf(got)
	for i := range v.NumField() {
		name := v.Type().Field(i).Name
		if zero := v.Field(i).IsZero(); zero != unsetByDaemon[name] {
			t.Errorf("RuleHashInputs.%s: zero = %v, want %v; read it from the request or list it in unsetByDaemon", name, zero, unsetByDaemon[name])
		}
	}
}
