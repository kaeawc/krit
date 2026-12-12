package daemon

// The analyze-project request groups each feature's flags into one small
// struct embedded in AnalyzeProjectArgs (#2198). A new flag of that feature
// adds a field here, which the CLI fills from its own flag group and the
// daemon reads where it uses it, instead of extending the shared request,
// runner-state and serve field lists. Embedding keeps every field top-level
// in the JSON, so the wire shape is unchanged.

// CacheOptions are the cache-bypass flags of an analyze-project request.
type CacheOptions struct {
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
}

// ProfileOptions are the timing and profiling flags of an analyze-project
// request.
type ProfileOptions struct {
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
}

// FixOptions are the fix flags of an analyze-project request.
type FixOptions struct {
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
}

// ReportOptions are the flags of an analyze-project request that shape
// which findings are reported and how their paths are spelled.
type ReportOptions struct {
	// MinConfidence drops findings below the threshold from output.
	MinConfidence float64 `json:"min_confidence,omitempty"`
	// WarningsAsErrors promotes warning-severity findings to errors
	// before format dispatch.
	WarningsAsErrors bool `json:"warnings_as_errors,omitempty"`
	// BasePath mirrors --base-path: empty means the daemon falls
	// back to the first scan path (matching CLI semantics). The
	// value participates in baseline ID generation when
	// CreateBaseline is set.
	BasePath string `json:"base_path,omitempty"`
	// AbsolutePaths mirrors --absolute-paths: report finding paths as absolute.
	AbsolutePaths bool `json:"absolute_paths,omitempty"`
}

// FIROptions are the FIR checker pass flags of an analyze-project request.
type FIROptions struct {
	// Fir mirrors --fir (after --no-fir): run the FIR checker pass and
	// apply its authoritative verdict, like an in-process scan does.
	Fir bool `json:"fir,omitempty"`
	// NoFir explicitly opts a daemon scan out of the default FIR pass.
	NoFir bool `json:"no_fir,omitempty"`
	// NoFirDaemon mirrors --no-fir-daemon: run the FIR checkers one-shot
	// instead of through the persistent krit-fir daemon.
	NoFirDaemon bool `json:"no_fir_daemon,omitempty"`
	// CustomRuleJars are Kotlin custom-rule plugin jars loaded by the
	// resident krit-fir daemon.
	CustomRuleJars []string `json:"custom_rule_jars,omitempty"`
}

// OracleOptions are the type-oracle flags of an analyze-project request.
type OracleOptions struct {
	// InputTypesPath mirrors --input-types: an absolute path to a
	// prebuilt oracle JSON dump. When non-empty, the daemon bypasses
	// its resident OracleDaemon for this call and loads the dump
	// directly. The path is read by the daemon process, so callers
	// must hand the daemon a path it can open (the CLI resolves to
	// absolute before forwarding).
	InputTypesPath string `json:"input_types_path,omitempty"`
	// OracleBackend mirrors --oracle-backend. Only "fir" (or empty)
	// is accepted; any other value, including the removed "kaa",
	// triggers a typed error response so a stale selection is
	// reported rather than silently ignored.
	OracleBackend string `json:"oracle_backend,omitempty"`
	// NoTypeOracle mirrors --no-type-oracle: the request runs without any
	// JVM type oracle (no krit-fir oracle daemon is started or
	// consulted) even though the resident daemon may hold one warm for other
	// requests. Findings caches are keyed apart from oracle-backed runs.
	NoTypeOracle bool `json:"no_type_oracle,omitempty"`
	// NoCacheOracle mirrors --no-cache-oracle: the oracle computes its
	// facts afresh for this request. NoCache implies it.
	NoCacheOracle bool `json:"no_cache_oracle,omitempty"`
}

// RuleSelectionOptions are the flags of an analyze-project request that
// choose which rules run.
type RuleSelectionOptions struct {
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
}

// BaselineOptions are the baseline flags of an analyze-project request.
type BaselineOptions struct {
	// BaselinePath, when non-empty, points at a baseline file used
	// to suppress known findings.
	BaselinePath string `json:"baseline,omitempty"`
	// CreateBaseline, when true, signals the daemon to compute
	// baseline IDs from the final findings and return them via
	// AnalyzeProjectStats.BaselineIDs. The CLI writes the XML
	// baseline file locally so the daemon never touches user
	// files. The findings JSON is still produced (and ignored by
	// the CLI) to keep the streaming envelope unchanged.
	CreateBaseline bool `json:"create_baseline,omitempty"`
}

// ModelOptions are the build-model flags of an analyze-project request.
type ModelOptions struct {
	// GradleModel mirrors --gradle-model: read the exported Gradle model
	// from this directory.
	GradleModel string `json:"gradle_model,omitempty"`
	// NoGradleModel mirrors --no-gradle-model: skip automatic Gradle model
	// discovery.
	NoGradleModel bool `json:"no_gradle_model,omitempty"`
}
