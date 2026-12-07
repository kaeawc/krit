package pipeline

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
	"golang.org/x/sync/errgroup"
)

// DispatchPhase runs per-file rule dispatch in parallel. One AST walk
// per file dispatches every active per-file rule through the existing
// Dispatcher (by way of rules.NewDispatcher). The dispatcher
// internally applies each file's SuppressionIndex, so the Findings
// returned here are already suppression-filtered.
type DispatchPhase struct {
	// Workers overrides the dispatch worker count. Zero =
	// sysres.CPUs().
	Workers int
}

// Name returns the stable phase identifier used for timing and error tags.
func (DispatchPhase) Name() string { return "dispatch" }

// dispatchWorkerCount returns the effective number of parallel workers for
// the dispatch loop.
func (d DispatchPhase) dispatchWorkerCount(in IndexResult) int {
	workers := d.Workers
	if workers <= 0 {
		workers = in.Jobs
	}
	if workers <= 0 {
		workers = sysres.CPUs()
	}
	if workers <= 0 {
		workers = 1
	}
	return workers
}

// emitPanicDiagnostics reports any rule panics that occurred during dispatch.
//
// Errors are sorted before emission so that warning output has a stable
// ordering across runs regardless of which goroutine recovered each
// panic first — see #28.
func (DispatchPhase) emitPanicDiagnostics(in IndexResult, acc rules.RunStats) {
	if len(acc.Errors) == 0 {
		return
	}
	rules.SortDispatchErrors(acc.Errors)
	for _, de := range acc.Errors {
		in.Reporter.Warnf("%s\n", de.Error())
	}
	in.Reporter.Warnf("krit: %d rule panic(s) during scan\n", len(acc.Errors))
}

// emitRuleTimings emits per-family and top-rule timing entries under
// ruleTracker when EmitPerFileStats is set.
func (DispatchPhase) emitRuleTimings(in IndexResult, ruleTracker perf.Tracker, acc rules.RunStats) {
	if ruleTracker == nil || !in.EmitPerFileStats {
		return
	}
	perf.AddEntry(ruleTracker, "suppressionIndex", time.Duration(acc.SuppressionIndexMs)*time.Millisecond)
	ruleCallbackTotal := time.Duration(acc.DispatchRuleNs)
	perf.AddEntry(ruleTracker, "ruleCallbacks", ruleCallbackTotal)
	perf.AddEntry(ruleTracker, "aggregateCollect", time.Duration(acc.AggregateCollectNs))
	perf.AddEntry(ruleTracker, "aggregateFinalize", time.Duration(acc.AggregateFinalizeMs)*time.Millisecond)
	perf.AddEntry(ruleTracker, "lineRules", time.Duration(acc.LineRuleMs)*time.Millisecond)
	perf.AddEntry(ruleTracker, "suppressionFilter", time.Duration(acc.SuppressionFilterMs)*time.Millisecond)
	if len(acc.RuleStatsByRule) > 0 {
		topRules := rules.SortedRuleExecutionStats(acc)
		if len(topRules) > 20 {
			topRules = topRules[:20]
		}
		topRuleTracker := ruleTracker.Serial("topRuleExecution")
		for _, tr := range topRules {
			perf.AddEntry(topRuleTracker, tr.Rule, time.Duration(tr.DurationNs))
		}
		topRuleTracker.End()
	}
}

// mergeCachedFindings appends any cache-hit findings to allColumns.
func (DispatchPhase) mergeCachedFindings(in IndexResult, allColumns scanner.FindingColumns) scanner.FindingColumns {
	if in.CacheResult == nil || in.CacheResult.CachedColumns.Len() == 0 {
		return allColumns
	}
	cachedCols := in.CacheResult.CachedColumns
	collector := scanner.NewFindingCollector(allColumns.Len() + cachedCols.Len())
	collector.AppendColumns(&allColumns)
	collector.AppendColumns(&cachedCols)
	return *collector.Columns()
}

// writeCacheBack updates per-file cache entries, prunes, and persists the
// cache to disk under a "cacheSave" tracker entry.
func (DispatchPhase) writeCacheBack(in IndexResult, findingsByFile map[string]scanner.FindingColumns) {
	if canSkipCacheSave(in) {
		if in.Tracker != nil {
			in.Tracker.TrackVoid("cacheSave", func() {})
		}
		if in.CacheStats != nil {
			in.CacheStats.SaveDurMs = 0
		}
		return
	}
	var infos fileTypeInfoProvider
	if rulesReadResolver(in.ActiveRules) {
		infos = resolverFileInfos(in.Resolver)
	}
	for _, pf := range in.SourceFiles() {
		if in.CacheResult == nil || !in.CacheResult.CachedPaths[pf.Path] {
			fileColumns := findingsByFile[pf.Path]
			blobHash := ""
			if in.OracleBlobHash != nil {
				blobHash = in.OracleBlobHash(pf.Path)
			}
			in.Cache.UpdateEntryFromContent(pf.Path, pf.Content, &fileColumns, blobHash, declFactsFor(infos, pf.Path))
		}
	}
	in.Cache.SetHeader(in.Version, in.RuleHash, in.CacheScanPaths)
	in.Cache.Prune()
	// Every run saves, even a small git-dirty delta: a later run need not
	// reach this save, since a findings-bundle hit skips dispatch (#1967).
	// A save that is lost anyway is repaired by the next bundle hit, which
	// dispatches the per-file misses instead (#1996).
	//
	// Encode an immutable snapshot synchronously (under the cache's read
	// lock) so the next analyze's UpdateEntryColumns can't tear it. In
	// daemon mode only the atomic disk write is handed to the
	// background-save worker, taking the ~90 ms write I/O off the warm
	// critical path; the "cacheSave" tracker then measures just the
	// encode. CLI callers leave CacheBackgroundSave nil, so the write
	// runs inline and SaveDurMs still reflects the full encode+write.
	var (
		data        []byte
		shouldWrite bool
		encErr      error
	)
	encodeStart := time.Now()
	encodeFn := func() { data, shouldWrite, encErr = in.Cache.EncodeSnapshot() }
	if in.Tracker != nil {
		in.Tracker.TrackVoid("cacheSave", encodeFn)
	} else {
		encodeFn()
	}
	if encErr != nil {
		in.Reporter.Warnf("warning: Failed to encode cache: %v\n", encErr)
	} else if shouldWrite {
		path := in.CacheFilePath
		if in.CacheBackgroundSave != nil {
			// Daemon mode: the write runs after the analyze response is
			// sent, so the per-request Reporter is no longer a safe sink
			// and errors are swallowed. A lost write only costs a recompute.
			in.CacheBackgroundSave(func() { _ = cache.WriteSnapshot(path, data) })
		} else if err := cache.WriteSnapshot(path, data); err != nil {
			// CLI mode: the write runs inline while the Reporter is still
			// a valid sink, so surface failures the way Save used to.
			in.Reporter.Warnf("warning: Failed to save cache: %v\n", err)
		}
	}
	if in.CacheStats != nil {
		in.CacheStats.SaveDurMs = time.Since(encodeStart).Milliseconds()
	}
}

func canSkipCacheSave(in IndexResult) bool {
	if in.Cache == nil || in.CacheResult == nil {
		return false
	}
	if in.CacheResult.TotalFiles == 0 || in.CacheResult.TotalCached != in.CacheResult.TotalFiles {
		return false
	}
	if len(in.SourceFiles()) != 0 {
		return false
	}
	return true
}

// Run executes the Dispatch phase. It walks every non-cached source file in
// in.KotlinFiles and in.JavaFiles in parallel, dispatching per-file rules through the
// shared dispatcher, and accumulates the findings and run statistics.
//
// It creates the dispatcher from in.ActiveRules ([]*api.Rule) via
// NewDispatcher. When in.Tracker is non-nil it wraps the dispatch loop in a
// "ruleExecution" serial child and emits per-family timing entries plus a
// topDispatchRules breakdown. When in.UseCache / Cache / Version are set, the
// phase updates and saves the cache under a "cacheSave" tracker entry.
func (d DispatchPhase) Run(ctx context.Context, in IndexResult) (DispatchResult, error) {
	if err := ctx.Err(); err != nil {
		return DispatchResult{}, err
	}

	dispatcher := rules.NewDispatcher(in.ActiveRules, in.Resolver)
	// The same root the per-file cache relocates against, so a relocated
	// entry's verdicts match a fresh scan at the new root. Only a marked
	// root counts: without one, Find falls back to the scanned directory,
	// which can be the very source folder (src/, a Bazel package) whose
	// name a path heuristic needs, and the cache is not relocated.
	SetDispatcherProjectRoot(dispatcher, in.Paths)
	dispatcher.SetLibraryFacts(in.LibraryFacts)
	dispatcher.SetLibraryScopeResolver(in.LibraryScope)
	dispatcher.SetJavaSemanticFacts(in.JavaSemanticFacts)
	setPerFileModuleGraph(dispatcher, in.ActiveRules, in.Graph)
	dispatcher.SetRuleTiming(!in.SkipRuleTiming)

	if in.Reporter.VerboseEnabled() {
		dispatcher.ReportMissingCapabilities(dispatchOracleAvailable(in), in.Reporter.Verbosef)
	}

	workers := d.dispatchWorkerCount(in)
	useCache := in.Cache != nil && in.CacheFilePath != ""
	findingsByFile := map[string]scanner.FindingColumns{}

	var (
		mu sync.Mutex
		// Each file's findings are appended once; rebuilding the merged columns per file made the merge
		// O(files x findings) under mu.
		collector   = scanner.NewFindingCollector(0)
		fileTimings []FileTiming
		acc         = rules.RunStats{
			DispatchRuleNsByRule: make(map[string]int64),
			RuleStatsByRule:      make(map[string]rules.RuleExecutionStat),
		}
	)

	ruleTracker := perf.Tracker(nil)
	if in.Tracker != nil {
		ruleTracker = in.Tracker.Serial("ruleExecution")
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(workers)
	sourceFiles := in.SourceFiles()
	sort.SliceStable(sourceFiles, func(i, j int) bool {
		return len(sourceFiles[i].Content) > len(sourceFiles[j].Content)
	})
	dispatchState := dispatchFileState{
		dispatcher:     dispatcher,
		useCache:       useCache,
		mu:             &mu,
		collector:      collector,
		fileTimings:    &fileTimings,
		findingsByFile: findingsByFile,
		acc:            &acc,
	}
	for _, f := range sourceFiles {
		if in.CacheResult != nil && in.CacheResult.CachedPaths[f.Path] {
			continue
		}
		var dispatchedAt time.Time
		if in.ProfileDispatch {
			dispatchedAt = time.Now()
		}
		file, dispatched := f, dispatchedAt
		g.Go(func() error {
			// Honor cancellation at the per-file boundary. errgroup's
			// SetLimit serialises submissions but does not abort
			// already-queued goroutines; without this guard every queued
			// file would still call into the dispatcher even after the
			// caller cancelled ctx. RunWithStats itself does not (yet)
			// accept a ctx, so per-rule preemption is still coarse, but
			// skipping the remaining files turns "cancel and wait for
			// the entire sweep to drain" into "cancel and finish the
			// in-progress files only".
			if err := gctx.Err(); err != nil {
				return err
			}
			dispatchState.runFile(in, file, dispatched)
			return nil
		})
	}
	_ = g.Wait()

	if err := ctx.Err(); err != nil {
		if ruleTracker != nil {
			ruleTracker.End()
		}
		return DispatchResult{}, err
	}

	d.emitPanicDiagnostics(in, acc)
	d.emitRuleTimings(in, ruleTracker, acc)
	if ruleTracker != nil {
		ruleTracker.End()
	}

	allColumns := d.mergeCachedFindings(in, *collector.Columns())

	if useCache && in.Version != "" {
		d.writeCacheBack(in, findingsByFile)
	}

	return DispatchResult{
		IndexResult:    in,
		Findings:       allColumns,
		Stats:          acc,
		FileTimings:    fileTimings,
		FindingsByFile: findingsByFile,
	}, nil
}

// dispatchFileState carries the per-Run shared state that each
// file-level goroutine needs to consult or mutate. Extracted so the
// per-file body lives outside (DispatchPhase).Run, keeping Run's
// cyclomatic complexity below the project lint threshold.
type dispatchFileState struct {
	dispatcher     *rules.Dispatcher
	useCache       bool
	mu             *sync.Mutex
	collector      *scanner.FindingCollector
	fileTimings    *[]FileTiming
	findingsByFile map[string]scanner.FindingColumns
	acc            *rules.RunStats
}

func (s dispatchFileState) runFile(in IndexResult, file *scanner.File, dispatched time.Time) {
	var startedAt, finishedRunAt, lockedAt time.Time
	if in.ProfileDispatch {
		startedAt = time.Now()
	}

	fileColumns, fileStats := s.dispatcher.RunWithStats(file)
	filtered, findingsInErrorRegions := scanner.FilterColumnsByErrorRegions(
		&fileColumns,
		map[string]*scanner.File{file.Path: file},
	)
	fileColumns = filtered
	fileStats.FindingsInErrorRegions = findingsInErrorRegions

	if in.ProfileDispatch {
		finishedRunAt = time.Now()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if in.ProfileDispatch {
		lockedAt = time.Now()
	}
	s.collector.AppendColumns(&fileColumns)
	if s.useCache {
		s.findingsByFile[file.Path] = fileColumns
	}
	mergeStats(s.acc, fileStats)
	if in.ProfileDispatch {
		endAt := time.Now()
		*s.fileTimings = append(*s.fileTimings, FileTiming{
			Path:     file.Path,
			Size:     len(file.Content),
			QueueMs:  startedAt.Sub(dispatched).Milliseconds(),
			RunMs:    finishedRunAt.Sub(startedAt).Milliseconds(),
			LockMs:   lockedAt.Sub(finishedRunAt).Milliseconds(),
			AggMs:    endAt.Sub(lockedAt).Milliseconds(),
			TotalMs:  endAt.Sub(dispatched).Milliseconds(),
			Findings: fileColumns.Len(),
		})
	}
}

type oracleLookupProvider interface {
	Oracle() oracle.Lookup
}

func dispatchOracleAvailable(in IndexResult) bool {
	if in.Oracle != nil {
		return true
	}
	if provider, ok := in.Resolver.(oracleLookupProvider); ok {
		return provider.Oracle() != nil
	}
	return false
}

// mergeStats folds src's counters into dst. Counter fields add, the
// per-rule map merges by summing matching keys, and the error slice
// appends. Matches the manual accumulation in cmd/krit/main.go:1039-1052.
func mergeStats(dst *rules.RunStats, src rules.RunStats) {
	dst.SuppressionIndexMs += src.SuppressionIndexMs
	dst.DispatchWalkMs += src.DispatchWalkMs
	dst.DispatchRuleNs += src.DispatchRuleNs
	dst.AggregateCollectNs += src.AggregateCollectNs
	dst.AggregateFinalizeMs += src.AggregateFinalizeMs
	dst.LineRuleMs += src.LineRuleMs
	dst.SuppressionFilterMs += src.SuppressionFilterMs
	dst.FindingsInErrorRegions += src.FindingsInErrorRegions
	if src.DispatchRuleNsByRule != nil {
		if dst.DispatchRuleNsByRule == nil {
			dst.DispatchRuleNsByRule = make(map[string]int64, len(src.DispatchRuleNsByRule))
		}
		for name, dur := range src.DispatchRuleNsByRule {
			dst.DispatchRuleNsByRule[name] += dur
		}
	}
	if src.RuleStatsByRule != nil {
		if dst.RuleStatsByRule == nil {
			dst.RuleStatsByRule = make(map[string]rules.RuleExecutionStat, len(src.RuleStatsByRule))
		}
		for name, stat := range src.RuleStatsByRule {
			existing := dst.RuleStatsByRule[name]
			if existing.Rule == "" {
				existing.Rule = stat.Rule
			}
			if existing.Family == "" {
				existing.Family = stat.Family
			}
			existing.Invocations += stat.Invocations
			existing.DurationNs += stat.DurationNs
			dst.RuleStatsByRule[name] = existing
		}
	}
	if len(src.Errors) > 0 {
		dst.Errors = append(dst.Errors, src.Errors...)
	}
}

// Compile-time check: DispatchPhase satisfies Phase[IndexResult, DispatchResult].
var _ Phase[IndexResult, DispatchResult] = DispatchPhase{}
