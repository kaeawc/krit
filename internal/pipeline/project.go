package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// RunProject runs the core scan pipeline against the given input and
// returns the formatted output bytes alongside the parsed result.
//
// The function intentionally does not own:
//   - File enumeration: callers pass Paths; ParsePhase walks them.
//   - Configuration loading: callers pass a constructed *config.Config.
//   - Fix application, baseline-audit, FIR check: those remain CLI-only.
//   - CPU/memory profiling: those wrap RunProject at the call site.
//
// Callers that need any of the above continue to use scan.Run (the CLI
// front door) or compose the phase types directly.
func RunProject(ctx context.Context, in ProjectInput) (ProjectResult, error) {
	var buf bytes.Buffer
	res, err := RunProjectStreaming(ctx, in, &buf)
	if err != nil {
		return ProjectResult{}, err
	}
	res.JSON = buf.Bytes()
	return res, nil
}

// RunProjectStreaming is the streaming form of RunProject (#60). It runs
// the same scan pipeline but writes the OutputPhase's formatted bytes
// directly into out instead of buffering them on the heap. The returned
// ProjectResult.JSON is nil — callers that need the bytes in memory
// should wrap a bytes.Buffer (RunProject does exactly that).
//
// On the JetBrains/kotlin corpus the OutputPhase JSON is ~27 MB;
// streaming it lets the daemon write directly into the response socket
// without allocating an intermediate copy per call.
func RunProjectStreaming(ctx context.Context, in ProjectInput, out io.Writer) (ProjectResult, error) {
	// The res-dir groups decide what the resource phase scans, so a run never reuses an earlier run's (#2186).
	resDirGroupsMemo.reset()
	startTime, format, err := validateAndDefaultStreaming(ctx, in, out)
	if err != nil {
		return ProjectResult{}, err
	}
	in.Args.ActiveRules = api.ResolveActiveRulesAtDepth(in.Args.ActiveRules, in.Args.TargetedResolution)
	in.Host = withLibraryScopeMemo(in.Host)
	args := in.Args
	host := in.Host

	var phaseTimings PhaseTimingsMs
	if res, ok, err := tryLoadFindingsBundleBeforeParse(ctx, startTime, format, args, host, out, &phaseTimings); ok || err != nil {
		return res, err
	}
	analysis, err := RunProjectAnalysis(ctx, in)
	if err != nil {
		return ProjectResult{}, err
	}
	if analysis.PendingFindingsPass != nil {
		defer analysis.PendingFindingsPass.Cancel()
	}
	phaseTimings = analysis.PhaseTimingsMs

	// Post-parse BundleOutput cache shortcut. When the dispatch path
	// hit a bundle (cacheHitFullBundle, including an alias saved
	// under the current key), the FindingColumns flowing
	// out of RunProjectAnalysis is byte-identical to what the prior
	// run produced. If the host's BundleOutput cache already holds
	// the formatted bytes for analysis.RunFP, we can emit them
	// directly and skip the ~100 ms FixupPhase + OutputPhase
	// re-formatting on kotlin-corpus scale.
	//
	// Gates mirror tryLoadFindingsBundleBeforeParse so the same
	// correctness envelope applies: Fix / FixBinary / DryRun all
	// force the full FixupPhase+OutputPhase route.
	// canUseBundleOutputCache catches the remaining response-shape
	// requirements (Format=json, JSONCompact, no baseline/diff
	// filtering, no custom rule jars, etc.).
	if analysis.FindingsBundleHit && canUsePostParseBundleOutputShortcut(args, host) {
		perfTimings, caches, budget := capturePerfOutputs(args, host)
		shortcutStart := time.Now()
		res, ok, err := serveBundleHitFromOutputCache(
			&analysis.CrossFileResult.Findings, analysis.RunFP,
			analysis.ParseResult.KotlinFiles, analysis.ParseResult.JavaFiles,
			args, host, out, startTime, perfTimings, caches, budget, args.gradleProjects(host))
		if err != nil {
			return ProjectResult{}, err
		}
		if ok {
			phaseTimings.Output = time.Since(shortcutStart).Milliseconds()
			res.PhaseTimingsMs = phaseTimings
			res.ParseErrors = analysis.ParseErrors
			res.Stats = analysis.Stats
			res.ParseHits = analysis.ParseHits
			res.ParseMisses = analysis.ParseMisses
			res.FileTimings = analysis.DispatchResult.FileTimings
			return res, nil
		}
		// ok=false with nil error → cache build declined (degenerate
		// FindingColumns). Fall through to FixupPhase+OutputPhase for
		// correctness.
	}

	if analysis.PendingFindingsPass != nil {
		postStart := time.Now()
		post, err := analysis.PendingFindingsPass.Finish(analysis.CrossFileResult.Findings.Findings())
		if err != nil {
			return ProjectResult{}, err
		}
		analysis.CrossFileResult.Findings = scanner.CollectFindings(post)
		perf.AddEntry(host.Tracker, "findingsPostPass", time.Since(postStart))
	}
	if host.FindingsPostPass != nil {
		postStart := time.Now()
		post := host.FindingsPostPass(analysis.ParseResult, analysis.CrossFileResult.Findings.Findings())
		analysis.CrossFileResult.Findings = scanner.CollectFindings(post)
		perf.AddEntry(host.Tracker, "findingsPostPass", time.Since(postStart))
	}

	fixupStart := time.Now()
	fixupView, err := runFixupPhase(ctx, args, analysis.CrossFileResult)
	phaseTimings.Fixup = time.Since(fixupStart).Milliseconds()
	if err != nil {
		return ProjectResult{}, err
	}
	// Phase 5: output. Writes formatted bytes directly to the
	// caller-provided writer; #60 lets the daemon stream this into
	// the response socket without an intermediate 27 MB copy.
	perfTimings, caches, budget := capturePerfOutputs(args, host)
	var perfRuleStats []rules.RuleExecutionStat
	if args.PerfRules {
		perfRuleStats = rules.SortedRuleExecutionStats(analysis.DispatchResult.Stats)
	}
	// CacheStats is gated on ShowPerf so the daemon's analyze-project
	// JSON keeps omitting the "cache" key by default; auto-forwarding
	// would silently widen the daemon's wire format.
	var cacheStatsOut *cache.Stats
	if args.ShowPerf {
		cacheStatsOut = analysis.IndexResult.CacheStats
	}
	var firDegraded *output.FirDegraded
	if host.FirDegraded != nil {
		firDegraded = host.FirDegraded()
	}
	var firCoverage *output.FirCoverage
	if host.FirCoverage != nil {
		firCoverage = host.FirCoverage()
	}
	outputStart := time.Now()
	// The same model the index phase reads, for per-project report attribution (#1635).
	gradleProjects := args.gradleProjects(host)
	outResult, err := OutputPhase{}.Run(ctx, OutputInput{
		FixupResult:      fixupView,
		FirDegraded:      firDegraded,
		FirCoverage:      firCoverage,
		GradleProjects:   gradleProjects,
		Reporter:         host.Reporter,
		Writer:           out,
		Format:           format,
		BaselinePath:     args.BaselinePath,
		DiffRef:          args.DiffRef,
		BasePath:         args.BasePath,
		AbsolutePaths:    args.AbsolutePaths,
		StartTime:        startTime,
		Version:          args.Version,
		ExperimentNames:  args.ExperimentNames,
		WarningsAsErrors: args.WarningsAsErrors,
		MinConfidence:    args.MinConfidence,
		JSONCompact:      args.JSONCompact,
		ShowPerf:         args.ShowPerf,
		PerfTimings:      perfTimings,
		PerfRuleStats:    perfRuleStats,
		CacheStats:       cacheStatsOut,
		Caches:           caches,
		CacheBudget:      budget,
	})
	phaseTimings.Output = time.Since(outputStart).Milliseconds()
	if err != nil {
		return ProjectResult{}, fmt.Errorf("output: %w", err)
	}
	stats := analysis.Stats
	stats.FindingsInErrorRegions += outResult.FindingsInErrorRegions

	return ProjectResult{
		FinalFindings:     outResult.FinalFindings,
		FilesScanned:      analysis.FilesScanned,
		FindingsCount:     outResult.FinalFindings.Len(),
		ParseErrors:       analysis.ParseErrors,
		Stats:             stats,
		ParseHits:         analysis.ParseHits,
		ParseMisses:       analysis.ParseMisses,
		Fixup:             fixupView,
		FindingsBundleHit: analysis.FindingsBundleHit,
		PhaseTimingsMs:    phaseTimings,
		FileTimings:       analysis.DispatchResult.FileTimings,
	}, nil
}

// testHookBeforeManifestData, when set by a test, runs between the analysis
// reading the sources and buildManifestData stat-ing them.
var testHookBeforeManifestData func()

// testHookIndexInput, when set by a test, observes the IndexInput a project
// run hands IndexPhase.
var testHookIndexInput func(IndexInput)

func runTestHookIndexInput(in IndexInput) {
	if testHookIndexInput != nil {
		testHookIndexInput(in)
	}
}

func runTestHookBeforeManifestData() {
	if testHookBeforeManifestData != nil {
		testHookBeforeManifestData()
	}
}

// analysisReadBound returns a time no source of the run was read before: the
// caller's start time when it is set and earlier than now, otherwise now.
// buildManifestData's racily-clean check keys off it.
func analysisReadBound(start time.Time) time.Time {
	now := time.Now()
	if !start.IsZero() && start.Before(now) {
		return start
	}
	return now
}

// RunProjectAnalysis runs the shared parse/index/dispatch/cross-file/Android
// core and returns findings before fixup and output formatting.
func RunProjectAnalysis(ctx context.Context, in ProjectInput) (ProjectAnalysisResult, error) {
	if _, _, err := validateAndDefaultStreaming(ctx, in, io.Discard); err != nil {
		return ProjectAnalysisResult{}, err
	}
	readBound := analysisReadBound(in.Args.StartTime)
	// One scan sees one read of each XML and Gradle file it anchors findings in (#1882).
	api.ResetXMLLineCache()
	in.Args.ActiveRules = api.ResolveActiveRulesAtDepth(in.Args.ActiveRules, in.Args.TargetedResolution)
	in.Host = withLibraryScopeMemo(in.Host)
	args := in.Args
	args.customRuleJarTokens = customRuleJarTokens(args.CustomRuleJars)
	args.customRulesFP = pinnedCustomRulesFingerprint(args, in.Host)
	if in.Host.PreparseBundleShortcut {
		if res, ok := preparseBundleAnalysis(args, in.Host); ok {
			return res, nil
		}
	}
	host := awaitAnalysisCacheFuture(in.Host)
	hits0, misses0 := parseCacheCounters(host.ParseCache)
	warmPlan := buildWarmAnalysisCachePlan(args, host)
	if warmPlan.cache != nil {
		host.AnalysisCache = warmPlan.cache
	}

	var phaseTimings PhaseTimingsMs
	parseStart := time.Now()
	parseResult, err := runProjectParsePhase(ctx, args, host, warmPlan)
	phaseTimings.Parse = time.Since(parseStart).Milliseconds()
	if err != nil {
		return ProjectAnalysisResult{}, fmt.Errorf("parse: %w", err)
	}
	pending, err := startPendingFindingsPass(ctx, host.StartFindingsPass, parseResult)
	if err != nil {
		return ProjectAnalysisResult{}, err
	}
	completed := false
	defer cancelPendingUnlessComplete(pending, &completed)
	// Every return below, including the early bundle hits that never reach
	// the oracle, ends the pass's wait for the oracle's decision.
	defer host.FIRCheckBroker.Done("analysis returned")

	// Augment the watcher's dirty set with paths whose on-disk stat has
	// drifted from the prior manifest's recorded FileStats. Moved ahead
	// of IndexPhase so previewPostParseBundleHit (below) sees the same
	// dirty set computeRunFingerprint will see later — both must hash
	// the same parsed contents through priorOrCompute, otherwise the
	// preview's runFP diverges from the canonical one.
	host.SourceSetDirty = augmentDirtyWithStatDrift(host, parseResult)

	// Early post-parse bundle check. When the canonical runFP we'd
	// compute after IndexPhase already matches a stored bundle, the
	// IndexPhase's codeIndexBuild + buildBaseResolver + module index
	// work is pure overhead — the bundle's FindingColumns is the only
	// output we need. Populate warmPlan.cross with the cached bundle
	// so runProjectIndexPhase's `buildCodeIndex := hasIndexBackedCrossFileRule
	// && warm.cross == nil` gate flips false and codeIndexBuild is
	// skipped. The post-IndexPhase runDispatchOrLoadBundle still calls
	// Load with the same key and short-circuits dispatch via the
	// existing cacheHitFullBundle paths.
	earlyBundle := previewBundleUnlessRepair(args, host, parseResult, warmPlan.result)
	if earlyBundle != nil {
		warmPlan.cross = earlyBundle
		// Mark warm.cross as the FULL bundle so #605's
		// runDispatchOrLoadBundle preloaded short-circuit fires
		// (saving the redundant disk Load). The analysis-cache path
		// in canSkipRunProjectParse leaves this false because it
		// only populates cross with cross-file findings — the
		// downstream still needs to run dispatch for per-file rules.
		warmPlan.crossIsFullBundle = true
	}

	indexStart := time.Now()
	indexResult, err := runProjectIndexPhase(ctx, args, host, warmPlan, parseResult)
	phaseTimings.Index = time.Since(indexStart).Milliseconds()
	// The oracle has said everything it will say. Resolving here, not only at
	// return, matters: the pass is joined after the analysis and must not wait
	// on a decision the index phase skipped or abandoned.
	host.FIRCheckBroker.Done("index phase returned")
	if err != nil {
		return ProjectAnalysisResult{}, fmt.Errorf("index: %w", err)
	}
	// The #1778 pass parsed the resolver-only files it re-analyzes (#1803);
	// the parse-error filter and other post-dispatch steps read them here.
	parseResult = mergeParsedFiles(parseResult, indexResult.ResolverParsed.Kotlin, indexResult.ResolverParsed.Java)
	// Oracle facts are produced inside IndexPhase for daemon/input-types
	// project runs. Make the current lookup available to the bundle manifest
	// builder that runs immediately afterward.
	host.OracleBlobHash = runOracleBlobLookup(args, host, warmPlan, &indexResult)
	defer endProjectAnalysisTrackers(indexResult)
	if err := loadJavaSemanticFacts(ctx, args, host, parseResult.JavaFiles, &indexResult); err != nil {
		return ProjectAnalysisResult{}, err
	}
	// The post-index glue below runs while the "crossFileAnalysis" scope
	// is open but is not cross-file work, so without these leaves the
	// time lands in crossFileAnalysis's untracked self-gap. Record each
	// as a top-level sibling on host.Tracker so warm+ABI attribution is
	// legible. (loadJavaSemanticFacts already emits "javaSemanticFacts"
	// from the loader; dispatch/android emit their own spans.)
	targetedStart := time.Now()
	perf.AddEntry(host.Tracker, "targetedResolution", time.Since(targetedStart))

	fpStart := time.Now()
	sourceInputs := fingerprintSourceInputs(parseResult, indexResult)
	host.SourceSetDirty = augmentDirtyWithAddedJavaDrift(host, parseResult, sourceInputs)
	runFP, bundleEnabled := computeRunFingerprint(args, host, sourceInputs, indexResult)
	perf.AddEntry(host.Tracker, "computeRunFingerprint", time.Since(fpStart))

	manifestStart := time.Now()
	runTestHookBeforeManifestData()
	manifestData := buildManifestData(args, host, sourceInputs, readBound, bundleEnabled)
	perf.AddEntry(host.Tracker, "buildManifestData", time.Since(manifestStart))

	var early *earlyAndroid
	dispatchResult, crossFileResult, bundleHit, dispatchTimes, err := runDispatchOrLoadBundle(ctx, args, host, indexResult, parseResult, runFP, bundleEnabled, manifestData, &early)
	if err != nil {
		_, _, _ = early.wait() // drain the early Android phase; the dispatch error wins
		return ProjectAnalysisResult{}, err
	}
	phaseTimings.Dispatch = dispatchTimes.dispatchMs
	phaseTimings.CrossFile = dispatchTimes.crossFileMs

	androidStart := time.Now()
	if err := runAndroidPhaseAndMerge(ctx, args, host, indexResult, &crossFileResult, bundleHit, early); err != nil {
		return ProjectAnalysisResult{}, err
	}
	emitProjectAnalysisDiagnostics(host.Reporter, crossFileResult.Stats.Errors, dispatchResult.Stats.Errors, parseResult.ParseErrors)
	kotlinPluginStart := time.Now()
	pluginSkip, err := runKotlinPluginRulesAndMerge(ctx, args, host, indexResult, &crossFileResult, bundleHit)
	if err != nil {
		return ProjectAnalysisResult{}, err
	}
	perf.AddEntry(host.Tracker, "kotlinPluginRules", time.Since(kotlinPluginStart))
	phaseTimings.Android = time.Since(androidStart).Milliseconds()
	filteredFindings, findingsInErrorRegions := filterColumnsByParsedErrorRegions(
		&crossFileResult.Findings,
		parseResult.KotlinFiles,
		parseResult.JavaFiles,
	)
	crossFileResult.Findings = filteredFindings
	crossFileResult.Stats.FindingsInErrorRegions += findingsInErrorRegions
	if crossFileResult.Stats.FindingsInErrorRegions > 0 {
		host.Reporter.Verbosef(
			"verbose: %d finding(s) dropped: anchored inside a parse-error region\n",
			crossFileResult.Stats.FindingsInErrorRegions,
		)
	}

	if bundleEnabled {
		bundleSaveStart := time.Now()
		bundleKey := scanner.FindingsBundleKey(runFP)
		manifestData.declHashes = bundleManifestDeclHashes(&indexResult, manifestData, bundleHit, func(key string) (scanner.FindingsBundleManifest, bool) {
			return loadBundleManifest(host, key)
		})
		manifest := buildDeltaManifest(manifestData, runFP)
		skipReason := bundleSaveSkipReason(len(crossFileResult.Stats.Errors), pluginSkip)
		findingsCacheable := skipReason == ""
		// Update the in-memory mirrors synchronously so the next analyze
		// reuses them no matter when the disk write lands. The disk write
		// itself is the slow part (~300 ms on kotlin-corpus), so defer it
		// to the daemon's background-save worker; correctness holds because
		// a not-yet-flushed disk write only costs a recompute on a daemon
		// restart, never a stale read (the resident bundle is keyed by the
		// content-addressed FindingsBundleKey).
		//
		// The resident mirror and the background save get their own
		// sorted snapshot rather than &crossFileResult.Findings: the
		// returned result shares that backing storage, and OutputPhase
		// sorts it in place while the save goroutine is still gob-
		// encoding it (#770). Pre-sorting makes the stable in-place sort
		// a no-write identity pass when a later warm hit replays the
		// resident snapshot.
		var bundleSnapshot *scanner.FindingColumns
		if !bundleHit && findingsCacheable {
			snapshot := crossFileResult.Findings.Clone()
			snapshot.SortByFileLine()
			bundleSnapshot = &snapshot
			residentBundleStash(host, bundleKey, bundleSnapshot)
		}
		if !findingsCacheable && host.Reporter != nil {
			host.Reporter.Verbosef("verbose: Findings bundle cache: save skipped after %s\n", skipReason)
		}
		storeDeltaManifestResident(host, manifestData, manifest)
		runBackgroundSave(host, func() {
			if bundleSnapshot != nil {
				_ = host.FindingsBundleStore.Save(host.FindingsBundleCacheRoot, runFP, bundleSnapshot)
			}
			_ = saveDeltaManifestDisk(host, manifestData, manifest)
		})
		perf.AddEntry(host.Tracker, "bundleSave", time.Since(bundleSaveStart))
	}

	hits1, misses1 := parseCacheCounters(host.ParseCache)
	completed = true
	return ProjectAnalysisResult{
		ParseResult:         parseResult,
		PendingFindingsPass: pending,
		IndexResult:         indexResult,
		DispatchResult:      dispatchResult,
		CrossFileResult:     crossFileResult,
		FilesScanned:        len(parseResult.KotlinFiles) + len(parseResult.JavaFiles),
		ParseErrors:         parseResult.ParseErrors,
		Stats:               crossFileResult.Stats,
		ParseHits:           hits1 - hits0,
		ParseMisses:         misses1 - misses0,
		RunFP:               runFP,
		FindingsBundleHit:   bundleHit,
		PhaseTimingsMs:      phaseTimings,
	}, nil
}

// bundleSaveSkipReason names why a run's findings must not be saved to the findings bundle, "" when they may be:
// a recovered rule panic leaves them partial, and pluginSkip is runKotlinPluginRulesAndMerge's reason.
func bundleSaveSkipReason(ruleErrors int, pluginSkip string) string {
	if ruleErrors > 0 {
		return "recovered rule panic"
	}
	return pluginSkip
}

func startPendingFindingsPass(ctx context.Context, start func(context.Context, ParseResult) (PendingFindingsPass, error), parsed ParseResult) (PendingFindingsPass, error) {
	if start == nil {
		return nil, nil
	}
	pending, err := start(ctx, parsed)
	if err != nil {
		if pending != nil {
			pending.Cancel()
		}
		return nil, fmt.Errorf("start findings pass: %w", err)
	}
	return pending, nil
}

func cancelPendingUnlessComplete(pending PendingFindingsPass, completed *bool) {
	if !*completed && pending != nil {
		pending.Cancel()
	}
}

// capturePerfOutputs snapshots the host tracker plus the global
// cacheutil stats so OutputPhase can emit them in the JSON header.
// Returns (nil, nil, nil) when args.ShowPerf is false.
func capturePerfOutputs(args ProjectArgs, host ProjectHostState) ([]perf.TimingEntry, []cacheutil.NamedCacheStats, *cacheutil.BudgetReport) {
	if !args.ShowPerf {
		return nil, nil, nil
	}
	var timings []perf.TimingEntry
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		timings = host.Tracker.GetTimings()
	}
	capBytes := args.ParseCacheCapBytes
	if capBytes == 0 {
		capBytes = cacheutil.DefaultParseCacheCapBytes
	}
	caches := cacheutil.AllStats()
	b := cacheutil.Budget(capBytes)
	return timings, caches, &b
}

func awaitAnalysisCacheFuture(host ProjectHostState) ProjectHostState {
	if host.AnalysisCache != nil || host.AnalysisCacheLoadFuture == nil {
		return host
	}
	host.AnalysisCache = host.AnalysisCacheLoadFuture.Await()
	if host.AnalysisCache == nil && host.AnalysisCacheFilePath != "" {
		host.AnalysisCache = cache.Load(host.AnalysisCacheFilePath)
	}
	if host.Tracker != nil {
		perf.AddEntry(host.Tracker, "cacheLoadAsync", host.AnalysisCacheLoadFuture.Duration())
	}
	host.AnalysisCacheLoadFuture = nil
	return host
}

// customRulesMayNeedCodeIndex reports whether a Kotlin custom rule could read
// the code index. The rules' capabilities are known only after the index
// phase, so any custom rule jar counts when the scope filter admits
// cross-file rules (rules.PluginRuleScope).
func customRulesMayNeedCodeIndex(args ProjectArgs) bool {
	return len(args.CustomRuleJars) > 0 && rules.ScopeAdmits(args.OnlyScope, args.ExcludeScope, api.ScopeCrossFile)
}

// runFixupPhase invokes FixupPhase when one of the fix knobs is set.
// Fixup runs after Android merge so cached/delta findings paths
// receive on-disk fixes too — symmetric with the CLI's ordering.
func runFixupPhase(ctx context.Context, args ProjectArgs, crossFile CrossFileResult) (FixupResult, error) {
	if !args.Fix && !args.FixBinary && !args.DryRun {
		return FixupResult{CrossFileResult: crossFile}, nil
	}
	res, err := FixupPhase{}.Run(ctx, FixupInput{
		CrossFileResult: crossFile,
		Apply:           args.Fix && !args.DryRun,
		ApplyBinary:     args.FixBinary,
		Suffix:          args.FixSuffix,
		MaxFixLevel:     args.MaxFixLevel,
		DryRunBinary:    args.DryRun,
		CountOnly:       args.DryRun,
	})
	if err != nil {
		return FixupResult{}, fmt.Errorf("fixup: %w", err)
	}
	return res, nil
}

// validateAndDefaultStreaming checks RunProjectStreaming's preconditions
// and resolves the StartTime / Format defaults. Extracted to keep the
// orchestrator under the gocyclo budget.
func validateAndDefaultStreaming(ctx context.Context, in ProjectInput, out io.Writer) (time.Time, string, error) {
	if out == nil {
		return time.Time{}, "", fmt.Errorf("RunProjectStreaming: out writer is nil")
	}
	if err := ctx.Err(); err != nil {
		return time.Time{}, "", err
	}
	args := in.Args
	if args.Config == nil {
		return time.Time{}, "", fmt.Errorf("RunProject: Config is required")
	}
	if len(args.ActiveRules) == 0 {
		return time.Time{}, "", fmt.Errorf("RunProject: ActiveRules is empty")
	}
	if len(args.Paths) == 0 {
		return time.Time{}, "", fmt.Errorf("RunProject: Paths is empty")
	}
	startTime := args.StartTime
	if startTime.IsZero() {
		startTime = time.Now()
	}
	format := args.Format
	if format == "" {
		format = "json"
	}
	return startTime, format, nil
}

// parseCacheCounters extracts the cumulative Hits/Misses pair from a
// *scanner.ParseCache. nil pc returns (0, 0). RunProject snaps these
// before and after the run so the delta is the per-call accounting.
func parseCacheCounters(pc *scanner.ParseCache) (int64, int64) {
	if pc == nil {
		return 0, 0
	}
	s := pc.Stats()
	return s.Hits, s.Misses
}
