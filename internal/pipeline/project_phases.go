package pipeline

// Index and parse phases of RunProjectAnalysis, split from project.go (#2198).

import (
	"context"
	"fmt"

	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

func runProjectIndexPhase(ctx context.Context, args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, parseResult ParseResult) (IndexResult, error) {
	hasIndexBackedCrossFileRule, hasParsedFilesRule, hasModuleAwareRule := ClassifyCrossFileNeeds(args.ActiveRules)
	// IndexPhase's runCodeIndexBuild and runModuleIndexBuild treat a
	// nil parent tracker as "this phase is disabled" and early-return
	// without producing CodeIndex / Graph / ModuleIndex. That coupling
	// is correct when perf timing is the only consumer, but it silently
	// drops cross-file / module-aware findings when callers (like the
	// daemon, which sets host.Tracker to a nil interface unless --perf
	// is requested) leave host.Tracker unset. Fall back to a no-op
	// tracker so the IndexPhase steps still execute. Issue: warm-path
	// daemon returns ~31k fewer findings than in-process on Signal-
	// Android because ModuleDeadCode / cross-file rules see nil Graph
	// / CodeIndex.
	hostTracker := host.Tracker
	if hostTracker == nil {
		hostTracker = perf.New(false)
	}
	var crossTracker perf.Tracker
	if hasIndexBackedCrossFileRule || hasParsedFilesRule {
		crossTracker = hostTracker.Serial("crossFileAnalysis")
	}
	// Mirror the bundle-hit gate for moduleAwareAnalysis: when
	// warm.cross is non-nil the module phase is skipped, so opening
	// the parent scope just produces a wall-clock measurement of
	// "everything else after parse" with no useful children.
	var moduleTracker perf.Tracker
	if hasModuleAwareRule && warm.cross == nil {
		moduleTracker = hostTracker.Serial("moduleAwareAnalysis")
	}
	scanRoot := "."
	if len(args.Paths) > 0 {
		scanRoot = args.Paths[0]
	}
	moduleNeeds := rules.CollectModuleAwareNeeds(args.ActiveRules)
	// When warm.cross is non-nil, the early bundle preview has
	// confirmed a stored
	// bundle that runDispatchOrLoadBundle will Load with the same
	// runFP. Both DispatchPhase and CrossFilePhase short-circuit on
	// the bundle hit, and runAndroidPhaseAndMerge /
	// runKotlinPluginRulesAndMerge skip when bundleHit=true. Module-
	// aware rules run through the same dispatch+crossfile path, so
	// they also won't fire. Skipping the module-index build here
	// avoids ~300-400 ms of crossFileAnalysis time on kotlin-corpus
	// warm+ABI.
	buildModuleIndex := hasModuleAwareRule && warm.cross == nil
	buildCodeIndex := warm.cross == nil &&
		(hasIndexBackedCrossFileRule || moduleNeeds.NeedsIndex || customRulesMayNeedCodeIndex(args))
	indexInput := IndexInput{
		CustomRuleJars:           len(args.CustomRuleJars) > 0,
		ParseResult:              parseResult,
		Preparse:                 host.Preparse,
		PrebuiltResolver:         host.PrebuiltResolver,
		PrebuiltLibraryFacts:     host.PrebuiltLibraryFacts,
		PrebuiltAndroidProject:   host.PrebuiltAndroidProject,
		libraryScopes:            host.libraryScopes,
		LibraryFactsCache:        host.LibraryFactsCache,
		CodeIndexCache:           host.CodeIndexCache,
		CodeIndexSnapshotLoader:  host.CodeIndexSnapshotLoader,
		CodeIndexSnapshotSaver:   host.CodeIndexSnapshotSaver,
		XMLFilesLoader:           host.XMLFilesLoader,
		JavaSourceIndexCache:     host.JavaSourceIndexCache,
		ResolverCache:            host.ResolverCache,
		ResolverFingerprintCache: host.ResolverFingerprintCache,
		AndroidProjectCache:      host.AndroidProjectCache,
		CrossFileCacheDir:        host.CrossFileCacheDir,
		CrossFindingsCacheDir:    host.CrossFindingsCacheDir,
		CrossFindingsRootKey:     cacheRootKey(host.CrossFindingsCacheRepoDir, args.Paths),
		TypeIndexCacheDir:        host.TypeIndexCacheDir,
		ResidentFileTypeInfo:     host.ResidentFileTypeInfo,
		Reporter:                 host.Reporter,
		Tracker:                  host.Tracker,
		Verbose:                  host.Reporter.VerboseEnabled(),
		FIRCheckBroker:           host.FIRCheckBroker,
		WarnedModelDirs:          args.WarnedModelDirs,
		FIRIncrementalDir:        host.FIRIncrementalDir,
		BuildCodeIndex:           buildCodeIndex,
		CrossFileParentTracker:   crossTracker,
		CrossFileJobsFlag:        args.Workers,
		CrossFileJavaPaths:       args.JavaPaths,
		GeneratedSourceDirs:      args.GeneratedSourceDirs,
		IncludeGenerated:         args.IncludeGenerated,
		ParseCache:               host.ParseCache,
		BuildModuleIndex:         buildModuleIndex,
		// Skip buildBaseResolver on bundle-hit candidates: the early
		// preview has already proved a stored bundle will hit, so
		// result.Resolver is never read by the downstream dispatch /
		// cross-file / Android / kotlin-plugin work (all gated on
		// bundleHit). Saves ~128 ms on kotlin-corpus warm+ABI.
		SkipBaseResolver:    warm.cross != nil,
		ModuleParentTracker: moduleTracker,
		ModuleScanRoot:      scanRoot,
		ModuleJobsFlag:      args.Workers,
		ModuleHasAwareRule:  hasModuleAwareRule,
		GradleModelDir:      args.GradleModelDir,
		NoGradleModel:       args.NoGradleModel,
		ModuleGraphModel:    args.ModuleGraphModel,
		InputTypesPath:      args.InputTypesPath,
		OracleClasspath:     args.OracleClasspath,
		OracleSourceDirs:    args.OracleSourceDirs,
		OracleJvmTarget:     args.OracleJvmTarget,
		OracleKotlin:        args.OracleKotlin,
		NoCacheOracle:       args.NoCacheOracle,
		Thorough:            args.TargetedResolution,
	}
	wireOracleHandles(&indexInput, args, host)
	if warm.result == nil {
		wireAnalysisCacheLookup(&indexInput, args, host)
	}
	wireRuleHashInputs(&indexInput, args, host)
	runTestHookIndexInput(indexInput)
	indexResult, err := IndexPhase{Workers: args.Workers}.Run(ctx, indexInput)
	if err != nil {
		return IndexResult{}, err
	}
	if moduleTracker != nil && (indexResult.Graph == nil || len(indexResult.Graph.Modules) == 0) {
		moduleTracker.End()
		moduleTracker = nil
	}
	indexResult.CrossFileParentTracker = crossTracker
	indexResult.ModuleParentTracker = moduleTracker
	completeRunProjectIndexResult(args, host, warm, &indexResult)
	if n := invalidateResolverDependents(&indexResult, func(kotlin, java []string) ([]*scanner.File, []*scanner.File, error) {
		return parseFilesByPath(ctx, args, host, kotlin, java)
	}); n > 0 && host.Reporter != nil {
		host.Reporter.Verbosef("verbose: analysis cache: re-analyzing %d cached files whose resolver facts changed\n", n)
	}
	if n := invalidateBundleResolverDependents(&indexResult, priorBundleManifestLoader(args, host)); n > 0 && host.Reporter != nil {
		host.Reporter.Verbosef("verbose: findings bundle: %d files resolve through declarations changed since the bundle was saved\n", n)
	}
	return indexResult, nil
}

func endProjectAnalysisTrackers(indexResult IndexResult) {
	if indexResult.CrossFileParentTracker != nil {
		indexResult.CrossFileParentTracker.End()
	}
	if indexResult.ModuleParentTracker != nil {
		indexResult.ModuleParentTracker.End()
	}
}

func completeRunProjectIndexResult(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult *IndexResult) {
	if host.Oracle != nil && indexResult.Oracle == nil {
		indexResult.Oracle = host.Oracle
	}
	if host.OracleBlobHash != nil && indexResult.OracleBlobHash == nil {
		indexResult.OracleBlobHash = host.OracleBlobHash
	}
	if host.OracleDaemon != nil && indexResult.Daemon == nil {
		indexResult.Daemon = host.OracleDaemon
	}
	indexResult.Cache = host.AnalysisCache
	indexResult.CacheBackgroundSave = host.BackgroundSave
	indexResult.Jobs = args.Workers
	indexResult.ProfileDispatch = args.ProfileDispatch
	indexResult.EmitPerFileStats = args.EmitPerFileStats
	indexResult.SkipRuleTiming = !args.ShowPerf && !args.PerfRules && !args.ProfileDispatch && (host.Tracker == nil || !host.Tracker.IsEnabled())
	indexResult.Reporter = host.Reporter
	indexResult.Tracker = host.Tracker
	// WarmCrossFindings carries the pre-loaded findings forward to
	// runDispatchOrLoadBundle so it can short-circuit the disk Load
	// when previewPostParseBundleHit already produced the bundle.
	// Lifted out of the warm.result branch (which gates on the
	// analysis-cache hit) because the early bundle preview runs
	// independently and may populate warm.cross even when warm.result
	// is nil. Without this lift, warm+ABI on a cold-analysis-cache
	// daemon would Load the bundle twice — once in the preview, once
	// in runDispatchOrLoadBundle's cacheHitFullBundle path.
	if warm.cross != nil {
		indexResult.WarmCrossFindings = warm.cross
		indexResult.WarmCrossFindingsAreBundle = warm.crossIsFullBundle
	}
	if warm.result != nil {
		indexResult.CacheResult = warm.result
		indexResult.RuleHash = warm.ruleHash
		indexResult.CacheFilePath = host.AnalysisCacheFilePath
		indexResult.CacheStats = warm.stats
	}
	if host.AnalysisCache == nil {
		return
	}
	indexResult.CacheFilePath = host.AnalysisCacheFilePath
	indexResult.CacheScanPaths = args.Paths
	indexResult.Version = args.Version
	if indexResult.RuleHash == "" {
		indexResult.RuleHash = projectAnalysisCacheRuleHash(args, host, false)
	}
}

func loadJavaSemanticFacts(ctx context.Context, args ProjectArgs, host ProjectHostState, javaFiles []*scanner.File, indexResult *IndexResult) error {
	if host.JavaSemanticFacts != nil {
		indexResult.JavaSemanticFacts = host.JavaSemanticFacts
		return nil
	}
	if host.JavaSemanticFactsLoader == nil || !api.NeedsJavaFacts(args.ActiveRules) || len(javaFiles) == 0 {
		return nil
	}
	facts, warning, err := host.JavaSemanticFactsLoader(ctx, args.Paths, javaFiles, indexResult.LibraryFacts, host.Tracker)
	if err != nil {
		return fmt.Errorf("java semantic facts: %w", err)
	}
	if warning != "" {
		host.Reporter.Warnf("warning: %s\n", warning)
	} else if facts != nil {
		host.Reporter.Verbosef("verbose: Java semantic facts loaded (%d calls, %d classes)\n", len(facts.Calls), len(facts.Classes))
	}
	indexResult.JavaSemanticFacts = facts
	return nil
}

func runProjectParsePhase(ctx context.Context, args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (ParseResult, error) {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		kotlinPaths = warm.kotlinPaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		javaPaths = warm.javaPaths
	}
	if canSkipRunProjectParse(args, host, warm) {
		host.Reporter.Verbosef("verbose: Skipped parse; findings cache covers %d files and no active phase needs parsed sources\n", len(warm.filePaths))
		if host.Tracker != nil {
			host.Tracker.TrackVoid("parse", func() {})
		}
		return ParseResult{
			Config:      args.Config,
			ActiveRules: args.ActiveRules,
			KotlinFiles: filesForPaths(kotlinPaths, scanner.LangKotlin),
			KotlinPaths: append([]string(nil), kotlinPaths...),
			JavaFiles:   filesForPaths(javaPaths, scanner.LangJava),
			Paths:       args.Paths,

			PartialSources: true,
		}, nil
	}
	allowCrossFile := warm.cross != nil
	if !allowCrossFile {
		allowCrossFile, _ = warmCrossVerdict(args, host, warm)
	}
	allowResourceSource := allowWarmResourceSourceDelta(args, host, warm)
	missOnly := CanParseOnlyCacheMisses(args.ActiveRules, warm.result, warm.result != nil, allowCrossFile, allowResourceSource)
	// Resolver rules alone need no full parse when the type-index cache
	// can give the resolver the unparsed files' declarations (#1803).
	resolverOnly := !missOnly && canIndexResolverFromTypeIndex(args, host, warm) &&
		parsedSourceReason(args.ActiveRules, allowCrossFile, allowResourceSource, true) == ""
	var resolverOnlyFiles []*scanner.File
	var resolverOnlyInfos map[string]*typeinfer.FileTypeInfo
	if missOnly || resolverOnly {
		allKotlin, allJava := kotlinPaths, javaPaths
		kotlinPaths = CacheMissPaths(kotlinPaths, warm.result)
		javaPaths = CacheMissPaths(javaPaths, warm.result)
		if resolverOnly {
			var reparseKotlin, reparseJava []string
			resolverOnlyFiles, resolverOnlyInfos, reparseKotlin, reparseJava = loadResolverOnlyFiles(host,
				cachedPaths(allKotlin, warm.result), cachedPaths(allJava, warm.result))
			kotlinPaths = append(kotlinPaths, reparseKotlin...)
			javaPaths = append(javaPaths, reparseJava...)
			host.Reporter.Verbosef("verbose: Resolver indexes %d cached files from the type-index cache; %d without an entry are parsed\n",
				len(resolverOnlyFiles), len(reparseKotlin)+len(reparseJava))
		}
		missOnly = true
		host.Reporter.Verbosef("verbose: Parsing %d cache-miss files; findings cache covers %d/%d files\n", len(kotlinPaths), warm.result.TotalCached, warm.result.TotalFiles)
	} else if warm.result != nil && warm.result.TotalCached > 0 {
		host.Reporter.Verbosef("verbose: Parse miss-only unavailable: %s (cross=%t resourceSource=%t)\n",
			ParsedSourceBlockReason(args.ActiveRules, allowCrossFile, allowResourceSource), allowCrossFile, allowResourceSource)
	}
	// The cross-file phase collects Java on its own, after the resolver is
	// built; a rule that needs Java before dispatch (the resolver indexes
	// Java classes, #1885) needs it from the parse phase.
	skipJavaCollection := len(javaPaths) == 0 && allowCrossFile && !NeedsJavaBeforeDispatch(args.ActiveRules)
	parseInput := projectParseInput(args, host, kotlinPaths, javaPaths, skipJavaCollection)
	parsed, ok := host.Preparse.Take(parseInput)
	if !ok {
		var err error
		if parsed, err = (ParsePhase{Workers: args.Workers}).Run(ctx, parseInput); err != nil {
			return parsed, err
		}
	}
	// Only the misses parsed: hashing this result would key the bundle on
	// the misses alone, so a later state whose misses match loads this
	// state's findings although other files changed since.
	parsed.PartialSources = parsed.PartialSources || missOnly
	parsed.ResolverOnlyFiles = resolverOnlyFiles
	parsed.ResolverOnlyInfos = resolverOnlyInfos
	return parsed, nil
}

// projectParseInput is the parse phase input for the given paths. The background parse
// (StartPreparse) builds its input here too, so the two cannot drift apart.
func projectParseInput(args ProjectArgs, host ProjectHostState, kotlinPaths, javaPaths []string, skipJavaCollection bool) ParseInput {
	return ParseInput{
		Config:              args.Config,
		Paths:               args.Paths,
		ActiveRules:         args.ActiveRules,
		IncludeGenerated:    args.IncludeGenerated,
		GeneratedSourceDirs: args.GeneratedSourceDirs,
		KotlinPaths:         kotlinPaths,
		JavaPaths:           javaPaths,
		Workers:             args.Workers,
		SkipJavaCollection:  skipJavaCollection,
		Reporter:            host.Reporter,
		Tracker:             host.Tracker,
		ParseCache:          host.ParseCache,
		ResidentFiles:       host.ResidentFiles,
	}
}
