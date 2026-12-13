package scan

import "github.com/kaeawc/krit/internal/pipeline"

// ruleHashInputs reads the run options that key the per-file analysis cache
// (pipeline.RuleHashInputs) from this scan's config and flags. It is the one
// place the CLI fills them, so a new flag-sourced cache input adds a line
// here instead of to projectInput's ProjectArgs literal (#2198).
// TestRuleHashInputsSetsEveryField fails until the new field is read here.
func (r *runner) ruleHashInputs() pipeline.RuleHashInputs {
	return pipeline.RuleHashInputs{
		Config:              r.cfg,
		EditorConfigEnabled: *r.f.EditorConfig,
		// Separates --no-type-oracle (and --depth fast) runs from
		// oracle-backed ones in the findings bundle's rule hash.
		NoTypeOracle:     *r.f.NoTypeOracle,
		ModuleGraphModel: *r.f.ModuleGraphModel,
	}
}
