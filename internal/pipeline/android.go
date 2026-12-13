package pipeline

// AndroidPhase runs project-level Android analysis: manifest, resource,
// Gradle, and icon rules. The phase owns the async resource/icon scan
// providers, dispatch wiring, and perf tracking. All three Android rule
// families dispatch through the unified rules.Dispatcher.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
)

// AndroidInput is the entry value for the Android phase.
type AndroidInput struct {
	// moduleGraphs shares the module graph Run builds between withRtlMains
	// and withResourceModules.
	moduleGraphs *moduleGraphMemo
	// libraryScopes is the run's library scope memo; nil builds the scope here.
	libraryScopes *libraryScopeMemo
	// gradleModelDir is the Gradle model the library scope reads; "" keeps the project-wide view.
	gradleModelDir string
	// Project is the detected Android project (manifest paths, res dirs,
	// gradle paths). When nil or empty, Run returns an empty result
	// without doing any work.
	Project *android.Project
	// ActiveRules is used to derive the set of active rule names (for
	// icon rule dispatch) and resource dependency mask.
	ActiveRules []*api.Rule
	// Dispatcher routes manifest/resource/gradle rule execution. When
	// nil, Run returns no findings (but still walks the project for
	// parity with the pre-refactor empty-dispatcher behavior).
	Dispatcher *rules.Dispatcher
	// SourceFiles are parsed Kotlin files. Resource-backed source rules run
	// over these once the merged ResourceIndex is available.
	SourceFiles []*scanner.File
	// SourcePaths is the collected source set used to validate warm
	// resource-source bundle cache hits when parsing was skipped.
	SourcePaths []string
	// SourceHashes are content hashes for SourcePaths already validated by
	// the incremental findings cache. They let warm Android resource-source
	// bundle loads avoid rehashing every source file after parse skip.
	SourceHashes map[string]string
	// ParseSources, when set, parses source paths SourceFiles lacks (a warm
	// run that parsed only its cache misses), for a resource rule that reads
	// the whole source set. Nil leaves such a rule SourceFiles alone, and its
	// findings uncached when that is not every path.
	ParseSources func(paths []string) ([]*scanner.File, error)
	// ruleSources is the run's shared view of the whole source set, installed
	// by withResourceRuleSources.
	ruleSources *resourceRuleSources
	// buildInfoKeys computes the build-info parts of the run's resource keys once, installed by
	// withResourceBuildInfoKeys.
	buildInfoKeys *resourceBuildInfoKeys
	// Providers is an optional async scan provider bundle. When nil,
	// Run constructs one lazily using sysres.CPUs() workers.
	Providers *AndroidProjectProviders
	// Tracker, when non-nil, receives manifestAnalysis / resourceAnalysis
	// / gradleAnalysis child Trackers.
	Tracker perf.Tracker

	// RuleHash is the active-rule + config fingerprint produced by
	// cache.ComputeCacheKeyHash. Reserved for the upcoming
	// android-findings-cache: any change in active rules or their config
	// must invalidate cached project-level findings, so we plumb it now
	// even though Run does not yet read it.
	RuleHash string
	// LibraryFactsFP is the fingerprint of the library-model facts
	// (Gradle, version-catalog, dependency-derived facts) that Android
	// rules consume. A change here means library-aware findings must be
	// recomputed. Plumbed for android-findings-cache.
	LibraryFactsFP string
	// JavaSemanticFactsFP is the fingerprint of the Java semantic facts
	// (call sites, class shells) that Android rules consume. Plumbed for
	// android-findings-cache.
	JavaSemanticFactsFP string

	// CacheDir is the android-findings-cache root for this run. When
	// empty, the phase falls back to the un-cached path.
	CacheDir string
	// CacheWriter persists fresh cache entries asynchronously. When nil,
	// the phase falls back to the un-cached path.
	CacheWriter *scanner.AndroidCacheWriter
	// GradleFindingsCache, when non-nil, memoizes per-gradle-file
	// findings across analyzes. Daemon callers wire this to a
	// WorkspaceState-resident map; cache keys include the content
	// hash + rule hash so config changes invalidate. CLI passes nil.
	GradleFindingsCache func(key string, build func() (scanner.FindingColumns, bool)) (scanner.FindingColumns, bool)
	// MarkedRoot is the scan's marked project root, "" when unmarked. It
	// keys GradleFindingsCache, which outlives a root moving between nested
	// markers while rule excludes match root-relative paths (#1855).
	MarkedRoot string

	// BackgroundSave, when non-nil, runs the resource-source bundle
	// manifest disk write on the daemon's background-save worker instead
	// of inline on the warm analyze critical path. The resident manifest
	// mirror is updated synchronously first, so a not-yet-flushed write
	// only costs a recompute on daemon restart, never a stale read. CLI
	// callers leave it nil and the write runs inline.
	// Wired from ProjectHostState.BackgroundSave.
	BackgroundSave func(fn func())
	// ResidentResourceSourceManifest / StoreResidentResourceSourceManifest
	// mirror the on-disk resource-source bundle manifest in daemon memory,
	// keyed by manifestKey. The delta path reads the mirror before the
	// on-disk JSON load and writes it on every save. Both nil in CLI mode.
	// Wired from ProjectHostState.{,Store}ResidentResourceSourceManifest.
	ResidentResourceSourceManifest      func(key string) (resourceSourceBundleManifest, bool)
	StoreResidentResourceSourceManifest func(key string, manifest resourceSourceBundleManifest)
}

// AndroidResult is the output of the Android phase.
type AndroidResult struct {
	// Findings holds every finding produced during the phase, already
	// stamped through the dispatcher's rule/finding post-processing.
	Findings scanner.FindingColumns
	// Stats captures recovered project-scope rule panics from the dispatcher.
	Stats rules.RunStats
}

// AndroidPhase is the Phase wrapper for project-level Android analysis.
type AndroidPhase struct{}

// Name implements Phase.
func (AndroidPhase) Name() string { return "android" }

// androidResourceDeps computes the AndroidDataDependency mask for the
// active rule set, restricted to resource-related dependency bits.
func (AndroidPhase) androidResourceDeps(activeRules []*api.Rule) rules.AndroidDataDependency {
	var resourceDeps rules.AndroidDataDependency
	for _, rule := range activeRules {
		if rule == nil {
			continue
		}
		dep := rules.AndroidDataDependency(rule.AndroidDeps)
		if dep&(rules.AndroidDepValues|rules.AndroidDepLayout|rules.AndroidDepResources|rules.AndroidDepValuesStrings|rules.AndroidDepValuesPlurals|rules.AndroidDepValuesArrays|rules.AndroidDepValuesExtraText) != 0 {
			resourceDeps |= dep
		}
	}
	return resourceDeps
}

type androidPhaseNeeds struct {
	manifest  bool
	resources bool
	icons     bool
	gradle    bool
}

func (n androidPhaseNeeds) any() bool {
	return n.manifest || n.resources || n.icons || n.gradle
}

func classifyAndroidPhaseNeeds(activeRules []*api.Rule) androidPhaseNeeds {
	var needs androidPhaseNeeds
	for _, rule := range activeRules {
		if rule == nil {
			continue
		}
		deps := rules.AndroidDataDependency(rule.AndroidDeps)
		if rule.Needs.Has(api.NeedsManifest) || deps&rules.AndroidDepManifest != 0 {
			needs.manifest = true
		}
		if rule.Needs.Has(api.NeedsResources) || deps&(rules.AndroidDepLayout|rules.AndroidDepValues) != 0 {
			needs.resources = true
		}
		if deps&rules.AndroidDepIcons != 0 {
			needs.icons = true
		}
		if rule.Needs.Has(api.NeedsGradle) || deps&rules.AndroidDepGradle != 0 {
			needs.gradle = true
		}
	}
	return needs
}

// hasResourceRulesReadingSources reports whether an active resource rule
// reads the parsed sources (NeedsParsedFiles; OnClick). Its findings then
// depend on the sources, so every cache of resource-rule output keys on them.
func hasResourceRulesReadingSources(activeRules []*api.Rule) bool {
	for _, rule := range activeRules {
		if rule != nil && rule.Needs.Has(api.NeedsParsedFiles) && rules.RuleScope(rule) == api.ScopeResource {
			return true
		}
	}
	return false
}

func hasResourceSourceRules(activeRules []*api.Rule) bool {
	for _, rule := range activeRules {
		if rule == nil || !rule.Needs.Has(api.NeedsResources) || len(rule.NodeTypes) == 0 {
			continue
		}
		for _, lang := range api.RuleLanguages(rule) {
			if lang != scanner.LangXML {
				return true
			}
		}
	}
	return false
}

// gradleCacheStats counts cache outcomes during the gradle loop.
type gradleCacheStats struct {
	hits   int
	misses int
	skips  int
}

func saveAndroidFindingsIfCacheable(in AndroidInput, key string, cols scanner.FindingColumns, cacheable bool) {
	if cacheable && in.CacheWriter != nil && key != "" {
		in.CacheWriter.Save(in.CacheDir, key, cols)
	}
}

func combineCacheability(current, next bool) bool {
	return current && next
}

func (AndroidPhase) gradleBundleFingerprint(paths []string) (string, bool) {
	h := hashutil.Hasher().New()
	if !writePathHashes(h, "gradle", paths) || !writeGradlePropertiesHashes(h, paths) {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// runGradlePhase iterates over all Gradle paths, parses each (or loads
// cached findings), dispatches Gradle rules on miss, and queues fresh
// entries on the writer. Cross-file context — version catalogs and
// dependency closures — is captured in libraryFactsFP, which is part of
// every cache key. So a `libs.versions.toml` edit invalidates every
// Gradle entry; a single build script edit only invalidates that one.
func (p AndroidPhase) runGradlePhase(in AndroidInput, collector *scanner.FindingCollector) (readParseDur, rulesDur time.Duration, stats gradleCacheStats) {
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	var bundleKey string
	var bundleCollector *scanner.FindingCollector
	if cacheable {
		if bundleFP, ok := p.gradleBundleFingerprint(in.Project.GradlePaths); ok {
			bundleKey = in.gradleBundleKey(bundleFP)
			if cached, hit := scanner.LoadAndroidFindings(in.CacheDir, bundleKey); hit {
				collector.AppendColumns(&cached)
				stats.hits = len(in.Project.GradlePaths)
				return 0, 0, stats
			}
			bundleCollector = scanner.NewFindingCollector(len(in.Project.GradlePaths) * 4)
		}
	}
	bundleCacheable := true
	memo := hashutil.Default()
	for _, path := range in.Project.GradlePaths {
		// In-memory daemon cache: keyed by (contentHash, ruleHash) so a
		// rule-config change forces a fresh dispatch. Falls through to
		// the disk-cache and uncached paths when no resident cache is
		// wired (CLI path).
		if in.GradleFindingsCache != nil {
			contentHash, herr := memo.HashFile(path, nil)
			if herr == nil {
				key := path + "\x00" + contentHash + "\x00" + in.RuleHash + "\x00" + gradlePropertiesKey(path) + "\x00" + in.MarkedRoot
				var rpdur, rdur time.Duration
				cols, resultCacheable := in.GradleFindingsCache(key, func() (scanner.FindingColumns, bool) {
					c, ok, rp, rd := p.runGradleOne(in, path)
					rpdur, rdur = rp, rd
					return c, ok
				})
				readParseDur += rpdur
				rulesDur += rdur
				collector.AppendColumns(&cols)
				if bundleCollector != nil {
					bundleCollector.AppendColumns(&cols)
				}
				bundleCacheable = combineCacheability(bundleCacheable, resultCacheable)
				continue
			}
		}
		if cacheable {
			contentHash, err := memo.HashFile(path, nil)
			if err != nil {
				stats.skips++
			} else {
				key := in.gradleKey(path, contentHash)
				if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, key); ok {
					collector.AppendColumns(&cached)
					if bundleCollector != nil {
						bundleCollector.AppendColumns(&cached)
					}
					stats.hits++
					continue
				}
				stats.misses++
				cols, resultCacheable, rpdur, rdur := p.runGradleOne(in, path)
				readParseDur += rpdur
				rulesDur += rdur
				collector.AppendColumns(&cols)
				if bundleCollector != nil {
					bundleCollector.AppendColumns(&cols)
				}
				saveAndroidFindingsIfCacheable(in, key, cols, resultCacheable)
				bundleCacheable = combineCacheability(bundleCacheable, resultCacheable)
				continue
			}
		}
		cols, resultCacheable, rpdur, rdur := p.runGradleOne(in, path)
		readParseDur += rpdur
		rulesDur += rdur
		collector.AppendColumns(&cols)
		if bundleCollector != nil {
			bundleCollector.AppendColumns(&cols)
		}
		bundleCacheable = combineCacheability(bundleCacheable, resultCacheable)
	}
	if bundleKey != "" && bundleCollector != nil && bundleCacheable {
		in.CacheWriter.Save(in.CacheDir, bundleKey, *bundleCollector.Columns())
	}
	return readParseDur, rulesDur, stats
}

// runGradleOne reads, parses, and dispatches Gradle rules for a single
// build script. Returns empty columns when the file can't be read or
// parsed.
func (AndroidPhase) runGradleOne(in AndroidInput, path string) (scanner.FindingColumns, bool, time.Duration, time.Duration) {
	readParseStart := time.Now()
	content, err := os.ReadFile(path)
	if err != nil {
		return scanner.FindingColumns{}, true, time.Since(readParseStart), 0
	}
	cfg, err := android.ParseBuildGradleContent(string(content))
	readParseDur := time.Since(readParseStart)
	if err != nil {
		return scanner.FindingColumns{}, true, readParseDur, 0
	}
	if in.Dispatcher == nil {
		return scanner.FindingColumns{}, true, readParseDur, 0
	}
	ruleStart := time.Now()
	file := scanner.ParseGradleScript(context.Background(), path, content, cfg)
	installAndroidSuppression(file, in.Dispatcher.ProjectRoot())
	raw, cacheable := in.Dispatcher.RunGradle(file, cfg)
	cols := filterAndroidSuppressedFindings(file, raw)
	return cols, cacheable, readParseDur, time.Since(ruleStart)
}

// installAndroidSuppression gives project-scope files the same suppression
// filter the per-file dispatcher receives from ParsePhase. Manifest, resource,
// and icon files currently have no Content or FlatTree, so their filters only
// carry path excludes (a no-op today); inline krit:ignore/@Suppress works for
// Gradle (.kts). Keep this hook for future XML content plumbing.
func installAndroidSuppression(file *scanner.File, projectRoot string) {
	if file == nil || file.Suppression != nil {
		return
	}
	file.Suppression = scanner.BuildSuppressionFilterAt(file, nil, rules.GetAllRuleExcludes(), "", projectRoot).WithRuleAliases(rules.AllSuppressionAliases()).WithExcludedRules(rules.ScriptPolicyExcludes(file))
	file.SuppressionIdx = file.Suppression.Annotations()
}

func filterAndroidSuppressedFindings(file *scanner.File, cols scanner.FindingColumns) scanner.FindingColumns {
	if file == nil || file.Suppression == nil || cols.Len() == 0 {
		return cols
	}
	return cols.FilterRows(func(row int) bool {
		// A rule can report on a sibling file such as gradle.properties; the script's suppressions do not apply there.
		if cols.FileAt(row) != file.Path {
			return true
		}
		return !file.Suppression.IsSuppressedAtColumn(cols.RuleAt(row), cols.RuleSetAt(row), cols.LineAt(row), cols.ColumnAt(row))
	})
}

func (p AndroidPhase) runManifestSubphase(in AndroidInput, collector *scanner.FindingCollector, tracker perf.Tracker) {
	manifestTracker := tracker.Serial("manifestAnalysis")
	manifests := &parsedManifests{}
	manifestParseDur, manifestRuleDur, manifestStats := p.runManifestPhase(in, manifests, collector)
	p.runManifestSourcePass(in, manifests, collector, manifestTracker)
	perf.AddEntry(manifestTracker, "manifestParse", manifestParseDur)
	perf.AddEntry(manifestTracker, "manifestRuleChecks", manifestRuleDur)
	if manifestStats.hits+manifestStats.misses+manifestStats.skips > 0 {
		perf.AddEntryDetails(manifestTracker, "manifestCache", 0, map[string]int64{
			"hits":   int64(manifestStats.hits),
			"misses": int64(manifestStats.misses),
			"skips":  int64(manifestStats.skips),
		}, nil)
	}
	manifestTracker.End()
}

func (p AndroidPhase) runResourceSubphase(in AndroidInput, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, needResources bool, needIcons bool, providers *AndroidProjectProviders, collector *scanner.FindingCollector, tracker perf.Tracker) {
	resourceTracker := tracker.Serial("resourceAnalysis")
	t := androidResourceTimings{measureCPU: resourceTracker.IsEnabled()}
	var resourceStats resourceCacheStats
	var resourceSourceIndexes []*android.ResourceIndex
	var resourceBundleCollector *scanner.FindingCollector
	resDirFPs := in.newResDirFingerprints()
	androidFindingsCacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	needResourceSource := hasResourceSourceRules(in.ActiveRules) && (len(in.SourceFiles) > 0 || len(in.SourcePaths) > 0)
	if p.tryWarmResourceSubphase(in, resourceDeps, valueKinds, needResources, needIcons, needResourceSource, androidFindingsCacheable, &resDirFPs, collector, resourceTracker) {
		return
	}
	warmResourceIndexHit := false
	if idx, stats, ok := p.tryWarmResourceIndexBundle(in, resourceDeps, valueKinds, needResources, needIcons, needResourceSource, androidFindingsCacheable, &resDirFPs, collector); ok {
		resourceSourceIndexes = append(resourceSourceIndexes, idx)
		resourceStats = stats
		warmResourceIndexHit = true
	}
	if !warmResourceIndexHit {
		if needResources && androidFindingsCacheable {
			resourceBundleCollector = scanner.NewFindingCollector(len(in.Project.ResDirs) * 8)
		}
		var resourceBundleCacheable bool
		resourceSourceIndexes, resourceBundleCacheable = p.runResourceDirs(in, resourceDeps, valueKinds, needResources && androidFindingsCacheable, needIcons, needResourceSource, providers, collector, resourceBundleCollector, &resDirFPs, &t, &resourceStats)
		if resourceBundleCollector != nil && resourceBundleCacheable {
			mergedResourceFP := mergedResourceIndexFingerprintWith(in.Project.ResDirs, &resDirFPs)
			in.CacheWriter.Save(in.CacheDir, in.resourceBundleKey(mergedResourceFP, resourceDeps, valueKinds, resourceStats.readsSources), *resourceBundleCollector.Columns())
		}
	}
	perf.AddEntry(resourceTracker, "resourceDirScan", t.waitDur)
	perf.AddEntry(resourceTracker, "resourceDirScanCPUTime", t.scanCPUTime)
	perf.AddEntry(resourceTracker, "resourceDirScanCPU", t.scanDur)
	perf.AddEntry(resourceTracker, "layoutDirScan", t.layoutScanDur)
	perf.AddEntry(resourceTracker, "valuesDirScanCPU", t.valuesScanDur)
	perf.AddEntry(resourceTracker, "valuesFileRead", t.valuesReadDur)
	perf.AddEntry(resourceTracker, "valuesXMLParseCPU", t.valuesParseDur)
	perf.AddEntry(resourceTracker, "valuesIndexBuild", t.valuesIndexDur)
	perf.AddEntry(resourceTracker, "resourceMerge", t.mergeDur)
	perf.AddEntry(resourceTracker, "maxLayoutDirScan", t.maxLayoutDur)
	perf.AddEntry(resourceTracker, "maxValuesDirScan", t.maxValuesDur)
	perf.AddEntry(resourceTracker, "maxDrawableDirScan", t.maxDrawableDur)
	perf.AddEntry(resourceTracker, "drawableDirScan", t.drawableScanDur)
	perf.AddEntry(resourceTracker, "resourceRuleChecks", t.rulesDur)
	perf.AddEntry(resourceTracker, "resourceRuleChecksCPUTime", t.rulesCPUTime)
	if resourceStats.hits+resourceStats.misses+resourceStats.skips > 0 {
		perf.AddEntryDetails(resourceTracker, "resourceCache", 0, map[string]int64{
			"hits":   int64(resourceStats.hits),
			"misses": int64(resourceStats.misses),
			"skips":  int64(resourceStats.skips),
		}, nil)
	}
	if needResourceSource {
		p.runResourceSourceSubphase(in, resourceSourceIndexes, resDirFPs, androidFindingsCacheable, collector, resourceTracker, &t)
	}
	perf.AddEntry(resourceTracker, "iconScan", t.iconWaitDur)
	perf.AddEntry(resourceTracker, "iconScanCPU", t.iconScanDur)
	perf.AddEntry(resourceTracker, "iconScanCPUTime", t.iconScanCPUTime)
	perf.AddEntry(resourceTracker, "iconRuleChecks", t.iconRulesDur)
	perf.AddEntry(resourceTracker, "iconRuleChecksCPUTime", t.iconRulesCPUTime)
	resourceTracker.End()
}

// runResourceDirs runs every resDir concurrently and merges results in resDir
// order. It returns the merged indexes for resource-source rules and whether
// every dir's findings are cacheable.
func (p AndroidPhase) runResourceDirs(in AndroidInput, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, fingerprint, needIcons, needResourceSource bool, providers *AndroidProjectProviders, collector, resourceBundleCollector *scanner.FindingCollector, resDirFPs *resDirFingerprints, t *androidResourceTimings, resourceStats *resourceCacheStats) ([]*android.ResourceIndex, bool) {
	resourceBundleCacheable := true
	var resourceSourceIndexes []*android.ResourceIndex
	resDirs := in.Project.ResDirs
	groupDirs := make([][]string, len(resDirs))
	{
		at := make(map[string]int, len(resDirs))
		for i, resDir := range resDirs {
			at[resDir] = i
		}
		for _, g := range resDirGroupsOf(resDirs).groups {
			groupDirs[at[g.Dir]] = g.Dirs
		}
	}
	fps := make([]string, len(resDirs))
	if fingerprint {
		for i, resDir := range resDirs {
			if groupDirs[i] != nil {
				fps[i] = resDirFPs.fingerprint(resDir)
			}
		}
	}
	results := make([]resourceDirResult, len(resDirs))
	runOne := func(i int) {
		r := &results[i]
		r.t.measureCPU = t.measureCPU
		r.collector = scanner.NewFindingCollector(8)
		if resourceBundleCollector != nil {
			r.bundle = scanner.NewFindingCollector(8)
		}
		r.idx, r.cacheable = p.runResourceDir(in, resDirs[i], groupDirs[i], fps[i], resourceDeps, valueKinds, needIcons, needResourceSource, providers, r.collector, r.bundle, &r.t, &r.stats)
	}
	forEachParallel(len(resDirs), sysres.CPUs(), runOne)
	// Merge in resDir order so output matches the serial loop.
	for i := range results {
		r := &results[i]
		collector.AppendColumns(r.collector.Columns())
		if resourceBundleCollector != nil {
			resourceBundleCollector.AppendColumns(r.bundle.Columns())
		}
		t.add(&r.t)
		resourceStats.hits += r.stats.hits
		resourceStats.misses += r.stats.misses
		resourceStats.skips += r.stats.skips
		resourceStats.readsSources = resourceStats.readsSources || r.stats.readsSources
		resourceBundleCacheable = resourceBundleCacheable && r.cacheable
		if r.idx != nil {
			resourceSourceIndexes = append(resourceSourceIndexes, r.idx)
		}
	}
	return resourceSourceIndexes, resourceBundleCacheable
}

func (p AndroidPhase) tryWarmResourceSubphase(in AndroidInput, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, needResources, needIcons, needResourceSource, cacheable bool, resDirFPs *resDirFingerprints, collector *scanner.FindingCollector, resourceTracker perf.Tracker) bool {
	if !cacheable || !needResourceSource || needIcons || in.Project == nil || in.Dispatcher == nil {
		return false
	}
	var sourceStats resourceSourceCacheStats
	warmCollector := scanner.NewFindingCollector(len(in.Project.ResDirs) * 8)
	resourceStats, ok := in.loadWarmResourceFindings(resourceDeps, valueKinds, needResources, resDirFPs, warmCollector)
	if !ok {
		return false
	}
	mergedResourceFP := mergedResourceIndexFingerprintWith(in.Project.ResDirs, resDirFPs)
	sourceSetFP, sourceCount, ok := in.warmResourceSourceBundleFingerprint()
	if !ok {
		return false
	}
	cached, ok := scanner.LoadAndroidFindings(in.CacheDir, in.resourceSourceBundleKey(sourceSetFP, mergedResourceFP))
	if !ok {
		return false
	}
	warmCollector.AppendColumns(&cached)
	collector.AppendColumns(warmCollector.Columns())
	sourceStats.hits = sourceCount
	sourceStats.bundles = 1
	perf.AddEntry(resourceTracker, "resourceDirScan", 0)
	perf.AddEntry(resourceTracker, "resourceDirScanCPUTime", 0)
	perf.AddEntry(resourceTracker, "resourceDirScanCPU", 0)
	perf.AddEntry(resourceTracker, "layoutDirScan", 0)
	perf.AddEntry(resourceTracker, "valuesDirScanCPU", 0)
	perf.AddEntry(resourceTracker, "valuesFileRead", 0)
	perf.AddEntry(resourceTracker, "valuesXMLParseCPU", 0)
	perf.AddEntry(resourceTracker, "valuesIndexBuild", 0)
	perf.AddEntry(resourceTracker, "resourceMerge", 0)
	perf.AddEntry(resourceTracker, "maxLayoutDirScan", 0)
	perf.AddEntry(resourceTracker, "maxValuesDirScan", 0)
	perf.AddEntry(resourceTracker, "maxDrawableDirScan", 0)
	perf.AddEntry(resourceTracker, "drawableDirScan", 0)
	perf.AddEntry(resourceTracker, "resourceRuleChecks", 0)
	perf.AddEntry(resourceTracker, "resourceRuleChecksCPUTime", 0)
	if resourceStats.hits+resourceStats.misses+resourceStats.skips > 0 {
		perf.AddEntryDetails(resourceTracker, "resourceCache", 0, map[string]int64{
			"hits":   int64(resourceStats.hits),
			"misses": int64(resourceStats.misses),
			"skips":  int64(resourceStats.skips),
		}, nil)
	}
	perf.AddEntry(resourceTracker, "resourceSourceRuleChecks", 0)
	perf.AddEntryDetails(resourceTracker, "resourceSourceCache", 0, map[string]int64{
		"hits":    int64(sourceStats.hits),
		"misses":  int64(sourceStats.misses),
		"skips":   int64(sourceStats.skips),
		"bundles": int64(sourceStats.bundles),
	}, nil)
	perf.AddEntry(resourceTracker, "iconScan", 0)
	perf.AddEntry(resourceTracker, "iconScanCPU", 0)
	perf.AddEntry(resourceTracker, "iconScanCPUTime", 0)
	perf.AddEntry(resourceTracker, "iconRuleChecks", 0)
	perf.AddEntry(resourceTracker, "iconRuleChecksCPUTime", 0)
	resourceTracker.End()
	return true
}

func (in AndroidInput) loadWarmResourceFindings(resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, needResources bool, resDirFPs *resDirFingerprints, warmCollector *scanner.FindingCollector) (resourceCacheStats, bool) {
	var resourceStats resourceCacheStats
	if !needResources || resourceDeps&(rules.AndroidDepLayout|rules.AndroidDepValues) == 0 {
		return resourceStats, true
	}
	for _, g := range resDirGroupsOf(in.Project.ResDirs).groups {
		cached, _, ok := in.loadResourceDirFindings(g.Dir, resDirFPs.fingerprint(g.Dir), resourceDeps, valueKinds)
		if !ok {
			return resourceStats, false
		}
		warmCollector.AppendColumns(&cached)
		resourceStats.hits++
	}
	return resourceStats, true
}

// loadResourceBundleFindings is loadResourceDirFindings for the bundle of
// every res directory: source-free when no rule read the sources for any.
func (in AndroidInput) loadResourceBundleFindings(mergedFP string, deps rules.AndroidDataDependency, valueKinds android.ValuesScanKind) (scanner.FindingColumns, bool) {
	if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, in.resourceBundleKey(mergedFP, deps, valueKinds, false)); ok {
		return cached, true
	}
	if !hasResourceRulesReadingSources(in.ActiveRules) {
		return scanner.FindingColumns{}, false
	}
	key := in.resourceBundleKey(mergedFP, deps, valueKinds, true)
	if key == "" {
		return scanner.FindingColumns{}, false
	}
	return scanner.LoadAndroidFindings(in.CacheDir, key)
}

func (in AndroidInput) warmResourceSourceBundleFingerprint() (string, int, bool) {
	if len(in.SourceFiles) > 0 {
		if sourceSetFP, ok := in.resourceSourceSetFingerprintReusingHashes(); ok {
			return sourceSetFP, len(in.SourceFiles), true
		}
	}
	if len(in.SourcePaths) > 0 && len(in.SourceHashes) > 0 {
		sourceSetFP, ok := resourceSourceEntriesFingerprintFromHashes(in.SourcePaths, in.SourceHashes)
		if ok {
			return sourceSetFP, len(in.SourcePaths), true
		}
	}
	if len(in.SourcePaths) > 0 {
		sourceSetFP, ok := resourceSourceSetFingerprintFromPaths(in.SourcePaths)
		return sourceSetFP, len(in.SourcePaths), ok
	}
	return "", len(in.SourceFiles), false
}

func (p AndroidPhase) tryWarmResourceIndexBundle(in AndroidInput, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, needResources, needIcons, needResourceSource, cacheable bool, resDirFPs *resDirFingerprints, collector *scanner.FindingCollector) (*android.ResourceIndex, resourceCacheStats, bool) {
	var stats resourceCacheStats
	if !cacheable || !needResourceSource || needIcons || in.Project == nil || in.Dispatcher == nil || len(in.SourceFiles) == 0 {
		return nil, stats, false
	}
	warmCollector := scanner.NewFindingCollector(len(in.Project.ResDirs) * 8)
	mergedResourceFP := mergedResourceIndexFingerprintWith(in.Project.ResDirs, resDirFPs)
	if needResources && resourceDeps&(rules.AndroidDepLayout|rules.AndroidDepValues) != 0 {
		if cached, ok := in.loadResourceBundleFindings(mergedResourceFP, resourceDeps, valueKinds); ok {
			warmCollector.AppendColumns(&cached)
			stats.hits = len(in.Project.ResDirs)
		} else {
			for _, g := range resDirGroupsOf(in.Project.ResDirs).groups {
				cached, _, ok := in.loadResourceDirFindings(g.Dir, resDirFPs.fingerprint(g.Dir), resourceDeps, valueKinds)
				if !ok {
					return nil, stats, false
				}
				warmCollector.AppendColumns(&cached)
				stats.hits++
			}
		}
	}
	idx, ok := loadMergedResourceIndexBundle(in.CacheDir, in.resourceSourceIndexBundleKey(mergedResourceFP, resourceDeps, valueKinds))
	if !ok {
		return nil, stats, false
	}
	collector.AppendColumns(warmCollector.Columns())
	return idx, stats, true
}

func (p AndroidPhase) runResourceSourceSubphase(in AndroidInput, resourceSourceIndexes []*android.ResourceIndex, resDirFPs resDirFingerprints, cacheable bool, collector *scanner.FindingCollector, resourceTracker perf.Tracker, t *androidResourceTimings) {
	var sourceStats resourceSourceCacheStats
	var mergedResourceFP string
	if cacheable && len(in.SourceFiles) > 0 && len(resourceSourceIndexes) > 0 {
		mergedResourceFP = mergedResourceIndexFingerprintWith(in.Project.ResDirs, &resDirFPs)
	}
	t.sourceRulesDur, sourceStats = p.runResourceSourceRules(in, resourceSourceIndexes, mergedResourceFP, collector)
	perf.AddEntry(resourceTracker, "resourceSourceRuleChecks", t.sourceRulesDur)
	if sourceStats.hits+sourceStats.misses+sourceStats.skips > 0 {
		perf.AddEntryDetails(resourceTracker, "resourceSourceCache", 0, map[string]int64{
			"hits":    int64(sourceStats.hits),
			"misses":  int64(sourceStats.misses),
			"skips":   int64(sourceStats.skips),
			"bundles": int64(sourceStats.bundles),
		}, nil)
	}
}

func (p AndroidPhase) runGradleSubphase(in AndroidInput, collector *scanner.FindingCollector, tracker perf.Tracker) {
	gradleTracker := tracker.Serial("gradleAnalysis")
	gradleReadParseDur, gradleRulesDur, gradleStats := p.runGradlePhase(in, collector)
	perf.AddEntry(gradleTracker, "gradleReadParse", gradleReadParseDur)
	perf.AddEntry(gradleTracker, "gradleRuleChecks", gradleRulesDur)
	if gradleStats.hits+gradleStats.misses+gradleStats.skips > 0 {
		perf.AddEntryDetails(gradleTracker, "gradleCache", 0, map[string]int64{
			"hits":   int64(gradleStats.hits),
			"misses": int64(gradleStats.misses),
			"skips":  int64(gradleStats.skips),
		}, nil)
	}
	gradleTracker.End()
}

func projectRulePanicCount(dispatcher *rules.Dispatcher) int {
	if dispatcher == nil {
		return 0
	}
	return len(dispatcher.ProjectRuleStats().Errors)
}

func saveAndroidProjectBundle(in AndroidInput, key string, cols scanner.FindingColumns, cacheable bool) {
	if key != "" && in.CacheWriter != nil && cacheable {
		in.CacheWriter.Save(in.CacheDir, key, cols)
	}
}

// describedViewRuleID is the layout rule that skips views whose description source code sets.
const describedViewRuleID = "ClickableViewAccessibilityResource"

// withDescribedViewNames scans the project's source files for views that get a content description at
// runtime, hands the names to the dispatcher, and folds them into the cache key so findings are
// recomputed when the set changes.
func (in AndroidInput) withDescribedViewNames() AndroidInput {
	if in.Dispatcher == nil || !anyRuleNamed(in.ActiveRules, describedViewRuleID) {
		return in
	}
	var sources [][]byte
	if len(in.SourceFiles) > 0 {
		for _, f := range in.SourceFiles {
			sources = append(sources, f.Content)
		}
	} else {
		for _, path := range in.SourcePaths {
			if !strings.HasSuffix(path, ".kt") && !strings.HasSuffix(path, ".java") {
				continue
			}
			if data, err := os.ReadFile(path); err == nil {
				sources = append(sources, data)
			}
		}
	}
	names := rules.ComputeDescribedViewNames(sources)
	in.Dispatcher.SetDescribedViewNames(names)
	if in.RuleHash != "" {
		sorted := make([]string, 0, len(names))
		for name := range names {
			sorted = append(sorted, name)
		}
		sort.Strings(sorted)
		sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
		in.RuleHash += "|described=" + hex.EncodeToString(sum[:8])
	}
	return in
}

// unusedResourceRuleIDs are the rules that need to know which resources source code refers to. InconsistentLayout
// only reports ids that source reads.
var unusedResourceRuleIDs = []string{"UnusedResources", "UnusedIds", "InconsistentLayout"}

// withResourceCodeRefs scans the project's source files for R.type.name references and view binding
// classes, hands them to the dispatcher, and folds them into the cache key so findings are recomputed
// when the set changes.
func (in AndroidInput) withResourceCodeRefs() AndroidInput {
	if in.Dispatcher == nil {
		return in
	}
	wanted := false
	for _, id := range unusedResourceRuleIDs {
		wanted = wanted || anyRuleNamed(in.ActiveRules, id)
	}
	if !wanted {
		return in
	}
	var sources [][]byte
	if len(in.SourceFiles) > 0 {
		for _, f := range in.SourceFiles {
			sources = append(sources, f.Content)
		}
	} else {
		for _, path := range in.SourcePaths {
			if !strings.HasSuffix(path, ".kt") && !strings.HasSuffix(path, ".java") {
				continue
			}
			if data, err := os.ReadFile(path); err == nil {
				sources = append(sources, data)
			}
		}
	}
	refs := rules.ComputeResourceCodeRefs(sources)
	if in.Project != nil {
		// Every module's res directories, its other source sets' included (#2186), whichever module runs first.
		refs.ResRoots = append([]string(nil), resDirGroupsOf(in.Project.ResDirs).dirs...)
	}
	in.Dispatcher.SetResourceCodeRefs(refs)
	if in.RuleHash != "" {
		var keys []string
		for key := range refs.Refs {
			keys = append(keys, key)
		}
		for key := range refs.Bindings {
			keys = append(keys, "binding:"+key)
		}
		sort.Strings(keys)
		sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
		in.RuleHash += "|resrefs=" + hex.EncodeToString(sum[:8])
		// Each module's result depends on every other module's resources, manifests and build scripts.
		if in.Project != nil {
			in.RuleHash += "|resproject=" + mergedResourceIndexFingerprint(in.Project.ResDirs)[:16] +
				"|resfiles=" + fileContentsFingerprint(append(append([]string(nil), in.Project.ManifestPaths...), in.Project.GradlePaths...))
		}
	}
	return in
}

// Run implements Phase.
func (p AndroidPhase) Run(ctx context.Context, in AndroidInput) (AndroidResult, error) {
	if err := ctx.Err(); err != nil {
		return AndroidResult{}, err
	}
	if in.Project == nil || in.Project.IsEmpty() {
		return AndroidResult{}, nil
	}

	needs := classifyAndroidPhaseNeeds(in.ActiveRules)
	if !needs.any() {
		return AndroidResult{}, nil
	}

	in = in.withSDKLevels()
	in.moduleGraphs = &moduleGraphMemo{}
	in = in.withRtlMains()
	in = in.withResourceModules()
	in = in.withLibraryScope()
	in = in.withDescribedViewNames()
	in = in.withResourceCodeRefs()
	in = in.withResourceRuleSources()
	in = in.withResourceBuildInfoKeys()

	collector := scanner.NewFindingCollector(len(in.Project.ManifestPaths)*4 + len(in.Project.ResDirs)*8 + len(in.Project.GradlePaths)*4)
	projectPanicCount := projectRulePanicCount(in.Dispatcher)

	resourceDeps := p.androidResourceDeps(in.ActiveRules)
	valueKinds := androidValuesScanKinds(resourceDeps)
	tracker := in.Tracker
	if tracker == nil {
		tracker = perf.New(false)
	}
	providers := in.Providers
	if providers == nil {
		providers = NewAndroidProjectProviders(in.Project, CollectAndroidDependenciesV2(in.ActiveRules), sysres.CPUs(), tracker.IsEnabled())
	}

	projectBundleKey := ""
	if in.CacheDir != "" && in.RuleHash != "" && len(in.SourceFiles) == 0 {
		resDirFPs := in.newResDirFingerprints()
		if key, ok := in.androidProjectBundleKey(needs, resourceDeps, valueKinds, &resDirFPs); ok {
			if cached, hit := scanner.LoadAndroidFindings(in.CacheDir, key); hit {
				perf.AddEntryDetails(tracker, "androidProjectCache", 0, map[string]int64{
					"hits": 1,
				}, nil)
				return AndroidResult{Findings: cached}, nil
			}
			projectBundleKey = key
			perf.AddEntryDetails(tracker, "androidProjectCache", 0, map[string]int64{
				"misses": 1,
			}, nil)
		}
	}

	// The subphases are independent, so run them concurrently into their own
	// collectors and append in manifest, resource, gradle order for stable output.
	var manifestCol, resourceCol, gradleCol *scanner.FindingCollector
	var wg sync.WaitGroup
	if needs.manifest {
		manifestCol = scanner.NewFindingCollector(len(in.Project.ManifestPaths) * 4)
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.runManifestSubphase(in, manifestCol, tracker)
		}()
	}
	if needs.gradle {
		gradleCol = scanner.NewFindingCollector(len(in.Project.GradlePaths) * 4)
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.runGradleSubphase(in, gradleCol, tracker)
		}()
	}
	if needs.resources || needs.icons {
		resourceCol = scanner.NewFindingCollector(len(in.Project.ResDirs) * 8)
		p.runResourceSubphase(in, resourceDeps, valueKinds, needs.resources, needs.icons, providers, resourceCol, tracker)
	}
	wg.Wait()
	for _, c := range []*scanner.FindingCollector{manifestCol, resourceCol, gradleCol} {
		if c != nil {
			collector.AppendColumns(c.Columns())
		}
	}

	cols := *collector.Columns()
	result := AndroidResult{Findings: cols}
	runHadPanic := false
	if in.Dispatcher != nil {
		result.Stats = in.Dispatcher.ProjectRuleStats()
		runHadPanic = len(result.Stats.Errors) > projectPanicCount
	}
	// A resource rule that read sources the fingerprint does not describe
	// leaves the run's findings uncacheable as a whole, too.
	saveAndroidProjectBundle(in, projectBundleKey, cols, !runHadPanic && in.resourceRuleSources().cacheable())
	return result, nil
}

// fileContentsFingerprint hashes the paths and contents of the given files.
func fileContentsFingerprint(paths []string) string {
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	h := sha256.New()
	for _, path := range sorted {
		h.Write([]byte(path))
		h.Write([]byte{0})
		if data, err := os.ReadFile(path); err == nil {
			h.Write(data)
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
