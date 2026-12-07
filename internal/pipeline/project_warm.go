package pipeline

// Warm analysis-cache plan and warm source hashing, split from project.go (#2198).

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/scanner"
)

func allowWarmResourceSourceDelta(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) bool {
	if !HasResourceSourceRules(args.ActiveRules) || warm.result == nil || len(warm.filePaths) == 0 {
		return true
	}
	if host.AndroidCacheDir == "" || warm.ruleHash == "" {
		return false
	}
	project := host.PrebuiltAndroidProject
	if project == nil {
		project = cachedDetectAndroidProject(args, host)
	}
	if project == nil || project.IsEmpty() || len(project.ResDirs) == 0 {
		return false
	}
	_, libraryFactsFP := preparseProjectFingerprints(args, host)
	if len(warm.result.CachedHashes) > 0 {
		return true
	}
	ruleHash := androidDiskRuleHash(warm.ruleHash, args, host)
	if EnsureWarmResourceSourceBundleWithHashes(
		host.AndroidCacheDir,
		warm.filePaths,
		project.ResDirs,
		warm.result.CachedHashes,
		ruleHash,
		libraryFactsFP,
		host.JavaSemanticFacts.Fingerprint(),
	) {
		return true
	}
	return HasWarmResourceSourceBundleManifest(
		host.AndroidCacheDir,
		warm.filePaths,
		project.ResDirs,
		ruleHash,
		libraryFactsFP,
		host.JavaSemanticFacts.Fingerprint(),
	)
}

func buildWarmAnalysisCachePlan(args ProjectArgs, host ProjectHostState) warmAnalysisCachePlan {
	if host.AnalysisCache == nil || !host.AnalysisCacheLookup {
		return warmAnalysisCachePlan{}
	}
	// Project-hosted oracle runs refresh facts inside IndexPhase. A findings
	// lookup before that refresh would key on prior facts and could skip parsing
	// a dependent whose semantics changed, so defer lookup to IndexPhase.
	if args.OracleEnabled {
		return warmAnalysisCachePlan{}
	}
	kotlinPaths, javaPaths := warmSourcePaths(args)
	filePaths := warmCacheFilePaths(args, kotlinPaths, javaPaths)
	ruleHash := projectAnalysisCacheRuleHash(args, host, args.EditorConfigEnabled)
	result, stats := warmAnalysisCacheResult(args, host, filePaths, ruleHash)
	plan := warmAnalysisCachePlan{
		cache:       host.AnalysisCache,
		result:      result,
		stats:       stats,
		ruleHash:    ruleHash,
		filePaths:   filePaths,
		kotlinPaths: kotlinPaths,
		javaPaths:   javaPaths,
	}
	ok, cols := loadWarmCrossFindings(args, host, plan)
	plan.crossChecked, plan.crossAllowed = true, ok
	if ok {
		plan.cross = cols
	}
	return plan
}

// warmCrossVerdict is loadWarmCrossFindings for warm, reusing the verdict the
// plan recorded when it has one.
func warmCrossVerdict(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (bool, *scanner.FindingColumns) {
	if warm.crossChecked {
		return warm.crossAllowed, warm.cross
	}
	return loadWarmCrossFindings(args, host, warm)
}

func warmAnalysisCacheResult(args ProjectArgs, host ProjectHostState, filePaths []string, ruleHash string) (*cache.Result, *cache.Stats) {
	// Dispatch writes back through the same cache, so attach before any lookup.
	attachAnalysisStore(host.AnalysisCache, host.AnalysisCacheStore, ruleHash, args.Paths, args.ActiveRules)
	if host.AnalysisCacheResult != nil && host.AnalysisCacheRuleHash == ruleHash && host.AnalysisCacheResult.TotalFiles == len(filePaths) {
		stats := host.AnalysisCacheStats
		if stats == nil {
			stats = &cache.Stats{
				Cached:    host.AnalysisCacheResult.TotalCached,
				Total:     host.AnalysisCacheResult.TotalFiles,
				LoadDurMs: 0,
			}
			if stats.Total > 0 {
				stats.HitRate = float64(stats.Cached) / float64(stats.Total)
			}
		}
		host.Reporter.Verbosef("verbose: Cache: %d/%d files cached (%d%% hit rate, reused)\n",
			host.AnalysisCacheResult.TotalCached, host.AnalysisCacheResult.TotalFiles, cacheHitPercent(host.AnalysisCacheResult))
		return host.AnalysisCacheResult, stats
	}
	start := time.Now()
	var result *cache.Result
	if host.AnalysisCacheDirty != nil {
		result = host.AnalysisCache.CheckFilesIncrementalWithOracle(filePaths, host.AnalysisCacheDirty, ruleHash, host.OracleBlobHash, args.Paths...)
	} else {
		result = host.AnalysisCache.CheckFilesWithOracle(filePaths, ruleHash, host.OracleBlobHash, args.Paths...)
	}
	stats := &cache.Stats{
		Cached:    result.TotalCached,
		Total:     result.TotalFiles,
		LoadDurMs: 0,
	}
	if result.TotalFiles > 0 {
		stats.HitRate = float64(result.TotalCached) / float64(result.TotalFiles)
	}
	host.Reporter.Verbosef("verbose: Cache: %d/%d files cached (%d%% hit rate)\n",
		result.TotalCached, result.TotalFiles, cacheHitPercent(result))
	if host.Tracker != nil {
		perf.AddEntry(host.Tracker, "cacheCheck", time.Since(start))
	}
	return result, stats
}

func cacheHitPercent(result *cache.Result) int {
	if result == nil || result.TotalFiles == 0 {
		return 0
	}
	return 100 * result.TotalCached / result.TotalFiles
}

func warmSourcePaths(args ProjectArgs) ([]string, []string) {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		if collected, err := scanner.CollectKotlinFiles(args.Paths, nil); err == nil {
			kotlinPaths = collected
		}
	}
	kotlinPaths = filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	javaPaths := args.JavaPaths
	if javaPaths == nil && NeedsJavaBeforeDispatch(args.ActiveRules) {
		if collected, err := scanner.CollectJavaFiles(args.Paths, nil); err == nil {
			javaPaths = collected
		}
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	return kotlinPaths, javaPaths
}

func warmCacheFilePaths(args ProjectArgs, kotlinPaths, javaPaths []string) []string {
	filePaths := make([]string, 0, len(kotlinPaths)+len(javaPaths))
	filePaths = append(filePaths, kotlinPaths...)
	if NeedsJavaBeforeDispatch(args.ActiveRules) {
		filePaths = append(filePaths, javaPaths...)
	}
	return filePaths
}

func canSkipRunProjectParse(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) bool {
	if warm.result == nil || warm.result.TotalFiles == 0 || warm.result.TotalCached != warm.result.TotalFiles {
		return false
	}
	if len(warm.result.CachedPaths) != len(warm.filePaths) {
		return false
	}
	allowCrossFile := warm.cross != nil
	if !allowCrossFile {
		var loaded *scanner.FindingColumns
		allowCrossFile, loaded = warmCrossVerdict(args, host, warm)
		warm.cross = loaded
	}
	allowResourceSource := allowWarmResourceSourceDelta(args, host, warm)
	if RulesNeedParsedSource(args.ActiveRules, allowCrossFile, allowResourceSource) {
		host.Reporter.Verbosef("verbose: Parse skip unavailable: active rule requires parsed source: %s\n", ParsedSourceBlockReason(args.ActiveRules, allowCrossFile, allowResourceSource))
		return false
	}
	return true
}

// testHookLoadWarmCrossFindings, when set by a test, runs on every
// loadWarmCrossFindings call.
var testHookLoadWarmCrossFindings func()

func loadWarmCrossFindings(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (bool, *scanner.FindingColumns) {
	if testHookLoadWarmCrossFindings != nil {
		testHookLoadWarmCrossFindings()
	}
	if !RulesNeedCrossOrParsedFiles(args.ActiveRules) {
		return true, nil
	}
	if host.CrossFileCacheDir == "" || host.CrossFindingsCacheDir == "" || warm.ruleHash == "" {
		return false, nil
	}
	crossRuleHash := crossFindingsRuleHash(warm.ruleHash, cacheRootKey(host.CrossFindingsCacheRepoDir, args.Paths))
	meta, ok := scanner.LoadCurrentCrossFileCacheMeta(host.CrossFileCacheDir)
	if !ok {
		return false, nil
	}
	// Cross findings are only valid for the files the index was built from.
	// After a delete or rename every remaining file can still be a per-file
	// cache hit (or a lexically irrelevant miss), and so can a file returned
	// to an earlier version (#1820), so compare the indexed Kotlin/Java paths
	// and contents with the current ones before any reuse.
	sourcePaths := crossIndexSourcePaths(args, warm)
	if !coversWarmSources(meta, sourcePaths, warm) {
		return false, nil
	}
	// XML layouts, manifests and navigation graphs feed class references into
	// the same index, and an XML edit leaves every Kotlin/Java per-file cache
	// entry valid. Compare their content hashes too. The daemon's resident
	// XML loader makes this free until a watcher event bumps its version.
	if !meta.CoversXMLFiles(warmXMLFiles(host, warm)) {
		return false, nil
	}
	if warm.result != nil && warm.result.TotalFiles > 0 && warm.result.TotalCached != warm.result.TotalFiles {
		missPaths := CacheMissPaths(warm.filePaths, warm.result)
		// The last-value slot is read without its key, so its reuse key must
		// show the same rules and tag meaning (#1893).
		if cols, tags, reuseKey, ok := scanner.LoadLastCrossFindings(host.CrossFindingsCacheDir); ok && reuseKey == lexicalReuseKey(crossRuleHash) && canReuseCrossFindingsForLexicallyIrrelevantMisses(args.ActiveRules, missPaths, tags) {
			return true, &cols
		}
		return false, nil
	}
	cols, ok := scanner.LoadCrossFindings(host.CrossFindingsCacheDir, scanner.CrossFindingsKey(meta.Fingerprint, crossRuleHash))
	if !ok {
		return false, nil
	}
	return true, &cols
}

// warmXMLFiles loads the XML files the cross-file index fingerprints, through
// the host's resident loader when it has one, the way IndexPhase does.
func warmXMLFiles(host ProjectHostState, warm warmAnalysisCachePlan) []*scanner.XMLCacheFile {
	build := func() []*scanner.XMLCacheFile {
		return scanner.LoadXMLFilesForCache(filesForPaths(warm.kotlinPaths, scanner.LangKotlin))
	}
	if host.XMLFilesLoader != nil {
		return host.XMLFilesLoader(build)
	}
	return build()
}

// warmSourceHash returns the current content hash lookup the warm
// cross-findings reuse compares against the cross-file index meta. A per-file
// cache hit supplies the hash the cache already holds for that content, so
// nothing is re-read. A per-file miss returns "": the lexically-irrelevant-miss
// check decides those. A path outside the per-file set (Java, when no rule
// needs it before dispatch) is hashed from disk; a Java edit leaves every
// Kotlin entry valid.
func warmSourceHash(warm warmAnalysisCachePlan, paths []string) func(string) string {
	analyzed := make(map[string]bool, len(warm.filePaths))
	for _, p := range warm.filePaths {
		analyzed[p] = true
	}
	// Hash the paths outside the per-file set up front, in parallel: on a
	// Java-heavy project they are most of the sources.
	var outside []string
	for _, p := range paths {
		if warm.result != nil {
			if _, ok := warm.result.CachedHashes[p]; ok || analyzed[p] {
				continue
			}
		}
		outside = append(outside, p)
	}
	disk := hashSourceFiles(outside)
	return func(path string) string {
		if warm.result != nil {
			if hash, ok := warm.result.CachedHashes[path]; ok {
				return hash
			}
			if analyzed[path] {
				return ""
			}
		}
		if hash, ok := disk[path]; ok {
			return hash
		}
		return hashSourceFile(path)
	}
}

// coversWarmSources reports whether meta's index was built from exactly
// paths, at their current content. A changed path set rejects reuse without
// reading a file, so it is checked before warmSourceHash hashes them all.
func coversWarmSources(meta scanner.CrossFileCacheMeta, paths []string, warm warmAnalysisCachePlan) bool {
	return meta.CoversSourcePaths(paths, nil) && meta.CoversSourcePaths(paths, warmSourceHash(warm, paths))
}

// testHookHashSourceFiles, when set by a test, sees every hashSourceFiles batch.
var testHookHashSourceFiles func(paths []string)

// hashSourceFiles returns hashSourceFile for each of paths, hashed on
// GOMAXPROCS workers.
func hashSourceFiles(paths []string) map[string]string {
	if testHookHashSourceFiles != nil {
		testHookHashSourceFiles(paths)
	}
	hashes := make([]string, len(paths))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(paths) {
		workers = len(paths)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int(next.Add(1) - 1); i < len(paths); i = int(next.Add(1) - 1) {
				hashes[i] = hashSourceFile(paths[i])
			}
		}()
	}
	wg.Wait()
	out := make(map[string]string, len(paths))
	for i, p := range paths {
		out[p] = hashes[i]
	}
	return out
}

// hashSourceFile returns path's content hash, or a hash no index entry has
// when it cannot be read, so reuse is refused.
func hashSourceFile(path string) string {
	hash, err := hashutil.Default().HashFile(path, nil)
	if err != nil {
		return "unreadable-source-file"
	}
	return hash
}

// crossIndexSourcePaths returns the Kotlin and Java source paths the
// cross-file index covers. The index always includes Java, while
// warm.filePaths carries Java only when a rule needs it before dispatch.
func crossIndexSourcePaths(args ProjectArgs, warm warmAnalysisCachePlan) []string {
	if NeedsJavaBeforeDispatch(args.ActiveRules) {
		return warm.filePaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		if collected, err := scanner.CollectJavaFiles(args.Paths, nil); err == nil {
			javaPaths = collected
		}
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	paths := make([]string, 0, len(warm.filePaths)+len(javaPaths))
	paths = append(paths, warm.filePaths...)
	return append(paths, javaPaths...)
}
