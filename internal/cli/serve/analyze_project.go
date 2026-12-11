package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/projectroot"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
	"github.com/kaeawc/krit/internal/sysres"
	"github.com/kaeawc/krit/internal/trackedfiles"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// errDaemonNotWarm is returned to RequireWarm clients on a cold
// invocation. Sentinel so clients can errors.Is against it without
// string matching.
var errDaemonNotWarm = errors.New("daemon not warm yet")

// handleAnalyzeProject runs the whole-project scan pipeline against
// the daemon's resident state and returns the formatted findings.
//
// Concurrency: serialised on daemonState.analyzeMu across the full
// call. Unlocking before pipeline.RunProject would allow concurrent
// runs, but rules.ApplyConfig (called inside buildProjectInput) writes
// to package-global state (DefaultInactive, rule excludes, custom
// pattern registry) that RunProject reads via AllSuppressionAliases
// and the dispatcher — a verified DATA RACE under -race. Loosening
// the lock requires making the rules config state per-call or
// initialising it once at daemon startup. See issue #53.
// pingOracleDaemonFor health-checks cached oracle daemons unless the request
// opted out of the oracle: a --no-type-oracle request neither consults nor
// restarts the oracle JVM up front. One that carries custom Kotlin rule jars
// health-checks when its custom rules start (customRuleDaemonStarter), so a
// findings bundle hit touches no JVM.
func (s *daemonState) pingOracleDaemonFor(args daemon.AnalyzeProjectArgs) {
	if args.NoTypeOracle {
		return
	}
	s.pingOracleDaemon()
}

// customRuleDaemonStarter is the pipeline's StartCustomRuleDaemon for a
// --no-type-oracle request that carries custom Kotlin rule jars: the rules run
// in the krit-fir JVM, which this request otherwise does not use. The pipeline
// calls it only when the custom rules run, so a findings bundle hit starts no
// JVM, as in an in-process scan (#2141). It is nil for any other request: an
// oracle-backed request starts its daemon up front and the custom rules share it.
func (s *daemonState) customRuleDaemonStarter(args daemon.AnalyzeProjectArgs, paths []string, backend oracle.Backend) func() (*oracle.Daemon, error) {
	if !args.NoTypeOracle || len(args.CustomRuleJars) == 0 {
		return nil
	}
	// Install the krit-fir jar now (no JVM): the run fingerprint pins its
	// identity before the custom rules start, so a lazy download would key the
	// findings bundle on a missing jar. A failure surfaces when the daemon starts.
	_ = oracleJarForBackend(paths, backend)
	return func() (*oracle.Daemon, error) {
		s.pingOracleDaemon()
		return s.ensureOracleDaemonFor(paths, backend, oracleContextFor(args))
	}
}

func handleAnalyzeProject(ctx context.Context, state *daemonState, raw json.RawMessage) (any, error) {
	var args daemon.AnalyzeProjectArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fmt.Errorf("decode args: %w", err)
		}
	}
	args.Fir = !args.NoFir

	if daemonHash := daemonBinaryHash(); args.ClientBinaryHash != "" && daemonHash != "" && args.ClientBinaryHash != daemonHash {
		return nil, fmt.Errorf("%s (daemon=%s client=%s)", daemon.ErrBinaryHashMismatchPrefix, daemonHash, args.ClientBinaryHash)
	}

	// Validate the requested oracle backend up front. Unrecognised or
	// removed spellings (such as "kaa") surface as a typed
	// ErrUnsupportedOracleBackendPrefix so the CLI falls back to
	// in-process via runDaemonAnalyze, which reports the error.
	backend, err := oracle.ParseBackend(args.OracleBackend)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", daemon.ErrUnsupportedOracleBackendPrefix, err)
	}

	state.analyzeMu.Lock()
	// The shared memo is valid for one scan, not the daemon's lifetime. A
	// rewrite between requests can preserve both size and mtime; clearing
	// here prevents its old digest from validating on-disk caches.
	hashutil.ResetDefault()
	// Before anything resolves a path: the preflight, the config-driven
	// walks and the pipeline all read args.Paths relative to the working
	// directory.
	if err := state.enterCallerCwd(args.Cwd); err != nil {
		state.analyzeMu.Unlock()
		return nil, err
	}
	// The FIR preflight runs before the request's reporter exists; its
	// warnings (a stale Gradle model, unbuilt module outputs) are held and
	// forwarded to the client once it does.
	var preflightWarnings bytes.Buffer
	if args.Fir {
		if !args.FirPreflightPassed {
			paths := args.Paths
			if len(paths) == 0 {
				paths = []string{state.root}
			}
			cfg, cfgErr := state.ensureConfig()
			if cfgErr != nil {
				state.analyzeMu.Unlock()
				return nil, cfgErr
			}
			model, preflightErr := scan.PreflightFIR(context.Background(), paths, cfg, args.GradleModel, args.NoGradleModel, &preflightWarnings)
			if preflightErr != nil {
				state.analyzeMu.Unlock()
				return nil, preflightErr
			}
			args.OracleClasspath = append(model, args.OracleClasspath...)
		}
	}
	cold := !state.coldDone.Load()
	if args.RequireWarm && cold {
		state.analyzeMu.Unlock()
		return nil, errDaemonNotWarm
	}
	// Health-check + auto-rebuild any cached oracle daemons before
	// the verb runs. A JVM that died (OOM, host kill) gets replaced
	// here so RunProject sees a live handle. No-op when no daemon is
	// cached. See issue #125 PR-A for the lifecycle plumbing.
	state.pingOracleDaemonFor(args)
	start := time.Now()
	dirty := state.workspace.DrainDirty()

	in, err := state.buildProjectInput(args, backend)
	if err != nil {
		state.workspace.RestoreDirty(dirty)
		state.analyzeMu.Unlock()
		return nil, err
	}
	streamVerboseOutput(ctx, state, args, in.Host.Reporter)
	forwardPreflightWarnings(preflightWarnings.Bytes(), in.Host.Reporter, os.Stderr)
	state.applyDirtySet(&in, cold, state.watcherVouchesForRun(), dirty)

	// Defer pipeline execution into WriteRawResponse so the
	// OutputPhase JSON streams directly into the connection instead
	// of being buffered in memory (#60). The lock is held for the
	// duration of the run.
	//
	// Strict-verify takes a buffered detour: same envelope shape, but
	// the response runs the daemon path, a cold baseline, and a diff
	// before writing — see strict_verify.go.
	if state.strictVerify {
		return &strictVerifyAnalyzeResponse{
			state:       state,
			args:        args,
			in:          in,
			start:       start,
			cold:        cold,
			dirtyN:      len(dirty),
			dirty:       dirty,
			releaseLock: state.analyzeMu.Unlock,
		}, nil
	}
	return &streamingAnalyzeResponse{
		state:           state,
		in:              in,
		start:           start,
		cold:            cold,
		dirtyN:          len(dirty),
		dirty:           dirty,
		profileDispatch: args.ProfileDispatch,
		cpuProfilePath:  args.CPUProfilePath,
		memProfilePath:  args.MemProfilePath,
		basePath:        in.Args.BasePath,
		createBaseline:  args.CreateBaseline,
		dryRun:          args.DryRun,
		includeColumns:  args.IncludeColumns,
		noParseCache:    args.NoParseCache,
		noCache:         args.NoCache,
		releaseLock:     state.analyzeMu.Unlock,
	}, nil
}

// applyDirtySet tells the pipeline what the watcher's drained dirty set
// proves. Only a warm call whose watcher covers the whole tree may read
// it as the complete list of changes; any other call (cold, no watcher,
// a watcher still walking or one that hit its descriptor budget)
// validates every file against disk.
func (s *daemonState) applyDirtySet(in *pipeline.ProjectInput, cold, watcherCovers bool, dirty []string) {
	trustDirty := !cold && watcherCovers
	in.Host.SourceSetClean = trustDirty && len(dirty) == 0
	dropStalePrepopulatedPaths(in, !trustDirty, dirty)
	if !trustDirty {
		if !cold {
			distrustEmptyDirtySet(&in.Host)
			// The stats-clean memo is advanced only by watcher events.
			in.Host.BundleStatsClean = nil
		}
		return
	}
	// Hand the watcher's observed-dirty set to the pipeline so
	// preparseSourcePaths can skip the 30-40s cold-OS-dentry-cache
	// filesystem walk when every dirty path is an EDIT of an
	// already-indexed file (not an ADD or DELETE). nil-vs-empty
	// matters: empty means "I'm sure nothing changed", nil means
	// "no opinion" and the pipeline walks.
	if dirty == nil {
		in.Host.SourceSetDirty = []string{}
		in.Host.AnalysisCacheDirty = []string{}
		s.distrustUnvouchedEmptyDirtySet(in)
	} else {
		in.Host.SourceSetDirty = dirty
		in.Host.AnalysisCacheDirty = dirty
	}
	// AnalysisCacheDirty opts cacheCheck into the incremental
	// CheckFilesIncremental path: only files in the dirty set
	// get the os.Stat + content-hash NeedsReanalysis check; the
	// rest hit the cache directly. On a large-repo warm
	// baseline this collapses a large per-file stat sweep
	// to a map walk. The watcher's continuous presence is the
	// correctness gate — same trust contract as the resident
	// parsed-trees cache.
	//
	// Cold runs (first analyze after daemon start) leave
	// AnalysisCacheDirty nil so CheckFiles still validates
	// every cached entry against disk — the watcher hasn't been
	// running long enough to vouch for "non-dirty == unchanged".
}

// distrustEmptyDirtySet withdraws the two shortcuts that take an empty dirty
// set to mean "nothing changed": the analysis cache is then validated against
// each file instead of trusted, and files are parsed from disk instead of
// taken from the resident parse cache.
//
// It is for a warm call whose drained dirty set is empty although the source
// stats are no longer vouched for. The watcher bumps the source-mtime version
// on every event but touches the path only after dropping the file's resident
// state, and a later write of a burst touches nothing until its debounce
// fires, so a call can land between the two with the edit not yet reported.
// Trusting the empty set there analyses a stale tree or replays the edited
// file's cached findings, and saves the result under the new content's
// fingerprint, which the next call (now dirty) hits and replays (#832).
func distrustEmptyDirtySet(host *pipeline.ProjectHostState) {
	host.AnalysisCacheDirty = nil
	host.ResidentFiles = nil
}

// distrustUnvouchedEmptyDirtySet applies distrustEmptyDirtySet to a warm call
// that drained an empty dirty set unless the source stats were verified at the
// current watcher version (see pipeline.WorkspaceState.BundleStatsClean).
func (s *daemonState) distrustUnvouchedEmptyDirtySet(in *pipeline.ProjectInput) {
	key := scanner.FindingsBundleManifestKey(in.Host.FindingsBundleCacheRoot, in.Args.Paths)
	if !s.workspace.BundleStatsClean(key) {
		distrustEmptyDirtySet(&in.Host)
	}
}

type streamingAnalyzeResponse struct {
	state           *daemonState
	in              pipeline.ProjectInput
	start           time.Time
	cold            bool
	dirtyN          int
	dirty           []string // drained from the workspace; restored when the run does not complete (#2162)
	profileDispatch bool
	cpuProfilePath  string
	memProfilePath  string
	basePath        string
	createBaseline  bool
	dryRun          bool
	includeColumns  bool
	noParseCache    bool
	noCache         bool
	releaseLock     func()
}

var _ daemon.RawResponseWriter = (*streamingAnalyzeResponse)(nil)

// addFirStats records the FIR pass's degraded state and coverage, when the
// request ran one.
func (r *streamingAnalyzeResponse) addFirStats(stats *daemon.AnalyzeProjectStats) {
	if r.in.Host.FirDegraded != nil {
		if d := r.in.Host.FirDegraded(); d != nil {
			stats.FirDegraded = &daemon.FirDegradedStats{Reason: d.Reason, FallbackRules: d.FallbackRules}
		}
	}
	if r.in.Host.FirCoverage != nil {
		stats.FirCoverage = r.in.Host.FirCoverage()
	}
}

func (r *streamingAnalyzeResponse) WriteRawResponse(ctx context.Context, w io.Writer) error {
	defer r.releaseLock()
	completed := false
	defer func() {
		if !completed {
			r.state.workspace.RestoreDirty(r.dirty)
		}
	}()

	cpuProfile, profileWarnings := startDaemonCPUProfile(r.cpuProfilePath)

	sink := daemon.StreamSinkFrom(ctx)
	hw := &analyzeRespWriter{out: w, head: []byte(`{"ok":true,"data":{"findings":`), onHead: sink.Seal}
	res, err := pipeline.RunProjectStreaming(ctx, r.in, hw)
	sink.Seal()
	stopDaemonCPUProfile(cpuProfile)
	profileWarnings = append(profileWarnings, writeDaemonMemProfile(r.memProfilePath)...)
	if err != nil {
		if !hw.headWritten {
			return daemon.WriteErrorResponseLine(w, err.Error())
		}
		// Head already flushed; the connection is borked and the
		// caller will close it after seeing the error.
		return err
	}
	completed = true
	r.state.coldDone.Store(true)
	xfile := r.state.workspace.CrossFileStats()

	stats := daemon.AnalyzeProjectStats{
		FilesScanned:       res.FilesScanned,
		FindingsCount:      res.FindingsCount,
		WallSeconds:        time.Since(r.start).Seconds(),
		CodeIndexHit:       xfile.HasCodeIndex,
		LibraryFactsHit:    xfile.HasLibraryFacts,
		ResolverHit:        xfile.HasResolver,
		DirtyFiles:         r.dirtyN,
		Cold:               r.cold,
		ParseHits:          res.ParseHits,
		ParseMisses:        res.ParseMisses,
		ParseCacheBypassed: r.noParseCache,
		// buildProjectInput detached the resident analysis state.
		ResidentStateBypassed: r.noCache,
		FindingsBundleHit:     res.FindingsBundleHit,
		PhaseTimingsMs: daemon.PhaseTimingsMs{
			Parse:     res.PhaseTimingsMs.Parse,
			Index:     res.PhaseTimingsMs.Index,
			Dispatch:  res.PhaseTimingsMs.Dispatch,
			CrossFile: res.PhaseTimingsMs.CrossFile,
			Android:   res.PhaseTimingsMs.Android,
			Fixup:     res.PhaseTimingsMs.Fixup,
			Output:    res.PhaseTimingsMs.Output,
		},
		ProfileWarnings: profileWarnings,
	}
	r.addFirStats(&stats)
	// CreateBaseline ships a sorted+deduped baseline-ID list so the
	// CLI can write the XML locally — daemon never writes user
	// files. See scanner.CollectBaselineIDs / WriteBaselineIDsXML.
	if r.createBaseline {
		stats.BaselineIDs = scanner.CollectBaselineIDs(&res.FinalFindings, r.basePath)
	}
	// DryRun ships the same file list runFixup → printDryRunFixResult
	// would write to stdout in-process. Iterate post-fixup findings so
	// the FixLevel cap is reflected (StripTextFixes runs inside
	// FixupPhase). FixupResult.Findings carries the post-strip view.
	if r.dryRun {
		dryFiles := collectFixableFiles(&res.Fixup.Findings)
		stats.DryRunFiles = dryFiles
		stats.DryRunFixableCount = res.Fixup.FixableCount
		stats.DryRunStrippedByLevel = res.Fixup.StrippedByLevel
	}
	statsBytes, err := json.Marshal(stats)
	if err != nil {
		return fmt.Errorf("marshal stats: %w", err)
	}
	if _, err := w.Write([]byte(`,"stats":`)); err != nil {
		return err
	}
	if _, err := w.Write(statsBytes); err != nil {
		return err
	}
	if r.profileDispatch && len(res.FileTimings) > 0 {
		profile := daemon.DispatchProfile{
			WallMs:  res.PhaseTimingsMs.Dispatch,
			Workers: sysres.CPUs(),
			Timings: convertFileTimings(res.FileTimings),
		}
		profileBytes, err := json.Marshal(profile)
		if err != nil {
			return fmt.Errorf("marshal dispatch profile: %w", err)
		}
		if _, err := w.Write([]byte(`,"dispatch_profile":`)); err != nil {
			return err
		}
		if _, err := w.Write(profileBytes); err != nil {
			return err
		}
	}
	if r.includeColumns {
		// Ship the post-pipeline FindingColumns so CLI-side audit /
		// delta paths (--rule-audit, --baseline-audit, --delta) can
		// run their column-oriented work locally without needing to
		// reconstruct the column index from the findings JSON. The
		// segment is only emitted when the caller opts in so non-
		// audit scans keep the original envelope shape.
		columnsBytes, err := json.Marshal(&res.FinalFindings)
		if err != nil {
			return fmt.Errorf("marshal columns: %w", err)
		}
		if _, err := w.Write([]byte(`,"columns":`)); err != nil {
			return err
		}
		if _, err := w.Write(columnsBytes); err != nil {
			return err
		}
	}
	if err := writeVerboseOutput(w, r.in.Host.Reporter); err != nil {
		return err
	}
	_, err = w.Write(envelopeTail)
	return err
}

// convertFileTimings copies pipeline.FileTiming entries into the
// wire-shaped daemon.FileTiming slice. Two distinct types so the
// daemon protocol package doesn't depend on internal/pipeline.
func convertFileTimings(in []pipeline.FileTiming) []daemon.FileTiming {
	if len(in) == 0 {
		return nil
	}
	out := make([]daemon.FileTiming, len(in))
	for i, t := range in {
		out[i] = daemon.FileTiming{
			Path:     t.Path,
			Size:     t.Size,
			QueueMs:  t.QueueMs,
			RunMs:    t.RunMs,
			LockMs:   t.LockMs,
			AggMs:    t.AggMs,
			TotalMs:  t.TotalMs,
			Findings: t.Findings,
		}
	}
	return out
}

// collectFixableFiles walks columns and returns the sorted, deduped
// list of file paths with at least one available text fix. Mirrors
// the in-process printDryRunFixResult enumeration so the CLI can
// replay the daemon's output line-for-line.
func collectFixableFiles(columns *scanner.FindingColumns) []string {
	if columns == nil {
		return nil
	}
	seen := make(map[string]struct{}, columns.Len())
	for row := 0; row < columns.Len(); row++ {
		if !columns.HasFix(row) {
			continue
		}
		seen[columns.FileAt(row)] = struct{}{}
	}
	if len(seen) == 0 {
		return nil
	}
	files := make([]string, 0, len(seen))
	for file := range seen {
		files = append(files, file)
	}
	sort.Strings(files)
	return files
}

// envelopeTail closes the streaming response: end-of-stats, end-of-data,
// end-of-envelope, line-delimited newline.
var envelopeTail = []byte("}}\n")

// newlineSlice is referenced from analyzeRespWriter when reissuing a
// held trailing newline so each held-flush doesn't allocate a 1-byte
// slice.
var newlineSlice = []byte{'\n'}

// analyzeRespWriter wraps the underlying writer with two transforms:
// it lazily emits an envelope head on the first non-empty Write (so a
// pre-output pipeline error can still produce a clean error envelope),
// and it strips the trailing '\n' that json.Encoder appends to its
// value (the daemon wire is line-delimited; an internal '\n' would let
// the client's bufio.Reader.ReadBytes('\n') return a truncated body).
// Held newlines are reissued before the next chunk so internal '\n'
// bytes survive — only the final one is silently dropped.
type analyzeRespWriter struct {
	out         io.Writer
	head        []byte
	headWritten bool
	heldNewline bool
	// onHead runs just before the head is written, so streamed frames
	// stop before the envelope starts.
	onHead func()
}

func (w *analyzeRespWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !w.headWritten {
		if w.onHead != nil {
			w.onHead()
		}
		if _, err := w.out.Write(w.head); err != nil {
			return 0, err
		}
		w.headWritten = true
	}
	if w.heldNewline {
		if _, err := w.out.Write(newlineSlice); err != nil {
			return 0, err
		}
		w.heldNewline = false
	}
	n := len(p)
	if p[n-1] == '\n' {
		w.heldNewline = true
		p = p[:n-1]
		if len(p) == 0 {
			return n, nil
		}
	}
	if _, err := w.out.Write(p); err != nil {
		return 0, err
	}
	return n, nil
}

// buildProjectInput translates wire args into a pipeline.ProjectInput
// against daemon-resident state. The function is the single seam
// where CLI-flag-style knobs (rule lists, format) are wired into the
// pipeline's typed value inputs. backend is parsed/validated upstream
// in handleAnalyzeProject.
func (s *daemonState) buildProjectInput(args daemon.AnalyzeProjectArgs, backend oracle.Backend) (pipeline.ProjectInput, error) {
	cfg, err := s.ensureConfig()
	if err != nil {
		return pipeline.ProjectInput{}, fmt.Errorf("load config: %w", err)
	}
	rules.ApplyConfig(cfg)

	disabledSet := clishared.ParseRuleNameSetCSV(args.DisableRules)
	enabledSet := clishared.ParseRuleNameSetCSV(args.EnableRules)
	experimental := args.Experimental || cfg.GetTopLevelBool("experimental", false)
	strict := args.Strict || cfg.GetTopLevelBool("strict", false)
	activeRules := rules.ActiveRulesV2(disabledSet, enabledSet, args.AllRules, experimental, strict)

	paths := args.Paths
	if len(paths) == 0 {
		paths = []string{s.root}
	}

	// Cached at construction — oracle.FindRepoDir is a filesystem walk
	// for VCS markers and the answer can't change for the duration of
	// a daemon process. See #49.
	repoDir := s.repoDir
	if repoDir == "" {
		repoDir = s.root
	}
	hashutil.CalibrateClock(fsutil.ProjectStateDir(repoDir))
	androidCacheWriter, androidCacheDir := s.androidCacheWriterFor(repoDir)
	// --no-cache disables every on-disk cache for this single call:
	// parse cache, AnalysisCache, findings bundle store, cross-file/
	// findings/type-index disk shards. It also leaves out the resident
	// analysis state (withoutResidentAnalysisState); only the resident
	// parsed trees stay, which --no-parse-cache drops. The next analyze
	// without NoCache resumes normal cache behavior.
	parseCache, residentFiles := s.requestParseCaches(args, repoDir)

	// AnalysisCache is daemon-resident: lazy-loaded on first request,
	// keyed by the resolved cache file path so distinct scan-path sets
	// don't share an entry. DispatchPhase will merge new findings into
	// it and persist to disk on each call.
	var (
		analysisCache     *cache.Cache
		analysisCachePath string
	)
	var analysisCacheStore *store.FileStore
	if !args.NoCache {
		analysisCache, analysisCachePath = s.analysisCacheFor(paths)
		analysisCacheStore = daemonStoreCacheBackend(s.root)
	}

	// OracleDaemon is daemon-resident: lazy-started on first request
	// when the krit-fir jar is found. nil daemon means oracle stays disabled
	// (no JVM, no behavior change). Per-verb ping happens at the
	// call boundary in handleAnalyzeProject.
	//
	// --no-type-oracle skips the oracle for this request only: the
	// resident JVM stays cached for other requests, but this one neither
	// starts nor consults it, matching an in-process scan.
	//
	// Custom Kotlin rule jars run inside the krit-fir JVM. A
	// --no-type-oracle request that carries them starts that JVM only
	// when its custom rules run (Host.StartCustomRuleDaemon), so a
	// findings bundle hit starts none; OracleEnabled stays false.
	var oracleDaemon *oracle.Daemon
	if !args.NoTypeOracle {
		oracleDaemon, err = s.ensureOracleDaemonFor(paths, backend, oracleContextFor(args))
	}
	if err != nil {
		// Best-effort degrade: a failed daemon start shouldn't fail
		// the whole verb. Log via stderr; the verb continues with
		// oracle disabled.
		fmt.Fprintf(os.Stderr, "warning: oracle daemon start: %v\n", err)
		oracleDaemon = nil
	}

	// Prepopulate the source-path slices from the prior manifest when
	// available so runProjectParsePhase doesn't walk the filesystem
	// again on every analyze. The pipeline already trusts these as
	// canonical when args.KotlinPaths is non-nil. fsnotify/manifest
	// drift is caught at the bundle-fingerprint comparison, which
	// runs whether or not we walk; bypassing the walk just saves the
	// 30-40s cold-OS-dentry-cache cost on kotlin-corpus scale.
	//
	// Also pull the prior content-hash and structural-fp maps off the
	// resident manifest so RunProjectAnalysis can short-circuit per-
	// file fingerprint recomputation for the 16 k+ unchanged files of
	// a kotlin-corpus scan. Returns nil maps when no prior is cached;
	// in that case the pipeline falls back to recomputing per-file.
	kotlinPaths, javaPaths, priorManifest := s.priorSourceState(args.NoCache, repoDir, paths)

	// Build a perf.Tracker only when the caller asked for --perf or
	// --perf-rules. A nil-interface (untyped) Tracker keeps every
	// pipeline.host.Tracker check a no-op; constructing one
	// unconditionally would steal the noopTracker fast path the
	// non-perf hot path relies on.
	var perfTracker perf.Tracker
	if args.ShowPerf || args.PerfRules {
		perfTracker = perf.New(true)
	}

	diskCache := s.resolveDiskCacheWiring(args, repoDir, androidCacheWriter, androidCacheDir)
	baselinePath, basePath, maxFixLevel := resolveBaselineDryRunArgs(args, paths)
	in := pipeline.ProjectInput{
		Args: pipeline.ProjectArgs{
			// This scan's FIR preflight, or the client's, printed these models' warnings.
			WarnedModelDirs:     warnedModelDirs(args, paths, s.root),
			Config:              cfg,
			Paths:               paths,
			KotlinPaths:         kotlinPaths,
			JavaPaths:           javaPaths,
			ActiveRules:         activeRules,
			Format:              args.Format,
			BaselinePath:        baselinePath,
			DiffRef:             args.DiffRef,
			MinConfidence:       args.MinConfidence,
			WarningsAsErrors:    args.WarningsAsErrors,
			IncludeGenerated:    args.IncludeGenerated,
			GeneratedSourceDirs: args.OracleGeneratedSourceDirs,
			Version:             kritVersion(),
			OracleEnabled:       !args.NoTypeOracle && (oracleDaemon != nil || args.InputTypesPath != ""),
			NoTypeOracle:        args.NoTypeOracle,
			NoCacheOracle:       noCacheOracle(args),
			ShowPerf:            args.ShowPerf || args.PerfRules,
			PerfRules:           args.PerfRules,
			ProfileDispatch:     args.ProfileDispatch,
			CustomRuleJars:      args.CustomRuleJars,
			InputTypesPath:      args.InputTypesPath,
			DryRun:              args.DryRun,
			MaxFixLevel:         maxFixLevel,
			BasePath:            basePath,
			AbsolutePaths:       args.AbsolutePaths,
			// Wire is line-delimited; compact JSON keeps the body
			// free of internal newlines.
			JSONCompact: true,
			// IncludeColumns asks the pipeline for the post-pipeline
			// FindingColumns so streamingAnalyzeResponse can ship them
			// in the "columns" wire segment. Without this the pre-Load
			// BundleOutput cache fast-path returns FinalFindings empty
			// and the CLI gets {} for columns.
			RequireFinalFindings: args.IncludeColumns,
		},
		Host: pipeline.ProjectHostState{
			Reporter:            newVerboseReporter(args.Verbose),
			ParseCache:          parseCache,
			ResidentFiles:       residentFiles,
			Tracker:             perfTracker,
			LibraryFactsCache:   s.workspace.LibraryFacts,
			CodeIndexCache:      s.workspace.CodeIndex,
			XMLFilesLoader:      s.workspace.XMLFiles,
			ResolverCache:       s.workspace.Resolver,
			AndroidProjectCache: s.androidProjectCache(args.NoCache, paths),
			DaemonCaches: pipeline.DaemonCaches{
				CodeIndexSnapshotLoader:  s.workspace.LoadCodeIndexSnapshot,
				CodeIndexSnapshotSaver:   s.workspace.StoreCodeIndexSnapshot,
				JavaSourceIndexCache:     s.workspace.JavaSourceIndex,
				ResolverFingerprintCache: s.workspace.ResolverFingerprint,
				GradleFindingsCache:      s.workspace.GradleFindings,
				BundleStatsClean:         s.workspace.BundleStatsClean,
				MarkBundleStatsClean:     s.workspace.MarkBundleStatsClean,
				SourceMTimeVersion:       s.workspace.SourceMTimeVersion,
				BundleOutput:             s.workspace.BundleOutput,
				StoreBundleOutput:        s.workspace.StoreBundleOutput,
				ResidentBundle:           s.workspace.ResidentBundle,
				StoreResidentBundle:      s.workspace.StoreResidentBundle,

				ResidentResourceSourceManifest:      s.workspace.ResidentResourceSourceManifest,
				StoreResidentResourceSourceManifest: s.workspace.StoreResidentResourceSourceManifest,
				BackgroundSave:                      s.workspace.EnqueueBackgroundSave,
			},
			AndroidCacheWriter:           diskCache.androidCacheWriter,
			AndroidCacheDir:              diskCache.androidCacheDir,
			AndroidCacheRepoDir:          repoDir,
			CrossFileCacheDir:            diskCache.crossFileCacheDir,
			CrossFindingsCacheDir:        diskCache.crossFindingsCacheDir,
			CrossFindingsCacheRepoDir:    repoDir,
			TypeIndexCacheDir:            diskCache.typeIndexCacheDir,
			ResidentFileTypeInfo:         s.workspace,
			AnalysisCache:                analysisCache,
			AnalysisCacheFilePath:        analysisCachePath,
			AnalysisCacheLookup:          analysisCache != nil,
			AnalysisCacheStore:           analysisCacheStore,
			OracleDaemon:                 oracleDaemon,
			StartCustomRuleDaemon:        s.customRuleDaemonStarter(args, paths, backend),
			FindingsBundleStore:          diskCache.findingsBundleStore,
			FindingsBundleCacheRoot:      diskCache.findingsBundleRoot,
			FindingsBundleManifestLoader: diskCache.manifestLoader,
			FindingsBundleManifestSaver:  diskCache.manifestSaver,
			PriorContentHashes:           priorManifest.ContentHashes,
			PriorStructuralFPs:           priorManifest.StructuralFPs,
			PriorOracleBlobHashes:        priorManifest.OracleBlobHashes,
			PriorAbiHashes:               priorManifest.AbiHashes,
			PriorFileStats:               priorManifest.FileStats,
		},
	}
	if args.NoCache {
		withoutResidentAnalysisState(&in.Host)
	}
	applyOracleModelArgs(args, &in.Args)
	if args.Fir {
		// The oracle daemon and the pass compile the same module; the broker
		// lets the oracle's compile answer the pass's check too (#810).
		in.Host.FIRCheckBroker = firchecks.NewBroker()
		if !noCacheOracle(args) {
			// An oracle-only request (the check served by its cache) still
			// lets krit-fir load its bundle and answer an unchanged module
			// without a compile (#957). The directory is the one the pass's
			// checker persists to (scan.NewFIRChecker), not the daemon root.
			in.Host.FIRIncrementalDir = firchecks.IncrementalDir(oracle.FindRepoDir(paths))
		}
	}
	if args.NoTypeOracle {
		// No oracle run in this request, so there is no compile to share.
		in.Host.FIRCheckBroker.Done("type oracle disabled for this request")
	}
	var firDegraded atomic.Pointer[output.FirDegraded]
	in.Host.FirDegraded = firDegraded.Load
	var firCoverage atomic.Pointer[output.FirCoverage]
	in.Host.FirCoverage = firCoverage.Load
	in.Host.StartFindingsPass = firStartFindingsPass(args, paths, cfg, in.Host.FIRCheckBroker, oracleDaemonMatcher(oracleDaemon), in.Host.Tracker, in.Host.Reporter, firDegraded.Store, func(c output.FirCoverage) { firCoverage.Store(&c) })
	return in, nil
}

// withoutResidentAnalysisState detaches the daemon's resident analysis
// state from a --no-cache request: type facts, the resolver and its
// fingerprint, the code index and its snapshot, library facts, XML files,
// the Java source index, Gradle findings and the resident bundles. Some of
// it is keyed by path alone and kept fresh only by the watcher, so it can
// come from a tree an earlier request read; a request that is the cold
// baseline for warm runs builds all of it afresh, as an in-process
// --no-cache scan does, and writes none of it, so later requests keep
// theirs (#1947).
func withoutResidentAnalysisState(host *pipeline.ProjectHostState) {
	host.LibraryFactsCache = nil
	host.CodeIndexCache = nil
	host.XMLFilesLoader = nil
	host.ResolverCache = nil
	host.ResidentFileTypeInfo = nil
	host.DaemonCaches = pipeline.DaemonCaches{}
}

// requestParseCaches returns the parse cache and the resident parsed trees a
// request parses through.
//
// --no-cache skips the parse cache, which is on disk. --no-parse-cache skips
// the resident trees as well: they are filled from the parse cache, so a stale
// entry an earlier request read would otherwise still be served (#1919). It
// writes neither, as an in-process --no-parse-cache scan writes no parse
// cache, and both stay as they are for later requests.
func (s *daemonState) requestParseCaches(args daemon.AnalyzeProjectArgs, repoDir string) (*scanner.ParseCache, pipeline.ResidentFileCache) {
	if args.NoParseCache {
		return nil, nil
	}
	if args.NoCache {
		return nil, s.workspace
	}
	parseCache, err := s.parseCacheFor(repoDir, cacheutil.DefaultParseCacheCapBytes)
	if err != nil {
		// A failed parse cache isn't fatal — RunProject tolerates nil and
		// falls back to direct tree-sitter parses, so the verb stays useful
		// even when the cache directory is read-only.
		return nil, s.workspace
	}
	return parseCache, s.workspace
}

// applyOracleModelArgs copies the caller's Gradle-derived oracle model into
// the project arguments. Both the daemon analysis and strict-verify baseline
// use this mapping so their oracle inputs stay identical.
func applyOracleModelArgs(args daemon.AnalyzeProjectArgs, projectArgs *pipeline.ProjectArgs) {
	projectArgs.OracleClasspath = args.OracleClasspath
	projectArgs.OracleSourceDirs = args.OracleSourceDirs
	projectArgs.OracleJvmTarget = args.OracleJvmTarget
	projectArgs.OracleKotlin = args.OracleKotlin
	projectArgs.GeneratedSourceDirs = args.OracleGeneratedSourceDirs
	// The resident daemon that runs custom rules compiles with the same classpath, source roots and Kotlin settings.
	projectArgs.CustomRuleClasspath = args.OracleClasspath
	projectArgs.CustomRuleSourceDirs = args.OracleSourceDirs
	projectArgs.CustomRuleKotlin = args.OracleKotlin
}

// firStartFindingsPass returns the pipeline hook that starts the --fir pass
// for a delegated `krit --fir` scan, or nil when FIR is off. It is the same
// pass (and compile context) the in-process scan runs in firCheckAndCollect.
// recordDegraded receives the degraded state when the checker fails.
func firStartFindingsPass(args daemon.AnalyzeProjectArgs, paths []string, cfg *config.Config, broker *firchecks.Broker, matchOracle firchecks.ContextMatcher, tracker perf.Tracker, reporter *diag.Reporter, recordDegraded func(*output.FirDegraded), recordCoverage func(output.FirCoverage)) func(context.Context, pipeline.ParseResult) (pipeline.PendingFindingsPass, error) {
	if !args.Fir {
		return nil
	}
	var verboseOut io.Writer
	if reporter != nil {
		verboseOut = reporter.Verbose
	}
	return func(ctx context.Context, parsed pipeline.ParseResult) (pipeline.PendingFindingsPass, error) {
		checker := scan.NewFIRChecker(paths, cfg, !args.NoFirDaemon, false)
		checker.NoCache = args.NoCache
		checker.Classpath = args.OracleClasspath
		checker.SourceDirs = oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(checker.SourceDirs, args.OracleSourceDirs))
		checker.JvmTarget = args.OracleJvmTarget
		checker.Kotlin = args.OracleKotlin
		checker.GeneratedSourceDirs = args.OracleGeneratedSourceDirs
		projectRoot, _ := projectroot.FindMarked(paths)
		opts := firchecks.PassOptions{
			Enabled:             true,
			ProjectRoot:         projectRoot,
			Verbose:             args.Verbose,
			VerboseOut:          verboseOut,
			Checker:             checker,
			ActiveRules:         parsed.ActiveRules,
			Config:              cfg,
			ParsedFiles:         parsed.KotlinFiles,
			KotlinPaths:         parsed.KotlinPaths,
			IncludeGenerated:    args.IncludeGenerated,
			GeneratedSourceDirs: args.OracleGeneratedSourceDirs,
			SourceDirs:          checker.SourceDirs,
			Classpath:           checker.Classpath,
			Tracker:             tracker,
			Isolator:            scan.SourceSetIsolator(paths, args.GradleModel, args.NoGradleModel, args.NoCache, nil, verboseIfEnabled(args.Verbose, verboseOut)),
			SettingsSplitter:    scan.SettingsSplitter(paths, args.GradleModel, args.NoGradleModel, args.NoCache, nil, verboseIfEnabled(args.Verbose, verboseOut)),
			OnDegraded: func(err error) {
				if recordDegraded != nil {
					recordDegraded(scan.CheckerFailureDegraded(err, parsed.ActiveRules))
				}
			},
			OnCoverage: recordCoverage,
		}
		// Offer the pass's check to the oracle compile before the pass starts:
		// the pass waits on the broker whenever it has files to compile.
		if len(rules.KotlinOracleRulesV2(parsed.ActiveRules)) == 0 {
			// No oracle run for this request: nothing to share, so do not wait
			// through the index phase to find out.
			broker.Done("no oracle rules active")
		}
		if prefetch := firchecks.NewPrefetch(opts); prefetch != nil && broker != nil {
			checker.Prefetch, checker.Broker = prefetch, broker
			opts.Broker = broker
			// Declines that do not depend on the oracle run are decided here.
			broker.Arm(prefetch, matchOracle)
			broker.Watch(ctx)
		} else {
			broker.Done("no fir check to carry")
		}
		return firchecks.StartPass(ctx, opts), nil
	}
}

// verboseIfEnabled is w when verbose, else nil.
func verboseIfEnabled(verbose bool, w io.Writer) io.Writer {
	if verbose {
		return w
	}
	return nil
}

// diskCacheWiring bundles the on-disk cache pointers buildProjectInput
// hands to the pipeline host. Aggregating these lets the --no-cache
// branch flip the whole set in one place without inflating
// buildProjectInput's cyclomatic complexity.
type diskCacheWiring struct {
	crossFileCacheDir     string
	crossFindingsCacheDir string
	typeIndexCacheDir     string
	androidCacheWriter    *scanner.AndroidCacheWriter
	androidCacheDir       string
	findingsBundleStore   scanner.FindingsBundleStore
	findingsBundleRoot    string
	manifestLoader        pipeline.FindingsBundleManifestLoader
	manifestSaver         pipeline.FindingsBundleManifestSaver
}

// androidProjectCache returns the request's Android project detection slot.
// The resident slot may hold a detection built from the persisted
// tracked-files listing, which a --no-cache request neither reads nor
// writes, so that request detects once from a fresh git listing instead.
func (s *daemonState) androidProjectCache(noCache bool, paths []string) pipeline.AndroidProjectCache {
	if !noCache {
		return s.workspace.AndroidProject
	}
	var once sync.Once
	var project *android.Project
	return func(string, func() *android.Project) *android.Project {
		once.Do(func() {
			project = android.DetectProjectWithIndex(paths, trackedfiles.NewUncachedGitIndex())
		})
		return project
	}
}

// noCacheOracle reports whether the request's oracle computes its facts
// afresh: --no-cache-oracle, or --no-cache, which implies it as it does for
// a one-shot scan.
func noCacheOracle(args daemon.AnalyzeProjectArgs) bool {
	return args.NoCacheOracle || args.NoCache
}

// resolveDiskCacheWiring computes the per-call on-disk cache pointer
// set. --no-cache zeroes every pointer for this single call;
// resident WorkspaceState slots stay live (they're per-process memory
// keyed on input fingerprints, so reuse is idempotent and a no-cache
// call cannot dirty them for subsequent calls).
func (s *daemonState) resolveDiskCacheWiring(args daemon.AnalyzeProjectArgs, repoDir string, androidCacheWriter *scanner.AndroidCacheWriter, androidCacheDir string) diskCacheWiring {
	if args.NoCache {
		// Drop Android cache pointers too — the
		// androidFindingsCacheable gate checks both writer and dir, so
		// emptying them matches the other on-disk cache zeroing.
		return diskCacheWiring{}
	}
	return diskCacheWiring{
		crossFileCacheDir:     scanner.CrossFileCacheDir(repoDir),
		crossFindingsCacheDir: scanner.CrossFindingsCacheDir(repoDir),
		typeIndexCacheDir:     typeinfer.TypeIndexCacheDir(repoDir),
		androidCacheWriter:    androidCacheWriter,
		androidCacheDir:       androidCacheDir,
		findingsBundleStore:   scanner.DiskFindingsBundleStore{},
		findingsBundleRoot:    repoDir,
		manifestLoader:        s.loadManifest,
		manifestSaver:         s.saveManifest,
	}
}

// resolveBaselineDryRunArgs resolves three knobs that the CLI-side
// dry-run / create-baseline routing relies on:
//   - baselinePath: dropped to "" when CreateBaseline is set so
//     OutputPhase's applyBaseline never runs (mirrors the in-process
//     short-circuit).
//   - basePath: defaults to the first scan path when empty so daemon-
//     computed baseline IDs match WriteBaselineColumns byte-for-byte.
//   - maxFixLevel: parses FixLevel only when DryRun is set; empty or
//     unknown values leave the cap at zero (matches FixupPhase
//     semantics: no cap).
func resolveBaselineDryRunArgs(args daemon.AnalyzeProjectArgs, paths []string) (string, string, rules.FixLevel) {
	baselinePath := args.BaselinePath
	if args.CreateBaseline {
		baselinePath = ""
	}
	basePath := args.BasePath
	if basePath == "" && len(paths) > 0 {
		basePath = paths[0]
	}
	maxFixLevel := rules.FixLevel(0)
	if args.DryRun && args.FixLevel != "" {
		if lvl, ok := rules.ParseFixLevel(args.FixLevel); ok {
			maxFixLevel = lvl
		}
	}
	return baselinePath, basePath, maxFixLevel
}

// loadDaemonConfig loads the krit.yml the daemon should honour for
// rule selection. Mirrors the CLI's two-source precedence (user
// config in repo + default config), but tolerates a missing config
// silently — the daemon should be useful out of the box without
// requiring krit.yml.
func loadDaemonConfig(root string) (*config.Config, error) {
	userCfgPath := clishared.FindConfigInDir(root)
	cfg, mergeErr := config.LoadAndMergeDefaults(userCfgPath, root)
	if cfg == nil {
		cfg = config.NewConfig()
	}
	// Surface load errors via wrap rather than fatal — the daemon
	// already returns a Config (default or partial) that callers can
	// proceed with.
	if mergeErr != nil {
		return cfg, fmt.Errorf("config merge: %w", mergeErr)
	}
	return cfg, nil
}

// oracleDaemonMatcher says whether the resident oracle daemon compiles in a
// given context; nil when there is no daemon (the pass then compiles itself).
func oracleDaemonMatcher(d *oracle.Daemon) firchecks.ContextMatcher {
	if d == nil {
		return nil
	}
	return func(jarPath string, sourceDirs []string, kt gradlemodel.KotlinSettings, classpath []string) bool {
		return d.MatchesRepoSettings(jarPath, sourceDirs, kt, classpath...)
	}
}

// forwardPreflightWarnings sends the daemon-side FIR preflight's warnings to
// the request's reporter, which a -v client receives, and otherwise to the
// daemon's own stderr as before.
func forwardPreflightWarnings(warnings []byte, reporter *diag.Reporter, fallback io.Writer) {
	if len(warnings) == 0 {
		return
	}
	if reporter != nil && reporter.Warning != nil {
		_, _ = reporter.Warning.Write(warnings)
		return
	}
	_, _ = fallback.Write(warnings)
}

// warnedModelDirs are the Gradle model directories whose warnings the FIR preflight of a --fir scan
// printed, this daemon's or the client's: those of its paths, or of the root without paths.
func warnedModelDirs(args daemon.AnalyzeProjectArgs, paths []string, root string) []string {
	if !args.Fir {
		return nil
	}
	if len(paths) == 0 {
		paths = []string{root}
	}
	return scan.FIRModelDirs(paths, args.GradleModel, args.NoGradleModel)
}
