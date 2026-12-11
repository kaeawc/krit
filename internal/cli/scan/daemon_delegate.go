package scan

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/cli/daemonclient"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/selfexec"
)

var ensureDaemonForScan = daemonclient.EnsureCompatible

// daemonSupported is a test seam over daemon.Supported.
var daemonSupported = daemon.Supported

// tryDaemonDelegate attempts to dispatch the current scan through a
// compatible krit daemon, starting or replacing one when needed.
// handled=true means the daemon produced the output and the caller
// should exit with the returned code; handled=false means the caller
// falls back to the in-process path. Fallback is silent except when
// daemon startup or a daemon call fails after the flag set has been
// accepted for delegation.
func tryDaemonDelegate(f *scanFlags, paths []string, repoDir string) (bool, int) {
	if f == nil {
		return false, 0
	}
	verb, ok := scanDelegation(f, flag.CommandLine, paths, repoDir)
	if !ok {
		return false, 0
	}
	if f.Verbose != nil && *f.Verbose {
		daemon.SetProbeVerbose(os.Stderr)
	}
	if verb != metaVerbNone {
		client, ok := daemonclient.TryConnect(repoDir, *f.DaemonSocket)
		if !ok {
			return false, 0
		}
		return runDaemonMetaVerb(client, f, paths, verb)
	}
	if *f.DaemonSocket != "" {
		client, ok := daemonclient.TryConnect(repoDir, *f.DaemonSocket)
		if !ok {
			return false, 0
		}
		return runDaemonAnalyze(client, f, paths)
	}
	// A daemon keeps its socket, lock, PID file and log in <project>/.krit
	// and its caches in its own state directory, so a relocated-state scan
	// stays in-process unless --daemon-socket names a daemon explicitly.
	if fsutil.StateDirRelocated() {
		return false, 0
	}
	if daemonAutoStartDisabled() {
		client, ok := daemonclient.TryConnect(repoDir, "")
		if !ok {
			return false, 0
		}
		return runDaemonAnalyze(client, f, paths)
	}
	client, ok, err := ensureDaemonForScan(repoDir, daemonclient.SpawnOptions{
		Binary:      daemonBinaryForScan(),
		WaitTimeout: 30 * time.Second,
		LogPath:     filepath.Join(repoDir, ".krit", "daemon.log"),
		AutoRestart: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: krit daemon unavailable (%v); falling back to in-process\n", err)
		return false, 0
	}
	if !ok {
		return false, 0
	}
	return runDaemonAnalyze(client, f, paths)
}

// scanDelegation decides from the flags alone whether a daemon serves the
// scan: ok=false keeps it in-process, and verb names the meta verb that
// answers it (metaVerbNone means analyze-project). fs is the parsed flag set,
// which the --depth preset reads to leave explicit flags alone. It resolves
// the preset into f first, as the request must carry it.
func scanDelegation(f *scanFlags, fs *flag.FlagSet, paths []string, repoDir string) (verb metaVerbName, ok bool) {
	// Unsupported platforms (Windows) never connect, spawn, or wait: the
	// scan goes straight to in-process analysis.
	if *f.NoDaemon || !daemonSupported() {
		return metaVerbNone, false
	}
	resolveDepthForDelegation(f, fs, paths)
	if verb, ok := metaVerbForFlags(f); ok {
		return verb, true
	}
	// A failed FIR preflight is reported in-process: the wire carries no
	// degraded state, so a delegated report would omit summary.firDegraded.
	if !daemonCompatibleFlags(f) || !configServedByDaemon(f, repoDir) || f.firDegraded != nil {
		return metaVerbNone, false
	}
	return metaVerbNone, true
}

// resolveDepthForDelegation applies the --depth / krit.yml analysis.depth
// preset to f before it becomes a daemon request. The in-process path applies
// it later (newRunner); without this a delegated --depth=fast scan would still
// ask the daemon for the oracle. Warnings are left to the in-process path,
// which repeats the (idempotent) resolution if delegation falls back.
func resolveDepthForDelegation(f *scanFlags, fs *flag.FlagSet, args []string) {
	if f == nil || f.Depth == nil {
		return
	}
	cfgPath := ""
	if f.Config != nil {
		cfgPath = *f.Config
	}
	if cfgPath == "" {
		cfgPath = detectConfigForScanArgs(args)
	}
	cfg, _ := config.LoadAndMergeDefaultsWith(detektLoadOptions(f), cfgPath, args...)
	applyDetektBaseline(f, cfg)
	applyDepthPreset(resolveDepthPreset(*f.Depth, cfg, io.Discard), f, fs)
	applyNoCache(f)
}

// DaemonServedPerfMarker is printed to stderr under -perf when a krit daemon
// served the scan, so a harness can tell delegation from an in-process run.
const DaemonServedPerfMarker = "perf: served by krit daemon"

type daemonProjectClient interface {
	AnalyzeProject(daemon.AnalyzeProjectArgs) (daemon.AnalyzeProjectResult, error)
}

// streamingProjectClient is the optional client capability to receive
// verbose output while the daemon scans.
type streamingProjectClient interface {
	AnalyzeProjectStream(daemon.AnalyzeProjectArgs, func(string)) (daemon.AnalyzeProjectResult, error)
}

func runDaemonAnalyze(client daemonProjectClient, f *scanFlags, paths []string) (bool, int) {
	start := time.Now()
	announce := sync.OnceFunc(func() {
		if !*f.Quiet {
			fmt.Fprintln(os.Stderr, "info: using daemon")
		}
	})
	args := buildDaemonAnalyzeArgs(f, paths)
	res, err := analyzeViaDaemon(client, f, args, announce)
	if err != nil {
		if daemonclient.IsBinaryHashMismatch(err) {
			fmt.Fprintf(os.Stderr, "warning: krit daemon rejected request (%v); falling back to in-process. Restart it with: krit daemon restart\n", err)
			return false, 0
		}
		if daemonclient.IsUnsupportedOracleBackend(err) {
			// Silent fallback: the daemon doesn't spawn the requested
			// backend yet (e.g. --oracle-backend=fir before the FIR
			// jar lifecycle landed). The in-process path handles the
			// flag correctly via runOracleIndex, so we just let it
			// run without a noisy warning — preserves the historical
			// `--oracle-backend fir` behavior from before the wire
			// carried this field.
			return false, 0
		}
		fmt.Fprintf(os.Stderr, "warning: krit daemon call failed (%v); falling back to in-process\n", err)
		return false, 0
	}
	if args.NoParseCache && !res.Stats.ParseCacheBypassed {
		// A daemon that predates no_parse_cache ignored it and parsed
		// through its parse cache, so its findings are not a cold-parse
		// result (#1919).
		fmt.Fprintln(os.Stderr, "warning: krit daemon does not support --no-parse-cache; falling back to in-process. Restart it with: krit daemon restart")
		return false, 0
	}
	if args.NoCache && !res.Stats.ResidentStateBypassed {
		// A daemon that predates the confirmation served the request from
		// resident type facts, resolver and code index an earlier request
		// may have built from a stale tree, so its findings are not the
		// cold baseline --no-cache asks for (#1947).
		fmt.Fprintln(os.Stderr, "warning: krit daemon does not support --no-cache; falling back to in-process. Restart it with: krit daemon restart")
		return false, 0
	}

	announce()
	if *f.Verbose {
		fmt.Fprint(os.Stderr, res.VerboseOutput)
	}
	if *f.Perf {
		// Positive proof of delegation for benchmarks, which run with -q.
		fmt.Fprintln(os.Stderr, DaemonServedPerfMarker)
	}
	if handled, code := dispatchDaemonShortCircuits(f, paths, res); handled {
		return true, code
	}
	return true, writeDaemonFindings(f, res, start)
}

// analyzeViaDaemon streams verbose output to stderr when -v is set and the
// client supports it. announce runs before the first streamed text.
//
// A --no-parse-cache or --no-cache result is kept only when the daemon
// confirms the bypass, so its verbose output is not streamed: it arrives in
// the result and is printed once the result is accepted. Otherwise a fallback
// would print -v output twice, the daemon's and then the in-process scan's.
func analyzeViaDaemon(client daemonProjectClient, f *scanFlags, args daemon.AnalyzeProjectArgs, announce func()) (daemon.AnalyzeProjectResult, error) {
	streamer, ok := client.(streamingProjectClient)
	if !ok || !*f.Verbose || args.NoParseCache || args.NoCache {
		return client.AnalyzeProject(args)
	}
	return streamer.AnalyzeProjectStream(args, func(text string) {
		announce()
		fmt.Fprint(os.Stderr, text)
	})
}

// dispatchDaemonShortCircuits handles the per-flag post-response
// branches that consume the daemon's findings JSON (or its columns
// segment) instead of streaming bytes to the output writer. Pulled
// out of tryDaemonDelegate so the per-call body stays under the
// gocyclo cap as new column-consuming flags (--rule-audit,
// --baseline-audit, --delta) join the daemon path.
//
// handled=false means no short-circuit fired and the caller should
// fall through to writeDaemonFindings; handled=true returns the
// short-circuit's exit code as-is.
func dispatchDaemonShortCircuits(f *scanFlags, paths []string, res daemon.AnalyzeProjectResult) (handled bool, code int) {
	switch {
	case *f.SampleRule != "":
		// --sample-rule consumes the JSON envelope and prints a
		// deterministic per-rule sample. Forwarding the envelope
		// verbatim would be confusing for an interactive flag.
		return true, runDaemonSampleRule(f, paths, res.Findings)
	case *f.CreateBaseline != "":
		// CreateBaseline replaces the findings-write path entirely:
		// no findings JSON, just the XML baseline file.
		return true, runDaemonCreateBaseline(f, res.Stats)
	case *f.DryRun:
		// DryRun prints the fixable-file list + summary lines; no
		// findings JSON. Mirrors printDryRunFixResult byte-for-byte.
		runDaemonDryRun(f, res.Stats)
		return true, 0
	case *f.RuleAudit:
		return true, runDaemonRuleAudit(f, paths, res.Columns)
	case *f.BaselineAudit:
		return true, runDaemonBaselineAudit(f, paths, res.Columns)
	case *f.RemoveDeadCode:
		// --remove-dead-code mirrors the in-process
		// applyBaselinesAndDiff short-circuit: take the daemon-
		// shipped columns, run BuildPlanColumns + Apply locally so
		// the daemon never edits user source, and emit the
		// dry-run / apply report.
		return true, runDaemonRemoveDeadCode(f, paths, res.Columns)
	case *f.Delta != "":
		return true, runDaemonDelta(f, paths, res.Columns)
	case *f.Fix || *f.FixBinary:
		// --fix / --fix-binary mirror the in-process runFixup path:
		// the daemon ships post-pipeline FindingColumns (no fixes
		// applied daemon-side because args.Fix/FixBinary are not on
		// the wire), and the CLI replays
		// fixer.ApplyAllFixesColumns /
		// fixer.ApplyBinaryFixesBatchColumns locally with the
		// user's --fix-level cap.
		return runDaemonFix(f, paths, res)
	}
	return false, 0
}

// formatNeedsLocalColumnar reports whether the configured output
// format is non-JSON-shaped and must be rendered locally from the
// daemon-shipped FindingColumns. AnalyzeProjectResult.Findings is a
// json.RawMessage on the wire, so checkstyle XML / plain text bytes
// would corrupt the envelope JSON if formatted daemon-side.
func formatNeedsLocalColumnar(format string) bool {
	return format == "checkstyle" || format == "plain"
}

// writeDaemonColumnarFindings decodes the daemon-shipped FindingColumns
// segment and runs the columnar formatter for non-JSON-shaped outputs.
// Called when formatNeedsLocalColumnar(format) is true.
func writeDaemonColumnarFindings(w io.Writer, format string, rawColumns json.RawMessage) error {
	cols, err := decodeDaemonColumns(rawColumns)
	if err != nil {
		return fmt.Errorf("decode columns: %w", err)
	}
	switch format {
	case "plain":
		output.FormatPlainColumns(w, cols)
	case "checkstyle":
		output.FormatCheckstyleColumns(w, cols)
	default:
		return fmt.Errorf("unsupported columnar format: %s", format)
	}
	return nil
}

// writeDaemonFindings handles the common path: stream the daemon's
// findings JSON to the configured output writer, surface any
// profile warnings, render the dispatch-profile table when armed,
// and produce the final exit code.
func writeDaemonFindings(f *scanFlags, res daemon.AnalyzeProjectResult, start time.Time) int {
	w, closer, openErr := openDaemonOutputWriter(f)
	if openErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", openErr)
		return 2
	}
	effectiveFormat := resolveEffectiveFormat(f)
	if formatNeedsLocalColumnar(effectiveFormat) {
		if err := writeDaemonColumnarFindings(w, effectiveFormat, res.Columns); err != nil {
			_ = closer(2)
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 2
		}
	} else if _, err := w.Write(res.Findings); err != nil {
		_ = closer(2)
		fmt.Fprintf(os.Stderr, "error: write findings: %v\n", err)
		return 2
	}
	// Decide the degraded exit first: exit 2 discards the staged -o report, as in-process.
	failDegraded := res.Stats.FirDegraded != nil && f.FailOnDegraded != nil && *f.FailOnDegraded
	closeCode := 0
	if failDegraded {
		closeCode = 2
	}
	// The coverage line and --min-fir-coverage are decided before the
	// report closes too, so a coverage failure discards it as in-process.
	var coverage strings.Builder
	coverageCode := 0
	if !failDegraded {
		coverageCode = reportFirCoverage(&coverage, f, res.Stats.FirCoverage, res.Stats.FirDegraded != nil)
		closeCode = max(closeCode, coverageCode)
	}
	if err := closer(closeCode); err != nil {
		fmt.Fprintf(os.Stderr, "error: close output: %v\n", err)
		return 2
	}
	for _, msg := range res.Stats.ProfileWarnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	}
	if *f.ProfileDispatch && res.DispatchProfile != nil && len(res.DispatchProfile.Timings) > 0 {
		emitDaemonDispatchProfile(res.DispatchProfile)
	}
	if d := res.Stats.FirDegraded; d != nil {
		// The daemon's own warning goes to its stderr, so the client repeats it.
		msg := degradedMessage(&output.FirDegraded{Reason: d.Reason, FallbackRules: d.FallbackRules})
		if failDegraded {
			fmt.Fprintf(os.Stderr, "error: %s\n", msg)
			return 2
		}
		fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	}
	fmt.Fprint(os.Stderr, coverage.String())
	if coverageCode != 0 {
		return coverageCode
	}
	return finalScanExit(os.Stderr, res.Stats.FindingsCount, time.Since(start), *f.Quiet)
}

// metaVerbName tags the routable read-only meta queries the daemon
// can answer (list-rules, list-experiments, validate-config,
// oracle-filter-fingerprint, dump-types). Returned by metaVerbForFlags
// so the dispatch in tryDaemonDelegate stays a single switch.
//
// dump-types is "meta" in the routing sense (short-circuits before
// rule dispatch, writes a single artifact, captured stderr replayed
// on the CLI) even though the daemon does invoke the krit-fir JVM
// to produce it — same as the in-process --output-types flow.
type metaVerbName int

const (
	metaVerbNone metaVerbName = iota
	metaVerbListRules
	metaVerbListExperiments
	metaVerbValidateConfig
	metaVerbOracleFilterFingerprint
	metaVerbDumpTypes
)

// metaVerbForFlags inspects f and returns which read-only meta verb
// the daemon should answer (when any). Mutually exclusive with the
// analyze-project route — these flags short-circuit before any rule
// dispatch in the in-process path, and the daemon mirrors that.
//
// Returns metaVerbNone when no meta flag is set, OR when other
// excluded flags would force in-process anyway (e.g. --custom-rule-jars
// for list-rules, --config for validate-config). The caller falls
// back to in-process in those cases.
func metaVerbForFlags(f *scanFlags) (metaVerbName, bool) {
	switch {
	case *f.List:
		// CustomRuleJars requires the krit-fir JVM the daemon
		// doesn't manage on behalf of meta queries; defer to
		// in-process so plugin descriptors still surface.
		if *f.CustomRuleJars != "" {
			return metaVerbNone, false
		}
		return metaVerbListRules, true
	case *f.ListExperiments:
		return metaVerbListExperiments, true
	case *f.ValidateConfig:
		return metaVerbValidateConfig, true
	case *f.OracleFilterFingerprint:
		return metaVerbOracleFilterFingerprint, true
	case *f.OutputTypes != "":
		return metaVerbDumpTypes, true
	}
	return metaVerbNone, false
}

// runDaemonMetaVerb dispatches verb against the connected client and
// replays the captured Stdout/Stderr/ExitCode against the CLI's own
// streams. Any daemon-side error falls back to in-process by
// returning handled=false (matching the analyze-project route).
func runDaemonMetaVerb(client *daemonclient.Client, f *scanFlags, paths []string, verb metaVerbName) (bool, int) {
	res, err := callMetaVerb(client, f, paths, verb)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: krit daemon call failed (%v); falling back to in-process\n", err)
		return false, 0
	}
	if len(res.Stdout) > 0 {
		_, _ = os.Stdout.Write(res.Stdout)
	}
	if len(res.Stderr) > 0 {
		_, _ = os.Stderr.Write(res.Stderr)
	}
	return true, res.ExitCode
}

// callMetaVerb dispatches the appropriate daemonclient verb for
// verb. Pulled out of runDaemonMetaVerb so the switch is local and
// the caller stays small.
func callMetaVerb(client *daemonclient.Client, f *scanFlags, paths []string, verb metaVerbName) (daemon.MetaResult, error) {
	switch verb {
	case metaVerbListRules:
		return client.ListRules(daemon.ListRulesArgs{
			Verbose:    *f.Verbose,
			Maturity:   *f.Maturity,
			TaxonomyID: *f.ListRulesCWE,
			Format:     listRulesFormat(f, flag.CommandLine),
		})
	case metaVerbListExperiments:
		// Mirror runner_state.go's effectiveFormat resolution so
		// daemon-routed --list-experiments matches the in-process
		// auto-promote-to-plain TTY behaviour.
		return client.ListExperiments(daemon.ListExperimentsArgs{
			Format: resolveEffectiveFormat(f),
		})
	case metaVerbValidateConfig:
		return client.ValidateConfig(daemon.ValidateConfigArgs{
			ConfigPath: *f.Config,
		})
	case metaVerbOracleFilterFingerprint:
		return client.OracleFilterFingerprint(daemon.OracleFilterFingerprintArgs{
			Paths:    paths,
			Cwd:      callerCwd(),
			AllRules: *f.AllRules,
		})
	case metaVerbDumpTypes:
		// Absolutise the output path so the dump lands where the
		// caller asked even if the daemon cannot enter the caller's
		// working directory. filepath.Abs only fails
		// when CWD is unreadable; fall back to the raw value so the
		// daemon surfaces a clean create-file error rather than
		// silently writing somewhere unexpected.
		outputPath := *f.OutputTypes
		if abs, err := filepath.Abs(outputPath); err == nil {
			outputPath = abs
		}
		return client.DumpTypes(daemon.DumpTypesArgs{
			Paths:            paths,
			Cwd:              callerCwd(),
			OutputPath:       outputPath,
			NoCacheOracle:    *f.NoCacheOracle,
			Verbose:          *f.Verbose,
			OracleClasspath:  effectiveOracleClasspath(f.modelClasspath, loadScanConfig(f)),
			OracleSourceDirs: f.modelSourceDirs,
			OracleJvmTarget:  f.modelJvmTarget,
			OracleKotlin:     f.modelKotlin,
			NoFirDaemon:      *f.NoFirDaemon,
		})
	}
	return daemon.MetaResult{}, fmt.Errorf("unknown meta verb %d", verb)
}

// runDaemonCreateBaseline writes the daemon-computed sorted baseline
// ID list out to *f.CreateBaseline. Mirrors the in-process
// applyBaselinesAndDiff early-exit: no findings JSON, just the XML
// file plus a "Created baseline" stderr summary.
func runDaemonCreateBaseline(f *scanFlags, stats daemon.AnalyzeProjectStats) int {
	if err := scanner.WriteBaselineIDsXML(*f.CreateBaseline, stats.BaselineIDs); err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to write baseline: %v\n", err)
		return 2
	}
	if !*f.Quiet {
		fmt.Fprintf(os.Stderr, "info: Created baseline with %d issue(s) at %s\n", len(stats.BaselineIDs), *f.CreateBaseline)
	}
	return 0
}

// runDaemonDryRun replays the daemon-computed fixable-file list and
// summary lines. Matches printDryRunFixResult byte-for-byte:
// file-per-line on stdout plus the "N fix(es) available across M
// file(s)" stderr summary (or a level-aware "no fixable" hint).
func runDaemonDryRun(f *scanFlags, stats daemon.AnalyzeProjectStats) {
	for _, file := range stats.DryRunFiles {
		fmt.Println(file)
	}
	if *f.Quiet {
		return
	}
	if stats.DryRunFixableCount == 0 {
		if stats.DryRunStrippedByLevel > 0 {
			fmt.Fprintf(os.Stderr, "info: No auto-fixable issues at level %s. %d fix(es) available at higher levels (use --fix-level=semantic).\n",
				*f.FixLevel, stats.DryRunStrippedByLevel)
		} else {
			fmt.Fprintln(os.Stderr, "info: No auto-fixable issues found.")
		}
		return
	}
	fmt.Fprintf(os.Stderr, "info: %d fix(es) available across %d file(s).\n",
		stats.DryRunFixableCount, len(stats.DryRunFiles))
}

// runDaemonSampleRule decodes the daemon's JSON envelope into a
// FindingColumns and runs the sampler. Mirrors the in-process
// runner.outputPhase short-circuit so users see the same human output
// regardless of whether the daemon served the call.
func runDaemonSampleRule(f *scanFlags, paths []string, findingsJSON []byte) int {
	var report output.JSONReport
	if err := json.Unmarshal(findingsJSON, &report); err != nil {
		fmt.Fprintf(os.Stderr, "error: decode daemon findings: %v\n", err)
		return 2
	}
	collector := scanner.NewFindingCollector(len(report.Findings))
	for _, finding := range report.Findings {
		collector.Append(scanner.Finding{
			File:    finding.File,
			Line:    finding.Line,
			Col:     finding.Column,
			RuleSet: finding.RuleSet,
			Rule:    finding.Rule,
			Message: finding.Message,
		})
	}
	columns := collector.Columns()
	basePath := *f.BasePath
	if basePath == "" && len(paths) > 0 {
		basePath, _ = filepath.Abs(paths[0])
	}
	return RunSampleFindingsColumns(columns, *f.SampleRule, *f.SampleCount, *f.SampleContext, basePath)
}

// tryDaemonClearCache routes --clear-cache through a running daemon
// when one is reachable. Returning true means the daemon performed
// the clear and the caller should exit 0; false means the caller
// falls back to in-process clear-cache (which still works when no
// daemon is up). See tryDaemonClearMatrixCache below for the matrix-
// baseline cache equivalent.
func tryDaemonClearCache(f *scanFlags, repoDir string) bool {
	if f == nil || *f.NoDaemon || !*f.ClearCache {
		return false
	}
	client, ok := daemonclient.TryConnect(repoDir, *f.DaemonSocket)
	if !ok {
		return false
	}
	res, err := client.ClearCache(daemon.ClearCacheArgs{})
	if err != nil {
		if daemonclient.IsBinaryHashMismatch(err) {
			fmt.Fprintf(os.Stderr, "warning: krit daemon rejected request (%v); falling back to in-process. Restart it with: krit daemon restart\n", err)
			return false
		}
		fmt.Fprintf(os.Stderr, "warning: krit daemon clear-cache failed (%v); falling back to in-process\n", err)
		return false
	}
	if res.Cleared {
		fmt.Fprintln(os.Stderr, "info: Cache cleared (via daemon).")
	} else {
		fmt.Fprintln(os.Stderr, "info: Cache clear completed with errors (via daemon).")
	}
	return true
}

// tryDaemonClearMatrixCache routes --clear-matrix-cache through a
// running daemon when one is reachable. Returning true means the
// daemon performed the clear and the caller should exit 0; false
// means the caller falls back to in-process ClearMatrixCache (which
// still works when no daemon is up).
//
// The matrix cache lives at a host-wide path (~/.cache/krit/
// matrix-baseline). Multiple per-repo daemons can share it, but the
// clear itself is best-effort (matrixSave/Load tolerate missing or
// partial entries — a wiped slot just triggers a recompute). The
// daemon serialises against its own analyze loop on state.analyzeMu
// to avoid intra-daemon races; cross-daemon races are tolerated by
// the matrix runner's own miss-then-recompute design, so no extra
// host-level lock is needed.
func tryDaemonClearMatrixCache(f *scanFlags, repoDir string) bool {
	if f == nil || *f.NoDaemon || !*f.ClearMatrixCache {
		return false
	}
	client, ok := daemonclient.TryConnect(repoDir, *f.DaemonSocket)
	if !ok {
		return false
	}
	res, err := client.ClearMatrixCache(daemon.ClearMatrixCacheArgs{})
	if err != nil {
		if daemonclient.IsBinaryHashMismatch(err) {
			fmt.Fprintf(os.Stderr, "warning: krit daemon rejected request (%v); falling back to in-process. Restart it with: krit daemon restart\n", err)
			return false
		}
		fmt.Fprintf(os.Stderr, "warning: krit daemon clear-matrix-cache failed (%v); falling back to in-process\n", err)
		return false
	}
	if res.Cleared {
		fmt.Fprintln(os.Stderr, "info: Matrix baseline cache cleared (via daemon).")
	} else {
		fmt.Fprintln(os.Stderr, "info: Matrix baseline cache clear completed with errors (via daemon).")
	}
	return true
}

// emitDaemonDispatchProfile renders the daemon-served dispatch
// profile through the same reportDispatchProfile path the in-process
// runner uses. The wire-shaped daemon.FileTiming entries are copied
// into the pipeline.FileTiming slice the renderer expects so the
// stderr distribution table is byte-identical regardless of which
// path executed the scan.
func emitDaemonDispatchProfile(p *daemon.DispatchProfile) {
	if p == nil || len(p.Timings) == 0 {
		return
	}
	timings := make([]fileTiming, len(p.Timings))
	for i, t := range p.Timings {
		timings[i] = fileTiming{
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
	reportDispatchProfile(timings, p.Workers, time.Duration(p.WallMs)*time.Millisecond)
}

func daemonBinaryForScan() string {
	exe, err := selfexec.Executable()
	if err != nil {
		return ""
	}
	return exe
}

func daemonAutoStartDisabled() bool {
	return os.Getenv("KRIT_NO_DAEMON_AUTOSTART") == "1"
}

// prModeRequested reports whether a scan runs PR mode's JVM work in-process
// (#1660): --diff, --delta or --delta's base scan (--pr-files), without
// --no-pr-mode, with FIR or the type oracle on and a Java launcher to run
// them. Without JVM work PR mode changes nothing, and the scan may go to the
// daemon as before.
func prModeRequested(f *scanFlags) bool {
	if *f.Diff == "" && *f.Delta == "" && *f.PRFiles == "" || *f.NoPRMode {
		return false
	}
	if (!*f.Fir || *f.NoFir) && *f.NoTypeOracle {
		return false
	}
	_, err := javaForPRMode()
	return err == nil
}

// javaForPRMode finds the Java launcher PR mode's JVM work would use; tests
// replace it.
var javaForPRMode = oracle.JavaPath

// daemonCompatibleFlags reports whether the requested flag set can be
// served by the daemon's analyze-project verb. Modes that write files
// or run meta commands stay on the in-process path. Order kept as
// named groups so a future flag's owner can decide which bucket their
// flag belongs in.
//
// The flags in the meta / mutating buckets below are intentionally
// pinned in-process. See docs/daemon-flag-routing.md for the per-flag
// rationale (writes file at client CWD, reports on calling binary's
// env, mutates checked-in registry source, re-execs subprocesses,
// etc.) and for the wire change each one would need before daemon
// routing becomes safe. Update that doc when adding to or removing
// from these lists.
//
// Profiling flags ARE compatible:
//
//   - --perf / --perf-rules: the daemon wires its own perf.Tracker
//     when ShowPerf is set in args; OutputPhase emits the
//     hierarchical timing tree in the JSON envelope.
//   - --profile-dispatch: per-file timings ride back through the
//     daemon response's dispatch_profile field; the CLI renders the
//     same distribution table either way.
//   - --cpuprofile / --memprofile: the daemon process is wrapped in
//     pprof.StartCPUProfile / WriteHeapProfile around the
//     analyze-project call and writes the profile to the path the
//     CLI provided. Profiling the daemon is the documented behavior
//     when a daemon is in use; pair with --no-daemon to profile the
//     short-lived CLI process instead.
//
// --no-cache, --no-parse-cache, --clear-cache, --clear-matrix-cache
// are also daemon-routable: --no-cache rides on AnalyzeProjectArgs.NoCache
// (the daemon nils every disk-cache pointer and skips .krit/fir-cache for
// this single call); --no-parse-cache rides on
// AnalyzeProjectArgs.NoParseCache (the daemon parses every file it does not
// replay from the findings or analysis cache, bypassing its parse cache and
// resident parsed trees for this call, and confirms it in the stats, so a
// daemon that predates the field falls back to in-process); the two clear-*
// flags are handled by tryDaemonClearCache and tryDaemonClearMatrixCache
// before tryDaemonDelegate runs (early-exit verbs), and stay in-process here
// when no daemon is running, so they clear instead of starting a daemon
// (#1956). --clear-cache also drops the daemon's resident
// WorkspaceState slots so the next analyze rebuilds from cold;
// --clear-matrix-cache only touches the host-wide matrix baseline
// directory because the matrix cache has no resident counterpart.
//
// Every scan flag is classified as forwarded, in-process or not needed by
// the lists in daemon_flag_routing_test.go, which fail when a new flag has
// no route; docs/daemon-flag-routing.md carries the same table.
//
// --create-baseline and --dry-run ARE compatible: the daemon computes
// the baseline-ID list / fixable-file list from the same FindingColumns
// the in-process flow uses, ships them in AnalyzeProjectStats, and the
// CLI writes the baseline file (or prints the dry-run lines) locally.
// The daemon never touches user files; the file write happens with the
// CLI's CWD and permissions, preserving the daemon's read-only invariant.
//
// --rule-audit, --baseline-audit, and --delta --no-pr-mode are
// daemon-compatible too (a PR-mode --delta runs in-process, see
// prModeRequested): the daemon ships post-pipeline FindingColumns on the wire
// (under AnalyzeProjectResult.Columns) when AnalyzeProjectArgs.
// IncludeColumns is true, and the CLI runs the audit / delta filter
// locally against the deserialized columns. --delta's worktree
// orchestration stays CLI-side (daemon-side worktree spawning would
// add filesystem side-effects to a long-lived service); only the
// current-tree scan and the delta diff step are daemon-routable.
//
// --fix, --fix-binary, and --remove-dead-code are now daemon-
// compatible too. No new wire schema was required: the daemon already
// ships the post-pipeline FindingColumns (FixPool / BinaryFixPool
// included) under AnalyzeProjectResult.Columns when
// AnalyzeProjectArgs.IncludeColumns is true, and the daemon-side
// pipeline never invokes FixupPhase apply because args.Fix /
// args.FixBinary are not forwarded across the wire. The CLI replays
// fixer.ApplyAllFixesColumns / fixer.ApplyBinaryFixesBatchColumns /
// RunDeadCodeRemovalColumns against the deserialised columns locally
// (see runDaemonFix / runDaemonRemoveDeadCode), preserving the
// "daemon never writes user files" invariant — every os.WriteFile
// / os.Rename still happens with the CLI's CWD and permissions.
func daemonCompatibleFlags(f *scanFlags) bool {
	meta := []bool{*f.Init, *f.Doctor, *f.Version, *f.List, *f.ValidateConfig, *f.GenerateSchema,
		*f.OracleFilterFingerprint, *f.DumpOracleDiagnostics, *f.ListExperiments,
		*f.ClearCache, *f.ClearMatrixCache}
	for _, on := range meta {
		if on {
			return false
		}
	}
	strs := []string{*f.Completions,
		*f.PromoteExperiment, *f.DeprecateExperiment, *f.NewExperiment, *f.ExperimentMatrix}
	for _, s := range strs {
		if s != "" {
			return false
		}
	}
	// The analyze-project wire carries no rule-scope or cost filter, so a
	// delegated scan would run the full rule set.
	if scopeFlagsSet(f) || strings.TrimSpace(*f.MaxCost) != "" {
		return false
	}
	if processStateFlagsSet(f) || localCacheFlagsSet(f) {
		return false
	}
	// PR mode compiles only the changed files' modules in-process (#1660);
	// the analyze-project wire carries no changed-file list. --delta's base
	// scan runs in PR mode only when this side did, so it stays here too.
	if prModeRequested(f) {
		return false
	}
	// The daemon renders the JSON envelope with its own timings and cache
	// statistics, and the wire has no reproducible switch.
	if *f.Reproducible {
		return false
	}
	// The daemon renders a single report per request; several --report
	// FORMAT=PATH files are written in-process from one result set.
	if len(f.Reports) > 0 {
		return false
	}
	if firReportFlagsSet(f) {
		return false
	}
	if unwiredInputFlagsSet(f) {
		return false
	}
	// The analyze-project wire carries no SDK levels, and the default they set
	// is process-wide (android.SetDefaultSDKLevels), which a daemon serving
	// other scans must not keep.
	if (f.MinSdk != nil && *f.MinSdk != 0) || (f.TargetSdk != nil && *f.TargetSdk != 0) {
		return false
	}
	// A pooled FIR check daemon (KRIT_FIR_DAEMON_POOL) is chosen from this process's
	// environment, which a delegated scan would not see.
	if strings.TrimSpace(os.Getenv(firchecks.FirDaemonPoolEnv)) != "" {
		return false
	}
	// `--oracle-backend` is forwarded verbatim by buildDaemonAnalyzeArgs;
	// the serve handler validates it, so it never forces in-process.
	return true
}

// unwiredInputFlagsSet reports whether the scan reads an input file the
// analyze-project wire does not carry.
func unwiredInputFlagsSet(f *scanFlags) bool {
	// Without the project outputs the daemon would compile the built project
	// dependencies from source again; without the module graph model it
	// would discover modules from build files instead.
	return *f.GradleProjectOutputs != "" || *f.ModuleGraphModel != ""
}

// processStateFlagsSet reports flags that change state a daemon holds once
// for every request, so a delegated scan cannot apply them for one request
// (#1956):
//
//   - --experiment / --experiment-off set the process-wide experiment set
//     (experiment.SetCurrent) that rules read while they run, and no findings
//     cache is keyed on it, so the daemon would replay findings of another
//     experiment set.
//   - --enable-editorconfig rewrites the config, and the daemon keeps one
//     resident config.
//   - --no-oracle-filter feeds every file to the resident type oracle. It is
//     the findings-equivalence baseline for the oracle filter, so it runs
//     in-process.
func processStateFlagsSet(f *scanFlags) bool {
	return strings.TrimSpace(*f.Experiment) != "" || strings.TrimSpace(*f.ExperimentOff) != "" ||
		*f.EditorConfig || *f.NoOracleFilter
}

// localCacheFlagsSet reports cache flags a daemon cannot honour, since it keeps
// its caches in its own state directory and its own memory (#1956, #1947):
// --cache-dir and --store-dir move caches it does not use, --parse-cache-cap-mb
// sizes its resident parse cache, and --no-cross-file-cache on its own leaves
// the daemon's resident code index in place (with --no-cache, which implies it,
// the daemon skips the disk caches as before). KRIT_STORE_CACHE=1 picks the
// analysis cache backend from this process's environment, not the daemon's.
func localCacheFlagsSet(f *scanFlags) bool {
	return *f.CacheDir != "" || *f.StoreDir != "" || *f.ParseCacheCapMB != 0 ||
		*f.NoCrossFileCache && !*f.NoCache || pipeline.StoreCacheEnabled()
}

// configServedByDaemon reports whether the daemon would analyze with the
// config the user asked for. The analyze-project wire carries no config
// path: the daemon always loads the krit.yml / .krit.yml at its repo root.
// An explicit --config naming any other file must run in-process, or the
// daemon would silently apply the wrong config.
func configServedByDaemon(f *scanFlags, repoDir string) bool {
	// The wire carries no detekt options either, so they force in-process.
	if (f.DetektConfig != nil && *f.DetektConfig != "") || (f.NoDetektConfig != nil && *f.NoDetektConfig) {
		return false
	}
	if f.Config == nil || *f.Config == "" {
		return true
	}
	rootCfg := clishared.FindConfigInDir(repoDir)
	if rootCfg == "" {
		return false
	}
	return sameFile(*f.Config, rootCfg)
}

func sameFile(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// buildDaemonAnalyzeArgs translates the scan-flag set into the
// daemon's wire args. Only flags daemonCompatibleFlags admits are
// propagated; anything outside that set should have been filtered
// upstream.
func buildDaemonAnalyzeArgs(f *scanFlags, paths []string) daemon.AnalyzeProjectArgs {
	// Use resolveEffectiveFormat so the wire-side and the local-side
	// (writeDaemonFindings) agree on what the CLI is going to render:
	// `-f json` to a char-device stdout (e.g. /dev/null in CI's
	// run_lint_test) auto-promotes to "plain", and if the wire decision
	// here is taken on raw *f.Format the daemon ships no columns while
	// writeDaemonFindings tries to render them. See formatNeedsLocalColumnar
	// below — the includeColumns / wireFormat rewrite for plain / checkstyle
	// only fires when both sides see the promoted "plain".
	format := resolveEffectiveFormat(f)
	// --sample-rule asks for JSON findings post-processed on the CLI
	// side. Force the daemon to emit JSON regardless of the user's
	// --format choice so the writer can decode the envelope. The
	// human-formatted sampler output is then printed by the CLI.
	if *f.SampleRule != "" {
		format = "json"
	}
	// Resolve --input-types to an absolute path before forwarding:
	// the daemon process has its own CWD (the project root) and a
	// caller-relative path would resolve elsewhere. filepath.Abs
	// only fails when CWD is unreadable; in that case forward the
	// raw value so the daemon can return a clean "open" error rather
	// than silently swallowing the flag.
	inputTypesPath := *f.InputTypes
	if inputTypesPath != "" {
		if abs, err := filepath.Abs(inputTypesPath); err == nil {
			inputTypesPath = abs
		}
	}
	// CreateBaseline mirrors applyBaselinesAndDiff: when set, the
	// in-process flow short-circuits before baseline filtering, so
	// the daemon must too. The daemon's analyze_project drops
	// BaselinePath internally when CreateBaseline is true, but
	// leaving it empty here keeps the wire intent explicit.
	baselinePath := *f.Baseline
	if *f.CreateBaseline != "" {
		baselinePath = ""
	}
	// --rule-audit / --baseline-audit / --delta / --fix / --fix-binary
	// / --remove-dead-code need the post-pipeline FindingColumns
	// shipped back so the CLI can run the audit / delta filter / fix
	// application locally. The daemon ships the columns alongside the
	// normal findings JSON only when IncludeColumns is true so non-
	// column-consuming scans stay on the original
	// {findings,stats[,dispatch_profile]} wire shape.
	//
	// Also force JSON format when --rule-audit's caller picked a
	// non-default --format: the audit short-circuit consumes columns
	// directly and discards the findings JSON, but the daemon still
	// streams it. --baseline-audit / --delta tolerate any format on
	// the daemon side because the bytes are discarded the same way.
	//
	// Non-JSON-shaped formats (checkstyle XML / plain text) must also
	// ride the columns wire: AnalyzeProjectResult.Findings is a
	// json.RawMessage, so daemon-side formatted XML / text would
	// corrupt the envelope JSON. Force the daemon to emit JSON for
	// findings (cheap, columns are the source of truth) and run the
	// columnar formatter locally in writeDaemonFindings.
	wireFormat := format
	includeColumns := *f.RuleAudit || *f.BaselineAudit || *f.Delta != "" ||
		*f.Fix || *f.FixBinary || *f.RemoveDeadCode
	if formatNeedsLocalColumnar(format) {
		includeColumns = true
		wireFormat = "json"
	}
	return daemon.AnalyzeProjectArgs{
		Paths:                     paths,
		Cwd:                       callerCwd(),
		Format:                    wireFormat,
		Verbose:                   *f.Verbose,
		BaselinePath:              baselinePath,
		DiffRef:                   *f.Diff,
		MinConfidence:             *f.MinConfidence,
		WarningsAsErrors:          *f.WarningsAsErrors,
		IncludeGenerated:          *f.IncludeGenerated,
		AllRules:                  *f.AllRules,
		Experimental:              *f.Experimental,
		Strict:                    *f.Strict,
		EnableRules:               *f.EnableRules,
		DisableRules:              daemonDisableRules(f),
		CustomRuleJars:            parseCustomRuleJars(*f.CustomRuleJars),
		ShowPerf:                  *f.Perf || *f.PerfRules,
		PerfRules:                 *f.PerfRules,
		InputTypesPath:            inputTypesPath,
		NoCache:                   *f.NoCache,
		NoParseCache:              *f.NoParseCache,
		ProfileDispatch:           *f.ProfileDispatch,
		CPUProfilePath:            absoluteProfilePath(*f.CPUProfile),
		MemProfilePath:            absoluteProfilePath(*f.MemProfile),
		BasePath:                  resolveBasePath(*f.BasePath, paths),
		AbsolutePaths:             *f.AbsolutePaths,
		CreateBaseline:            *f.CreateBaseline != "",
		DryRun:                    *f.DryRun,
		FixLevel:                  *f.FixLevel,
		IncludeColumns:            includeColumns,
		OracleBackend:             *f.OracleBackend,
		Fir:                       *f.Fir && !*f.NoFir,
		NoFir:                     *f.NoFir || !*f.Fir,
		NoTypeOracle:              *f.NoTypeOracle,
		NoCacheOracle:             *f.NoCacheOracle,
		GradleModel:               *f.GradleModel,
		NoGradleModel:             *f.NoGradleModel,
		FirPreflightPassed:        f.firPreflightPassed,
		OracleClasspath:           effectiveOracleClasspath(f.modelClasspath, loadScanConfig(f)),
		OracleSourceDirs:          f.modelSourceDirs,
		OracleGeneratedSourceDirs: f.modelGeneratedSourceDirs,
		OracleJvmTarget:           f.modelJvmTarget,
		OracleKotlin:              f.modelKotlin,
		NoFirDaemon:               *f.NoFirDaemon,
		ClientBinaryHash:          daemonclient.CurrentBinaryHash(),
	}
}

// firReportFlagsSet reports whether a flag that shapes the FIR pass's report
// is set that a delegated scan would ignore. The daemon's delta and fix render
// paths carry no --min-fir-coverage gate, and the analyze-project wire does
// not carry --keep-unverified, so a delegated scan would withhold the findings
// it asks to keep (#1755).
func firReportFlagsSet(f *scanFlags) bool {
	return (f.MinFirCoverage != nil && *f.MinFirCoverage > 0) ||
		(f.KeepUnverified != nil && *f.KeepUnverified)
}

// daemonDisableRules is the --disable-rules list a delegated scan sends. With
// --disable-related the CLI adds the related rules itself, so the daemon
// disables the same rules as an in-process scan without knowing the flag.
func daemonDisableRules(f *scanFlags) string {
	if !*f.DisableRelated {
		return *f.DisableRules
	}
	names := make([]string, 0, 8)
	for name := range scanDisabledRuleSet(f) {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// callerCwd returns the working directory the daemon must resolve this
// invocation's relative paths against. The daemon is found by repo
// directory, not by working directory, so it may have been started from
// anywhere; without this it would resolve `krit sub/` against the
// directory of whichever invocation spawned it. Empty when the working
// directory is unreadable, which leaves the daemon on its own.
func callerCwd() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}

// absoluteProfilePath converts a CLI-supplied profile path into an
// absolute path so the daemon writes next to the calling user's
// working directory regardless of where `krit serve` was launched
// from. Empty input returns empty (no profile requested). Failures
// to resolve fall back to the original value — the daemon will
// surface a create error in ProfileWarnings.
func absoluteProfilePath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// resolveBasePath mirrors runner_state.go's basePath resolution so
// daemon-computed baseline IDs match the in-process
// WriteBaselineColumns output byte-for-byte: an explicit --base-path is
// made absolute against the caller's working directory, as runner_state
// does, and an empty one falls back to the absolute first scan path.
func resolveBasePath(explicit string, paths []string) string {
	if explicit != "" {
		if abs, err := filepath.Abs(explicit); err == nil {
			return abs
		}
		return explicit
	}
	if len(paths) == 0 {
		return ""
	}
	abs, _ := filepath.Abs(paths[0])
	return abs
}

// openDaemonOutputWriter mirrors runner.openOutputWriter for the
// daemon path. The returned closer takes the exit code: a -o report is
// staged beside the target and published only when the code is not 2, so a
// failed run never truncates a previous good report. Stdout is a no-op.
func openDaemonOutputWriter(f *scanFlags) (io.Writer, func(exitCode int) error, error) {
	if *f.Output != "" {
		if out := openAtomicOutput(*f.Output); out != nil {
			return out.file, out.Finish, nil
		}
		file, err := os.Create(*f.Output)
		if err != nil {
			return nil, func(int) error { return nil }, fmt.Errorf("create %s: %w", *f.Output, err)
		}
		return file, func(int) error { return file.Close() }, nil
	}
	return os.Stdout, func(int) error { return nil }, nil
}
