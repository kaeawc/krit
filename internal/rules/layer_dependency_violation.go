package rules

import (
	"fmt"
	"path/filepath"

	"github.com/kaeawc/krit/internal/arch"
	"github.com/kaeawc/krit/internal/module"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// LayerDependencyViolationRule enforces a configurable layer dependency
// matrix (e.g. ui may depend on domain, domain may depend on data).
// Inactive by default: requires project-specific layer config.
type LayerDependencyViolationRule struct {
	BaseRule
	LayerConfig *arch.LayerConfig
}

// Confidence is 0.95 — given a well-defined layer matrix, the check is
// a deterministic graph walk. False positives only occur from misconfigured
// layer definitions, not from algorithm imprecision.
func (r *LayerDependencyViolationRule) Confidence() float64 { return api.ConfidenceVeryHigh }

func (r *LayerDependencyViolationRule) ModuleAwareNeeds() ModuleAwareNeeds {
	return ModuleAwareNeeds{NeedsDependencies: true}
}

func (r *LayerDependencyViolationRule) check(ctx *api.Context) {
	pmi := ctx.ModuleIndex
	if pmi == nil || pmi.Graph == nil || r.LayerConfig == nil {
		return
	}

	violations := arch.ValidateLayers(r.LayerConfig, pmi.Graph)
	for _, v := range violations {
		mod, ok := pmi.Graph.Modules[v.SourceModule]
		if !ok {
			continue
		}
		ctx.Emit(scanner.Finding{
			File:     moduleReportFile(mod),
			Line:     1,
			Col:      1,
			RuleSet:  r.RuleSetName,
			Rule:     r.RuleName,
			Severity: r.Sev,
			Message: fmt.Sprintf("Module %s (layer %q) must not depend on %s (layer %q): %q → %q is not in the allowed matrix.",
				v.SourceModule, v.SourceLayer, v.TargetModule, v.TargetLayer, v.SourceLayer, v.TargetLayer),
		})
	}
}

// moduleReportFile is the file a module-level finding is reported at: a
// Bazel target's BUILD file, else the module's build.gradle.kts.
func moduleReportFile(mod *module.Module) string {
	if mod.BuildFile != "" {
		return mod.BuildFile
	}
	return filepath.Join(mod.Dir, "build.gradle.kts")
}
