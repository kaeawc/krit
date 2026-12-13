package serve

import (
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/pipeline"
)

// ruleHashInputs reads the run options that key the per-file analysis cache
// (pipeline.RuleHashInputs) from a daemon analyze request. buildProjectInput
// and the strict-verify baseline both use it, so the two runs key the cache
// the same way and a new cache input the daemon carries adds a line here
// only (#2198).
//
// EditorConfigEnabled and ModuleGraphModel stay zero: false editorconfig is
// the daemon's existing hash contract, and --module-graph-model scans run
// in-process. TestServeRuleHashInputsSetsEveryField fails until a new field
// is read here or added to its list of fields the daemon leaves unset.
func ruleHashInputs(args daemon.AnalyzeProjectArgs, cfg *config.Config) pipeline.RuleHashInputs {
	return pipeline.RuleHashInputs{
		Config:       cfg,
		NoTypeOracle: args.NoTypeOracle,
	}
}
