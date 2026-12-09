package scan

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/experiment"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

func (r *runner) runProjectAnalysis(ctx context.Context) (int, error) {
	r.ruleStart = r.start
	analysis, err := pipeline.RunProjectAnalysis(ctx, r.projectInput())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2, err
	}
	r.applyProjectAnalysis(analysis)
	r.pendingFIR = analysis.PendingFindingsPass
	return 0, nil
}

func (r *runner) projectInput() pipeline.ProjectInput {
	// --no-cache is the fresh baseline warm runs are checked against, so it
	// skips every cache that serves findings, as the daemon does (#1818).
	// applyNoCache already set NoCrossFileCache for a parsed command line;
	// the NoCache check covers runners built from flags directly.
	noCrossFindings := *r.f.NoCrossFileCache || *r.f.NoCache
	host := pipeline.ProjectHostState{
		Reporter:               r.reporter,
		Tracker:                r.tracker,
		ParseCache:             r.sess.ParseCache,
		Preparse:               r.preparse,
		PrebuiltResolver:       r.resolver,
		PrebuiltLibraryFacts:   r.sess.LibraryFacts,
		PrebuiltAndroidProject: r.sess.AndroidProject,
		JavaSemanticFacts:      r.javaSemanticFacts,
		DaemonCaches: pipeline.DaemonCaches{
			JavaSemanticFactsLoader: runJavaSemanticFacts,
		},
		CrossFileCacheDir:     resolveCrossFileCacheDir(r.paths, *r.f.NoCrossFileCache),
		CrossFindingsCacheDir: resolveCrossFindingsCacheDir(r.paths, noCrossFindings),
		AnalysisCache:         r.sess.AnalysisCache,
		AnalysisCacheFilePath: r.cacheFilePath,
		AnalysisCacheLookup:   r.useCache && r.sess.AnalysisCache != nil,
		AnalysisCacheResult:   r.cacheResult,
		AnalysisCacheStats:    r.cacheStats,
		AnalysisCacheRuleHash: r.ruleHash,
		Oracle:                r.typeOracle,
		OracleBlobHash:        r.oracleBlobHash,
		OracleDaemon:          r.sess.OracleDaemon,
		StartCustomRuleDaemon: r.customRuleDaemonStarter(),
		AndroidProviders:      r.androidProviders,
		AndroidCacheDir:       r.androidCacheDir,
		AndroidCacheWriter:    r.androidCacheWriter,
	}
	if r.useCache && r.sess.AnalysisCache != nil {
		host.AnalysisCacheStore = storeCacheBackend(r.f.StoreDir, r.paths)
	}
	if r.useCache {
		host.TypeIndexCacheDir = typeinfer.TypeIndexCacheDir(oracle.FindRepoDir(r.paths))
		// Wire the bundle manifest store for one-shot CLI scans so the
		// oracle freshness gate has prior-run file stats to compare
		// against on warm runs. Without this, runOracleIndex's
		// computeStaleOraclePaths always returns nil and the lazy-load
		// short-circuit silently serves a stale types.json after an
		// in-place edit. The bundle store also opportunistically
		// short-circuits whole runs when the RunFingerprint matches
		// — that's a secondary win on top of the freshness signal.
		if repoDir := oracle.FindRepoDir(r.paths); repoDir != "" {
			host.FindingsBundleStore = scanner.DiskFindingsBundleStore{}
			host.FindingsBundleCacheRoot = repoDir
			host.PreparseBundleShortcut = r.preparseBundleShortcutEligible()
		}
	}
	if *r.f.Fir && !*r.f.NoFir {
		host.StartFindingsPass = func(ctx context.Context, parsed pipeline.ParseResult) (pipeline.PendingFindingsPass, error) {
			return firchecks.StartPass(ctx, r.firPassOptions(parsed)), nil
		}
	}
	// Run rejects invalid scope flags before the scan starts.
	onlyScope, excludeScope, _ := parseScopeFlags(r.f)
	customJars := parseCustomRuleJars(*r.f.CustomRuleJars)
	var customClasspath, customSourceDirs []string
	var customKotlin gradlemodel.KotlinSettings
	if len(customJars) > 0 {
		// What the custom-rule daemon compiles with (customRuleDaemonStarter starts it with these).
		customClasspath = effectiveOracleClasspath(r.f.modelClasspath, r.cfg)
		customSourceDirs = customRuleSourceDirs(r.f.modelSourceDirs, r.paths)
		customKotlin = r.f.modelKotlin
	}
	return pipeline.ProjectInput{
		Args: pipeline.ProjectArgs{
			ModelWarningsPrinted: shouldPreflightFIR(r.f),
			Config:               r.cfg,
			Paths:                r.paths,
			KotlinPaths:          r.files,
			JavaPaths:            r.allJavaPaths,
			ActiveRules:          r.activeRules,
			Format:               r.effectiveFormat,
			IncludeGenerated:     *r.f.IncludeGenerated,
			GeneratedSourceDirs:  r.f.modelGeneratedSourceDirs,
			GradleModelDir:       *r.f.GradleModel,
			NoGradleModel:        *r.f.NoGradleModel,
			ModuleGraphModel:     *r.f.ModuleGraphModel,
			EditorConfigEnabled:  *r.f.EditorConfig,
			Workers:              *r.f.Jobs,
			StartTime:            r.start,
			Version:              Version,
			ExperimentNames:      experiment.Current().Names(),
			JSONCompact:          *r.f.Output != "",
			OracleEnabled:        false,
			// Separates --no-type-oracle (and --depth fast) runs from
			// oracle-backed ones in the findings bundle's rule hash.
			NoTypeOracle:         *r.f.NoTypeOracle,
			NoCacheOracle:        *r.f.NoCacheOracle,
			CustomRuleJars:       customJars,
			CustomRuleClasspath:  customClasspath,
			CustomRuleSourceDirs: customSourceDirs,
			CustomRuleKotlin:     customKotlin,
			OnlyScope:            onlyScope,
			ExcludeScope:         excludeScope,
			TargetedResolution:   r.depthPreset == DepthThorough,
			ProfileDispatch:      *r.f.ProfileDispatch,
			EmitPerFileStats:     true,
		},
		Host: host,
	}
}

// preparseBundleShortcutEligible reports whether this run may be served from
// the findings bundle before parsing. Everything after the analysis that
// reads parsed sources rather than findings opts out: fixes, the FIR pass,
// and SLOs (which index the parsed files per module).
func (r *runner) preparseBundleShortcutEligible() bool {
	if *r.f.Fix || *r.f.DryRun || *r.f.FixBinary || (*r.f.Fir && !*r.f.NoFir) {
		return false
	}
	return r.cfg == nil || len(r.cfg.SLOs()) == 0
}

func parseCustomRuleJars(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (r *runner) applyProjectAnalysis(analysis pipeline.ProjectAnalysisResult) {
	r.parseResult = analysis.ParseResult
	r.parsedFiles = analysis.ParseResult.KotlinFiles
	r.sourceFiles = analysis.ParseResult.SourceFiles()
	r.javaSemanticFacts = analysis.IndexResult.JavaSemanticFacts
	r.outputJavaFiles = analysis.ParseResult.JavaFiles
	if len(analysis.IndexResult.JavaFiles) > 0 {
		r.outputJavaFiles = analysis.IndexResult.JavaFiles
	}
	r.moduleGraph = analysis.IndexResult.Graph
	r.pmi = analysis.IndexResult.ModuleIndex
	r.dispatchResult = analysis.DispatchResult
	r.cacheStats = analysis.IndexResult.CacheStats
	r.cacheResult = analysis.IndexResult.CacheResult
	r.sess.AnalysisCache = analysis.IndexResult.Cache
	r.ruleHash = analysis.IndexResult.RuleHash
	if *r.f.PerfRules {
		r.perfRuleStats = rules.SortedRuleExecutionStats(analysis.DispatchResult.Stats)
		if !*r.f.Quiet {
			reportRuleExecutionRanking(os.Stderr, r.perfRuleStats, 20)
		}
	}
	if *r.f.ProfileDispatch && len(analysis.DispatchResult.FileTimings) > 0 {
		dispatchDuration := time.Duration(analysis.PhaseTimingsMs.Dispatch) * time.Millisecond
		reportDispatchProfile(analysis.DispatchResult.FileTimings, phaseWorkerCount("ruleExecution", *r.f.Jobs, len(r.sourceFiles)), dispatchDuration)
	}
	r.allFindings = analysis.CrossFileResult.Findings.Findings()
}
