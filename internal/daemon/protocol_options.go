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
