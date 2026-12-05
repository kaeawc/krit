package scan

import (
	"flag"
	"testing"

	"github.com/kaeawc/krit/internal/perf"
)

func TestModuleGraphModelForcesInProcessScan(t *testing.T) {
	fs := flag.NewFlagSet("krit", flag.ContinueOnError)
	f := registerScanFlags(fs)
	if err := fs.Parse([]string{"--module-graph-model", "module-graph.json"}); err != nil {
		t.Fatal(err)
	}
	if daemonCompatibleFlags(f) {
		t.Fatal("--module-graph-model must run in-process: the daemon wire does not carry it")
	}
	r := &runner{f: f, sess: &Session{}, tracker: perf.New(false)}
	if got := r.projectInput().Args.ModuleGraphModel; got != "module-graph.json" {
		t.Errorf("ProjectArgs.ModuleGraphModel = %q", got)
	}
}
