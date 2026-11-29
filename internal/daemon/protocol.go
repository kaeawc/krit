// Package daemon implements a long-lived krit process that keeps parse
// trees, the cross-file index, oracle state, and typeinfer caches resident
// in memory. CLI verbs in the build-integration cluster prefer the daemon
// when a socket is reachable and fall back to in-process execution
// otherwise.
//
// The protocol is line-delimited JSON over a Unix socket. Each request is
// a single JSON object terminated by a newline; each response is a single
// JSON object terminated by a newline.
package daemon

import (
	"encoding/json"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/output"
)

// Request names a verb and carries its arguments as opaque JSON.
type Request struct {
	Verb string          `json:"verb"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Response is the wire form of a verb result. OK=false carries an Error
// message and an empty Data; OK=true carries the verb-specific Data.
type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Built-in verb names.
const (
	VerbStatus                  = "status"
	VerbShutdown                = "shutdown"
	VerbAbiHash                 = "abi-hash"
	VerbAnalyzeBuffer           = "analyze-buffer"
	VerbAnalyzeBuffers          = "analyze-buffers"
	VerbAnalyzeProject          = "analyze-project"
	VerbClearCache              = "clear-cache"
	VerbClearMatrixCache        = "clear-matrix-cache"
	VerbListRules               = "list-rules"
	VerbListExperiments         = "list-experiments"
	VerbValidateConfig          = "validate-config"
	VerbOracleFilterFingerprint = "oracle-filter-fingerprint"
	VerbDumpTypes               = "dump-types"
)

// ErrBinaryHashMismatchPrefix is the error.Error() prefix the daemon
// emits when it rejects a request whose ClientBinaryHash does not
// match its own. CLI callers detect this prefix to fall back to
// in-process execution after printing a short "binary diverged"
// warning. The full error reads
// "binary hash mismatch (daemon=<x> client=<y>)" so logs carry both
// hashes for diagnostics. Mirrors the JSON-RPC error code -32001 the
// issue calls out, transported via the daemon's
// `{ok:false,error:...}` envelope instead of a code field.
const ErrBinaryHashMismatchPrefix = "binary hash mismatch"

// ErrUnsupportedOracleBackendPrefix is emitted when the daemon
// receives an AnalyzeProjectArgs.OracleBackend value it can't honor
// (unknown spelling, or a backend the resident daemon doesn't spawn
// yet). CLI callers detect this prefix and fall back to in-process
// execution instead of failing the scan — preserving the historical
// `--oracle-backend fir` behavior from before the wire field
// existed.
const ErrUnsupportedOracleBackendPrefix = "unsupported oracle backend"

// ClearCacheArgs is the argument shape for the clear-cache verb.
// ClientBinaryHash mirrors AnalyzeProjectArgs: empty disables the
// handshake; non-empty values must match the daemon's hash or the
// daemon refuses the request.
type ClearCacheArgs struct {
	ClientBinaryHash string `json:"client_binary_hash,omitempty"`
}

// ClearCacheResult reports the outcome of a clear-cache verb. Cleared
// is true when the on-disk caches were removed. ResidentInvalidated is
// true when the daemon also dropped its resident WorkspaceState slots
// so the next analyze rebuilds from scratch.
type ClearCacheResult struct {
	Cleared             bool `json:"cleared"`
	ResidentInvalidated bool `json:"resident_invalidated"`
}

// ClearMatrixCacheArgs / ClearMatrixCacheResult mirror ClearCacheArgs /
// ClearCacheResult for the experiment-matrix baseline cache.
type ClearMatrixCacheArgs struct {
	ClientBinaryHash string `json:"client_binary_hash,omitempty"`
}

type ClearMatrixCacheResult struct {
	Cleared bool `json:"cleared"`
}

// AbiHashArgs is the argument shape for the abi-hash verb.
type AbiHashArgs struct {
	Target string `json:"target"`
}

// AbiHashResult is the response payload for the abi-hash verb.
type AbiHashResult struct {
	Target string `json:"target"`
	Module string `json:"module,omitempty"`
	File   string `json:"file,omitempty"`
	Hash   string `json:"hash"`
	Inputs int    `json:"inputs"`
}

// StatusResult reports daemon readiness and basic warm-up stats.
type StatusResult struct {
	Ready bool `json:"ready"`
	// PID is the daemon process id, so `krit daemon stop` can confirm a
	// pid file names the daemon that answers on the socket.
	PID         int     `json:"pid,omitempty"`
	Root        string  `json:"root"`
	Modules     int     `json:"modules"`
	Files       int     `json:"files"`
	WarmSeconds float64 `json:"warm_seconds"`
	// KritVersion is the daemon binary's compile-time version
	// string (e.g. "v0.42.0", "dev").
	KritVersion string `json:"krit_version,omitempty"`
	// BinaryHash is the SHA-256 of the daemon's running krit
	// binary. Clients with a different binary hash should restart
	// the daemon to avoid stale-protocol-or-rule-set drift.
	BinaryHash string `json:"binary_hash,omitempty"`
	// HasLibraryFacts reports whether the daemon's WorkspaceState
	// holds a cached *librarymodel.Facts. Useful for clients that
	// want to confirm cross-file warm state is populated before
	// running cross-file rules.
	HasLibraryFacts bool `json:"has_library_facts,omitempty"`
	// HasCodeIndex reports the same for *scanner.CodeIndex.
	HasCodeIndex bool `json:"has_code_index,omitempty"`
	// DirtyFiles is how many paths the filesystem watcher has reported since
	// the last analyze-project call. Unlike that call's own DirtyFiles stat it
	// does not drain the set, so a client can wait for an edit to be seen
	// without disturbing the daemon. Absent (zero) from older daemons.
	DirtyFiles int `json:"dirty_files,omitempty"`
}

// AnalyzeBufferArgs carries an in-memory file body for single-buffer
// per-file rule dispatch. The daemon parses the buffer (or reuses a
// cached parse when content is identical) and runs the same per-file
// rule pass the LSP / MCP single-file paths use.
type AnalyzeBufferArgs struct {
	// Path is the filesystem path the buffer represents. Used as the
	// cache key and as the file label in findings. Empty paths default
	// to "input.kt".
	Path string `json:"path"`
	// Content is the buffer body. UTF-8 Kotlin source.
	Content string `json:"content"`
}

// AnalyzeBufferResult carries the per-file findings for an
// analyze-buffer call. Findings is the canonical JSON form of
// scanner.FindingColumns so the wire shape matches `krit -f json`
// output. CacheHit is true when the daemon's WorkspaceState served
// this buffer from a prior parse.
type AnalyzeBufferResult struct {
	Findings json.RawMessage `json:"findings"`
	CacheHit bool            `json:"cache_hit"`
	// FixLevels maps the rule ID of each finding that carries an autofix
	// to the rule's fix level ("cosmetic", "idiomatic", "semantic"): the
	// value `krit -f json` reports as fixLevel, which the columnar
	// findings don't carry. Daemons that predate the field leave it out.
	FixLevels map[string]string `json:"fix_levels,omitempty"`
}

// AnalyzeBuffersArgs is the batched form of AnalyzeBufferArgs. The
// daemon processes Buffers in order and returns one result per buffer.
// Clients with N staged files trade N dial+RTT cycles for one.
type AnalyzeBuffersArgs struct {
	Buffers []AnalyzeBufferArgs `json:"buffers"`
}

// AnalyzeBuffersResult mirrors AnalyzeBuffersArgs: one result per
// input buffer in matching order. A buffer-level error (e.g. parse
// failure) populates Error and leaves Findings empty for that entry,
// so the caller still gets dispositive results for the rest of the
// batch instead of one bad file failing the whole call.
type AnalyzeBuffersResult struct {
	Results []AnalyzeBufferEntry `json:"results"`
	// Rules lists the IDs of the rules the buffer analysis evaluates:
	// the per-file rules active under the project config. Project-scope
	// rules (cross-file, module, Android, Gradle) are not run on buffers,
	// so a client merging buffer results into a project scan keeps the
	// project scan's findings for any rule not listed here. Daemons that
	// predate this field leave it empty.
	Rules []string `json:"rules,omitempty"`
}

// AnalyzeBufferEntry is one slot in AnalyzeBuffersResult.Results.
type AnalyzeBufferEntry struct {
	Findings json.RawMessage `json:"findings,omitempty"`
	CacheHit bool            `json:"cache_hit"`
	Error    string          `json:"error,omitempty"`
	// FixLevels is AnalyzeBufferResult.FixLevels for this buffer.
	FixLevels map[string]string `json:"fix_levels,omitempty"`
}

// AnalyzeProjectArgs drives the analyze-project verb. The verb runs
// the same whole-project scan pipeline as `krit -f json` against the
// daemon's resident parse cache (and, in future commits, resident
// resolver and oracle), so the JSON shape returned in
// AnalyzeProjectResult.Findings matches the CLI output byte-for-byte
// modulo timing fields.
//
// Empty fields take daemon defaults; fields mirror the most useful
// CLI flags one-to-one so client wrappers can translate flag-by-flag.
type AnalyzeProjectArgs struct {
	// Paths is the explicit scan target. Empty means "use the
	// daemon's --root".
	Paths []string `json:"paths,omitempty"`
	// Cwd is the caller's absolute working directory. Relative Paths
	// (and every other caller-relative argument) resolve against it,
	// and findings are reported in the caller's spelling, exactly as an
	// in-process run from that directory would. Empty keeps the
	// daemon's own working directory.
	Cwd string `json:"cwd,omitempty"`
	// Format is the output format. Empty defaults to "json".
	Format  string `json:"format,omitempty"`
	Verbose bool   `json:"verbose,omitempty"`
	// BaselinePath, when non-empty, points at a baseline file used
	// to suppress known findings.
	BaselinePath string `json:"baseline,omitempty"`
	// DiffRef, when non-empty, restricts findings to files changed
	// since the given git ref.
	DiffRef string `json:"diff,omitempty"`
	// MinConfidence drops findings below the threshold from output.
	MinConfidence float64 `json:"min_confidence,omitempty"`
	// WarningsAsErrors promotes warning-severity findings to errors
	// before format dispatch.
	WarningsAsErrors bool `json:"warnings_as_errors,omitempty"`
	// IncludeGenerated retains files under */generated/* during parse.
	IncludeGenerated bool `json:"include_generated,omitempty"`
	// AllRules opts into experimental rules in addition to the
	// default core set.
	AllRules bool `json:"all_rules,omitempty"`
	// Experimental enables experimental flags whose default-off behavior
	// the daemon would otherwise suppress.
	Experimental bool `json:"experimental,omitempty"`
	// Strict enables the strict preset: rules whose effective Noisiness
	// is NoisinessNoisy are excluded unless explicitly named in
	// EnableRules.
	Strict bool `json:"strict,omitempty"`
	// EnableRules / DisableRules are comma-separated rule-id lists.
	EnableRules  string `json:"enable_rules,omitempty"`
	DisableRules string `json:"disable_rules,omitempty"`
	// CustomRuleJars are Kotlin custom-rule plugin jars loaded by the
	// resident krit-fir daemon.
	CustomRuleJars []string `json:"custom_rule_jars,omitempty"`
	// InputTypesPath mirrors --input-types: an absolute path to a
	// prebuilt oracle JSON dump. When non-empty, the daemon bypasses
	// its resident OracleDaemon for this call and loads the dump
	// directly. The path is read by the daemon process, so callers
	// must hand the daemon a path it can open (the CLI resolves to
	// absolute before forwarding).
	InputTypesPath string `json:"input_types_path,omitempty"`
	// RequireWarm, when true, makes the verb fail fast (with a typed
	// error) instead of paying cold-warm cost. Clients that want a
	// hard SLA set this — useful for IDE workflows that can show a
	// "warming up" indicator instead of blocking on the first call.
	RequireWarm bool `json:"require_warm,omitempty"`
	// ClientBinaryHash is the SHA-256 of the calling CLI's krit
	// binary. When non-empty and the daemon's hash is non-empty, the
	// daemon refuses the request when they differ — prevents a
	// freshly-installed CLI from talking to a stale daemon. Empty
	// disables the handshake (back-compat for clients that don't
	// know their hash).
	ClientBinaryHash string `json:"client_binary_hash,omitempty"`
	// ShowPerf mirrors --perf: when true the daemon wires a
	// perf.Tracker into the pipeline so OutputPhase emits the
	// hierarchical timing tree in the JSON header (under
	// "performance"). PerfRules + ProfileDispatch ride on top of
	// this flag — both require ShowPerf to be true.
	ShowPerf bool `json:"show_perf,omitempty"`
	// PerfRules mirrors --perf-rules: when true (and ShowPerf is
	// true) the daemon also returns the per-rule execution-stat
	// ranking. Requires the dispatcher to record per-rule timings,
	// which the tracker arms automatically when active.
	PerfRules bool `json:"perf_rules,omitempty"`
	// NoCache mirrors --no-cache: when true the daemon serves the
	// request without consulting any on-disk cache (incremental
	// AnalysisCache, parse cache, findings bundle, cross-file/
	// findings/type-index disk shards) and without persisting back
	// to those caches. It also neither reads nor writes the resident
	// analysis state (type facts, resolver, code index, library facts,
	// resident bundles), which an earlier request may have built from a
	// stale tree; only the resident parsed trees stay, which
	// NoParseCache drops (#1947). A daemon that honours that confirms it
	// in AnalyzeProjectStats.ResidentStateBypassed; one that predates it
	// reuses its resident state, and the CLI then falls back to an
	// in-process scan. This flag is per-call: the next analyze-project
	// call without NoCache resumes normal cache behavior.
	NoCache bool `json:"no_cache,omitempty"`
	// NoParseCache mirrors --no-parse-cache: the request parses every
	// Kotlin and Java file it does not replay from the findings or
	// analysis cache (without NoCache the findings bundle still replays,
	// as in-process). It neither reads nor writes the
	// daemon's parse cache, nor its resident parsed trees (which are
	// filled from that cache), so a stale parse-cache entry cannot reach
	// it. Both stay as they are for later requests. A daemon that
	// honours the flag confirms it in AnalyzeProjectStats.
	// ParseCacheBypassed; one that predates it ignores the field, and the
	// CLI then falls back to an in-process scan.
	NoParseCache bool `json:"no_parse_cache,omitempty"`
	// ProfileDispatch mirrors --profile-dispatch: when true the
	// daemon arms DispatchPhase's per-file timing fan-out and emits
	// the resulting FileTiming slice plus the dispatch wall in
	// AnalyzeProjectResult.DispatchProfile, so the CLI can render
	// the same distribution table as the in-process path.
	ProfileDispatch bool `json:"profile_dispatch,omitempty"`
	// CPUProfilePath, when non-empty, asks the daemon to wrap the
	// analyze-project call in a runtime/pprof CPU profile and write
	// the resulting profile to this path on the daemon's filesystem.
	// The CLI sends an absolute path so the daemon can write next to
	// the calling user's working directory regardless of where the
	// daemon was launched from. Profiling failures are surfaced via
	// AnalyzeProjectStats.ProfileWarnings without failing the verb.
	CPUProfilePath string `json:"cpu_profile_path,omitempty"`
	// MemProfilePath mirrors CPUProfilePath for the heap profile.
	// Captured immediately after the dispatch + crossfile work
	// completes (and after a runtime.GC) so the heap reflects the
	// run's peak.
	MemProfilePath string `json:"mem_profile_path,omitempty"`
	// BasePath mirrors --base-path: empty means the daemon falls
	// back to the first scan path (matching CLI semantics). The
	// value participates in baseline ID generation when
	// CreateBaseline is set.
	BasePath string `json:"base_path,omitempty"`
	// AbsolutePaths mirrors --absolute-paths: report finding paths as absolute.
	AbsolutePaths bool `json:"absolute_paths,omitempty"`
	// CreateBaseline, when true, signals the daemon to compute
	// baseline IDs from the final findings and return them via
	// AnalyzeProjectStats.BaselineIDs. The CLI writes the XML
	// baseline file locally so the daemon never touches user
	// files. The findings JSON is still produced (and ignored by
	// the CLI) to keep the streaming envelope unchanged.
	CreateBaseline bool `json:"create_baseline,omitempty"`
	// DryRun, when true, runs the pipeline's fixup phase in
	// count-only mode and reports the fixable-file list and
	// strip/fixable counts via AnalyzeProjectStats.DryRun*. No
	// files are touched. Pairs with FixLevel to cap which fix
	// levels are counted.
	DryRun bool `json:"dry_run,omitempty"`
	// FixLevel caps the fix levels considered by the dry-run
	// count: "cosmetic", "idiomatic", or "semantic". Empty means
	// no cap (matches FixupPhase MaxFixLevel == 0).
	FixLevel string `json:"fix_level,omitempty"`
	// IncludeColumns, when true, asks the daemon to serialize the
	// post-pipeline scanner.FindingColumns into the response under
	// the optional "columns" segment. Used by CLI flows that need to
	// post-process column-oriented findings (--rule-audit,
	// --baseline-audit, --delta) — the daemon ships columns alongside
	// the normal findings JSON and the CLI runs the audit / delta
	// filter locally. Empty/false keeps the response envelope on the
	// existing {findings,stats[,dispatch_profile]} shape so common
	// scans stay byte-identical.
	IncludeColumns bool `json:"include_columns,omitempty"`
	// OracleBackend mirrors --oracle-backend. Only "fir" (or empty)
	// is accepted; any other value, including the removed "kaa",
	// triggers a typed error response so a stale selection is
	// reported rather than silently ignored.
	OracleBackend string `json:"oracle_backend,omitempty"`
	// Fir mirrors --fir (after --no-fir): run the FIR checker pass and
	// apply its authoritative verdict, like an in-process scan does.
	Fir bool `json:"fir,omitempty"`
	// NoFir explicitly opts a daemon scan out of the default FIR pass.
	NoFir bool `json:"no_fir,omitempty"`
	// NoTypeOracle mirrors --no-type-oracle: the request runs without any
	// JVM type oracle (no krit-fir oracle daemon is started or
	// consulted) even though the resident daemon may hold one warm for other
	// requests. Findings caches are keyed apart from oracle-backed runs.
	NoTypeOracle bool `json:"no_type_oracle,omitempty"`
	// NoCacheOracle mirrors --no-cache-oracle: the oracle computes its
	// facts afresh for this request. NoCache implies it.
	NoCacheOracle bool   `json:"no_cache_oracle,omitempty"`
	GradleModel   string `json:"gradle_model,omitempty"`
	NoGradleModel bool   `json:"no_gradle_model,omitempty"`
	// FirPreflightPassed means the CLI checked the FIR requirements and
	// supplied the resolved OracleClasspath for this request.
	FirPreflightPassed bool `json:"fir_preflight_passed,omitempty"`
	// OracleClasspath is the caller-resolved model, config, and environment classpath.
	OracleClasspath  []string `json:"oracle_classpath,omitempty"`
	OracleSourceDirs []string `json:"oracle_source_dirs,omitempty"`
	// OracleGeneratedSourceDirs is null when unknown and [] when the model
	// lists none; krit-fir treats the two differently (#1998).
	OracleGeneratedSourceDirs []string `json:"oracle_generated_source_dirs"`
	OracleJvmTarget           string   `json:"oracle_jvm_target,omitempty"`
	// OracleKotlin is the caller-resolved effective Kotlin compiler settings of
	// the Gradle model; part of the daemon's analysis and cache identity.
	OracleKotlin gradlemodel.KotlinSettings `json:"oracle_kotlin,omitzero"`
	// NoFirDaemon mirrors --no-fir-daemon: run the FIR checkers one-shot
	// instead of through the persistent krit-fir daemon.
	NoFirDaemon bool `json:"no_fir_daemon,omitempty"`
	// StreamVerbose asks the daemon to send Verbose output as stream
	// frames while the scan runs. Text it cannot stream still arrives in
	// AnalyzeProjectResult.VerboseOutput, and a daemon that predates the
	// field returns all of it there.
	StreamVerbose bool `json:"stream_verbose,omitempty"`
}

// AnalyzeProjectResult is the response payload. Findings is the raw
// bytes the OutputPhase formatter wrote, so callers can
// `json.Unmarshal(res.Findings, &theirSchema)` with no shape change
// from `krit -f json`.
type AnalyzeProjectResult struct {
	Findings      json.RawMessage     `json:"findings"`
	Stats         AnalyzeProjectStats `json:"stats"`
	VerboseOutput string              `json:"verbose_output,omitempty"`
	// DispatchProfile is populated only when AnalyzeProjectArgs
	// .ProfileDispatch is true. Empty otherwise so the response
	// envelope keeps the {findings,stats} shape the fast-scan
	// response decoder is keyed on (see ScanAnalyzeProjectResponse).
	DispatchProfile *DispatchProfile `json:"dispatch_profile,omitempty"`
	// Columns carries the post-pipeline FindingColumns JSON payload
	// when AnalyzeProjectArgs.IncludeColumns is true. The raw bytes
	// are the output of scanner.FindingColumns.MarshalJSON; CLI
	// callers feed them into json.Unmarshal on a *FindingColumns
	// before handing the columns to RunRuleAuditColumns /
	// RunBaselineAuditColumns / filterColumnsNewSince. Nil/absent
	// keeps the response on the original wire shape so non-audit /
	// non-delta scans hit the fast-scan response decoder's
	// {findings,stats[,dispatch_profile]} path.
	Columns json.RawMessage `json:"columns,omitempty"`
}

// FirDegradedStats mirrors output.FirDegraded on the wire.
type FirDegradedStats struct {
	Reason        string   `json:"reason"`
	FallbackRules []string `json:"fallback_rules,omitempty"`
}

// DispatchProfile carries the per-file dispatch timing fan-out the
// CLI's reportDispatchProfile renders into the stderr distribution
// table. WallMs is the dispatch wall the CLI uses to compute the
// parallelism ratio; Workers is the worker count DispatchPhase ran
// with so the CLI can label "ceiling N" without re-deriving from its
// own --jobs flag.
type DispatchProfile struct {
	WallMs  int64        `json:"wall_ms"`
	Workers int          `json:"workers"`
	Timings []FileTiming `json:"timings"`
}

// FileTiming mirrors pipeline.FileTiming on the wire so daemon
// clients can read per-file dispatch timings without depending on
// internal/pipeline.
type FileTiming struct {
	Path     string `json:"path"`
	Size     int    `json:"size"`
	QueueMs  int64  `json:"queue_ms"`
	RunMs    int64  `json:"run_ms"`
	LockMs   int64  `json:"lock_ms"`
	AggMs    int64  `json:"agg_ms"`
	TotalMs  int64  `json:"total_ms"`
	Findings int    `json:"findings"`
}

// AnalyzeProjectStats reports per-call observability data — useful
// for clients that want to log warm-vs-cold cadence, or for tests
// asserting that the dirty-set behaves as expected after a single-
// file change.
type AnalyzeProjectStats struct {
	FilesScanned    int     `json:"files_scanned"`
	FindingsCount   int     `json:"findings_count"`
	WallSeconds     float64 `json:"wall_seconds"`
	CodeIndexHit    bool    `json:"code_index_hit"`
	LibraryFactsHit bool    `json:"library_facts_hit"`
	// ResolverHit reports whether the resident type-resolver slot was
	// consulted and served (cached pointer reused). Mirrors
	// CodeIndexHit semantics — true means the slot was populated when
	// the verb ran; the run may have rebuilt mid-verb on fingerprint
	// mismatch.
	ResolverHit bool `json:"resolver_hit"`
	// DirtyFiles is the count of files Touched in WorkspaceState
	// since the last analyze-project call (drained at the start of
	// this call). Useful for clients that want to show "N files
	// changed since last scan" UX.
	DirtyFiles int `json:"dirty_files"`
	// Cold is true on the first analyze-project call after daemon
	// startup; subsequent calls report false.
	Cold bool `json:"cold"`
	// ParseHits and ParseMisses are the per-call delta against the
	// resident parse cache (combined Kotlin + Java). Both stay 0 when
	// no parse cache is attached.
	ParseHits   int64 `json:"parse_hits"`
	ParseMisses int64 `json:"parse_misses"`
	// ParseCacheBypassed confirms that the daemon served a NoParseCache
	// request without its parse cache or resident parsed trees. Daemons
	// that predate AnalyzeProjectArgs.NoParseCache leave it false.
	ParseCacheBypassed bool `json:"parse_cache_bypassed,omitempty"`
	// ResidentStateBypassed confirms that the daemon served a NoCache
	// request without its resident analysis state. Daemons that predate
	// it leave it false (#1947).
	ResidentStateBypassed bool `json:"resident_state_bypassed,omitempty"`
	// FindingsBundleHit is true when the whole-run findings cache
	// served the result without redoing dispatch or cross-file work.
	// A true value means the call replayed a prior identical-input
	// run. A body-only edit is never a hit: the edited file is
	// re-dispatched through the delta path.
	FindingsBundleHit bool `json:"findings_bundle_hit"`
	// PhaseTimingsMs is the per-phase wall-time breakdown for this
	// call. Phases skipped on a findings-bundle hit (dispatch,
	// crossfile, android) report 0. Useful for diagnosing which phase
	// dominates a slow warm call without a full pprof capture.
	PhaseTimingsMs PhaseTimingsMs `json:"phase_timings_ms"`
	// ProfileWarnings carries non-fatal CPU/mem profile errors from
	// the daemon (failed os.Create, pprof start error, etc.). Populated
	// only when CPU/MemProfilePath is set on the request and the
	// daemon-side capture failed; an empty slice means either profiling
	// wasn't requested or it succeeded. Surfacing as warnings keeps the
	// scan result intact even when diagnostic capture fails.
	ProfileWarnings []string `json:"profile_warnings,omitempty"`
	// FirDegraded is set when the FIR checker failed during this scan and
	// the findings fell back to the Go rules. The CLI warns on it and
	// enforces --fail-on-degraded.
	FirDegraded *FirDegradedStats `json:"fir_degraded,omitempty"`
	// FirCoverage is the FIR pass's coverage when it ran. The CLI prints the
	// coverage summary from it and enforces --min-fir-coverage.
	FirCoverage *output.FirCoverage `json:"fir_coverage,omitempty"`
	// BaselineIDs is populated only when AnalyzeProjectArgs.CreateBaseline
	// is true. The slice is sorted and deduplicated so the CLI can
	// hand it directly to scanner.WriteBaselineIDsXML (no further
	// post-processing) and produce a byte-identical XML to the
	// in-process WriteBaselineColumns path.
	BaselineIDs []string `json:"baseline_ids,omitempty"`
	// DryRunFiles is populated only when AnalyzeProjectArgs.DryRun
	// is true. The slice is sorted and lists every file that has at
	// least one available text fix after the FixLevel cap is
	// applied. Mirrors what runFixup → printDryRunFixResult would
	// emit to stdout in-process so the CLI can replay it line by
	// line.
	DryRunFiles []string `json:"dry_run_files,omitempty"`
	// DryRunFixableCount mirrors FixupResult.FixableCount when
	// DryRun is true: count of rows that still carry a text fix
	// after the FixLevel cap is applied. Zero when DryRun is false.
	DryRunFixableCount int `json:"dry_run_fixable_count,omitempty"`
	// DryRunStrippedByLevel mirrors FixupResult.StrippedByLevel
	// when DryRun is true: count of text fixes dropped because their
	// rule's level exceeded the FixLevel cap. Zero when DryRun is
	// false or when FixLevel is empty.
	DryRunStrippedByLevel int `json:"dry_run_stripped_by_level,omitempty"`
}

// PhaseTimingsMs mirrors pipeline.PhaseTimingsMs on the wire so
// daemon clients can introspect per-phase cost without a separate
// fetch. All values are wall-clock milliseconds.
type PhaseTimingsMs struct {
	Parse     int64 `json:"parse"`
	Index     int64 `json:"index"`
	Dispatch  int64 `json:"dispatch"`
	CrossFile int64 `json:"crossfile"`
	Android   int64 `json:"android"`
	Fixup     int64 `json:"fixup"`
	Output    int64 `json:"output"`
}

// MetaResult is the response payload shared by the read-only meta
// verbs (list-rules, list-experiments, validate-config,
// oracle-filter-fingerprint). The daemon captures the formatted bytes
// the in-process flag handlers would have written and the exit code
// they would have returned; the CLI replays them against its own
// stdout/stderr + exit so daemon-routed and in-process invocations
// remain byte-equivalent.
type MetaResult struct {
	Stdout   []byte `json:"stdout,omitempty"`
	Stderr   []byte `json:"stderr,omitempty"`
	ExitCode int    `json:"exit_code"`
}

// ListRulesArgs mirrors the --list-rules flag knobs. CustomRuleJars is
// intentionally omitted: the daemon-compatibility gate already keeps
// callers with --custom-rule-jars on the in-process path because plugin
// rule discovery requires the krit-fir JVM.
type ListRulesArgs struct {
	// Verbose mirrors -v: include fix levels, precision, maturity,
	// description.
	Verbose bool `json:"verbose,omitempty"`
	// Maturity filters by lifecycle (stable, experimental, deprecated).
	// Empty means no filter.
	Maturity string `json:"maturity,omitempty"`
	// TaxonomyID filters by --cwe (CWE / OWASP / SEI-CERT / MITRE).
	TaxonomyID string `json:"taxonomy,omitempty"`
	// Format is "json" for the --list-rules --format json document;
	// empty means the text table.
	Format string `json:"format,omitempty"`
}

// ListExperimentsArgs mirrors the --list-experiments flag knobs.
type ListExperimentsArgs struct {
	// Format is the output format ("json" or "plain"). Empty defaults
	// to "json" matching the CLI's default.
	Format string `json:"format,omitempty"`
}

// ValidateConfigArgs is the validate-config payload. The daemon uses
// its resident config (loaded from --root); the CLI may pass an
// explicit path via ConfigPath to override.
type ValidateConfigArgs struct {
	// ConfigPath, when non-empty, is the absolute path of the
	// krit.yml the daemon should validate. Empty means the daemon
	// uses its already-loaded resident config.
	ConfigPath string `json:"config_path,omitempty"`
}

// OracleFilterFingerprintArgs drives the oracle-filter-fingerprint
// verb. Paths is the explicit scan target; empty falls back to the
// daemon's --root. AllRules toggles the rule-set label between
// "default" and "all-rules" and broadens activeRules. Cwd is the
// caller's absolute working directory, against which relative Paths
// resolve; empty keeps the daemon's own.
type OracleFilterFingerprintArgs struct {
	Paths    []string `json:"paths,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	AllRules bool     `json:"all_rules,omitempty"`
}

// DumpTypesArgs drives the dump-types verb (CLI's --output-types). The
// daemon locates krit-fir.jar, invokes the JVM (honouring
// NoCacheOracle to bypass the incremental cache), and writes the
// resulting oracle JSON dump to OutputPath. No rules are loaded or
// fired. Paths is the explicit scan target; empty falls back to the
// daemon's --root. Cwd is the caller's absolute working directory,
// against which relative Paths resolve; empty keeps the daemon's own.
// OutputPath must be absolute so the dump lands where the caller asked
// even when Cwd is not sent; the CLI absolutizes before forwarding.
type DumpTypesArgs struct {
	Paths         []string `json:"paths,omitempty"`
	Cwd           string   `json:"cwd,omitempty"`
	OutputPath    string   `json:"output_path"`
	NoCacheOracle bool     `json:"no_cache_oracle,omitempty"`
	Verbose       bool     `json:"verbose,omitempty"`
	// The caller-resolved oracle compile context, as on AnalyzeProjectArgs,
	// so the dump compiles against the same classpath as a scan.
	OracleClasspath  []string                   `json:"oracle_classpath,omitempty"`
	OracleSourceDirs []string                   `json:"oracle_source_dirs,omitempty"`
	OracleJvmTarget  string                     `json:"oracle_jvm_target,omitempty"`
	OracleKotlin     gradlemodel.KotlinSettings `json:"oracle_kotlin,omitzero"`
	// NoFirDaemon mirrors --no-fir-daemon: cache misses run one-shot.
	NoFirDaemon bool `json:"no_fir_daemon,omitempty"`
}
