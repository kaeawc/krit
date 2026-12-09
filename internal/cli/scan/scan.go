package scan

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/experiment"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/memtune"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
	"github.com/kaeawc/krit/internal/sysres"
)

// resolveCrossFileCacheDir returns the directory that scanner.BuildIndexCached
// should use, or "" when caching is disabled. Disabling follows the
// --no-cross-file-cache flag or an empty scan-paths list (nothing to key).
func resolveCrossFileCacheDir(paths []string, disabled bool) string {
	if disabled {
		return ""
	}
	repoDir := oracle.FindRepoDir(paths)
	if repoDir == "" {
		return ""
	}
	return scanner.CrossFileCacheDir(repoDir)
}

// resolveCrossFindingsCacheDir returns the directory backing the
// cross-rule findings cache, or "" when caching is disabled (mirrors
// resolveCrossFileCacheDir).
func resolveCrossFindingsCacheDir(paths []string, disabled bool) string {
	if disabled {
		return ""
	}
	repoDir := oracle.FindRepoDir(paths)
	if repoDir == "" {
		return ""
	}
	return scanner.CrossFindingsCacheDir(repoDir)
}

func detectConfigForScanArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	root := args[0]
	if root == "" {
		return ""
	}
	info, err := os.Stat(root)
	if err != nil {
		return ""
	}
	dir := root
	if !info.IsDir() {
		dir = filepath.Dir(root)
	}
	return clishared.FindConfigInDir(dir)
}

// resolvedStore returns a *store.FileStore for the given --store-dir flag
// pointer, or nil when no store directory is configured and the default
// .krit/store does not yet exist.
func resolvedStore(storeDirFlag *string) *store.FileStore {
	if storeDirFlag == nil {
		return nil
	}
	dir := *storeDirFlag
	if dir == "" {
		dir = filepath.Join(fsutil.ProjectStateDir("."), "store")
		if _, err := os.Stat(dir); err != nil {
			return nil
		}
	}
	return store.New(dir)
}

// storeCacheBackend is the per-file analysis cache backend KRIT_STORE_CACHE=1
// selects (#2243): --store-dir, else .krit/store under the project root of
// paths, where a daemon for that root keeps it too, created on first write.
// Nil when the switch is off, so the cache file stays the only backend.
func storeCacheBackend(storeDirFlag *string, paths []string) *store.FileStore {
	if !pipeline.StoreCacheEnabled() {
		return nil
	}
	if storeDirFlag != nil && *storeDirFlag != "" {
		return store.New(*storeDirFlag)
	}
	// No paths scans ".", so the store is the one under its project root.
	if len(paths) == 0 {
		paths = []string{"."}
	}
	return store.New(filepath.Join(fsutil.ProjectStateDir(oracle.FindRepoDir(paths)), "store"))
}

// clearStoreCacheBackend removes every entry of the store storeCacheBackend
// resolves, for --clear-cache; a no-op when the switch is off.
func clearStoreCacheBackend(storeDirFlag *string, paths []string) error {
	st := storeCacheBackend(storeDirFlag, paths)
	if st == nil {
		return nil
	}
	return st.Invalidate()
}

func runJavaSemanticFacts(ctx context.Context, scanPaths []string, javaFiles []*scanner.File, facts *librarymodel.Facts, tracker perf.Tracker) (*javafacts.Facts, string, error) {
	if len(javaFiles) == 0 {
		return nil, "", nil
	}
	helperClasspath, cleanup, warning, err := compileJavaFactsHelper(scanPaths)
	if cleanup != nil {
		defer cleanup()
	}
	if warning != "" || err != nil {
		return nil, warning, err
	}
	opts := javafacts.DefaultOptions()
	opts.Classpath = javaSemanticClasspath(facts, javaFiles)
	return javafacts.Invoke(ctx, helperClasspath, javaFilePaths(javaFiles), opts, tracker)
}

func javaSemanticClasspath(facts *librarymodel.Facts, files []*scanner.File) string {
	seen := map[string]bool{}
	var entries []string
	add := func(path string) {
		if path == "" {
			return
		}
		clean := filepath.Clean(path)
		if seen[clean] {
			return
		}
		if _, err := os.Stat(clean); err != nil {
			return
		}
		seen[clean] = true
		entries = append(entries, clean)
	}
	if facts != nil {
		for _, path := range facts.Profile.Java.SourceRootsForScan(true, true, true) {
			add(path)
		}
		for _, path := range facts.Profile.Java.JavacClasspathCandidates() {
			add(path)
		}
	}
	for _, file := range files {
		if file != nil {
			add(filepath.Dir(file.Path))
		}
	}
	return strings.Join(entries, string(os.PathListSeparator))
}

func javaFilePaths(files []*scanner.File) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		if file != nil {
			out = append(out, file.Path)
		}
	}
	return out
}

// resolveParseCacheCap returns the parse cache size cap in bytes.
// Precedence: CLI flag > krit.yml parseCache.maxSizeMB > default
// (cacheutil.DefaultParseCacheCapBytes). A negative flag value disables
// the cap (unlimited cache growth — discouraged but supported for
// benchmarking).
func resolveParseCacheCap(flagMB int, cfg *config.Config) int64 {
	if flagMB < 0 {
		return -1
	}
	if flagMB > 0 {
		return int64(flagMB) * 1024 * 1024
	}
	if cfg != nil {
		if mb := cfg.ParseCache().MaxSizeMB; mb != 0 {
			if mb < 0 {
				return -1
			}
			return int64(mb) * 1024 * 1024
		}
	}
	return cacheutil.DefaultParseCacheCapBytes
}

func newParseCacheAsyncWriter(workers int) *cacheutil.AsyncWriter {
	if workers <= 0 {
		workers = sysres.CPUs()
	}
	if workers > 4 {
		workers = 4
	}
	if workers < 1 {
		workers = 1
	}
	return cacheutil.NewAsyncWriter(workers, workers*256)
}

// BaselineAuditVerb is set by the verb dispatcher in cmd/krit/main.go
// when the user invokes `krit baseline-audit`. Run treats this exactly
// like the --baseline-audit flag.
var BaselineAuditVerb bool

// Run executes the scan default verb. It reads os.Args directly
// (post-dispatch, so verb tokens have already been stripped). Returns
// the process exit code; some early-exit flag handlers still call
// os.Exit directly.
func Run() int {
	baselineAuditVerb := BaselineAuditVerb

	f := registerScanFlags(flag.CommandLine)

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: krit [flags] [paths...]\n\nFlags:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nSubcommands:\n")
		fmt.Fprintf(os.Stderr, "  krit baseline-audit [flags] [paths...]\n")
		fmt.Fprintf(os.Stderr, "  krit abi-hash <:module|path/to/File.kt> [--json]\n")
		fmt.Fprintf(os.Stderr, "  krit impact <fqn>... | --from-file PATH | --since GITREF [--json]\n")
		fmt.Fprintf(os.Stderr, "  krit metrics log|query [flags]\n")
		fmt.Fprintf(os.Stderr, "  krit score [--format json|number] [paths...]\n")
		fmt.Fprintf(os.Stderr, "  krit scorecard [--format markdown] [paths...]\n")
		fmt.Fprintf(os.Stderr, "  krit used-symbols <:module|path/to/File.kt> [--json]\n")
		fmt.Fprintf(os.Stderr, "  krit harvest SOURCE:LINE --rule RuleName --out fixture.kt\n")
		fmt.Fprintf(os.Stderr, "  krit rename [flags] <from-fqn> <to-fqn> [paths...]\n")
		fmt.Fprintf(os.Stderr, "  krit dead-code --project [--json] [--root FQN]... [paths...]\n")
		fmt.Fprintf(os.Stderr, "\nSARIF upload example:\n")
		fmt.Fprintf(os.Stderr, "  krit --report=sarif -o results.sarif src/\n")
		fmt.Fprintf(os.Stderr, "  # Then upload to GitHub Code Scanning:\n")
		fmt.Fprintf(os.Stderr, "  # gh api repos/{owner}/{repo}/code-scanning/sarifs -f sarif=@results.sarif\n")
		fmt.Fprintf(os.Stderr, "\nSeveral reports from one run:\n")
		fmt.Fprintf(os.Stderr, "  krit --report sarif=build/krit.sarif --report json=build/krit.json src/\n")
	}

	flag.Parse()
	applyNoTypeInferenceAlias(f, os.Stderr)
	f.skipPrimary = !primaryOutputRequested(f, flag.CommandLine)
	defer memtune.Start()()
	if baselineAuditVerb {
		*f.BaselineAudit = true
	}
	if *f.PerfRules {
		*f.Perf = true
	}
	if _, _, err := parseScopeFlags(f); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	// Scaffold mode: -new-experiment short-circuits the normal scan path.
	runNewExperimentScaffoldFlag(NewExperimentOpts{
		Name:        *f.NewExperiment,
		Description: *f.NewExperimentDescription,
		Intent:      *f.NewExperimentIntent,
		TargetRules: experiment.ParseCSV(*f.NewExperimentTargetRules),
		WireFile:    *f.NewExperimentWireFile,
	})

	ctx := context.Background()
	repoDir := oracle.FindRepoDir(flag.Args())
	if tryDaemonClearCache(f, repoDir) {
		// The daemon clears the store its own environment selects; this
		// process's switch picks the one its scans read.
		if err := clearStoreCacheBackend(f.StoreDir, flag.Args()); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 2
		}
		return 0
	}
	if tryDaemonClearMatrixCache(f, repoDir) {
		return 0
	}
	if err := loadScanGradleContext(ctx, f); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	if handled, code := tryDaemonDelegate(f, flag.Args(), repoDir); handled {
		return code
	}
	sess, err := NewSession(ctx, repoDir, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	defer sess.Close()

	// One-shot scans never touch the code index after building it, so its
	// cold-path cache write can run in the background; close() waits for it.
	scanner.SetAsyncCrossFileCacheSave(true)
	defer scanner.SetAsyncCrossFileCacheSave(false)
	r, code, ok := newRunner(f, sess)
	if !ok {
		return code
	}
	defer r.close()

	exitCode, _ := r.run(ctx)
	savePersistedHashes(r.cacheFilePath, *r.f.NoCache)
	return exitCode
}

func loadScanGradleContext(ctx context.Context, f *scanFlags) error {
	if *f.GradleProjectOutputs != "" {
		outputs, err := gradlemodel.LoadProjectOutputs(*f.GradleProjectOutputs)
		if err != nil {
			return fmt.Errorf("--gradle-project-outputs: %w", err)
		}
		f.projectOutputs = outputs
	}
	// No paths scan the working directory; every model read below takes the same paths, so the
	// classpath, Kotlin settings and JVM target come from one set of source sets (#2313).
	paths := flag.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	if shouldPreflightFIR(f) {
		cfg := loadScanConfig(f)
		model, err := PreflightFIR(ctx, paths, cfg, *f.GradleModel, *f.NoGradleModel, os.Stderr)
		if err != nil {
			if derr := handleFirPreflightFailure(f, cfg, err, os.Stderr); derr != nil {
				return derr
			}
			loadFallbackGradleClasspath(f)
		} else {
			f.modelClasspath = model
			f.firPreflightPassed = true
		}
	} else if !*f.Init && !*f.Version && *f.Completions == "" {
		model, err := loadGradleClasspath(paths, *f.GradleModel, *f.NoGradleModel, *f.Verbose, os.Stderr)
		if err != nil {
			return err
		}
		f.modelClasspath = model
	}
	if !*f.Init && !*f.Version && *f.Completions == "" {
		m := f.firModelContext()
		// R stubs serve FIR only; a Go-only scan never stats res/ trees for them (#2131).
		m.RStubs = f.firPreflightPassed
		// The scanned source sets' Kotlin settings and JVM target, as the LSP takes an open file's (#2313).
		m.settingsScope = ownSetsScope(paths)
		m.loadCompileContext(paths, *f.GeneratedSrcjars, quietScanConfig(f), *f.Verbose, os.Stderr)
		f.modelClasspath, f.modelSourceDirs, f.modelGeneratedSourceDirs = m.Classpath, m.SourceDirs, m.GeneratedSourceDirs
		f.modelJvmTarget, f.modelKotlin = m.JvmTarget, m.Kotlin
	}
	return nil
}

// firModelContext is the scan's model-derived compile context.
func (f *scanFlags) firModelContext() FIRModelContext {
	return FIRModelContext{
		ModelDir:            *f.GradleModel,
		NoModel:             *f.NoGradleModel,
		ProjectOutputs:      f.projectOutputs,
		Classpath:           f.modelClasspath,
		SourceDirs:          f.modelSourceDirs,
		GeneratedSourceDirs: f.modelGeneratedSourceDirs,
		JvmTarget:           f.modelJvmTarget,
		Kotlin:              f.modelKotlin,
	}
}

// loadFallbackGradleClasspath loads the model after a degraded preflight, so
// the Go-only scan still sees the project classpath when one exists.
func loadFallbackGradleClasspath(f *scanFlags) {
	// An unreadable model is not fatal here; the scan is already degraded.
	paths := flag.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	if model, err := loadGradleClasspath(paths, *f.GradleModel, *f.NoGradleModel, *f.Verbose, os.Stderr); err == nil {
		f.modelClasspath = model
	}
}

func shouldPreflightFIR(f *scanFlags) bool {
	if !*f.Fir || *f.NoFir {
		return false
	}
	return !*f.Init && !*f.Version && *f.Completions == "" && !*f.List && !*f.GenerateSchema && !*f.ValidateConfig && !*f.Doctor && !*f.ClearCache && !*f.ClearMatrixCache && !*f.ListExperiments && *f.PromoteExperiment == "" && *f.DeprecateExperiment == "" && *f.ExperimentMatrix == "" && *f.NewExperiment == "" && !*f.OracleFilterFingerprint && *f.OutputTypes == "" && !*f.DumpOracleDiagnostics
}

// run executes the scan phases against r.sess. Long-lived caches, the
// project model, and the oracle daemon flow through the session so
// daemon callers reuse them across requests; one-shot CLI builds a
// fresh Session and Close drains it on exit.
func (r *runner) run(ctx context.Context) (int, error) {
	defer func() {
		if r.pendingFIR != nil {
			r.pendingFIR.Cancel()
		}
	}()
	levels, err := r.checkedSDKLevelFlags(os.Stderr)
	if err != nil {
		return 2, err
	}
	if code, err := r.collectFiles(); err != nil {
		return code, err
	}
	r.applySDKLevelDefaults(levels)
	if handled, code := r.filterRules(); handled {
		return code, nil
	}
	r.bootstrapResolver()
	r.startPreparse(ctx)
	r.prFiles = r.prModeFiles()
	if code, err := r.runOracleIndex(); err != nil {
		return code, err
	}
	r.printVerboseBanner()
	r.setupAndroidProviders()
	r.setupParseCachesOnce()

	if code, err := r.runProjectAnalysis(ctx); err != nil {
		return code, err
	}
	r.firCheckAndCollect()

	if handled, code := r.applyBaselinesAndDiff(); handled {
		return code, nil
	}
	if handled, code := r.runFixup(); handled {
		return code, nil
	}

	// close() is idempotent, so invoking it here flushes once before the
	// output writer opens; the runner's defer takes care of any later attempts.
	r.flushCaches()

	if code, err := r.openOutputWriter(); err != nil {
		return code, err
	}

	// Flush again after openOutputWriter. flushCaches is idempotent.
	r.flushCaches()

	r.recordTotalTimingAndStopProfiles()
	exitCode := r.outputPhase()
	if r.outAtomic != nil {
		exitCode = finalizeOutputClose(finishCloser{r.outAtomic, exitCode}, os.Stderr, exitCode)
	} else if r.w != nil && r.w != os.Stdout {
		exitCode = finalizeOutputClose(r.w, os.Stderr, exitCode)
	}
	exitCode = r.closeReports(exitCode)
	return exitCode, nil
}

// finishCloser adapts atomicOutput.Finish to io.Closer.
type finishCloser struct {
	out  *atomicOutput
	code int
}

func (c finishCloser) Close() error { return c.out.Finish(c.code) }

// finalizeOutputClose closes the scan output writer and surfaces any
// Close error as a non-zero exit. Close is where buffered writes flush
// on many filesystems, so a deferred Close that drops its error lets
// scans report success while writing truncated JSON/SARIF to disk.
// A non-zero exitCode already in flight is preserved.
func finalizeOutputClose(w io.Closer, stderr io.Writer, exitCode int) int {
	if w == nil {
		return exitCode
	}
	if err := w.Close(); err != nil {
		fmt.Fprintf(stderr, "error: close output: %v\n", err)
		if exitCode == 0 {
			exitCode = 2
		}
	}
	return exitCode
}

// runLegacy remains as a no-op compile-time reference.
//
//nolint:unused

func FilterFixesByLevelColumns(columns *scanner.FindingColumns, registry []*api.Rule, maxLevel rules.FixLevel) (fixableCount, strippedByLevel int) {
	if columns == nil {
		return 0, 0
	}

	ruleLevels := make(map[string]rules.FixLevel, len(registry))
	for _, r := range registry {
		if r == nil {
			continue
		}
		if lvl, ok := rules.GetV2FixLevel(r); ok {
			ruleLevels[r.ID] = lvl
		}
	}

	strippedByLevel = columns.StripTextFixes(func(row int) bool {
		return ruleLevels[columns.RuleAt(row)] > maxLevel
	})
	return columns.CountTextFixes(), strippedByLevel
}

func reportRuleExecutionRanking(w *os.File, stats []rules.RuleExecutionStat, limit int) {
	if len(stats) == 0 {
		return
	}
	if limit <= 0 || limit > len(stats) {
		limit = len(stats)
	}
	fmt.Fprintln(w, "=== rule execution ranking ===")
	fmt.Fprintln(w, "rank  rule                              family    time(ms)  share   calls     avg(ns)")
	for i := 0; i < limit; i++ {
		stat := stats[i]
		fmt.Fprintf(w, "%4d  %-32s  %-8s  %8.3f  %5.1f%%  %7d  %8d\n",
			i+1, stat.Rule, stat.Family, stat.DurationMs, stat.SharePct, stat.Invocations, stat.AvgNs)
	}
	fmt.Fprintln(w, "=== end rule execution ranking ===")
}

// fileTiming is an alias for pipeline.FileTiming so profile-dispatch
// reporting can stay in main.go while the phase owns the capture path.
type fileTiming = pipeline.FileTiming

// reportDispatchProfile prints a distribution analysis of per-file dispatch
// timings. Used to diagnose parallelism-collapse on large corpora.
//
// This function is intentionally verbose and noisy — it's debug output behind
// the -profile-dispatch flag. Shipped on oracle-fixes-integration branch only.
func reportDispatchProfile(timings []fileTiming, workers int, wall time.Duration) {
	if len(timings) == 0 {
		return
	}
	n := len(timings)

	// Totals
	var sumRun, sumQueue, sumLock, sumAgg, sumTotal int64
	var maxRun, maxTotal int64
	for _, t := range timings {
		sumRun += t.RunMs
		sumQueue += t.QueueMs
		sumLock += t.LockMs
		sumAgg += t.AggMs
		sumTotal += t.TotalMs
		if t.RunMs > maxRun {
			maxRun = t.RunMs
		}
		if t.TotalMs > maxTotal {
			maxTotal = t.TotalMs
		}
	}

	// Duration distribution (percentiles of runMs)
	runs := make([]int64, n)
	for i, t := range timings {
		runs[i] = t.RunMs
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i] < runs[j] })
	pct := func(p float64) int64 {
		if n == 0 {
			return 0
		}
		idx := int(float64(n-1) * p)
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return runs[idx]
	}

	// Top 20 slowest files
	sorted := make([]int, n)
	for i := range sorted {
		sorted[i] = i
	}
	sort.Slice(sorted, func(i, j int) bool {
		return timings[sorted[i]].RunMs > timings[sorted[j]].RunMs
	})

	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "=== dispatch profile ===")
	fmt.Fprintf(os.Stderr, "files: %d   workers: %d   wall: %dms\n", n, workers, wall.Milliseconds())
	fmt.Fprintf(os.Stderr, "cumulative runMs: %d   cumulative queueMs: %d   cumulative lockMs: %d   cumulative aggMs: %d   cumulative totalMs: %d\n",
		sumRun, sumQueue, sumLock, sumAgg, sumTotal)
	fmt.Fprintf(os.Stderr, "parallelism (cumRun/wall): %.2fx   ceiling %d\n", float64(sumRun)/float64(wall.Milliseconds()), workers)
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "runMs distribution:")
	fmt.Fprintf(os.Stderr, "  p50=%dms  p75=%dms  p90=%dms  p95=%dms  p99=%dms  p99.9=%dms  max=%dms\n",
		pct(0.50), pct(0.75), pct(0.90), pct(0.95), pct(0.99), pct(0.999), pct(1.0))
	fmt.Fprintf(os.Stderr, "  mean=%dms\n", sumRun/int64(n))
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintf(os.Stderr, "per-file lock-wait (p50/p95/max): %dms / %dms / %dms   (cum %dms)\n",
		percentileInt(lockWaits(timings), 0.50),
		percentileInt(lockWaits(timings), 0.95),
		percentileInt(lockWaits(timings), 1.0),
		sumLock)
	fmt.Fprintf(os.Stderr, "per-file agg-hold  (p50/p95/max): %dms / %dms / %dms   (cum %dms)\n",
		percentileInt(aggHolds(timings), 0.50),
		percentileInt(aggHolds(timings), 0.95),
		percentileInt(aggHolds(timings), 1.0),
		sumAgg)
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "top 20 slowest files by runMs:")
	limit := 20
	if n < limit {
		limit = n
	}
	for i := 0; i < limit; i++ {
		t := timings[sorted[i]]
		fmt.Fprintf(os.Stderr, "  %6dms  %7dkb  %4d findings  %s\n",
			t.RunMs, t.Size/1024, t.Findings, t.Path)
	}
	// Sum of top 20 vs total: what fraction of work comes from the tail?
	var topSum int64
	for i := 0; i < limit; i++ {
		topSum += timings[sorted[i]].RunMs
	}
	fmt.Fprintf(os.Stderr, "  top %d account for %d%% of cumulative runMs\n",
		limit, int(topSum*100/sumRun))
	// How long would dispatch take if we had perfect scheduling (largest-first)?
	// Lower bound = max(cumRun/workers, maxFile)
	perfectWall := sumRun / int64(workers)
	if maxRun > perfectWall {
		perfectWall = maxRun
	}
	fmt.Fprintf(os.Stderr, "lower bound (perfect scheduling): wall = max(cumRun/workers, maxFile) = max(%d, %d) = %dms\n",
		sumRun/int64(workers), maxRun, perfectWall)
	fmt.Fprintln(os.Stderr, "=== end dispatch profile ===")
	fmt.Fprintln(os.Stderr, "")
}

// lockWaits extracts LockMs values for percentile computation.
func lockWaits(timings []fileTiming) []int64 {
	out := make([]int64, len(timings))
	for i, t := range timings {
		out[i] = t.LockMs
	}
	return out
}

// aggHolds extracts AggMs values for percentile computation.
func aggHolds(timings []fileTiming) []int64 {
	out := make([]int64, len(timings))
	for i, t := range timings {
		out[i] = t.AggMs
	}
	return out
}

// percentileInt returns the p-th percentile of a slice of ints (not in-place).
func percentileInt(xs []int64, p float64) int64 {
	if len(xs) == 0 {
		return 0
	}
	sorted := make([]int64, len(xs))
	copy(sorted, xs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func phaseWorkerCount(phase string, maxWorkers, workItems int) int {
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	if workItems < 1 {
		return 1
	}

	workers := maxWorkers
	if workItems < workers {
		workers = workItems
	}

	var phaseCap int
	switch phase {
	case "moduleAwareAnalysis":
		phaseCap = 8
	case "ruleExecution", "parse", "typeIndex", "crossFileAnalysis":
		phaseCap = 16
	default:
		phaseCap = workers
	}
	if phaseCap < 1 {
		phaseCap = 1
	}
	if workers > phaseCap {
		workers = phaseCap
	}
	return workers
}

func countActiveV2(registry []*api.Rule) int {
	count := 0
	for _, r := range registry {
		if rules.IsDefaultActive(r.ID) {
			count++
		}
	}
	return count
}

// filterGeneratedPathStrings drops generated sources, reading the
// "/generated/" folder check below roots (pipeline.GeneratedPathRoots).
func filterGeneratedPathStrings(paths, roots []string, generatedDirs ...string) []string {
	// Allocate a fresh slice — callers (runner_state.go) alias the
	// input via `r.javaPathsForDispatch = r.allJavaPaths` before
	// filtering, so a paths[:0] in-place rewrite would corrupt the
	// caller's r.allJavaPaths backing array. The tail of the original
	// slice would then alias kept entries from the front, causing
	// downstream parse/dispatch to process the same files multiple times.
	filtered := make([]string, 0, len(paths))
	for _, p := range paths {
		if pipeline.IsGeneratedSourcePathUnder(p, roots, generatedDirs) {
			continue
		}
		filtered = append(filtered, p)
	}
	return filtered
}

// getChangedLines runs git diff and returns a map of absolute file path → set of changed line numbers.
// getChangedFiles returns the set of absolute file paths that have changed
// since the given git ref. Uses git diff --name-only for robust file discovery,
// plus the untracked files under scanPaths: the working tree is compared with
// ref, so a new file not yet `git add`ed has changed too (#1958).
func getChangedFiles(ref string, scanPaths []string, untracked untrackedFiles) (map[string]bool, error) {
	// Get changed files: staged + unstaged modifications since ref
	args := []string{"diff", "--name-only", "--diff-filter=ACMR", ref, "--"}
	args = append(args, scanPaths...)
	cmd := exec.CommandContext(context.Background(), "git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff %s: %w", ref, err)
	}
	newFiles, err := untracked()
	if err != nil {
		return nil, err
	}

	result := make(map[string]bool)
	resolve := gitRootResolver()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		if absPath := resolve(line); absPath != "" {
			result[absPath] = true
		}
	}
	for _, path := range newFiles {
		result[path] = true
	}
	return result, nil
}

// sdkLevelFlags returns --min-sdk / --target-sdk; a negative level is a usage error.
func (r *runner) sdkLevelFlags() (android.SDKLevels, error) {
	levels := android.SDKLevels{}
	if r.f.MinSdk != nil {
		levels.MinSdk = *r.f.MinSdk
	}
	if r.f.TargetSdk != nil {
		levels.TargetSdk = *r.f.TargetSdk
	}
	if levels.MinSdk < 0 || levels.TargetSdk < 0 {
		return android.SDKLevels{}, fmt.Errorf("--min-sdk and --target-sdk must not be negative (got %d, %d)", levels.MinSdk, levels.TargetSdk)
	}
	return levels, nil
}

// checkedSDKLevelFlags is sdkLevelFlags that reports a usage error on w, as
// Run discards run's error.
func (r *runner) checkedSDKLevelFlags(w io.Writer) (android.SDKLevels, error) {
	levels, err := r.sdkLevelFlags()
	if err != nil {
		fmt.Fprintf(w, "error: %v\n", err)
	}
	return levels, err
}

// applySDKLevelDefaults makes the --min-sdk / --target-sdk levels the default
// of files whose build declares none (android.SetDefaultSDKLevels), for the
// Go rules and the FIR pass. A level the project's Gradle library profile
// declares (a version catalog's minSdk) is the build's own, so the default
// leaves it out and rules fall back to the profile as without the flag. It
// always sets the default, so a run without the flags clears an earlier one.
func (r *runner) applySDKLevelDefaults(levels android.SDKLevels) {
	if !levels.IsZero() {
		r.ensureProjectModel()
		if facts := r.sess.LibraryFacts; facts != nil {
			if facts.Profile.MinSdkVersion > 0 {
				levels.MinSdk = 0
			}
			if facts.Profile.TargetSdkVersion > 0 {
				levels.TargetSdk = 0
			}
		}
	}
	android.SetDefaultSDKLevels(levels)
}
