package pipeline

// AndroidPhase runs project-level Android analysis: manifest, resource,
// Gradle, and icon rules. The phase owns the async resource/icon scan
// providers, dispatch wiring, and perf tracking. All three Android rule
// families dispatch through the unified rules.Dispatcher.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/manifest"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
	"github.com/kaeawc/krit/internal/threadcpu"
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

// androidResourceTimings accumulates per-directory resource scan durations.
type androidResourceTimings struct {
	scanDur time.Duration
	waitDur time.Duration
	// scanCPUTime, rulesCPUTime and iconRulesCPUTime are the CPU time the
	// per-dir tasks used (threadcpu), which waiting for a core does not add to
	// the way it adds to the summed wall times (#2151).
	scanCPUTime      time.Duration
	rulesCPUTime     time.Duration
	iconRulesCPUTime time.Duration
	iconScanCPUTime  time.Duration
	layoutScanDur    time.Duration
	valuesScanDur    time.Duration
	drawableScanDur  time.Duration
	valuesReadDur    time.Duration
	valuesParseDur   time.Duration
	valuesIndexDur   time.Duration
	mergeDur         time.Duration
	maxLayoutDur     time.Duration
	maxValuesDur     time.Duration
	maxDrawableDur   time.Duration
	rulesDur         time.Duration
	sourceRulesDur   time.Duration
	iconScanDur      time.Duration
	iconWaitDur      time.Duration
	iconRulesDur     time.Duration
	// measureCPU is set when the perf tracker is on. Without it the CPUTime
	// fields stay 0 and no task is locked to an OS thread.
	measureCPU bool
}

// cpuCounter returns a Counter for one task, or nil (run unmeasured) unless
// measureCPU is set.
func (t *androidResourceTimings) cpuCounter() *threadcpu.Counter {
	if !t.measureCPU {
		return nil
	}
	return new(threadcpu.Counter)
}

// resourceDirResult holds one resDir's output so dirs can run concurrently
// and be merged in order.
type resourceDirResult struct {
	collector *scanner.FindingCollector
	bundle    *scanner.FindingCollector
	t         androidResourceTimings
	stats     resourceCacheStats
	idx       *android.ResourceIndex
	cacheable bool
}

// add accumulates o into t; max fields take the larger value.
func (t *androidResourceTimings) add(o *androidResourceTimings) {
	t.scanDur += o.scanDur
	t.waitDur += o.waitDur
	t.scanCPUTime += o.scanCPUTime
	t.rulesCPUTime += o.rulesCPUTime
	t.iconRulesCPUTime += o.iconRulesCPUTime
	t.iconScanCPUTime += o.iconScanCPUTime
	t.layoutScanDur += o.layoutScanDur
	t.valuesScanDur += o.valuesScanDur
	t.drawableScanDur += o.drawableScanDur
	t.valuesReadDur += o.valuesReadDur
	t.valuesParseDur += o.valuesParseDur
	t.valuesIndexDur += o.valuesIndexDur
	t.mergeDur += o.mergeDur
	t.maxLayoutDur = max(t.maxLayoutDur, o.maxLayoutDur)
	t.maxValuesDur = max(t.maxValuesDur, o.maxValuesDur)
	t.maxDrawableDur = max(t.maxDrawableDur, o.maxDrawableDur)
	t.rulesDur += o.rulesDur
	t.sourceRulesDur += o.sourceRulesDur
	t.iconScanDur += o.iconScanDur
	t.iconWaitDur += o.iconWaitDur
	t.iconRulesDur += o.iconRulesDur
}

// forEachParallel runs fn(0..n-1) on up to workers goroutines and waits.
func forEachParallel(n, workers int, fn func(i int)) {
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				fn(i)
			}
		}()
	}
	wg.Wait()
}

// scanLayoutDir scans the layout resources for one resDir and accumulates
// its timing/stat contributions into t. Returns the index and whether an
// error occurred.
func (AndroidPhase) scanLayoutDir(resDir string, providers *AndroidProjectProviders, t *androidResourceTimings) (*android.ResourceIndex, bool) {
	start := time.Now()
	var (
		idx   *android.ResourceIndex
		stats android.ResourceScanStats
		err   error
	)
	if future := providers.layout(resDir); future != nil {
		idx, stats, err = future.Await()
		t.scanDur += future.Duration()
	} else {
		idx, stats, err = android.ScanLayoutResourcesWithStatsWorkersCPU(resDir, sysres.CPUs(), t.measureCPU)
		t.scanDur += time.Since(start)
	}
	t.waitDur += time.Since(start)
	t.scanCPUTime += time.Duration(stats.CPUTimeNs)
	if err != nil {
		return nil, true
	}
	t.layoutScanDur += time.Duration(stats.LayoutScanMs) * time.Millisecond
	t.drawableScanDur += time.Duration(stats.DrawableScanMs) * time.Millisecond
	t.mergeDur += time.Duration(stats.MergeMs) * time.Millisecond
	if d := time.Duration(stats.MaxLayoutScanMs) * time.Millisecond; d > t.maxLayoutDur {
		t.maxLayoutDur = d
	}
	if d := time.Duration(stats.MaxDrawableScanMs) * time.Millisecond; d > t.maxDrawableDur {
		t.maxDrawableDur = d
	}
	return idx, false
}

// scanValuesDir scans the values resources for one resDir and accumulates
// timing/stat contributions. Returns the index and whether an error occurred.
func (AndroidPhase) scanValuesDir(resDir string, providers *AndroidProjectProviders, valueKinds android.ValuesScanKind, t *androidResourceTimings) (*android.ResourceIndex, bool) {
	start := time.Now()
	var (
		idx   *android.ResourceIndex
		stats android.ResourceScanStats
		err   error
	)
	if future := providers.values(resDir); future != nil {
		idx, stats, err = future.Await()
		t.scanDur += future.Duration()
	} else {
		idx, stats, err = android.ScanValuesResourcesWithStatsKindsWorkersCPU(resDir, sysres.CPUs(), valueKinds, t.measureCPU)
		t.scanDur += time.Since(start)
	}
	t.waitDur += time.Since(start)
	t.scanCPUTime += time.Duration(stats.CPUTimeNs)
	if err != nil {
		return nil, true
	}
	t.valuesScanDur += time.Duration(stats.ValuesScanMs) * time.Millisecond
	t.valuesReadDur += time.Duration(stats.ValuesReadMs) * time.Millisecond
	t.valuesParseDur += time.Duration(stats.ValuesParseMs) * time.Millisecond
	t.valuesIndexDur += time.Duration(stats.ValuesIndexMs) * time.Millisecond
	t.mergeDur += time.Duration(stats.MergeMs) * time.Millisecond
	if d := time.Duration(stats.MaxValuesScanMs) * time.Millisecond; d > t.maxValuesDur {
		t.maxValuesDur = d
	}
	return idx, false
}

// scanIconDir scans the icon resources for one resDir and accumulates icon
// timing contributions. Returns the index and whether an error occurred.
func (AndroidPhase) scanIconDir(resDir string, providers *AndroidProjectProviders, t *androidResourceTimings) (*android.IconIndex, bool) {
	start := time.Now()
	var (
		iconIdx *android.IconIndex
		err     error
	)
	if future := providers.icon(resDir); future != nil {
		iconIdx, err = future.Await()
		t.iconScanDur += future.Duration()
		t.iconScanCPUTime += future.CPUTime()
	} else {
		cpu := t.cpuCounter()
		cpu.Run(func() { iconIdx, err = android.ScanIconDirsCounted(resDir, sysres.CPUs(), cpu) })
		t.iconScanDur += time.Since(start)
		t.iconScanCPUTime += cpu.Total()
	}
	t.iconWaitDur += time.Since(start)
	return iconIdx, err != nil
}

// resourceCacheStats counts cache outcomes during the resource loop,
// summed across all resDirs.
type resourceCacheStats struct {
	hits   int
	misses int
	skips  int
	// readsSources is set when a resource rule read the parsed sources for
	// some res directory, so the resource bundle keys on them too.
	readsSources bool
}

// runResourceDir processes one resource directory: scans layout/values of
// the module res directories it represents (dirs, its android.ResDirGroup) as
// needed, merges the partial indexes, dispatches resource rules, and scans
// icons when requested. A directory another group holds has no dirs: only its
// icons are checked. Returns the merged ResourceIndex (nil on error or without
// dirs) for later source rule dispatch.
//
// The dispatcher's RunResource call (which dominates resourceAnalysis on
// large projects) is cached by resDir-content fingerprint. On a cache hit,
// scan + merge are skipped unless resource-source rules need the merged index
// to loop over SourceFiles after this returns.
func (p AndroidPhase) runResourceDir(in AndroidInput, resDir string, dirs []string, resDirFP string, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, scanIcons bool, needResourceSource bool, providers *AndroidProjectProviders, collector *scanner.FindingCollector, resourceBundleCollector *scanner.FindingCollector, t *androidResourceTimings, stats *resourceCacheStats) (*android.ResourceIndex, bool) {
	var mergedIdx *android.ResourceIndex
	cacheable := true
	if len(dirs) > 0 {
		resourceCacheHit, resourceKey := p.loadCachedResourceFindings(in, resDir, resDirFP, resourceDeps, valueKinds, collector, resourceBundleCollector, stats)
		partialIndexes, hadResourceErr := p.scanResourceIndexes(dirs, resourceDeps, valueKinds, needResourceSource, resourceCacheHit, providers, t)
		mergedIdx, cacheable = p.mergeResourceIndexes(in, resDir, resDirFP, resourceDeps, valueKinds, resourceKey, resourceCacheHit, partialIndexes, hadResourceErr, stats, collector, resourceBundleCollector, t)
	}
	p.scanResourceIcons(in, resDir, scanIcons, providers, collector, t)
	return mergedIdx, cacheable
}

func (p AndroidPhase) loadCachedResourceFindings(in AndroidInput, resDir, resDirFP string, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, collector *scanner.FindingCollector, resourceBundleCollector *scanner.FindingCollector, stats *resourceCacheStats) (resourceCacheHit bool, resourceKey string) {
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	if !cacheable || stats == nil || resDirFP == "" || resourceDeps&(rules.AndroidDepLayout|rules.AndroidDepValues) == 0 {
		return false, ""
	}
	resourceKey = in.resourceKey(resDir, resDirFP, resourceDeps, valueKinds, false)
	cached, readsSources, ok := in.loadResourceDirFindings(resDir, resDirFP, resourceDeps, valueKinds)
	if !ok {
		stats.misses++
		return false, resourceKey
	}
	collector.AppendColumns(&cached)
	if resourceBundleCollector != nil {
		resourceBundleCollector.AppendColumns(&cached)
	}
	stats.hits++
	stats.readsSources = stats.readsSources || readsSources
	return true, resourceKey
}

// loadResourceDirFindings returns a res directory's cached resource-rule
// findings: its source-free entry, else, when a resource rule reads the parsed
// sources, the entry keyed on them. Only one is ever written for given res
// content (mergeResourceIndexes), so a source-free hit holds whatever the
// sources are. readsSources reports that the sourced entry hit.
func (in AndroidInput) loadResourceDirFindings(resDir, resDirFP string, deps rules.AndroidDataDependency, valueKinds android.ValuesScanKind) (cols scanner.FindingColumns, readsSources, ok bool) {
	if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, in.resourceKey(resDir, resDirFP, deps, valueKinds, false)); ok {
		return cached, false, true
	}
	if !hasResourceRulesReadingSources(in.ActiveRules) {
		return scanner.FindingColumns{}, false, false
	}
	key := in.resourceKey(resDir, resDirFP, deps, valueKinds, true)
	if key == "" {
		return scanner.FindingColumns{}, false, false
	}
	cached, ok := scanner.LoadAndroidFindings(in.CacheDir, key)
	return cached, true, ok
}

// scanResourceIndexes scans the layout and values resources of dirs, in merge
// order, so a source set that overrides main replaces its entries.
func (p AndroidPhase) scanResourceIndexes(dirs []string, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, needResourceSource bool, resourceCacheHit bool, providers *AndroidProjectProviders, t *androidResourceTimings) (partialIndexes []*android.ResourceIndex, hadResourceErr bool) {
	if resourceCacheHit && !needResourceSource {
		return nil, false
	}
	for _, resDir := range dirs {
		if resourceDeps&rules.AndroidDepLayout != 0 {
			idx, hadErr := p.scanLayoutDir(resDir, providers, t)
			if hadErr {
				hadResourceErr = true
			} else {
				partialIndexes = append(partialIndexes, idx)
			}
		}
		if resourceDeps&rules.AndroidDepValues != 0 {
			idx, hadErr := p.scanValuesDir(resDir, providers, valueKinds, t)
			if hadErr {
				hadResourceErr = true
			} else {
				partialIndexes = append(partialIndexes, idx)
			}
		}
	}
	return partialIndexes, hadResourceErr
}

func (p AndroidPhase) mergeResourceIndexes(in AndroidInput, resDir, resDirFP string, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, resourceKey string, resourceCacheHit bool, partialIndexes []*android.ResourceIndex, hadResourceErr bool, stats *resourceCacheStats, collector *scanner.FindingCollector, resourceBundleCollector *scanner.FindingCollector, t *androidResourceTimings) (*android.ResourceIndex, bool) {
	if hadResourceErr || len(partialIndexes) == 0 || in.Dispatcher == nil {
		return nil, true
	}
	mergedIdx := android.MergeResourceIndexes(partialIndexes...)
	if resourceCacheHit {
		return mergedIdx, true
	}

	start := time.Now()
	var cacheable bool
	cpu := t.cpuCounter()
	cpu.Run(func() {
		cacheable = p.dispatchResourceRules(in, resDir, resDirFP, resourceDeps, valueKinds, resourceKey, mergedIdx, stats, collector, resourceBundleCollector)
	})
	t.rulesCPUTime += cpu.Total()
	t.rulesDur += time.Since(start)
	return mergedIdx, cacheable
}

// dispatchResourceRules runs the resource rules over one dir's merged index,
// adds their findings to collector and caches them. It reports whether the
// findings are cacheable.
func (p AndroidPhase) dispatchResourceRules(in AndroidInput, resDir, resDirFP string, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, resourceKey string, mergedIdx *android.ResourceIndex, stats *resourceCacheStats, collector, resourceBundleCollector *scanner.FindingCollector) bool {
	file := &scanner.File{
		Path:     resDir,
		Language: scanner.LangXML,
		Metadata: mergedIdx,
	}
	installAndroidSuppression(file, in.Dispatcher.ProjectRoot())

	// A directory a resource rule reads the parsed sources for gets the whole
	// source set, and its entry keys on it; any other keeps the source-free
	// key, so a source edit leaves it a hit (#1860).
	sourcesComplete := true
	raw, cacheable := in.Dispatcher.RunResource(file, mergedIdx, func() []*scanner.File {
		files, ok := in.resourceRuleSources().sources()
		sourcesComplete = ok
		return files
	})
	cacheable = cacheable && sourcesComplete
	if in.Dispatcher.ResourceReadsSources(mergedIdx) {
		resourceKey = in.resourceKey(resDir, resDirFP, resourceDeps, valueKinds, true)
		if stats != nil {
			stats.readsSources = true
		}
	}
	canCache := resourceKey != "" && stats != nil && in.CacheWriter != nil && in.CacheDir != "" && in.RuleHash != ""
	cols := filterAndroidSuppressedFindings(file, raw)
	collector.AppendColumns(&cols)
	if resourceBundleCollector != nil {
		resourceBundleCollector.AppendColumns(&cols)
	}
	if canCache && cacheable {
		in.CacheWriter.Save(in.CacheDir, resourceKey, cols)
	}
	return cacheable
}

func (p AndroidPhase) scanResourceIcons(in AndroidInput, resDir string, scanIcons bool, providers *AndroidProjectProviders, collector *scanner.FindingCollector, t *androidResourceTimings) {
	if !scanIcons || in.Dispatcher == nil {
		return
	}
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	var key string
	if cacheable {
		key = in.iconKey(resDir, iconInputFingerprint(resDir))
		if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, key); ok {
			collector.AppendColumns(&cached)
			return
		}
	}
	iconIdx, hadErr := p.scanIconDir(resDir, providers, t)
	if hadErr {
		return
	}
	start := time.Now()
	cpu := t.cpuCounter()
	cpu.Run(func() {
		file := &scanner.File{
			Path:     resDir,
			Language: scanner.LangXML,
			Metadata: iconIdx,
		}
		installAndroidSuppression(file, in.Dispatcher.ProjectRoot())
		raw, cacheable := in.Dispatcher.RunIcons(file, iconIdx)
		iconColumns := filterAndroidSuppressedFindings(file, raw)
		collector.AppendColumns(&iconColumns)
		if key != "" && cacheable {
			in.CacheWriter.Save(in.CacheDir, key, iconColumns)
		}
	})
	t.iconRulesCPUTime += cpu.Total()
	t.iconRulesDur += time.Since(start)
}

// manifestSourceFacts lazily derives source-backed facts shared by every manifest in a run. They come from the
// whole source set the run has: the Kotlin files, and the Java files when the run parsed Java. A warm run that
// parsed only its cache misses has the rest parsed first (#2223). A run that did not parse Java does not see Java
// subclasses, as before.
type manifestSourceFacts struct {
	needed                bool
	sources               *resourceRuleSources
	once                  sync.Once
	preferenceActivitySet map[string]bool
	preferenceOK          bool
}

func newManifestSourceFacts(in AndroidInput) *manifestSourceFacts {
	return &manifestSourceFacts{
		needed:  anyRuleNamed(in.ActiveRules, "ExportedPreferenceActivityManifest") && len(in.Project.ManifestPaths) > 0,
		sources: in.resourceRuleSources(),
	}
}

// preferenceActivities returns the facts ExportedPreferenceActivityManifest reads. ok is false when a source file
// the run left out could not be parsed; findings computed from the rest are then not cached.
func (f *manifestSourceFacts) preferenceActivities() (map[string]bool, bool) {
	f.once.Do(func() {
		files, ok := f.sources.sources()
		f.preferenceActivitySet, f.preferenceOK = rules.ComputeActivityPreferenceFactsForRun(files), ok
	})
	return f.preferenceActivitySet, f.preferenceOK
}

// keyFingerprint is the part of every manifest key that covers the sources. When the run parsed every source file
// it is the facts themselves, so an edit that changes no class declaration leaves the keys alone (#2223).
// Otherwise deriving the facts would parse the files the run skipped, so it is the content of every file the facts
// read: SourcePaths, and the parsed files SourcePaths does not list (Java on a run that parsed Java).
func (f *manifestSourceFacts) keyFingerprint() (string, bool) {
	if f.sources.complete() {
		facts, ok := f.preferenceActivities()
		if !ok {
			return "", false
		}
		return "preference-facts\x00" + preferenceFactsFingerprint(facts), true
	}
	fp, ok := f.sources.fingerprint()
	if !ok {
		return "", false
	}
	unlistedFP, ok := resourceSourceSetFingerprint(f.sources.unlisted())
	if !ok {
		return "", false
	}
	return "sources\x00" + fp + "\x00" + unlistedFP, true
}

// preferenceFactsFingerprint hashes every (class, extends PreferenceActivity) pair in FQN order. A class absent from
// the facts falls back to a name match in the rule, so the key covers every class, not only the subclasses.
func preferenceFactsFingerprint(facts map[string]bool) string {
	fqns := make([]string, 0, len(facts))
	for fqn := range facts {
		fqns = append(fqns, fqn)
	}
	sort.Strings(fqns)
	h := hashutil.Hasher().New()
	for _, fqn := range fqns {
		verdict := "0"
		if facts[fqn] {
			verdict = "1"
		}
		_, _ = h.Write([]byte(fqn + "\x00" + verdict + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func anyRuleNamed(active []*api.Rule, id string) bool {
	for _, r := range active {
		if r != nil && r.ID == id {
			return true
		}
	}
	return false
}

// manifestCacheStats counts cache outcomes during the manifest loop.
type manifestCacheStats struct {
	hits   int
	misses int
	skips  int
}

// manifestBundleFingerprint hashes the (path, content-hash) pairs of every
// manifest in the project. This lets a single manifest's cache key invalidate
// when *any* manifest changes — conservative behavior for merge-aware rules
// that can't be told which manifests overlay which without doing the merge.
func (AndroidPhase) manifestBundleFingerprint(paths []string) string {
	h := hashutil.Hasher().New()
	memo := hashutil.Default()
	for _, p := range paths {
		hx, err := memo.HashFile(p, nil)
		if err != nil {
			// Conservative miss-marker: include the path with an
			// "err" sentinel so the bundle fingerprint reflects
			// the failure and entries computed under it don't
			// silently match a later successful read.
			h.Write([]byte(p))
			h.Write([]byte("\x00err\x00"))
			continue
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(hx))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// runManifestPhase iterates over all manifest paths, parses each (or
// loads cached findings), dispatches manifest rules on miss, and queues
// fresh entries on the writer. Returns accumulated timing durations and
// cache outcome counts.
func (p AndroidPhase) runManifestPhase(in AndroidInput, manifests *parsedManifests, collector *scanner.FindingCollector) (parseDur, ruleDur time.Duration, stats manifestCacheStats) {
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	preferenceFacts := newManifestSourceFacts(in)
	var bundleFP string
	var bundleKey string
	var bundleCollector *scanner.FindingCollector
	var scope *manifestKeyScope
	resDirFPs := in.newResDirFingerprints()
	if cacheable {
		bundleFP = p.manifestBundleFingerprint(in.Project.ManifestPaths)
		for _, path := range in.Project.ManifestPaths {
			bundleFP += "\x00" + in.manifestModuleFP(path, &resDirFPs)
		}
		var shared string
		if preferenceFacts.needed {
			// Source-derived facts feed the manifest findings, so they must key the cache.
			if fp, ok := preferenceFacts.keyFingerprint(); ok {
				shared = fp
			} else {
				cacheable = false
			}
		}
		// Manifest rules read each manifest's build script and the version catalogs its aliases resolve through (an
		// app or a library module), which the module fingerprints above don't cover (#1853). Each manifest's key
		// takes only its own (#1960); the bundle takes every manifest's.
		scope = in.newManifestKeyScope(shared)
		scope.prepare(in.Project.ManifestPaths, sysres.CPUs())
		for _, path := range in.Project.ManifestPaths {
			bundleFP += "\x00" + scope.fingerprint(path)
		}
		bundleKey = in.manifestBundleKey(bundleFP)
		if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, bundleKey); ok {
			collector.AppendColumns(&cached)
			stats.hits = len(in.Project.ManifestPaths)
			return 0, 0, stats
		}
		bundleCollector = scanner.NewFindingCollector(len(in.Project.ManifestPaths) * 4)
	}
	bundleCacheable := true

	memo := hashutil.Default()
	for _, path := range in.Project.ManifestPaths {
		if cacheable {
			contentHash, err := memo.HashFile(path, nil)
			if err != nil {
				stats.skips++
			} else {
				key := in.manifestKey(in.manifestInputFP(path, contentHash, &resDirFPs), scope.fingerprint(path))
				if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, key); ok {
					collector.AppendColumns(&cached)
					bundleCollector.AppendColumns(&cached)
					stats.hits++
					continue
				}
				stats.misses++
				cols, resultCacheable, pdur, rdur := p.runManifestOne(in, path, manifests, preferenceFacts)
				parseDur += pdur
				ruleDur += rdur
				collector.AppendColumns(&cols)
				bundleCollector.AppendColumns(&cols)
				if resultCacheable {
					in.CacheWriter.Save(in.CacheDir, key, cols)
				} else {
					bundleCacheable = false
				}
				continue
			}
		}
		cols, resultCacheable, pdur, rdur := p.runManifestOne(in, path, manifests, preferenceFacts)
		parseDur += pdur
		ruleDur += rdur
		collector.AppendColumns(&cols)
		bundleCacheable = bundleCacheable && resultCacheable
		if bundleCollector != nil {
			bundleCollector.AppendColumns(&cols)
		}
	}
	if bundleKey != "" && bundleCollector != nil && bundleCacheable {
		in.CacheWriter.Save(in.CacheDir, bundleKey, *bundleCollector.Columns())
	}
	return parseDur, ruleDur, stats
}

// runManifestOne does the parse + rule dispatch for a single manifest path.
// Returns the empty FindingColumns when parsing fails.
func (AndroidPhase) runManifestOne(in AndroidInput, path string, manifests *parsedManifests, facts *manifestSourceFacts) (scanner.FindingColumns, bool, time.Duration, time.Duration) {
	parseStart := time.Now()
	manifest, err := manifests.get(path)
	parseDur := time.Since(parseStart)
	if err != nil {
		return scanner.FindingColumns{}, true, parseDur, 0
	}
	factsOK := true
	if facts != nil && facts.needed {
		manifest.ActivityExtendsPreferenceActivity, factsOK = facts.preferenceActivities()
	}
	if in.Dispatcher == nil {
		return scanner.FindingColumns{}, factsOK, parseDur, 0
	}
	ruleStart := time.Now()
	file := &scanner.File{
		Path:     path,
		Language: scanner.LangXML,
		Metadata: manifest,
	}
	installAndroidSuppression(file, in.Dispatcher.ProjectRoot())
	raw, cacheable := in.Dispatcher.RunManifest(file, manifest)
	cols := filterAndroidSuppressedFindings(file, raw)
	return cols, cacheable && factsOK, parseDur, time.Since(ruleStart)
}

// resourceSourceCacheStats counts cache outcomes during the resource-source
// loop, one entry per source file.
type resourceSourceCacheStats struct {
	hits    int
	misses  int
	skips   int
	bundles int
}

// runResourceSourceRules dispatches resource-backed source rules over all
// source files once the merged ResourceIndex is available. Each per-file
// result is cached by (sourceContentHash, mergedResourceIndexFP) so warm
// runs skip the dispatcher entirely for unchanged files.
func (p AndroidPhase) runResourceSourceRules(in AndroidInput, resourceSourceIndexes []*android.ResourceIndex, mergedFP string, collector *scanner.FindingCollector) (time.Duration, resourceSourceCacheStats) {
	var stats resourceSourceCacheStats
	if in.Dispatcher == nil || len(in.SourceFiles) == 0 || len(resourceSourceIndexes) == 0 {
		return 0, stats
	}
	start := time.Now()
	mergedSourceIdx := android.MergeResourceIndexes(resourceSourceIndexes...)
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != "" && in.Project != nil

	if cacheable && mergedFP == "" {
		mergedFP = mergedResourceIndexFingerprint(in.Project.ResDirs)
	}
	if cacheable {
		resourceDeps := p.androidResourceDeps(in.ActiveRules)
		_ = saveMergedResourceIndexBundle(in.CacheDir, in.resourceSourceIndexBundleKey(mergedFP, resourceDeps, androidValuesScanKinds(resourceDeps)), mergedSourceIdx)
	}
	if cacheable {
		if handled, deltaStats := tryResourceSourceBundleDelta(in, mergedSourceIdx, mergedFP, collector); handled {
			return time.Since(start), deltaStats
		}
	}
	var bundleCollector *scanner.FindingCollector
	if cacheable {
		bundleCollector = scanner.NewFindingCollector(len(in.SourceFiles))
	}
	memo := hashutil.Default()
	shortHashEntries := make([]resourceSourceEntry, 0, len(in.SourceFiles))
	fullHashes := make(map[string]string, len(in.SourceFiles))
	// Files are checked in parallel; results are applied in file order so the cache and the
	// collected findings match a serial run.
	results := runResourceSourceFiles(in, mergedSourceIdx, mergedFP, memo, cacheable)
	shortHashEntries = applyResourceSourceResults(in, results, cacheable, collector, bundleCollector, shortHashEntries, fullHashes, &stats)
	if cacheable {
		saveResourceSourceBundles(in, mergedFP, bundleCollector, shortHashEntries, fullHashes)
	}
	return time.Since(start), stats
}

func saveResourceSourceBundles(in AndroidInput, mergedFP string, bundleCollector *scanner.FindingCollector, shortHashEntries []resourceSourceEntry, fullHashes map[string]string) {
	if sourceSetFP, ok := resourceSourceSetFingerprint(in.SourceFiles); ok {
		bundleKey := in.resourceSourceBundleKey(sourceSetFP, mergedFP)
		in.CacheWriter.Save(in.CacheDir, bundleKey, *bundleCollector.Columns())
		manifestHashes := fullHashes
		if hashes, ok := resourceSourceHashes(in); ok {
			manifestHashes = hashes
		}
		if paths := sourcePathsForManifest(in); len(manifestHashes) == len(paths) {
			if manifestKey, ok := in.resourceSourceBundleManifestKey(paths, mergedFP); ok {
				in.persistResourceSourceBundleManifest(manifestKey, bundleKey, manifestHashes)
			}
		}
	}
	if sourceSetFP, ok := resourceSourceEntriesFingerprint(shortHashEntries); ok && len(shortHashEntries) == len(in.SourceFiles) {
		in.CacheWriter.Save(in.CacheDir, in.resourceSourceBundleKey(sourceSetFP, mergedFP), *bundleCollector.Columns())
	}
}

// mayReferenceAndroidResources is a fast prefilter for the
// resource-source-rule sweep. It returns true when file.Content
// contains the byte pair `R.` anywhere — the necessary precondition
// for any Kotlin / Java source-level Android-resource reference.
// Returns false for nil files or files without content (callers
// then skip the per-rule AST walk).
func mayReferenceAndroidResources(file *scanner.File) bool {
	if file == nil || len(file.Content) == 0 {
		return false
	}
	return bytes.Contains(file.Content, []byte("R.")) || rules.MayDeclareCustomView(file.Content)
}

// applyResourceSourceResults merges per-file results into the collectors and the cache, in file
// order, and returns the extended short-hash entry list.
func applyResourceSourceResults(in AndroidInput, results []resourceSourceFileResult, cacheable bool, collector, bundleCollector *scanner.FindingCollector, shortHashEntries []resourceSourceEntry, fullHashes map[string]string, stats *resourceSourceCacheStats) []resourceSourceEntry {
	for _, r := range results {
		if !r.considered {
			continue
		}
		if r.hashed {
			if len(r.srcHash) >= 16 {
				shortHashEntries = append(shortHashEntries, resourceSourceEntry{path: r.path, hash: r.srcHash[:16]})
			}
			fullHashes[r.path] = r.srcHash
			if r.cached {
				stats.hits++
			} else {
				stats.misses++
			}
		} else if cacheable {
			stats.skips++
		}
		collector.AppendColumns(&r.cols)
		if bundleCollector != nil {
			bundleCollector.AppendColumns(&r.cols)
		}
		if r.hashed && !r.cached {
			in.CacheWriter.Save(in.CacheDir, r.key, r.cols)
		}
	}
	return shortHashEntries
}

// resourceSourceFileResult is one source file's resource-source rule outcome.
type resourceSourceFileResult struct {
	path       string
	considered bool // the file may reference Android resources
	hashed     bool // the content hash and cache key are valid
	cached     bool // cols came from the cache
	srcHash    string
	key        string
	cols       scanner.FindingColumns
}

// runResourceSourceFiles runs the resource-source rules over every candidate source file on a
// bounded worker pool and returns one result per input file, in input order. It touches no shared
// output: callers apply the results serially.
func runResourceSourceFiles(in AndroidInput, mergedSourceIdx *android.ResourceIndex, mergedFP string, memo *hashutil.Memo, cacheable bool) []resourceSourceFileResult {
	results := make([]resourceSourceFileResult, len(in.SourceFiles))
	workers := min(runtime.GOMAXPROCS(0), len(in.SourceFiles))
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				results[i] = runResourceSourceFile(in, in.SourceFiles[i], mergedSourceIdx, mergedFP, memo, cacheable)
			}
		}()
	}
	for i := range in.SourceFiles {
		next <- i
	}
	close(next)
	wg.Wait()
	return results
}

func runResourceSourceFile(in AndroidInput, file *scanner.File, mergedSourceIdx *android.ResourceIndex, mergedFP string, memo *hashutil.Memo, cacheable bool) resourceSourceFileResult {
	// Pre-filter: resource-source rules check Kotlin / Java code for `R.string.X`, `R.layout.X`, etc.
	// references. A file without the byte pair `R.` cannot have an Android-R reference, so the
	// per-rule AST walk is skipped. A file that only mentions "R." in a comment still runs; the rule
	// layer stays the authoritative gate.
	if !mayReferenceAndroidResources(file) {
		return resourceSourceFileResult{}
	}
	res := resourceSourceFileResult{path: file.Path, considered: true}
	if cacheable {
		var provider func() ([]byte, error)
		if len(file.Content) > 0 {
			content := file.Content
			provider = func() ([]byte, error) { return content, nil }
		}
		if srcHash, err := memo.HashFile(file.Path, provider); err == nil {
			res.hashed = true
			res.srcHash = srcHash
			res.key = in.resourceSourceKey(file.Path, srcHash, mergedFP)
			if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, res.key); ok {
				res.cached = true
				res.cols = cached
				return res
			}
		}
	}
	res.cols = in.Dispatcher.RunResourceSource(file, mergedSourceIdx)
	return res
}

func tryResourceSourceBundleDelta(in AndroidInput, mergedSourceIdx *android.ResourceIndex, mergedFP string, collector *scanner.FindingCollector) (bool, resourceSourceCacheStats) {
	var stats resourceSourceCacheStats
	paths := sourcePathsForManifest(in)
	manifestKey, ok := in.resourceSourceBundleManifestKey(paths, mergedFP)
	if !ok {
		return false, stats
	}
	manifest, ok := in.lookupResourceSourceBundleManifest(manifestKey)
	if !ok {
		return false, stats
	}
	previous, ok := scanner.LoadAndroidFindings(in.CacheDir, manifest.BundleKey)
	if !ok {
		return false, stats
	}
	currentHashes, ok := resourceSourceHashes(in)
	if !ok || len(currentHashes) != len(manifest.Hashes) {
		return false, stats
	}
	var changed []*scanner.File
	var changedPaths []string
	sourceByPath := sourceFileByPath(in.SourceFiles)
	for _, path := range paths {
		if path == "" {
			return false, stats
		}
		if manifest.Hashes[path] != currentHashes[path] {
			file := sourceByPath[path]
			if file == nil {
				return false, stats
			}
			changed = append(changed, file)
			changedPaths = append(changedPaths, path)
		}
	}
	if len(changed) == 0 || len(changed) > 16 {
		return false, stats
	}
	replacementCollector := scanner.NewFindingCollector(len(changed))
	for _, file := range changed {
		cols := in.Dispatcher.RunResourceSource(file, mergedSourceIdx)
		replacementCollector.AppendColumns(&cols)
		srcHash := currentHashes[file.Path]
		if srcHash != "" {
			in.CacheWriter.Save(in.CacheDir, in.resourceSourceKey(file.Path, srcHash, mergedFP), cols)
		}
	}
	replacement := *replacementCollector.Columns()
	merged := scanner.ApplyDelta(&previous, &replacement, changedPaths)
	collector.AppendColumns(&merged)
	if sourceSetFP, ok := resourceSourceEntriesFingerprint(resourceSourceEntriesFromHashes(currentHashes)); ok {
		bundleKey := in.resourceSourceBundleKey(sourceSetFP, mergedFP)
		in.CacheWriter.Save(in.CacheDir, bundleKey, merged)
		in.persistResourceSourceBundleManifest(manifestKey, bundleKey, currentHashes)
	}
	stats.hits = len(paths) - len(changed)
	stats.misses = len(changed)
	stats.bundles = 1
	return true, stats
}

func sourcePathsForManifest(in AndroidInput) []string {
	// Build the set of paths we have hashable evidence for: a SourceFile or
	// a precomputed SourceHash. Anything else can't take part in the manifest
	// (its hash can't be recomputed at load time), so excluding it keeps the
	// save-side and load-side path lists in lockstep.
	have := make(map[string]struct{}, len(in.SourceFiles)+len(in.SourceHashes))
	for _, file := range in.SourceFiles {
		if file != nil && file.Path != "" {
			have[file.Path] = struct{}{}
		}
	}
	for path, hash := range in.SourceHashes {
		if path != "" && hash != "" {
			have[path] = struct{}{}
		}
	}
	src := in.SourcePaths
	if len(src) == 0 {
		src = make([]string, 0, len(have))
		for path := range have {
			src = append(src, path)
		}
	}
	seen := make(map[string]struct{}, len(src))
	out := make([]string, 0, len(src))
	for _, p := range src {
		if p == "" {
			continue
		}
		if _, ok := have[p]; !ok {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func resourceSourceHashes(in AndroidInput) (map[string]string, bool) {
	memo := hashutil.Default()
	paths := sourcePathsForManifest(in)
	hashes := make(map[string]string, len(paths))
	sourceByPath := sourceFileByPath(in.SourceFiles)
	for _, path := range paths {
		if path == "" {
			return nil, false
		}
		if hash := in.SourceHashes[path]; hash != "" {
			hashes[path] = canonResourceSourceHash(hash)
			continue
		}
		file := sourceByPath[path]
		if file == nil {
			return nil, false
		}
		var provider func() ([]byte, error)
		if len(file.Content) > 0 {
			content := file.Content
			provider = func() ([]byte, error) { return content, nil }
		}
		hash, err := memo.HashFile(path, provider)
		if err != nil {
			return nil, false
		}
		hashes[path] = canonResourceSourceHash(hash)
	}
	return hashes, true
}

func sourceFileByPath(files []*scanner.File) map[string]*scanner.File {
	out := make(map[string]*scanner.File, len(files))
	for _, file := range files {
		if file == nil || file.Path == "" {
			continue
		}
		out[file.Path] = file
	}
	return out
}

func resourceSourceEntriesFromHashes(hashes map[string]string) []resourceSourceEntry {
	entries := make([]resourceSourceEntry, 0, len(hashes))
	for path, hash := range hashes {
		entries = append(entries, resourceSourceEntry{path: path, hash: hash})
	}
	return entries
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

// withRtlMains hands the dispatcher the resolver for the main projects whose manifest and SDK levels decide
// the RTL rules, and folds what it read into the cache key so findings are recomputed when it changes.
func (in AndroidInput) withRtlMains() AndroidInput {
	gated := false
	for _, id := range rules.RtlGatedRuleIDs() {
		gated = gated || anyRuleNamed(in.ActiveRules, id)
	}
	if !gated || in.Project == nil {
		return in
	}
	resolve, fingerprint := in.moduleGraphs.projectRtlMains(in.Project.ManifestPaths, in.Project.GradlePaths)
	in.Dispatcher.SetRtlMainsResolver(resolve)
	if in.RuleHash != "" {
		in.RuleHash += "|rtl=" + fingerprint
	}
	return in
}

// moduleDirOfManifest returns the Gradle module directory holding a manifest
// under src/<sourceSet>/.
func moduleDirOfManifest(path string) string {
	dir := filepath.Dir(path)
	if i := strings.LastIndex(dir, string(filepath.Separator)+"src"+string(filepath.Separator)); i >= 0 {
		return dir[:i]
	}
	if filepath.Base(dir) == "src" {
		return filepath.Dir(dir)
	}
	return dir
}

// findGradleRoot walks up from dir to the directory holding settings.gradle(.kts).
func findGradleRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				return d
			}
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// moduleGraphFromBuildScripts treats each directory with a build script under
// root as a module whose Gradle path mirrors its relative directory.
func moduleGraphFromBuildScripts(root string, gradlePaths []string) *module.Graph {
	graph := module.NewModuleGraph(root)
	for _, path := range gradlePaths {
		dir := filepath.Dir(path)
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		modPath := ":" + strings.ReplaceAll(filepath.ToSlash(rel), "/", ":")
		graph.Modules[modPath] = &module.Module{Path: modPath, Dir: dir}
	}
	return graph
}

// rtlApp is an app (a module whose main manifest has an <application>) Lint would run the RTL checks from.
type rtlApp struct {
	moduleDir string
	main      api.RtlMainProject
}

// isMainSourceSetManifest reports whether a manifest is the module's main one rather than a debug, test or flavor copy.
func isMainSourceSetManifest(path string) bool {
	sep := string(filepath.Separator)
	dir := filepath.Dir(path)
	i := strings.LastIndex(dir, sep+"src"+sep)
	if i < 0 {
		return true
	}
	return dir[i+len(sep+"src"+sep):] == "main"
}

// rtlApps reads the app manifests: those of main source sets that declare an <application>.
func rtlApps(manifestPaths []string) []rtlApp {
	var apps []rtlApp
	for _, path := range manifestPaths {
		if !isMainSourceSetManifest(path) {
			continue
		}
		parsed, err := android.ParseManifest(path)
		if err != nil {
			continue
		}
		m := android.ConvertManifest(parsed, path)
		if !m.HasApplication && m.AppLine == 0 {
			continue
		}
		levels := android.ResolveSDKLevels(path)
		apps = append(apps, rtlApp{
			moduleDir: moduleDirOfManifest(path),
			main: api.RtlMainProject{
				HasApplication: true,
				RtlOff:         m.SupportsRtl != nil && !*m.SupportsRtl,
				MinSdk:         levels.MinSdk,
				TargetSdk:      levels.TargetSdk,
			},
		})
	}
	return apps
}

// moduleDirOfFile returns the Gradle module directory holding a resource or manifest file.
func moduleDirOfFile(path string) string {
	sep := string(filepath.Separator)
	dir := filepath.Dir(path)
	if i := strings.LastIndex(dir, sep+"src"+sep); i >= 0 {
		return dir[:i]
	}
	if filepath.Base(dir) == "src" {
		return filepath.Dir(dir)
	}
	if filepath.Base(filepath.Dir(dir)) == "res" {
		return filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	}
	return dir
}

// rtlDependencyConfig reports whether a dependency configuration puts a module into an app's merged resources.
func rtlDependencyConfig(config string) bool {
	lower := strings.ToLower(config)
	for _, skip := range []string{"test", "kapt", "ksp", "annotationprocessor", "lintchecks"} {
		if strings.Contains(lower, skip) {
			return false
		}
	}
	return true
}

// projectRtlMains answers, per resource or manifest file, which app main projects decide the RTL rules for the
// file's module, the way Lint judges a library's findings by the apps that include it: the module itself when it
// has an <application>, and every app that depends on it transitively. The bool is false when the project cannot
// say (no app manifest was scanned). Without a Gradle graph a module's own app counts, and a module that is not
// an app is judged by every app in the scan. The fingerprint changes with everything the answers depend on.
func projectRtlMains(manifestPaths, gradlePaths []string) (func(string) ([]api.RtlMainProject, bool), string) {
	return (*moduleGraphMemo)(nil).projectRtlMains(manifestPaths, gradlePaths)
}

// projectRtlMains is projectRtlMains reading the module graph through the memo.
func (m *moduleGraphMemo) projectRtlMains(manifestPaths, gradlePaths []string) (func(string) ([]api.RtlMainProject, bool), string) {
	apps := rtlApps(manifestPaths)
	if len(apps) == 0 {
		return func(string) ([]api.RtlMainProject, bool) { return nil, false }, "none"
	}
	all := make([]api.RtlMainProject, 0, len(apps))
	byDir := map[string]api.RtlMainProject{}
	for _, app := range apps {
		all = append(all, app.main)
		byDir[app.moduleDir] = app.main
	}
	lines := make([]string, 0, len(apps))
	for _, app := range apps {
		lines = append(lines, fmt.Sprintf("%s|%v", app.moduleDir, app.main))
	}
	fallbackMains := func(path string) []api.RtlMainProject {
		if own, ok := byDir[moduleDirOfFile(path)]; ok {
			return []api.RtlMainProject{own}
		}
		return all
	}
	fallback := func(path string) ([]api.RtlMainProject, bool) { return fallbackMains(path), true }

	root := findGradleRoot(moduleDirOfManifest(manifestPaths[0]))
	if root == "" {
		return fallback, finishRtlFingerprint(lines)
	}
	graph := m.parsedModuleGraph(root, gradlePaths)
	if len(graph.Modules) == 0 {
		return fallback, finishRtlFingerprint(lines)
	}

	mains := rtlMainsByModule(graph, apps)
	names := make([]string, 0, len(graph.Modules))
	for name := range graph.Modules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		levels := android.ResolveSDKLevels(filepath.Join(graph.Modules[name].Dir, "x"))
		lines = append(lines, fmt.Sprintf("%s|%v|%v", name, mains[name], levels))
	}
	resolve := func(path string) ([]api.RtlMainProject, bool) {
		mod := graph.FileToModule(path)
		if mod == "" {
			return fallbackMains(path), true
		}
		return mains[mod], true
	}
	return resolve, finishRtlFingerprint(lines)
}

// rtlModuleGraph discovers the Gradle modules under root, adding modules found
// only in the scanned build scripts.
func rtlModuleGraph(root string, gradlePaths []string) *module.Graph {
	graph, err := module.DiscoverModules(context.Background(), root)
	if err != nil || graph == nil {
		graph = module.NewModuleGraph(root)
	}
	// Settings that include modules through a plugin list few or none, so add
	// the modules found from the scanned build scripts.
	for path, m := range moduleGraphFromBuildScripts(root, gradlePaths).Modules {
		if _, ok := graph.Modules[path]; !ok {
			graph.Modules[path] = m
		}
	}
	return graph
}

// rtlMainsByModule lists, per module, the apps that include it, the module's own app first.
func rtlMainsByModule(graph *module.Graph, apps []rtlApp) map[string][]api.RtlMainProject {
	mains := map[string][]api.RtlMainProject{}
	for _, app := range apps {
		appModule := graph.FileToModule(app.moduleDir + string(filepath.Separator) + "x")
		if appModule == "" {
			continue
		}
		seen := map[string]bool{appModule: true}
		queue := []string{appModule}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			mains[cur] = append(mains[cur], app.main)
			for _, dep := range graph.Modules[cur].Dependencies {
				if _, ok := graph.Modules[dep.ModulePath]; ok && !seen[dep.ModulePath] && rtlDependencyConfig(dep.Configuration) {
					seen[dep.ModulePath] = true
					queue = append(queue, dep.ModulePath)
				}
			}
		}
	}
	return mains
}

func finishRtlFingerprint(lines []string) string {
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8])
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

// AndroidProjectProviders bundles the async scan futures for manifests,
// resources, and icons so IndexPhase can start them in parallel with
// Kotlin parsing and AndroidPhase can await them once the per-file pass
// is done.
type AndroidProjectProviders struct {
	project *android.Project
	deps    rules.AndroidDataDependency

	valuesFutures map[string]*android.ResourceScanFuture
	layoutFutures map[string]*android.ResourceScanFuture
	iconFutures   map[string]*android.IconScanFuture
}

// NewAndroidProjectProviders constructs a provider bundle for the given
// Android project and rule dependency mask. The bundle's futures are
// created (but not started) and sized via maxWorkers — call Start() to
// kick them off. measureCPU makes the scans report their CPU time for perf;
// it locks every scan goroutine to an OS thread, so pass it only when the perf
// tracker is on.
func NewAndroidProjectProviders(project *android.Project, deps rules.AndroidDataDependency, maxWorkers int, measureCPU bool) *AndroidProjectProviders {
	p := &AndroidProjectProviders{
		project:       project,
		deps:          deps,
		valuesFutures: make(map[string]*android.ResourceScanFuture),
		layoutFutures: make(map[string]*android.ResourceScanFuture),
		iconFutures:   make(map[string]*android.IconScanFuture),
	}
	if project == nil {
		return p
	}
	resourceWorkers := androidProviderWorkerCount(maxWorkers)
	iconWorkers := androidIconProviderWorkerCount(maxWorkers)
	resourceLimiter := make(chan struct{}, androidProviderStartConcurrency(maxWorkers))
	iconLimiter := make(chan struct{}, androidIconProviderStartConcurrency(maxWorkers))
	// The layout and values of every module's other source sets are scanned with its main ones (#2186).
	var scanDirs []string
	if deps&(rules.AndroidDepValues|rules.AndroidDepLayout) != 0 {
		scanDirs = resDirGroupsOf(project.ResDirs).dirs
	}
	if deps&rules.AndroidDepValues != 0 {
		valueKinds := androidValuesScanKinds(deps)
		for _, resDir := range scanDirs {
			p.valuesFutures[resDir] = android.NewValuesScanFuture(resDir, resourceLimiter, valueKinds, resourceWorkers).MeasureCPU(measureCPU)
		}
	}
	if deps&rules.AndroidDepLayout != 0 {
		for _, resDir := range scanDirs {
			p.layoutFutures[resDir] = android.NewLayoutScanFuture(resDir, resourceLimiter, resourceWorkers).MeasureCPU(measureCPU)
		}
	}
	if deps&rules.AndroidDepIcons != 0 {
		for _, resDir := range project.ResDirs {
			p.iconFutures[resDir] = android.NewIconScanFuture(resDir, iconLimiter, iconWorkers).MeasureCPU(measureCPU)
		}
	}
	return p
}

// Start kicks off every registered scan future. Safe to call on a nil
// receiver.
func (p *AndroidProjectProviders) Start() {
	if p == nil {
		return
	}
	for _, future := range p.valuesFutures {
		future.Start()
	}
	for _, future := range p.layoutFutures {
		future.Start()
	}
	for _, future := range p.iconFutures {
		future.Start()
	}
}

func (p *AndroidProjectProviders) values(resDir string) *android.ResourceScanFuture {
	if p == nil {
		return nil
	}
	return p.valuesFutures[resDir]
}

func (p *AndroidProjectProviders) layout(resDir string) *android.ResourceScanFuture {
	if p == nil {
		return nil
	}
	return p.layoutFutures[resDir]
}

func (p *AndroidProjectProviders) icon(resDir string) *android.IconScanFuture {
	if p == nil {
		return nil
	}
	return p.iconFutures[resDir]
}

// CollectAndroidDependenciesV2 reads AndroidDeps directly from
// api.Rule.AndroidDeps.
func CollectAndroidDependenciesV2(activeRules []*api.Rule) rules.AndroidDataDependency {
	var deps rules.AndroidDataDependency
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		deps |= rules.AndroidDataDependency(r.AndroidDeps)
	}
	return deps
}

func androidProviderWorkerCount(maxWorkers int) int {
	if maxWorkers < 1 {
		return 1
	}
	workers := maxWorkers / 4
	if workers < 2 && maxWorkers >= 8 {
		workers = 2
	}
	if workers < 1 {
		workers = 1
	}
	if workers > 4 {
		workers = 4
	}
	return workers
}

func androidIconProviderWorkerCount(maxWorkers int) int {
	if maxWorkers >= 16 {
		return 2
	}
	return 1
}

func androidProviderStartConcurrency(maxWorkers int) int {
	if maxWorkers >= 8 {
		return 2
	}
	return 1
}

func androidIconProviderStartConcurrency(_ int) int {
	return 1
}

func androidValuesScanKinds(deps rules.AndroidDataDependency) android.ValuesScanKind {
	var kinds android.ValuesScanKind
	if deps&rules.AndroidDepValuesStrings != 0 {
		kinds |= android.ValuesScanStrings
	}
	if deps&rules.AndroidDepValuesDimensions != 0 {
		kinds |= android.ValuesScanDimensions
	}
	if deps&rules.AndroidDepValuesPlurals != 0 {
		kinds |= android.ValuesScanPlurals
	}
	if deps&rules.AndroidDepValuesArrays != 0 {
		kinds |= android.ValuesScanArrays
	}
	if deps&rules.AndroidDepValuesExtraText != 0 {
		kinds |= android.ValuesScanExtraText
	}
	if deps&rules.AndroidDepValuesAliasItems != 0 {
		kinds |= android.ValuesScanAliasItems
	}
	if deps&rules.AndroidDepValuesTypography != 0 {
		kinds |= android.ValuesScanTypography
	}
	return kinds
}

// ConvertManifestForRules adapts an android.ConvertedManifest (produced
// by the XML parser) into a rules.Manifest suitable for manifest rules.
func ConvertManifestForRules(m *android.ConvertedManifest) *rules.Manifest {
	rm := &rules.Manifest{
		Path:            m.Path,
		Package:         m.Package,
		MinSDK:          m.MinSDK,
		TargetSDK:       m.TargetSDK,
		UsesPermissions: append([]string(nil), m.UsesPermissions...),
		Permissions:     append([]string(nil), m.Permissions...),

		UsesPermissionMaxSdk: m.UsesPermissionMaxSdk,
		UsesPermissionLines:  m.UsesPermissionLines,
		ToolsIgnoreByLine:    m.ToolsIgnoreByLine,
		RootLine:             m.RootLine,
		PermissionLines:      m.PermissionLines,
	}
	rm.Root = convertManifestNode(m.Root)
	for _, e := range m.UsesPermissionEntries {
		rm.UsesPermissionEntries = append(rm.UsesPermissionEntries, rules.ManifestUsesPermission{
			Name: e.Name, MaxSdk: e.MaxSdk, HasMaxSdk: e.HasMaxSdk, Line: e.Line,
		})
	}
	for _, f := range m.UsesFeatures {
		rm.UsesFeatures = append(rm.UsesFeatures, rules.ManifestUsesFeature{
			Name:        f.Name,
			Required:    f.Required,
			Line:        f.Line,
			GlEsVersion: f.GlEsVersion,
		})
	}

	for _, elem := range m.Elements {
		rm.Elements = append(rm.Elements, rules.ManifestElement{
			Tag:       elem.Tag,
			Line:      elem.Line,
			ParentTag: elem.ParentTag,
		})
	}
	if m.HasUsesSdk {
		rm.UsesSdk = &rules.ManifestElement{
			Tag:       "uses-sdk",
			Line:      m.UsesSdkLine,
			ParentTag: "manifest",
		}
	}

	if m.HasApplication {
		app := &rules.ManifestApplication{
			Line:                  m.AppLine,
			ToolsNode:             m.AppToolsNode,
			AllowBackup:           m.AllowBackup,
			Debuggable:            m.Debuggable,
			LocaleConfig:          m.LocaleConfig,
			SupportsRtl:           m.SupportsRtl,
			ExtractNativeLibs:     m.ExtractNativeLibs,
			Icon:                  m.Icon,
			HasBanner:             m.HasBanner,
			UsesCleartextTraffic:  m.UsesCleartextTraffic,
			FullBackupContent:     m.FullBackupContent,
			DataExtractionRules:   m.DataExtractionRules,
			NetworkSecurityConfig: m.NetworkSecurityConfig,
			LauncherAliasTargets:  m.LauncherAliasTargets,
		}
		for _, activity := range m.Activities {
			app.Activities = append(app.Activities, rules.ManifestComponent{
				Tag:                     activity.Tag,
				Name:                    activity.Name,
				Line:                    activity.Line,
				Exported:                activity.Exported,
				Permission:              activity.Permission,
				HasIntentFilter:         activity.HasIntentFilter,
				ParentTag:               activity.ParentTag,
				IntentFilterActions:     activity.IntentFilterActions,
				IntentFilterCategories:  activity.IntentFilterCategories,
				IntentFilterDataSchemes: activity.IntentFilterDataSchemes,
				IntentFilterDataHosts:   activity.IntentFilterDataHosts,
				ExportedRaw:             activity.ExportedRaw,
				HasBanner:               activity.HasBanner,
				HasNavGraph:             activity.HasNavGraph,
				FirstFilterAction:       activity.FirstFilterAction,
				FirstFilterCategory:     activity.FirstFilterCategory,
			})
		}
		for _, service := range m.Services {
			app.Services = append(app.Services, rules.ManifestComponent{
				Tag:                     service.Tag,
				Name:                    service.Name,
				Line:                    service.Line,
				Exported:                service.Exported,
				Permission:              service.Permission,
				HasIntentFilter:         service.HasIntentFilter,
				ParentTag:               service.ParentTag,
				IntentFilterActions:     service.IntentFilterActions,
				IntentFilterCategories:  service.IntentFilterCategories,
				IntentFilterDataSchemes: service.IntentFilterDataSchemes,
				IntentFilterDataHosts:   service.IntentFilterDataHosts,
				ExportedRaw:             service.ExportedRaw,
				HasNavGraph:             service.HasNavGraph,
				FirstFilterAction:       service.FirstFilterAction,
				FirstFilterCategory:     service.FirstFilterCategory,
			})
		}
		for _, receiver := range m.Receivers {
			var metaEntries []rules.ManifestMetaData
			for _, md := range receiver.MetaDataEntries {
				metaEntries = append(metaEntries, rules.ManifestMetaData{
					Name:     md.Name,
					Value:    md.Value,
					Resource: md.Resource,
				})
			}
			app.Receivers = append(app.Receivers, rules.ManifestComponent{
				Tag:                     receiver.Tag,
				Name:                    receiver.Name,
				Line:                    receiver.Line,
				Exported:                receiver.Exported,
				Permission:              receiver.Permission,
				HasIntentFilter:         receiver.HasIntentFilter,
				ParentTag:               receiver.ParentTag,
				IntentFilterActions:     receiver.IntentFilterActions,
				IntentFilterCategories:  receiver.IntentFilterCategories,
				IntentFilterDataSchemes: receiver.IntentFilterDataSchemes,
				IntentFilterDataHosts:   receiver.IntentFilterDataHosts,
				ExportedRaw:             receiver.ExportedRaw,
				HasNavGraph:             receiver.HasNavGraph,
				FirstFilterAction:       receiver.FirstFilterAction,
				FirstFilterCategory:     receiver.FirstFilterCategory,
				MetaDataEntries:         metaEntries,
			})
		}
		for _, provider := range m.Providers {
			app.Providers = append(app.Providers, rules.ManifestComponent{
				Tag:        provider.Tag,
				Name:       provider.Name,
				Line:       provider.Line,
				Exported:   provider.Exported,
				Permission: provider.Permission,
				ParentTag:  provider.ParentTag,
			})
		}
		rm.Application = app
	}

	return rm
}

// convertManifestNode copies the parsed element tree into the rule-facing manifest model.
func convertManifestNode(n *android.XMLNode) *manifest.Node {
	if n == nil {
		return nil
	}
	out := &manifest.Node{Tag: n.Tag, Line: n.Line, Col: n.Col}
	for _, a := range n.Attrs {
		attr := manifest.Attr{Name: a.Name, Value: a.Value, Line: a.Line, Col: a.Col}
		// The value starts after the opening quote, which sits before the value and the closing quote.
		attr.ValueCol = a.Col + int(a.EndByte-a.StartByte) - len(a.Value) - 1
		out.Attrs = append(out.Attrs, attr)
	}
	for _, c := range n.Children {
		out.Children = append(out.Children, convertManifestNode(c))
	}
	return out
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
