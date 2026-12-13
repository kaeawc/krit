package pipeline

// The run options that key the per-file analysis cache, grouped in one place (#2198).

import (
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// RuleHashInputs are the run options folded into the per-file analysis
// cache's rule hash. ProjectArgs embeds them and RunProject hands them to
// IndexPhase whole (IndexInput.RuleHashInputs), so a new cache input that
// comes from a flag is one field here plus its fold in perFileRuleHash:
// neither ProjectArgs nor IndexInput needs a field of its own, and the
// hosted and IndexPhase hashes cannot drift apart.
type RuleHashInputs struct {
	// Config is the loaded krit.yml / .krit.yml. Required for a hosted run.
	Config *config.Config
	// EditorConfigEnabled participates in the analysis-cache rule hash.
	// CLI callers set this from --editorconfig; false preserves the
	// daemon's existing hash contract.
	EditorConfigEnabled bool
	// NoTypeOracle mirrors --no-type-oracle for hosted runs. It forces the
	// oracle off and folds a marker into the rule hash so every cache keyed
	// on it (analysis cache, cross-file findings, findings bundles) is kept
	// apart from oracle-backed runs over the same sources.
	NoTypeOracle bool
	// ModuleGraphModel mirrors --module-graph-model: the Bazel target graph
	// module-aware rules read instead of discovered modules (#1694).
	ModuleGraphModel string
}

// perFileRuleHash is the one place the per-file analysis cache's rule hash is
// composed from the run's inputs, for both the hosted run
// (projectRuleHashForArgs) and IndexPhase (computeRuleHash, runCacheLoad).
// A new input that changes per-file verdicts is folded in here, so the two
// paths cannot drift apart (#2198). ruleNames already carry NoTypeOracle
// (cacheRuleNames). Project-level facts (SDK levels, library facts and
// scopes) are added on top by indexAnalysisRuleHash and
// projectAnalysisCacheRuleHash.
func perFileRuleHash(ruleNames []string, activeRules []*api.Rule, scanPaths []string, in RuleHashInputs) string {
	ruleHash := cache.ComputeCacheKeyHash(ruleNames, in.Config, in.EditorConfigEnabled)
	ruleHash = withOracleIdentity(ruleHash, scanPaths)
	ruleHash = withProjectRootIdentity(ruleHash, scanPaths)
	return withPerFileModuleGraph(ruleHash, activeRules, scanPaths, in.ModuleGraphModel)
}
