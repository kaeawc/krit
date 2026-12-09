package oracle

// Cache-aware oracle invocation.
//
// InvokeCached wraps Invoke with an on-disk incremental cache keyed by
// (content hash, closure fingerprint). On a cold run it delegates to a
// full krit-fir launch and writes per-file cache entries from the
// accompanying --cache-deps-out JSON. On a warm run it partitions source
// files into hits (served from cache, no JVM) and misses (re-analyzed via
// krit-fir with --files LISTFILE), then assembles a merged Data
// and writes it to outputPath so existing downstream consumers
// (oracle.Load, -output-types) keep working unchanged.
//
// The existing Invoke() signature is NOT touched — see invoke.go. Callers
// that want caching explicitly choose it via InvokeCached.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/fileignore"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/iterutil"
	"github.com/kaeawc/krit/internal/jvmargs"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/store"
)

// readFilterListFile parses a rule-classification filter list (one
// absolute path per line) into a set for fast membership tests. Used by
// InvokeCached to intersect the cache-lookup universe with the filter.
func readFilterListFile(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			set[t] = true
		}
	}
	return set, nil
}

// defaultExcludeGlobs mirrors the DEFAULT_EXCLUDE_GLOBS constant on the
// krit-fir Kotlin side. Files whose path below the source directory contains
// any of these substrings are skipped by the JVM-side analyze loop; we apply
// the same filter Go-side before classify so excluded files don't leak into
// the miss list. If this drifts from the Kotlin default, krit-fir wins
// (the jar's filter is authoritative); Go just avoids extra work.
var defaultExcludeSubstrings = []string{
	"/testData/",
	"/test-resources/",
}

// ExcludedByDefaultUnder reports whether path, found under the source directory root, is in a default-excluded
// directory (testData/ or test-resources/). Only the part of path below root counts, so a project checked out
// under a folder with such a name is still analysed (#1701). Uses substring matching rather than glob matching
// to avoid a dependency: "a directory segment named testData or test-resources below root".
func ExcludedByDefaultUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		rel = path
	}
	slash := "/" + strings.TrimPrefix(filepath.ToSlash(rel), "/")
	for _, s := range defaultExcludeSubstrings {
		if strings.Contains(slash, s) {
			return true
		}
	}
	return false
}

// CollectKtFiles walks the given source directories and returns
// absolute paths of all .kt files, matching what the JVM-side
// enumeration sees (DefaultPrunedDir + gitignore + krit-fir
// default exclude patterns, plus testData/test-resources).
func CollectKtFiles(sourceDirs []string) ([]string, error) {
	return collectKotlinSourceFiles(sourceDirs)
}

func collectKotlinSourceFiles(sourceDirs []string) ([]string, error) {
	// Each root is walked independently: the walks run in parallel, each worker with its own ignore
	// matchers (they cache parsed .gitignore files and are not safe to share), and the per-root lists
	// are merged in root order so the result matches a serial walk.
	perRoot := make([][]string, len(sourceDirs))
	errs := make([]error, len(sourceDirs))
	workers := min(runtime.GOMAXPROCS(0), len(sourceDirs))
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ignoreMatchers := make(map[string]*fileignore.Matcher)
			for i := range next {
				perRoot[i], errs[i] = walkKotlinRoot(sourceDirs[i], ignoreMatchers)
			}
		}()
	}
	for i := range sourceDirs {
		next <- i
	}
	close(next)
	wg.Wait()

	var out []string
	seen := map[string]bool{}
	for i := range sourceDirs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		for _, p := range perRoot[i] {
			// The same file can be reached through a relative and an absolute root, for example a
			// scanned path and a Gradle model root; key on the absolute path so it is listed once.
			key := filepath.Clean(AbsolutePath(p))
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// walkKotlinRoot returns the Kotlin source files under one root, in walk order.
func walkKotlinRoot(root string, ignoreMatchers map[string]*fileignore.Matcher) ([]string, error) {
	rootInfo, statErr := os.Stat(root)
	if statErr != nil {
		return nil, statErr
	}
	matcher := fileignore.MatcherForPath(root, rootInfo, ignoreMatchers)
	var out []string
	walkErr := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil //nolint:nilerr // Walk callback skip-and-continue: per-entry error means skip this entry
		}
		if info.IsDir() {
			base := filepath.Base(p)
			if fileignore.DefaultPrunedDir(base) || matcher.Ignored(p, true) {
				return filepath.SkipDir
			}
			if p != root && (base == "testData" || base == "test-resources") {
				return filepath.SkipDir
			}
			return nil
		}
		// Match the krit-fir JVM side: KtFile includes both .kt and
		// .kts (Kotlin script — used by build-logic gradle files).
		// Limiting Go-side collection to .kt only would cause the
		// cache path to silently drop .kts files that the plain
		// Invoke path would have analyzed.
		name := info.Name()
		if !strings.HasSuffix(name, ".kt") && !strings.HasSuffix(name, ".kts") {
			return nil
		}
		if matcher.Ignored(p, false) || ExcludedByDefaultUnder(root, p) {
			return nil
		}
		out = append(out, p)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return out, nil
}

// applyOracleFilter intersects ktFiles with the filter list at filterListPath.
// Returns the filtered slice; on any read error returns ktFiles unchanged.
func applyOracleFilter(ktFiles []string, filterListPath string, tracker perf.Tracker, verbose bool) []string {
	start := time.Now()
	wanted, ferr := readFilterListFile(filterListPath)
	if ferr != nil {
		if verbose {
			reporter().Verbosef("verbose: read filter list %s: %v (ignoring filter)\n", filterListPath, ferr)
		}
		addOracleEntry(tracker, "readOracleFilterList", start, nil, map[string]string{"error": ferr.Error()})
		return ktFiles
	}
	// The filter list holds absolute paths while ktFiles is spelled like the
	// scan root (relative for `krit .`), so compare in absolute form. The
	// result keeps the caller's spelling of each file.
	wantedAbs := make(map[string]bool, len(wanted))
	for p := range wanted {
		wantedAbs[filepath.Clean(AbsolutePath(p))] = true
	}
	before := len(ktFiles)
	filtered := ktFiles[:0]
	for _, p := range ktFiles {
		if wantedAbs[filepath.Clean(AbsolutePath(p))] {
			filtered = append(filtered, p)
		}
	}
	addOracleEntry(tracker, "applyOracleFilterList", start, map[string]int64{
		"before": int64(before),
		"after":  int64(len(filtered)),
		"wanted": int64(len(wanted)),
	}, nil)
	if verbose {
		reporter().Verbosef("verbose: cache filter intersection: %d/%d files after oracle-filter\n", len(filtered), before)
	}
	return filtered
}

// writeFreshCacheEntries persists freshData/depsFile to the cache (either via
// the async CacheWriter or synchronously) and logs the result.
func writeFreshCacheEntries(
	s *store.FileStore,
	root string,
	cacheDir string,
	freshData *Data,
	depsFile *CacheDepsFile,
	tracker perf.Tracker,
	opts InvocationOptions,
	verbose bool,
) {
	if opts.CacheWriter != nil {
		start := time.Now()
		queued, _ := opts.CacheWriter.QueueFreshEntriesToStoreAt(root, s, cacheDir, freshData, depsFile)
		perf.AddEntryDetails(tracker, "queueFreshCacheEntries", time.Since(start), map[string]int64{"queued": int64(queued)}, nil)
		addOracleInstant(tracker, "freshCacheEntriesQueued", map[string]int64{"entries": int64(queued)}, nil)
		if verbose {
			reporter().Verbosef("verbose: queued %d new cache entries\n", queued)
		}
		return
	}
	writeTracker := tracker.Serial("writeFreshCacheEntries")
	written, _ := WriteFreshEntriesToStoreAt(root, s, cacheDir, freshData, depsFile, writeTracker)
	writeTracker.End()
	addOracleInstant(tracker, "freshCacheEntriesWritten", map[string]int64{"entries": int64(written)}, nil)
	if verbose {
		reporter().Verbosef("verbose: wrote %d new cache entries\n", written)
	}
}

// minUnexplainedForMismatch is how many requested files the JVM must leave
// entirely unanswered, with no expected reason, before that is treated as a
// request mismatch rather than as skipped sources. One is enough: krit-fir
// answers for every in-root file at or under the size limit, even an empty
// one, a package-only file, a script or an expect declaration, so an
// unanswered one is never a normal skip and a marker for it would hide the
// file from later runs.
const minUnexplainedForMismatch = 1

// maxJVMSourceBytes is IntelliJ's idea.max.intellisense.filesize default
// (FileUtilRt.getUserFileSizeLimit: 2500 KB, so 2,560,000 bytes). An
// unanswered file above it is treated as an expected skip rather than a
// request mismatch; krit-fir answers oversized files, so in practice the
// guard only explains files a stale or custom jar dropped.
const maxJVMSourceBytes = 2560000

// pathUnderRoot reports whether the clean absolute path abs is root or lies
// below it. A sibling sharing a name prefix (/a/rootX for /a/root) is not under
// it, and a root that already ends in a separator (a filesystem root such as
// / or C:\) is not given a second one.
func pathUnderRoot(abs, root string) bool {
	if abs == root {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(abs, prefix)
}

// expectedlySkipped reports whether the JVM is expected not to answer for p:
// it is over the JVM source size limit, or it lies outside every source
// root (the JVM only builds KtFiles for files under them). Anything else it
// leaves unanswered is unexplained.
func expectedlySkipped(p string, absRoots []string) bool {
	abs := filepath.Clean(AbsolutePath(p))
	underRoot := false
	for _, root := range absRoots {
		if pathUnderRoot(abs, root) {
			underRoot = true
			break
		}
	}
	if !underRoot {
		return true
	}
	info, err := os.Stat(abs)
	return err != nil || info.Size() > maxJVMSourceBytes
}

// unexplainedMisses returns the misses to withhold skipped markers from: none
// unless the JVM answered for none of them and at least
// minUnexplainedForMismatch have no expected reason to be skipped.
func unexplainedMisses(sourceDirs, misses []string, analyzed map[string]bool) map[string]bool {
	for _, p := range misses {
		if analyzed[p] {
			return nil
		}
	}
	absRoots := make([]string, len(sourceDirs))
	for i, d := range sourceDirs {
		absRoots[i] = filepath.Clean(AbsolutePath(d))
	}
	unexplained := map[string]bool{}
	for _, p := range misses {
		if !expectedlySkipped(p, absRoots) {
			unexplained[p] = true
		}
	}
	if len(unexplained) < minUnexplainedForMismatch {
		return nil
	}
	return unexplained
}

// writeSkippedPoisonEntries writes jar-skipped poison cache entries for misses
// that freshData/depsFile did not cover, preventing them from re-entering miss
// lists on future warm runs.
//
// When the JVM answered for none of the misses and at least
// minUnexplainedForMismatch of them have no expected reason to be skipped
// (see expectedlySkipped), that is a request/response mismatch rather than
// skipped sources, and marking those files skipped would poison the cache for
// later runs: they get no marker, with a warning. Files with an expected
// reason, such as oversized sources, always get theirs.
func writeSkippedPoisonEntries(
	s *store.FileStore,
	cacheDir string,
	sourceDirs []string,
	misses []string,
	freshData *Data,
	depsFile *CacheDepsFile,
	tracker perf.Tracker,
	verbose bool,
) {
	analyzed := map[string]bool{}
	if freshData != nil {
		for path := range freshData.Files {
			analyzed[path] = true
		}
	}
	if depsFile != nil {
		for path := range depsFile.Crashed {
			analyzed[path] = true
		}
	}
	unexplained := unexplainedMisses(sourceDirs, misses, analyzed)
	if len(unexplained) > 0 {
		reporter().Warnf("warning: oracle analyzed 0 of %d requested files; not caching skipped markers for %d unexplained files\n", len(misses), len(unexplained))
		addOracleInstant(tracker, "skippedPoisonEntriesSuppressed", map[string]int64{"requested": int64(len(misses)), "unexplained": int64(len(unexplained))}, nil)
	}
	var skipped atomic.Int64
	_ = trackOracle(tracker, "writeSkippedPoisonEntries", func() error {
		pending := make([]string, 0, len(misses))
		for _, p := range misses {
			if !analyzed[p] && !unexplained[p] {
				pending = append(pending, p)
			}
		}
		// Each entry hashes one file and writes one store key, so workers do not share state.
		iterutil.ForEachParallel(pending, func(p string) {
			hash, herr := ContentHash(p)
			if herr != nil {
				return
			}
			entry := &CacheEntry{
				V:           CacheVersion,
				ContentHash: hash,
				// Absolute, so a relative FilePath on a skipped marker only
				// ever means a marker written by the relative-root bug.
				FilePath:               AbsolutePath(p),
				Crashed:                true,
				CrashError:             skipPoisonMarker + " file not in the oracle compilation (typically oversized source)",
				Approximation:          depsFile.approximation(),
				CompilationFingerprint: depsFile.compilationFingerprint(),
			}
			var writeErr error
			if s != nil {
				writeErr = WriteEntryToStore(s, entry)
			} else {
				writeErr = WriteEntry(cacheDir, entry)
			}
			if writeErr == nil {
				skipped.Add(1)
			}
		})
		return nil
	})
	written := int(skipped.Load())
	addOracleInstant(tracker, "skippedPoisonEntriesWritten", map[string]int64{"entries": int64(written)}, nil)
	if written > 0 && verbose {
		reporter().Verbosef("verbose: wrote %d jar-skipped poison entries\n", written)
	}
}

// assembleAndWriteOracle merges hits+freshData and writes the combined oracle
// JSON to outputPath. Also emits verbose cache-stats when requested.
func assembleAndWriteOracle(
	hits []*CacheEntry,
	freshData *Data,
	outputPath string,
	cacheDir string,
	tracker perf.Tracker,
	verbose bool,
) (string, error) {
	var merged *Data
	_ = trackOracle(tracker, "assembleOracle", func() error {
		merged = AssembleOracle(hits, freshData)
		return nil
	})
	if err := trackOracle(tracker, "writeOracleJSON", func() error {
		return writeOracleJSON(outputPath, merged)
	}); err != nil {
		return "", err
	}
	if verbose {
		var count int
		var bytes int64
		_ = trackOracle(tracker, "cacheStats", func() error {
			count, bytes, _ = CacheStats(cacheDir)
			return nil
		})
		reporter().Verbosef("verbose: cache now has %d entries, %d bytes total\n", count, bytes)
		addOracleInstant(tracker, "cacheStatsValues", map[string]int64{"entries": int64(count), "bytes": bytes}, nil)
	}
	return outputPath, nil
}

// splitForcedMisses partitions ktFiles into the subset that should
// be passed through the cache classifier and the subset that the
// caller has already pre-decided are stale. Paths in forcedMisses
// that are NOT in ktFiles are silently dropped — the caller's hint
// may include paths that fell out of the current source set (e.g.
// after a path filter) and we must not force-analyze something the
// JVM wasn't asked to look at.
//
// Returns (classifyInput, forcedInScan): classifyInput is the
// subset whose membership in the cache will be checked by
// ClassifyFilesWithStoreApproximation; forcedInScan is the subset that
// will be appended to the resulting miss list verbatim. When
// forcedMisses is empty both slices reuse ktFiles' backing array
// so the common path allocates nothing.
func splitForcedMisses(ktFiles []string, forcedMisses []string) ([]string, []string) {
	if len(forcedMisses) == 0 {
		return ktFiles, nil
	}
	// Compare in absolute form: the hint and the scan may spell one file
	// differently (`./x` vs `x`). The result keeps ktFiles' spelling.
	forcedSet := make(map[string]bool, len(forcedMisses))
	for _, p := range forcedMisses {
		forcedSet[filepath.Clean(AbsolutePath(p))] = true
	}
	classifyInput := make([]string, 0, len(ktFiles))
	forcedInScan := make([]string, 0, len(forcedSet))
	for _, p := range ktFiles {
		if forcedSet[filepath.Clean(AbsolutePath(p))] {
			forcedInScan = append(forcedInScan, p)
			continue
		}
		classifyInput = append(classifyInput, p)
	}
	return classifyInput, forcedInScan
}

// recordForcedMissCount emits a perf event when the caller supplied a
// forced-miss hint. Kept as a helper to bound the cyclomatic complexity
// of InvokeCachedWithOptions.
func recordForcedMissCount(tracker perf.Tracker, declared, inScan int) {
	if declared <= 0 {
		return
	}
	addOracleInstant(tracker, "forcedMisses", map[string]int64{
		"declared": int64(declared),
		"inScan":   int64(inScan),
	}, nil)
}

// InvokeCachedWithOptions is InvokeCached plus optional deep perf
// instrumentation for the cache/filter/JVM path.
func InvokeCachedWithOptions(
	jarPath string,
	sourceDirs []string,
	repoDir string,
	outputPath string,
	filterListPath string,
	verbose bool,
	s *store.FileStore,
	opts InvocationOptions,
) (string, error) {
	tracker := opts.tracker()
	if repoDir == "" {
		addOracleInstant(tracker, "cacheBypass", nil, map[string]string{"reason": "missingRepoDir"})
		return InvokeWithFilesWithOptions(jarPath, sourceDirs, outputPath, filterListPath, verbose, opts)
	}
	var cacheDir string
	if err := trackOracle(tracker, "cacheDirInit", func() error {
		var err error
		cacheDir, err = CacheDir(repoDir)
		return err
	}); err != nil {
		if verbose {
			reporter().Verbosef("verbose: cache dir init failed (%v), falling back to full run\n", err)
		}
		addOracleInstant(tracker, "cacheBypass", nil, map[string]string{"reason": "cacheDirInit"})
		return InvokeWithFilesWithOptions(jarPath, sourceDirs, outputPath, filterListPath, verbose, opts)
	}
	// Entries spell the paths they record relative to the repository root,
	// and the scope and compilation key on it too, so a cache restored into
	// a checkout at another path still hits (#1662).
	root := entryRoot(repoDir)
	cacheDir = legacyEntryDirForRun(s, root, cacheDir, opts)

	var ktFiles []string
	if err := trackOracle(tracker, "collectKtFiles", func() error {
		var err error
		ktFiles, err = collectKotlinSourceFiles(sourceDirs)
		return err
	}); err != nil || len(ktFiles) == 0 {
		if verbose {
			reporter().Verbosef("verbose: no .kt files discovered for cache; running full oracle\n")
		}
		if err != nil {
			addOracleInstant(tracker, "cacheBypass", nil, map[string]string{"reason": "collectKtFiles", "error": err.Error()})
		} else {
			addOracleInstant(tracker, "cacheBypass", map[string]int64{"files": 0}, map[string]string{"reason": "noKtFiles"})
		}
		return InvokeWithFilesWithOptions(jarPath, sourceDirs, outputPath, filterListPath, verbose, opts)
	}
	addOracleInstant(tracker, "ktFilesDiscovered", map[string]int64{"files": int64(len(ktFiles)), "sourceDirs": int64(len(sourceDirs))}, nil)
	compilation := wholeCompilationFingerprintAt(root, opts, sourceDirs, jarPath, tracker)

	if filterListPath != "" {
		ktFiles = applyOracleFilter(ktFiles, filterListPath, tracker, verbose)
	}

	classifyInput, forcedInScan := splitForcedMisses(ktFiles, opts.ForcedMisses)
	recordForcedMissCount(tracker, len(opts.ForcedMisses), len(forcedInScan))

	startClassify := time.Now()
	hits, misses := ClassifyFilesWithStoreApproximationAt(root, s, cacheDir, classifyInput, opts.Backend.CacheApproximation())
	if len(forcedInScan) > 0 {
		misses = append(misses, forcedInScan...)
	}
	misses = requestCompilationRefresh(opts, hits, misses, compilation, tracker, verbose)
	classifyElapsed := time.Since(startClassify)
	perf.AddEntryDetails(tracker, "cacheClassify", classifyElapsed, map[string]int64{
		"files":  int64(len(ktFiles)),
		"hits":   int64(len(hits)),
		"misses": int64(len(misses)),
	}, nil)
	if verbose {
		reporter().Verbosef("verbose: cache classify: %d hits, %d misses (%s, %d files)\n",
			len(hits), len(misses), classifyElapsed, len(ktFiles))
	}

	if len(misses) == 0 {
		var merged *Data
		_ = trackOracle(tracker, "assembleOracleFromCache", func() error {
			merged = AssembleOracle(hits, nil)
			return nil
		})
		if err := trackOracle(tracker, "writeOracleJSON", func() error {
			return writeOracleJSON(outputPath, merged)
		}); err != nil {
			return "", err
		}
		if verbose {
			var count int
			var bytes int64
			_ = trackOracle(tracker, "cacheStats", func() error {
				count, bytes, _ = CacheStats(cacheDir)
				return nil
			})
			reporter().Verbosef("verbose: oracle served entirely from cache (%d entries, %d bytes)\n", count, bytes)
			addOracleInstant(tracker, "cacheStatsValues", map[string]int64{"entries": int64(count), "bytes": bytes}, nil)
		}
		return outputPath, nil
	}

	var missListPath, missFreshPath, missDepsPath string
	if err := trackOracle(tracker, "prepareMissTemps", func() error {
		var err error
		missListPath, missFreshPath, missDepsPath, err = prepareMissTemps(misses)
		return err
	}); err != nil {
		return "", err
	}
	defer func() {
		_ = os.Remove(missListPath)
		_ = os.Remove(missFreshPath)
		_ = os.Remove(missDepsPath)
	}()

	freshData, depsFile, usedDaemon, err := missAnalyzer(
		jarPath, sourceDirs, misses,
		missListPath, missFreshPath, missDepsPath, verbose, tracker, opts,
	)
	if err != nil {
		return "", err
	}
	if verbose {
		source := "one-shot"
		if usedDaemon {
			source = "daemon"
		}
		reporter().Verbosef("verbose: miss analysis via %s\n", source)
	}

	stampCacheDeps(depsFile, opts, compilation)
	if depsFile == nil {
		if verbose {
			reporter().Verbosef("verbose: no cache deps returned; cache not updated\n")
		}
	} else {
		writeFreshCacheEntries(s, root, cacheDir, freshData, depsFile, tracker, opts, verbose)
	}

	writeSkippedPoisonEntries(s, cacheDir, sourceDirs, misses, freshData, depsFile, tracker, verbose)

	return assembleAndWriteOracle(hits, freshData, outputPath, cacheDir, tracker, verbose)
}

// wholeCompilationFingerprint returns the current compilation's fingerprint
// for a whole-compilation backend, or "" for other backends. The backend's
// facts depend on every file it compiles, including generated sources and
// files the oracle filter drops, so the fingerprint covers its own source
// enumeration rather than the classified files.
func wholeCompilationFingerprint(opts InvocationOptions, sourceDirs []string, jarPath string, tracker perf.Tracker) string {
	return wholeCompilationFingerprintAt("", opts, sourceDirs, jarPath, tracker)
}

// wholeCompilationFingerprintAt is wholeCompilationFingerprint with paths
// keyed relative to root (CompilationFingerprintAt), so a checkout restored at
// another path, with its jars under another GRADLE_USER_HOME, is the same
// compilation. Sources are made absolute first, so a relative scan root
// (`krit .`) keys them the same way an absolute one does.
func wholeCompilationFingerprintAt(root string, opts InvocationOptions, sourceDirs []string, jarPath string, tracker perf.Tracker) string {
	if !opts.Backend.ReturnsWholeCompilation() {
		return ""
	}
	var compilation string
	_ = trackOracle(tracker, "compilationFingerprint", func() error {
		sources := CompilationSources(sourceDirs)
		if root != "" {
			sources = AbsolutePaths(sources)
		}
		compilation = CompilationFingerprintAt(root, sources, opts.Classpath, jarPath)
		return nil
	})
	return compilation
}

// requestCompilationRefresh returns the misses to analyze. Every run of a
// whole-compilation backend refreshes every file's facts, so any miss already
// refreshes stale hits too. With no misses, a hit computed against a
// different compilation (a dependency outside the classified files changed, a
// file was deleted, or the classpath moved) still needs one run: it is
// requested for that file alone, and the backend answers with facts for the
// whole compilation.
func requestCompilationRefresh(opts InvocationOptions, hits []*CacheEntry, misses []string, compilation string, tracker perf.Tracker, verbose bool) []string {
	if !opts.Backend.ReturnsWholeCompilation() || len(misses) > 0 {
		return misses
	}
	stale := staleCompilationHit(hits, compilation)
	if stale == "" {
		return misses
	}
	addOracleInstant(tracker, "compilationChanged", nil, map[string]string{"refresh": stale})
	if verbose {
		reporter().Verbosef("verbose: cache classify: compilation changed; refreshing through %s\n", stale)
	}
	return []string{stale}
}

// stampCacheDeps records which backend and compilation produced depsFile, so
// the entries written from it say what Go ran rather than what the jar
// reported about itself.
func stampCacheDeps(depsFile *CacheDepsFile, opts InvocationOptions, compilation string) {
	if depsFile == nil || opts.Backend == "" {
		return
	}
	depsFile.Approximation = opts.Backend.CacheApproximation()
	depsFile.CompilationFingerprint = compilation
}

// readOneShotMissResult reads a one-shot JVM run's facts and cache deps and
// re-spells their absolute paths to the caller's spelling of requested and
// sourceDirs. A cache-deps read failure is returned separately (depsErr) so
// callers can choose to ignore it; err is set only when the facts are unreadable.
func readOneShotMissResult(tracker perf.Tracker, freshPath, depsPath string, sourceDirs, requested []string) (fresh *Data, deps *CacheDepsFile, depsErr, err error) {
	if err = trackOracle(tracker, "readFreshOracleJSON", func() error {
		var readErr error
		fresh, readErr = readOracleJSON(freshPath)
		return readErr
	}); err != nil {
		return nil, nil, nil, err
	}
	_ = trackOracle(tracker, "readCacheDepsJSON", func() error {
		deps, depsErr = LoadCacheDeps(depsPath)
		return nil
	})
	spelling := oneShotSpelling(sourceDirs, requested)
	spelling.CallerData(fresh)
	spelling.CallerCacheDeps(deps)
	return fresh, deps, depsErr, nil
}

// oneShotSpelling maps the absolute paths a one-shot JVM run reports back to
// the caller's spelling of the requested files and source roots, so a
// relative scan root (`krit .`) keeps the cache and merge keys it had before
// the request was absolutized.
func oneShotSpelling(sourceDirs, requested []string) PathSpelling {
	_, spelling := AbsoluteRequestPaths(requested)
	return spelling.WithDirs(sourceDirs)
}

// missListLines returns the --files entries for misses: absolute, and with
// forward slashes, which is how krit-fir's virtual file system spells paths
// on every platform (Main.kt compares entries by exact equality).
func missListLines(misses []string) []string {
	abs := AbsolutePaths(misses)
	out := make([]string, len(abs))
	for i, p := range abs {
		out[i] = filepath.ToSlash(p)
	}
	return out
}

// prepareMissTemps creates three tempfiles for the miss-run round trip:
//
//	missListPath — newline-separated absolute paths for --files
//	missFreshPath — krit-fir --output target (we'll read back)
//	missDepsPath  — krit-fir --cache-deps-out target (we'll read back)
//
// The caller is responsible for removing all three.
func prepareMissTemps(misses []string) (string, string, string, error) {
	f, err := os.CreateTemp("", "krit-miss-list-*.txt")
	if err != nil {
		return "", "", "", fmt.Errorf("tempfile (miss list): %w", err)
	}
	// krit-fir matches --files entries by exact equality with the absolute
	// virtual file path, so a relative scan root must be absolutized here.
	for _, p := range missListLines(misses) {
		fmt.Fprintln(f, p)
	}
	_ = f.Close()

	fresh, err := os.CreateTemp("", "krit-miss-fresh-*.json")
	if err != nil {
		_ = os.Remove(f.Name())
		return "", "", "", fmt.Errorf("tempfile (fresh): %w", err)
	}
	_ = fresh.Close()

	deps, err := os.CreateTemp("", "krit-miss-deps-*.json")
	if err != nil {
		_ = os.Remove(f.Name())
		_ = os.Remove(fresh.Name())
		return "", "", "", fmt.Errorf("tempfile (deps): %w", err)
	}
	_ = deps.Close()

	return f.Name(), fresh.Name(), deps.Name(), nil
}

// runOracleOneShot is the miss-run exec path: same JVM invocation as
// Invoke, with --files naming the miss list and --cache-deps-out receiving
// the per-file dependency closures. --sources still names every source root
// so the compilation sees the full module and resolves cross-file
// references; only the reported files are restricted to the miss list.
func runOracleOneShot(
	jarPath string,
	sourceDirs []string,
	missListPath, freshOutPath, depsOutPath string,
	verbose bool,
	tracker perf.Tracker,
	opts InvocationOptions,
) error {
	var javaPath string
	if err := trackOracle(tracker, "javaLookup", func() error {
		var err error
		javaPath, err = JavaPath()
		if err != nil {
			return fmt.Errorf("java not found: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := trackOracle(tracker, "freshOutputDirCreate", func() error {
		return os.MkdirAll(filepath.Dir(freshOutPath), 0o755)
	}); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	// Match the daemon launch's arg shape so the one-shot JVM gets
	// the same Leyden AOT / AppCDS startup-cache acceleration. On
	// the first call this writes the per-jar `.aotconf` / `.jsa`
	// under ~/.krit/cache/; subsequent one-shot calls reuse them
	// and cut JVM startup cost roughly in half.
	args := buildOneShotJVMArgs(configuredExtraJVMArgs(opts))
	args = appendOneShotStartupCacheArgs(args, javaPath, jarPath, verbose)
	args = append(args,
		"-jar", jarPath,
		"--sources", strings.Join(AbsolutePaths(sourceDirs), ","),
		"--output", freshOutPath,
		"--files", missListPath,
		"--cache-deps-out", depsOutPath,
	)
	args = append(args, compileContextArgs(jarPath, opts)...)
	rider, riderArgs, err := startCheckRider(opts)
	if err != nil {
		return err
	}
	defer rider.cleanup()
	args = append(args, riderArgs...)
	extraJVMArgs := configuredExtraJVMArgs(opts)
	args = appendExtraJVMArgsBeforeJar(args, extraJVMArgs)
	recordOracleJVMArgs(tracker, extraJVMArgs)
	rider.noteLaunch(args)
	if verbose {
		// Whatever jar the caller passed in — krit-fir.
		reporter().Verbosef("verbose: Running oracle JVM (cached) jar=%s: %s %s\n", filepath.Base(jarPath), javaPath, strings.Join(args, " "))
	}
	args, cleanupArgs, err := jvmargs.Prepare(args)
	if err != nil {
		return err
	}
	defer cleanupArgs()

	timeout := invokeTimeout()
	grace := invokeGraceExit()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var runErr error
	var proc oracleProcessResult
	trackErr := trackOracle(tracker, "oracleProcess", func() error {
		proc, runErr = runOracleProcessMeasured(ctx, javaPath, args, freshOutPath, timeout, grace, verbose)
		return runErr
	})
	addOracleProcessResources(tracker, "oracleProcessResources", proc.PeakRSSMB)
	rider.finish(tracker, trackErr)
	if trackErr != nil {
		return trackErr
	}
	return runErr
}

func configuredDaemonCacheMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KRIT_DAEMON_CACHE"))) {
	case "off", "false", "0", "one-shot", "oneshot":
		return "off"
	case "on", "true", "1", "daemon":
		return "on"
	default:
		return ""
	}
}

// daemonPreferredMissThreshold is the upper bound on miss count below
// which the persistent single-daemon path beats a one-shot run by a wide
// margin. A one-shot run pays JVM cold-start (~30-60s on first run,
// ~JIT-warm time subsequently) once per invocation; for a small miss set
// (a 1-file or 2-file analysis finishes in milliseconds) that cold-start
// cost dominates, while a reused daemon serves those same misses without
// paying startup at all on warm reruns. Threshold of 8 leaves enough
// headroom that the occasional handful of ABI-driven changes still hit the
// fast path while keeping large cache-miss waves on a fresh one-shot JVM.
//
// KRIT_DAEMON_CACHE=on / =off still wins.
const daemonPreferredMissThreshold = 8

func shouldUseOneShotMissAnalysis(misses int) (bool, string) {
	switch configuredDaemonCacheMode() {
	case "off":
		return true, "KRIT_DAEMON_CACHE=off"
	case "on":
		return false, ""
	}
	// Small miss sets: the persistent daemon amortizes JVM cold-start
	// across reruns, which dominates the per-file analysis cost for
	// ABI-sized changes (typically 1-few files).
	if misses > 0 && misses <= daemonPreferredMissThreshold {
		return false, ""
	}
	return true, fmt.Sprintf("default one-shot for %d misses (daemon only below %d)", misses, daemonPreferredMissThreshold+1)
}

// missAnalyzer analyzes the misses. It is runMissAnalysis except in tests,
// which substitute recorded facts for the JVM.
var missAnalyzer = runMissAnalysis

// runMissAnalysis runs the miss-list analysis. Large miss sets (and an empty
// one) run one-shot krit-fir; small ones (see daemonPreferredMissThreshold)
// go through the persistent daemon. Returns
// (freshData, depsFile, usedDaemon, err).
//
// The daemon path amortizes JVM start-up and the compiler session build
// across invocations. The one-shot path preserves the exact same output
// shape: runOracleOneShot writes tempfiles which are then loaded via
// readOracleJSON + LoadCacheDeps.
//
// Set KRIT_DAEMON_CACHE=on to force the persistent daemon path. Set
// KRIT_DAEMON_CACHE=off to force one-shot for every miss set.
// ConnectOrStartDaemon handles the "no daemon running" case by starting one
// when the daemon path is selected.
//
// On file-not-in-session errors from the daemon (the daemon's
// sourceModule was built before the file existed), this function
// calls daemon.Rebuild() once and retries AnalyzeWithDeps. If the
// second attempt also fails, falls through to one-shot.
func runMissAnalysis(
	jarPath string,
	sourceDirs []string,
	misses []string,
	missListPath, missFreshPath, missDepsPath string,
	verbose bool,
	tracker perf.Tracker,
	opts InvocationOptions,
) (*Data, *CacheDepsFile, bool, error) {
	// nolint:unparam // (bool) is the daemonPathUsed flag that the outer
	// function returns; this lambda is the false branch by definition,
	// but returning the full tuple lets call sites stay symmetric with
	// the daemon-success path (`return fresh, deps, true, nil`).
	fallback := func(reason string) (*Data, *CacheDepsFile, bool, error) {
		if verbose {
			reporter().Verbosef("verbose: daemon cache path falling back to one-shot: %s\n", reason)
		}
		addOracleInstant(tracker, "missAnalysisFallback", nil, map[string]string{"reason": reason})
		if err := runOracleOneShot(jarPath, sourceDirs, missListPath, missFreshPath, missDepsPath, verbose, tracker, opts); err != nil {
			return nil, nil, false, err
		}
		// Same swallowed-error policy as the pre-daemon code: missing or
		// malformed cache-deps is non-fatal, we just skip cache writes.
		fresh, deps, _, err := readOneShotMissResult(tracker, missFreshPath, missDepsPath, sourceDirs, misses)
		if err != nil {
			return nil, nil, false, fmt.Errorf("read fresh oracle: %w", err)
		}
		return fresh, deps, false, nil
	}

	if useOneShot, reason := oneShotMissAnalysisReason(len(misses), opts); useOneShot {
		return fallback(reason)
	}

	var d *Daemon
	if err := trackOracle(tracker, "daemonConnectOrStart", func() error {
		var err error
		d, err = ConnectOrStartDaemon(jarPath, sourceDirs, opts.Classpath, verbose, WithKotlinSettings(opts.Kotlin))
		return err
	}); err != nil {
		return fallback(fmt.Sprintf("ConnectOrStartDaemon: %v", err))
	}
	// Release (not Close): drops the TCP connection but leaves the
	// daemon process alive for the next krit invocation to find via
	// the per-repo PID file. The daemon self-terminates on its
	// 30-minute idle timeout if no new client connects. Using Close
	// here would shut down the daemon and wipe the PID file on every
	// invocation, defeating the whole purpose of the persistent daemon.
	defer func() { _ = d.Release() }()

	var matchErr error
	d, matchErr = reconnectMismatchedDaemon(d, jarPath, sourceDirs, opts.Classpath, opts.Kotlin, verbose, len(misses), tracker)
	if matchErr != nil {
		return fallback(matchErr.Error())
	}

	var fresh *Data
	var deps *CacheDepsFile
	if err := trackOracle(tracker, "daemonAnalyzeWithDeps", func() error {
		var err error
		fresh, deps, err = d.AnalyzeWithDeps(misses)
		return err
	}); err != nil {
		return fallback(fmt.Sprintf("AnalyzeWithDeps: %v", err))
	}

	// AnalyzeWithDeps no longer returns ErrDaemonFileNotInSession — instead
	// it folds "file not found in source module" errors into
	// deps.Crashed so the caller writes poison markers for them via
	// the existing WriteFreshEntries path. This matches the one-shot
	// jar-skipped-poison behavior and eliminates the rebuild-retry
	// cost that was doubling cold-run wall time on large repos.

	return fresh, deps, true, nil
}

func oneShotMissAnalysisReason(misses int, opts InvocationOptions) (bool, string) {
	if opts.NoPersistentDaemon {
		return true, "persistent krit-fir daemon disabled"
	}
	// The generic oracle daemon registry does not key JVM target. An
	// explicit FIR target uses the one-shot runner and its scoped cache.
	if opts.JvmTarget != "" {
		return true, "FIR JVM target requires target-scoped compilation"
	}
	return shouldUseOneShotMissAnalysis(misses)
}

func reconnectMismatchedDaemon(d *Daemon, jarPath string, sourceDirs, classpath []string, kt gradlemodel.KotlinSettings, verbose bool, misses int, tracker perf.Tracker) (*Daemon, error) {
	if d.MatchesRepoSettings(jarPath, sourceDirs, kt, classpath...) {
		return d, nil
	}
	addOracleInstant(tracker, "daemonRepoMismatch", map[string]int64{"misses": int64(misses)}, nil)
	_ = d.Release()
	replacement, err := ConnectOrStartDaemon(jarPath, sourceDirs, classpath, verbose, WithKotlinSettings(kt))
	if err != nil {
		return d, fmt.Errorf("reconnect daemon: %w", err)
	}
	if !replacement.MatchesRepoSettings(jarPath, sourceDirs, kt, classpath...) {
		_ = replacement.Release()
		return replacement, fmt.Errorf("daemon (jar, sourceDirs) mismatch after reconnect")
	}
	return replacement, nil
}

// readOracleJSON parses a krit-fir output file into Data. Shares
// format with oracle.Load but returns the raw struct rather than a fully
// indexed Oracle — the caller (InvokeCached) wants to merge with cache
// hits before indexing.
func readOracleJSON(path string) (*Data, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var od Data
	if err := json.Unmarshal(data, &od); err != nil {
		return nil, err
	}
	return &od, nil
}

// writeOracleJSON writes a merged Data to disk as JSON. Pretty
// printing is avoided to keep the file compact — the existing consumers
// (oracle.Load) parse via encoding/json which is indent-insensitive.
func writeOracleJSON(path string, data *Data) error {
	if data.Files == nil {
		data.Files = map[string]*File{}
	}
	if data.Dependencies == nil {
		data.Dependencies = map[string]*Class{}
	}
	if data.Version == 0 {
		data.Version = 1
	}
	b, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal oracle: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := fsutil.WriteFileAtomic(path, b, 0o644); err != nil {
		return fmt.Errorf("write oracle json: %w", err)
	}
	return nil
}

// legacyScopesDir is the directory under the versioned cache root holding the
// per-file entries of runs with Kotlin compiler settings, one subdirectory per
// settings identity.
const legacyScopesDir = "scopes"

// maxLegacyScopes bounds how many settings- and classpath-scoped entry
// directories are kept; the least recently used beyond it are pruned. Classpath
// scopes share the budget, and a classpath that flips between IDE and shell
// runs (or across a few dependency updates) would thrash a smaller cap, so it
// is 8 rather than 4.
const maxLegacyScopes = 8

// legacyScopeGrace protects a scope directory touched recently: a long
// concurrent run under other settings may still be reading and writing it.
const legacyScopeGrace = 10 * time.Minute

// LegacyEntryDir is where the per-file entries of the legacy (no .krit/store)
// layout live for the given Kotlin settings. Without a store the entries carry
// no scope of their own, so a settings-only change plus one edit would leave
// unchanged files hitting facts computed under the old settings. Zero settings
// use cacheDir itself, byte-identical to before settings existed, so projects
// without settings never re-analyze. Every reader of these entries (InvokeCached
// and the freshness gate's reverse-dependency expansion) must use this function.
//
// The classpath is part of the scope too: a changed dependency jar changes the
// facts of files whose own content did not change (issue #827). An empty
// classpath adds nothing, so classpath-less projects keep their existing
// directories. Relative entries resolve against the working directory, which
// can only cause a miss, never a stale hit.
func LegacyEntryDir(cacheDir string, kt gradlemodel.KotlinSettings, classpath []string) string {
	return LegacyEntryDirAt("", cacheDir, kt, classpath)
}

// LegacyEntryDirAt is LegacyEntryDir for a repository rooted at root. The
// classpath is identified as in the store scope (classpathScopeToken): jars by
// content and class directories by their path relative to root, so a checkout
// restored at another path, with its jars elsewhere, reads the same directory.
func LegacyEntryDirAt(root, cacheDir string, kt gradlemodel.KotlinSettings, classpath []string) string {
	hash := kt.IdentityHash()
	if len(classpath) > 0 {
		hash = hashutil.HashHex([]byte(kt.Identity() + "|classpath:" + classpathScopeToken(entryRoot(root), classpath)))[:16]
	}
	if hash == "" {
		return cacheDir
	}
	return filepath.Join(cacheDir, legacyScopesDir, hash)
}

// legacyEntryDirForRun is the per-file entry directory for one invocation. With
// a store the scope lives in the store keys, so the directory is not created:
// an empty scope would only take an LRU slot and could prune a real one.
func legacyEntryDirForRun(s *store.FileStore, root, cacheDir string, opts InvocationOptions) string {
	if s != nil {
		return LegacyEntryDirAt(root, cacheDir, opts.Kotlin, opts.Classpath)
	}
	return prepareLegacyEntryDirAt(root, cacheDir, opts.Kotlin, opts.Classpath)
}

// prepareLegacyEntryDir returns LegacyEntryDir, marks it most recently used and
// prunes the least recently used scopes beyond maxLegacyScopes.
func prepareLegacyEntryDir(cacheDir string, kt gradlemodel.KotlinSettings, classpath []string) string {
	return prepareLegacyEntryDirAt("", cacheDir, kt, classpath)
}

// prepareLegacyEntryDirAt is prepareLegacyEntryDir for LegacyEntryDirAt.
func prepareLegacyEntryDirAt(root, cacheDir string, kt gradlemodel.KotlinSettings, classpath []string) string {
	dir := LegacyEntryDirAt(root, cacheDir, kt, classpath)
	if dir == cacheDir {
		return dir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return dir
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	pruneLegacyScopes(filepath.Join(cacheDir, legacyScopesDir), filepath.Base(dir), maxLegacyScopes)
	return dir
}

func pruneLegacyScopes(root, keepName string, limit int) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type scope struct {
		name  string
		mtime time.Time
	}
	var scopes []scope
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		scopes = append(scopes, scope{e.Name(), info.ModTime()})
	}
	if len(scopes) <= limit {
		return
	}
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].name == keepName || scopes[j].name == keepName {
			return scopes[i].name == keepName
		}
		return scopes[i].mtime.After(scopes[j].mtime)
	})
	for _, old := range scopes[limit:] {
		if time.Since(old.mtime) < legacyScopeGrace {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, old.name))
	}
}
