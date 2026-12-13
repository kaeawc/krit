package pipeline

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
	"github.com/kaeawc/krit/internal/threadcpu"
)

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
