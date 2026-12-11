package pipeline

import (
	"io"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// PhaseTimings accumulates wall-clock durations for each phase. A zero
// PhaseTimings is valid; fields only populate for phases that actually
// ran. Consumers read the durations to emit --perf summaries.
type PhaseTimings struct {
	Parse     time.Duration
	Index     time.Duration
	Dispatch  time.Duration
	CrossFile time.Duration
	Fixup     time.Duration
	Output    time.Duration
}

// ParseInput is the entry value for the Parse phase.
type ParseInput struct {
	// Config is the loaded krit.yml / .krit.yml (or the default config).
	Config *config.Config
	// Paths are the CLI arguments: files or directories to analyse.
	Paths []string
	// Excludes are glob patterns pulled from Config that Parse honours
	// when walking directories.
	Excludes []string
	// ActiveRules declares which rules are enabled for this run. Parse
	// inspects the union of Needs bits to decide whether to collect
	// Java sources (NeedsCrossFile) or skip file-size-based LPT sort
	// (no heavy per-file rules).
	ActiveRules []*api.Rule
	// IncludeGenerated, when true, retains files under /generated/.
	IncludeGenerated bool
	// GeneratedSourceDirs are Gradle-model source roots that must receive the
	// same generated-file treatment as conventional /generated/ paths.
	GeneratedSourceDirs []string
	// IncludeGeneratedAllowlist is a list of path substrings that select
	// known-safe generated source directories (Hilt, KSP, Kapt,
	// ViewBinding, DataBinding, BuildConfig). When IncludeGenerated is
	// false, files whose path contains "/generated/" AND any one of these
	// substrings are KEPT in the parse result and have File.Generated set
	// to true. The resolver indexes them so cross-file references into
	// generated code resolve, but rules that opt out via File.Generated
	// will not run on them.
	//
	// A nil allowlist preserves the historical behavior: when
	// IncludeGenerated is false, every file under "/generated/" is
	// dropped. Use DefaultKnownSafeGenerators() for a sensible default.
	//
	// Note: the file collector prunes "build/" at walk time via
	// fileignore.DefaultPrunedDir, so allowlist substrings under build/
	// (the typical Gradle layout) only take effect when the caller
	// supplies KotlinPaths directly or otherwise places generated output
	// outside build/. Integration with the walker's prune list is a
	// follow-up for the broader Phase 3 effort.
	IncludeGeneratedAllowlist []string
	// KotlinPaths, when non-nil, short-circuits CollectKotlinFiles and
	// uses the supplied paths directly. Main already collects paths
	// early (for cache lookups and empty-project detection) and passes
	// them in so the phase doesn't walk the tree twice.
	KotlinPaths []string
	// JavaPaths, when non-nil, short-circuits CollectJavaFiles for runs
	// that need Java before dispatch. Main can pass the same list it used
	// for incremental cache lookup so Java source collection stays
	// consistent across parse and cache phases.
	JavaPaths []string
	// Workers overrides ParsePhase.Workers. Zero falls through to
	// ParsePhase.Workers which itself defaults to sysres.CPUs().
	// Main plugs its phaseWorkerCount("parse", ...) result here.
	Workers int
	// SkipJavaCollection, when true, suppresses the NeedsCrossFile-driven
	// Java collect/parse step. CLI callers keep Java collection in a
	// later phase scope so the "javaIndexing" perf label stays nested
	// under "crossFileAnalysis" as before.
	SkipJavaCollection bool
	// Reporter routes verbose progress and warning lines emitted from
	// the phase. Nil means silent. cmd/ packages construct a Reporter
	// with diag.NewStderr; tests substitute a buffer-backed Reporter.
	Reporter *diag.Reporter
	// Tracker, when non-nil, wraps expensive sub-phases with
	// Tracker.Serial(name). Zero value (nil interface) means no tracking.
	Tracker perf.Tracker
	// ParseCache, when non-nil, is consulted during the Kotlin parse
	// loop to skip tree-sitter on files whose SHA-256 matches a
	// previously-cached FlatTree. Misses trigger a normal parse and a
	// cache write-back. Nil disables the cache entirely.
	ParseCache *scanner.ParseCache
	// ResidentFiles, when non-nil, is checked by path before any disk
	// read. A hit skips the os.ReadFile + content-hash + parse-cache
	// lookup entirely — saving ~100µs/file at kotlin-corpus scale.
	// The watcher's Invalidate(path) hook is the correctness boundary;
	// callers wire this to a daemon-resident WorkspaceState.
	ResidentFiles ResidentFileCache
}

// ResidentFileCache is the optional fast-path the daemon hands the
// parse phase. Implementations are expected to be path-keyed and safe
// for concurrent use. The watcher invalidates entries on file events;
// the parse phase can trust the path-only lookup as long as the
// watcher is wired (the daemon's contract — CLI passes nil).
type ResidentFileCache interface {
	LookupParsedByPath(path string) (*scanner.File, bool)
	StoreParsed(path string, content []byte, file *scanner.File)
}

// logf forwards verbose progress lines to Reporter when set.
func (in ParseInput) logf(format string, args ...any) {
	in.Reporter.Verbosef(format, args...)
}

// trackSerial runs fn under a child Tracker named name when Tracker is
// non-nil; otherwise it just runs fn. Returns any error fn produced.
func (in ParseInput) trackSerial(name string, fn func() error) error {
	if in.Tracker == nil {
		return fn()
	}
	child := in.Tracker.Serial(name)
	err := fn()
	child.End()
	return err
}

// ParseResult is the output of Parse and the input of Index.
type ParseResult struct {
	// Config is carried forward unchanged for downstream phases.
	Config *config.Config
	// ActiveRules is carried forward unchanged.
	ActiveRules []*api.Rule
	// KotlinFiles are successfully parsed Kotlin sources, sorted by
	// content length descending for LPT scheduling.
	KotlinFiles []*scanner.File
	// KotlinPaths echoes the collected Kotlin file paths (either the
	// KotlinPaths input when supplied, or the internally collected
	// slice otherwise). Downstream callers need the raw path list for
	// incremental cache lookups.
	KotlinPaths []string
	// JavaFiles are Java sources collected when any active rule needs
	// cross-file analysis. Nil otherwise.
	JavaFiles []*scanner.File
	// Paths is the original input list, preserved for Output (base
	// path calculation for relative paths in reports).
	Paths []string
	// ParseErrors captures non-fatal read/parse failures. Parse still
	// returns a non-nil ParseResult so downstream phases can run on
	// the files that did parse.
	ParseErrors []error
	// Timings carries the cumulative phase timings so Output can emit
	// a --perf summary at the end.
	Timings PhaseTimings
	// PartialSources is set when the result lacks the content of some of
	// the run's source files: the findings cache let the run skip parsing
	// (paths without content) or parse only its cache misses. Content
	// fingerprints over it would cover only part of the source set, so the
	// findings bundle is neither loaded nor saved.
	PartialSources bool
	// ResolverOnlyFiles are cached sources a miss-only parse left unparsed
	// although a resolver rule is active (#1803): Path, Language and
	// Content only. The resolver indexes them from ResolverOnlyInfos, their
	// type-index cache entries, so it sees every file's declarations
	// without parsing them. Dispatch never sees them; the #1778 pass parses
	// the ones it re-analyzes.
	ResolverOnlyFiles []*scanner.File
	// ResolverOnlyInfos holds the type information of each
	// ResolverOnlyFiles path, loaded for its current content.
	ResolverOnlyInfos map[string]*typeinfer.FileTypeInfo
}

// SourceSet groups parsed source files by language while providing a unified
// view for pipeline steps whose behavior should be language-agnostic.
type SourceSet struct {
	Kotlin []*scanner.File
	Java   []*scanner.File
}

// All returns Kotlin and Java files in stable pipeline order.
func (s SourceSet) All() []*scanner.File {
	out := make([]*scanner.File, 0, len(s.Kotlin)+len(s.Java))
	out = append(out, s.Kotlin...)
	out = append(out, s.Java...)
	return out
}

// Paths returns file paths for every parsed source file.
func (s SourceSet) Paths() []string {
	all := s.All()
	if len(all) == 0 {
		return nil
	}
	paths := make([]string, 0, len(all))
	for _, f := range all {
		if f != nil {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// SourceSet returns the parsed Kotlin and Java source files.
func (r ParseResult) SourceSet() SourceSet {
	return SourceSet{Kotlin: r.KotlinFiles, Java: r.JavaFiles}
}

// SourceFiles returns all parsed source files.
func (r ParseResult) SourceFiles() []*scanner.File {
	return r.SourceSet().All()
}

// SourceFilePaths returns all parsed source file paths.
func (r ParseResult) SourceFilePaths() []string {
	return r.SourceSet().Paths()
}

// IndexResult is the output of Index and the input of Dispatch. It
// embeds ParseResult so callers can inspect the parse output from any
// later phase without chasing pointers.
type IndexResult struct {
	ParseResult
	// Resolver is the type resolver wired into rules that declare
	// NeedsResolver. Nil when no active rule needs it.
	Resolver typeinfer.TypeResolver
	// Oracle is the krit-fir-backed type oracle. Nil when
	// --no-type-oracle or no rule needs oracle data.
	Oracle *oracle.Oracle
	// OracleBlobHash returns the canonical facts hash for one source path.
	// Nil means no oracle was active for this run.
	OracleBlobHash func(string) string
	// Daemon is the optional long-lived krit-fir daemon handle
	// (populated when --daemon is set). Callers are responsible for
	// Close()-ing it at program exit.
	Daemon *oracle.Daemon
	// ResolverInvalidated holds the cached files the #1778 pass dropped
	// because a declaration they resolve through changed in another file
	// (invalidateResolverDependents). The bundle replay paths must
	// re-dispatch them rather than replay their prior findings.
	ResolverInvalidated map[string]bool
	// ResolverParsed holds the ResolverOnlyFiles the #1778 pass parsed
	// because it re-analyzes them; they are already in KotlinFiles and
	// JavaFiles, and the caller adds them to its own ParseResult.
	ResolverParsed SourceSet
	// CodeIndex is the cross-file symbol/reference index. Nil when
	// no active rule declares NeedsCrossFile.
	CodeIndex *scanner.CodeIndex
	// Thorough mirrors ProjectArgs.TargetedResolution and is forwarded
	// onto api.Context.AtThoroughDepth so rules can opt into stricter
	// helpers at --depth=thorough without consulting the runner.
	Thorough bool
	// Graph lists discovered Gradle modules. Always populated
	// (possibly empty).
	Graph *module.Graph
	// ModuleIndex is the per-module index of files/symbols for rules
	// that declare NeedsModuleIndex. Nil when no such rule is active.
	ModuleIndex *module.PerModuleIndex
	// AndroidProject is the detected Android project layout (manifest,
	// resources, gradle). Nil when no Android manifest is found or no
	// rule needs Android data.
	AndroidProject *android.Project
	// LibraryFacts is the project-wide library semantic model derived from
	// Gradle where available.
	LibraryFacts *librarymodel.Facts
	// LibraryScope answers api.Context.LibraryScopeFor, and LibraryScopeFP
	// fingerprints the Gradle model it reads. Both are zero when no active
	// rule reads it or the scan has no Gradle model.
	LibraryScope   func(path string) (api.LibraryScope, bool)
	LibraryScopeFP string
	// JavaSemanticFacts are optional javac-backed facts requested by Java
	// rules that need compiler-grade receiver/return/supertype evidence.
	JavaSemanticFacts *javafacts.Facts
	// Cache is the incremental analysis cache. Nil when --no-cache or
	// the cache file cannot be opened.
	Cache *cache.Cache
	// CacheResult holds the lookup result for the current paths.
	// CachedPaths lists files that hit the cache and can skip
	// per-file dispatch; CachedColumns holds the findings to be
	// re-merged into the final output.
	CacheResult *cache.Result
	// RuleHash is the hash of active rules + config used as the cache
	// key; carried so Fixup can update the cache with the same hash.
	RuleHash string
	// CacheFilePath is the resolved cache file location, empty when
	// caching is disabled.
	CacheFilePath string
	// CacheStats holds hit-rate / load-duration counters populated by
	// IndexPhase's cache load block. Nil when caching is disabled.
	CacheStats *cache.Stats
	// CacheBackgroundSave, when non-nil, runs the analysis-cache disk
	// write on the daemon's background-save worker. writeCacheBack
	// encodes an immutable snapshot synchronously (under the cache's
	// read lock) and hands only the byte-write to this hook, taking the
	// ~90 ms cacheSave disk I/O off the warm critical path. nil in CLI
	// mode (the write runs inline). Wired from
	// ProjectHostState.BackgroundSave.
	CacheBackgroundSave func(fn func())

	// Reporter routes verbose progress and warning lines from the
	// Dispatch and CrossFile phases. Nil means silent.
	Reporter *diag.Reporter
	// Tracker, when non-nil, wraps expensive sub-phases with
	// Tracker.Serial(name). Matches the pre-refactor perf label tree.
	Tracker perf.Tracker
	// Jobs is the CLI --jobs value used to derive worker counts in
	// DispatchPhase and CrossFilePhase. Zero falls back to DispatchPhase
	// / CrossFilePhase defaults.
	Jobs int
	// ProfileDispatch, when true, causes DispatchPhase to record per-file
	// timings for -profile-dispatch reporting. Result lands in
	// DispatchResult.FileTimings.
	ProfileDispatch bool
	// Version is the krit version string written into the cache on
	// write-back. Empty disables cache write-back (the caller keeps
	// ownership).
	Version string
	// CacheScanPaths is the scan-path list recorded on the cache before
	// Save. Zero-length leaves analysisCache.ScanPaths unchanged.
	CacheScanPaths []string
	// EmitPerFileStats, when true, makes DispatchPhase append
	// suppressionIndex / walkTraversal / ruleCallbacks / aggregateCollect
	// / aggregateFinalize / lineRules / suppressionFilter /
	// topDispatchRules entries onto the per-run ruleExecution tracker.
	EmitPerFileStats bool
	// SkipRuleTiming, when true, stops the dispatcher from timing each rule
	// call. Set when no perf output was requested; the timings feed only
	// --perf and --perf-rules.
	SkipRuleTiming bool
	// CrossFileParentTracker, when non-nil, is the "crossFileAnalysis"
	// parent tracker the CLI creates so IndexPhase and CrossFilePhase can
	// nest their children (indexing + rule execution) under the same
	// perf node. CrossFilePhase wraps its rule loop in a
	// "crossRuleExecution" Track under this parent.
	CrossFileParentTracker perf.Tracker
	// ModuleParentTracker, when non-nil, is the "moduleAwareAnalysis"
	// parent tracker used by IndexPhase (for pmi build) and
	// CrossFilePhase (moduleRuleExecution).
	ModuleParentTracker perf.Tracker
	// CrossFindingsCacheDir, when non-empty, enables the cross-rule
	// findings cache in CrossFilePhase. Cache miss runs cross-rules
	// normally and writes the result back; hit appends cached findings
	// to the run's collector and skips rule execution.
	CrossFindingsCacheDir string
	// CrossFindingsRootKey keys the cross-rule findings cache on the marked
	// root when it lives under another repo (crossFindingsRuleHash).
	CrossFindingsRootKey string
	// CrossFileCacheDir, when non-empty, enables the on-disk cross-file
	// CodeIndex cache used by CrossFilePhase.buildOrReuseCodeIndex when
	// in.CodeIndex is nil. Empty forces an uncached BuildIndex on every
	// rebuild. Mirrors the IndexInput field of the same name.
	CrossFileCacheDir string
	// CodeIndexCache, when non-nil, layers an in-memory CodeIndex slot
	// on top of the on-disk cache so a daemon avoids the disk-decode
	// pass on warm calls. Nil means no in-memory cache. *WorkspaceState
	// satisfies this interface.
	CodeIndexCache CodeIndexCache
	// JavaSourceIndexCache, when non-nil, lets CrossFilePhase consult a
	// daemon-resident *javafacts.SourceIndex slot before paying
	// SourceIndexForFiles' ~100 ms content-hash key build on every
	// warm call. The callback receives a build func and returns either
	// the cached slot (when the watcher's javaSourceVersion is still
	// current) or the build's result. *WorkspaceState's
	// JavaSourceIndex method satisfies this signature.
	JavaSourceIndexCache func(build func() *javafacts.SourceIndex) *javafacts.SourceIndex
	// WarmCrossFindings carries cross-rule findings loaded before
	// parsing on an all-files analysis-cache hit, OR the full bundle
	// findings when the early bundle preview confirmed a hit. The
	// WarmCrossFindingsAreBundle flag distinguishes the two sources:
	// only the preview-bundle case is safe for
	// runDispatchOrLoadBundle to short-circuit on.
	WarmCrossFindings *scanner.FindingColumns
	// WarmCrossFindingsAreBundle is true when WarmCrossFindings holds
	// the COMPLETE FindingColumns from a confirmed bundle hit (set by
	// previewPostParseBundleHit). False when WarmCrossFindings only
	// holds cross-file findings (set by canSkipRunProjectParse's
	// lexically-irrelevant fallback) — that case still requires the
	// dispatch + CrossFilePhase work to produce per-file findings.
	// Misreading this flag emits 0 findings on warm+ABI when the
	// lexically-irrelevant fallback fires for an analysis-cache-miss
	// edit.
	WarmCrossFindingsAreBundle bool
}

// XFileCache memoizes a single value of type T across RunProject
// calls, keyed by an opaque fingerprint string. A nil value disables
// caching; an empty fingerprint must also bypass the cache (callers
// rely on this to opt out without a type-side change). The host is
// responsible for invalidating its slot when underlying inputs
// change; mismatched fingerprints force build to fire.
type XFileCache[T any] func(fingerprint string, build func() T) T

// CodeIndexCache memoizes *scanner.CodeIndex across RunProject calls.
// The watcher's InvalidateCodeIndex call covers the daemon.
type CodeIndexCache = XFileCache[*scanner.CodeIndex]

// ResolverCache memoizes a typeinfer.TypeResolver across RunProject
// calls. Fingerprint must capture every input that affects resolver
// state: today the sorted (path, content-hash) pairs of every Kotlin
// file indexed. Mismatches force a fresh resolver — no stale entries
// from removed/renamed files leak across the boundary.
type ResolverCache = XFileCache[typeinfer.TypeResolver]

// AndroidProjectCache memoizes the detected *android.Project across
// RunProject calls. DetectProject walks the project tree for
// AndroidManifest.xml / build.gradle / src/main/res markers, which
// costs about a second on a large repo even when nothing changed. The
// watcher invalidates this slot whenever a build.gradle / version
// catalog changes (same hook as LibraryFactsCache), so a non-nil
// cached value is safe to reuse for the current run.
type AndroidProjectCache = XFileCache[*android.Project]

// FileTiming captures per-file dispatch timing recorded when
// IndexResult.ProfileDispatch is set.
type FileTiming struct {
	Path     string
	Size     int
	QueueMs  int64
	RunMs    int64
	LockMs   int64
	AggMs    int64
	TotalMs  int64
	Findings int
}

// DispatchResult is the output of Dispatch and the input of CrossFile.
// It adds the per-file findings (already filtered through each file's
// SuppressionIndex by the dispatcher) and the rule run statistics.
type DispatchResult struct {
	IndexResult
	// Findings are the per-file findings produced by the dispatcher,
	// already suppression-filtered.
	Findings scanner.FindingColumns
	// Stats captures per-rule CPU time, walk time, and any panics.
	Stats rules.RunStats
	// FileTimings is populated when IndexResult.ProfileDispatch is true.
	// One entry per dispatched (non-cached) file.
	FileTimings []FileTiming
	// FindingsByFile is populated when a cache is present on the input
	// IndexResult, for cache write-back.
	FindingsByFile map[string]scanner.FindingColumns
}

// CrossFileResult is the output of CrossFile and the input of Fixup.
// Cross-file, module-aware, and Android rule findings are appended to
// Findings after being run through each finding's target-file
// SuppressionIndex — fixing the bug where cross-file rules bypassed
// suppression in the pre-refactor code.
type CrossFileResult struct {
	DispatchResult
}

// FixupResult is the output of Fixup and the input of Output.
type FixupResult struct {
	CrossFileResult
	// AppliedFixes is the count of findings whose fix was applied to
	// disk (text + binary combined). Zero when --fix is not set.
	AppliedFixes int
	// TextApplied is the count of text fixes applied to disk. Zero when
	// Apply was false.
	TextApplied int
	// BinaryApplied is the count of binary fixes applied (or, when
	// DryRunBinary is true, the count that would be applied). Zero when
	// ApplyBinary was false.
	BinaryApplied int
	// StrippedByLevel is the number of text fixes dropped because their
	// rule's fix level exceeded MaxFixLevel. Zero when MaxFixLevel is 0
	// (no cap).
	StrippedByLevel int
	// FixableCount is the number of rows that still carry a text fix
	// after the MaxFixLevel filter ran. Callers use this to decide
	// whether there is anything to apply / report as available.
	FixableCount int
	// ModifiedFiles lists the files touched by Fixup, in stable order.
	ModifiedFiles []string
	// FixErrors captures non-fatal errors raised while applying text or
	// binary fixes. Callers surface these to stderr; Fixup itself does
	// not fail on per-file fix errors.
	FixErrors []error
	// BinaryErrors captures the subset of FixErrors that originated from
	// binary fix application. Callers that distinguish text vs binary in
	// their stderr output can use this slice directly.
	BinaryErrors []error
}

// OutputInput is the entry value for the Output phase. Output is the
// only phase whose side effect isn't a value return — it writes
// formatted findings to the supplied Writer.
// ReportWriter is one extra report of an Output phase: a format and the
// destination it is written to. JSON reports are written compact.
type ReportWriter struct {
	Format string
	Writer io.Writer
}

type OutputInput struct {
	FixupResult
	// Reporter routes verbose progress from the Output phase. Nil means silent.
	Reporter *diag.Reporter
	// Writer is where the formatted output lands (os.Stdout for CLI,
	// a buffer for tests and MCP).
	Writer io.Writer
	// Format is one of "json", "plain", "sarif", "checkstyle", or
	// empty to auto-detect based on whether Writer is a terminal.
	Format string
	// Reports are further reports written from the same final findings as
	// Writer (#1578), each in its own format. A nil Writer with Reports
	// writes only the reports.
	Reports []ReportWriter
	// BaselinePath, when non-empty, is the path to a baseline file
	// used to suppress known findings.
	BaselinePath string
	// BaselineSuppressed, when non-nil, is the count of findings a baseline
	// already removed before this phase. OutputPhase sets it itself when it
	// applies BaselinePath.
	BaselineSuppressed *int
	// FirDegraded, when non-nil, marks the report as produced without the FIR pass.
	FirDegraded *output.FirDegraded
	// FirCoverage, when non-nil, is the FIR pass's coverage: summary.fir in
	// JSON, runs[0].properties.fir in SARIF.
	FirCoverage *output.FirCoverage
	// GradleProjects, when non-nil, returns the loaded Gradle model's project
	// index, so JSON and SARIF reports attribute each finding to its project
	// (#1635). A nil or empty index reports no attribution.
	GradleProjects func() *gradlemodel.ProjectIndex
	// DiffRef, when non-empty, is a git ref (e.g. "main",
	// "origin/main") used to restrict findings to files changed
	// since that ref.
	DiffRef string
	// BasePath is the base for relative paths in the output; empty
	// means "first scan path".
	BasePath string
	// AbsolutePaths reports every finding path as absolute instead of
	// relative to BasePath.
	AbsolutePaths bool
	// ShowPerf, when true, causes Output to append a --perf summary
	// to Writer.
	ShowPerf bool
	// StartTime is when the overall run began; used by Output to
	// compute total duration in the JSON header.
	StartTime time.Time
	// Version is the krit version string embedded in JSON/SARIF output.
	Version string
	// ExperimentNames are the active experiment flag names, echoed in
	// JSON output.
	ExperimentNames []string
	// PerfTimings, when non-nil, are forwarded into FormatJSONColumns
	// so the JSON header includes a --perf timing summary.
	PerfTimings []perf.TimingEntry
	// PerfRuleStats, when non-nil, are forwarded into FormatJSONColumns
	// so the JSON header includes the --perf-rules timing ranking.
	PerfRuleStats []rules.RuleExecutionStat
	// CacheStats, when non-nil, are forwarded into FormatJSONColumns so
	// the JSON header includes cache hit/miss counters.
	CacheStats *cache.Stats
	// Caches is the unified per-subsystem cache stats array from
	// cacheutil.AllStats(), emitted under the top-level "caches" key.
	// Intended for --perf consumers that want to see every on-disk
	// cache's hit rate in one place.
	Caches []cacheutil.NamedCacheStats
	// CacheBudget, when non-nil, is the aggregate slice-of-cap view
	// derived from Caches + the global cap constant. Emitted under the
	// top-level "cacheBudget" JSON key so --perf consumers can see which
	// registered cache is eating which fraction of the cap.
	CacheBudget *cacheutil.BudgetReport
	// WarningsAsErrors, when true, promotes warning-severity findings
	// to errors before format dispatch.
	WarningsAsErrors bool
	// MinConfidence, when >0, drops findings whose confidence is below
	// the threshold before format dispatch.
	MinConfidence float64
	// Reproducible, when true, makes the "json" formatter drop run-dependent
	// fields (duration, cache statistics, perf timings) so identical inputs
	// give byte-identical output.
	Reproducible bool
	// JSONCompact, when true, disables JSON pretty-printing in the
	// "json" formatter. The daemon's streaming response path sets
	// this so the wire-level JSON has no internal newlines (the
	// line-delimited daemon protocol breaks on the first '\n'). The
	// CLI keeps it false so human-readable output stays indented.
	JSONCompact bool
}

// OutputResult captures post-Output metadata.
type OutputResult struct {
	// FinalFindings is the set that was actually written (after any
	// baseline/diff filters). Empty when Output ran in a mode that
	// filters everything out.
	FinalFindings scanner.FindingColumns
	// FindingsInErrorRegions is the number of findings removed because their
	// anchor fell inside a concrete tree-sitter ERROR or MISSING node.
	FindingsInErrorRegions int
	// Timings is the full phase timing set including Output.
	Timings PhaseTimings
}
