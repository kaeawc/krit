package pipeline

// Project input, host state and result types, split from project.go (#2198).

import (
	"context"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// LibraryFactsCache memoizes *librarymodel.Facts across RunProject
// calls so the daemon doesn't repay Gradle/version-catalog discovery
// on every analyze.
type LibraryFactsCache = XFileCache[*librarymodel.Facts]

// ProjectArgs is the per-call subset of ProjectInput: caller-provided
// knobs that mirror a small, stable subset of CLI flags. These change
// per request and are never stashed by the daemon.
type ProjectArgs struct {
	// ModelWarningsPrinted reports that a FIR preflight already printed the Gradle model's warnings
	// (IndexInput.ModelWarningsPrinted).
	ModelWarningsPrinted bool
	// Config is the loaded krit.yml / .krit.yml. Required.
	Config *config.Config
	// OracleClasspath is the caller-resolved compile classpath.
	OracleClasspath  []string
	OracleSourceDirs []string
	OracleJvmTarget  string
	// OracleKotlin is the project's effective Kotlin compiler settings from the
	// Gradle model. The zero value means the model had none and the embedded
	// compiler's defaults apply.
	OracleKotlin gradlemodel.KotlinSettings
	// Paths are the scan target paths (files or directories). Required.
	Paths []string
	// KotlinPaths, when non-nil, are the already-collected Kotlin
	// sources for this run. Supplying them lets RunProject perform
	// pre-parse cache lookup and parse only cache misses.
	KotlinPaths []string
	// JavaPaths, when non-nil, are the already-collected Java sources
	// for this run. Supplying them keeps Java cache lookup and parse
	// inputs aligned with the caller's file walk.
	JavaPaths []string
	// ActiveRules is the rule set to dispatch. Required and non-empty.
	ActiveRules []*api.Rule
	// Format is the output format ("json", "plain", "sarif",
	// "checkstyle"). Empty defaults to "json".
	Format string
	// BaselinePath, when non-empty, points at a baseline file used to
	// suppress known findings.
	BaselinePath string
	// DiffRef, when non-empty, restricts output to files changed since
	// the given git ref.
	DiffRef string
	// MinConfidence drops findings below the threshold from output.
	MinConfidence float64
	// WarningsAsErrors promotes warning-severity findings to errors
	// before format dispatch.
	WarningsAsErrors bool
	// IncludeGenerated retains files under */generated/* during parse.
	IncludeGenerated    bool
	GeneratedSourceDirs []string
	// GradleModelDir and NoGradleModel mirror --gradle-model and
	// --no-gradle-model for the oracle's file-to-project map.
	GradleModelDir string
	NoGradleModel  bool
	// ModuleGraphModel mirrors --module-graph-model: the Bazel target graph
	// module-aware rules read instead of discovered modules.
	ModuleGraphModel string
	// EditorConfigEnabled participates in the analysis-cache rule hash.
	// CLI callers set this from --editorconfig; false preserves the
	// daemon's existing hash contract.
	EditorConfigEnabled bool
	// Workers overrides per-phase worker counts. Zero falls back to
	// sysres.CPUs().
	Workers int
	// StartTime is the wall-clock origin used by Output's JSON header.
	// Zero means time.Now() is captured at RunProject entry.
	StartTime time.Time
	// Version is the krit version string written into JSON output.
	Version string
	// ExperimentNames are the active experiment flag names echoed in
	// JSON output.
	ExperimentNames []string
	// JSONCompact mirrors OutputInput.JSONCompact: when true the
	// "json" formatter omits indentation. The daemon's streaming
	// response path (#60) sets this; the CLI leaves it false.
	JSONCompact bool
	// OracleEnabled, when true, runs the oracle pipeline inside
	// IndexPhase (auto-detect / --input-types / --daemon paths). The
	// daemon sets this true when ensureOracleDaemon found a
	// krit-fir JAR; the CLI sets it from --type-oracle.
	OracleEnabled bool
	// NoTypeOracle mirrors --no-type-oracle for hosted runs. It forces the
	// oracle off and folds a marker into the rule hash so every cache keyed
	// on it (analysis cache, cross-file findings, findings bundles) is kept
	// apart from oracle-backed runs over the same sources.
	NoTypeOracle bool
	// NoCacheOracle mirrors --no-cache-oracle (and --no-cache): the oracle
	// neither reuses a cached types.json nor runs through its incremental
	// cache, so its facts are computed afresh.
	NoCacheOracle bool
	// CustomRuleJars are Kotlin custom-rule plugin jars loaded by the
	// krit-fir daemon and merged into the standard finding stream.
	CustomRuleJars []string
	// CustomRuleClasspath and CustomRuleSourceDirs are the classpath and source roots the custom-rule daemon
	// compiles with. NEEDS_RESOLVER rules read that compile even with the type oracle off, so they key the
	// findings bundle when CustomRuleJars is set; nothing else reads them.
	CustomRuleClasspath  []string
	CustomRuleSourceDirs []string
	// CustomRuleKotlin is the Kotlin compiler settings of that compile, read the same way.
	CustomRuleKotlin gradlemodel.KotlinSettings
	// customRuleJarTokens pins the jars' content hashes for one run, so the findings bundle key and the digests
	// krit-fir checks name the same bytes.
	customRuleJarTokens []string
	// customRulesFP pins customRulesFingerprint for one run, so its walk of the out-of-scan source roots runs once.
	customRulesFP string
	// OnlyScope and ExcludeScope mirror --only-scope and --exclude-scope for
	// the custom rules (rules.PluginRuleScope); ActiveRules is already
	// filtered by them. Nil sets filter nothing.
	OnlyScope    rules.ScopeSet
	ExcludeScope rules.ScopeSet
	// InputTypesPath mirrors --input-types: an explicit oracle JSON
	// path that bypasses the krit-fir JVM (one-shot or daemon) and
	// loads the prebuilt facts directly. When non-empty the daemon
	// host skips its resident OracleDaemon for this call so the
	// auto-detect oracle path can honour the user-supplied dump.
	InputTypesPath string
	// TargetedResolution is the --depth=thorough preset: it activates the
	// thorough-only rules and the oracle filter's thorough fields.
	TargetedResolution bool
	// Fix, when true, applies safe text auto-fixes to disk between
	// cross-file analysis and output. The set of applied fixes is
	// capped by MaxFixLevel. False (default) leaves files untouched.
	Fix bool
	// FixBinary, when true, additionally applies binary-format fixes
	// (file renames, resource moves). Independent of Fix.
	FixBinary bool
	// FixSuffix, when non-empty, writes fixed content to
	// "<path><suffix>" rather than in place.
	FixSuffix string
	// DryRun, when true, runs FixupPhase in count-only mode: no text
	// fixes are applied, but FixableCount and StrippedByLevel still
	// reflect what would have been done. Also forwards a "dry run"
	// signal to binary fix application via FixupInput.DryRunBinary.
	DryRun bool
	// MaxFixLevel caps which fix levels FixupPhase applies. Zero
	// means "apply everything FixupPhase would otherwise apply".
	MaxFixLevel rules.FixLevel
	// BasePath is the base for relative paths in the formatted
	// output. Empty means OutputPhase falls back to the first scan
	// path.
	BasePath string
	// AbsolutePaths reports finding paths as absolute instead of relative to
	// BasePath.
	AbsolutePaths bool
	// ShowPerf, when true, snapshots the host tracker + cache state
	// at OutputPhase time and forwards the result through
	// OutputInput.PerfTimings/Caches/CacheBudget.
	ShowPerf bool
	// PerfRules, when true, forwards the dispatcher's sorted per-rule
	// execution stats through OutputInput.PerfRuleStats.
	PerfRules bool
	// ProfileDispatch records per-file dispatch timings in DispatchResult.
	ProfileDispatch bool
	// EmitPerFileStats adds detailed dispatch timing entries under the
	// ruleExecution tracker.
	EmitPerFileStats bool
	// ParseCacheCapBytes is the effective parse-cache cap used when
	// ShowPerf builds OutputInput.CacheBudget. Zero falls back to
	// cacheutil.DefaultParseCacheCapBytes.
	ParseCacheCapBytes int64
	// RequireFinalFindings forces the pipeline to populate
	// ProjectResult.FinalFindings even when the streaming bundle-output
	// fast-path could otherwise skip loading the FindingsBundle. The
	// daemon sets this when AnalyzeProjectArgs.IncludeColumns is true so
	// the wire's "columns" segment carries real column data; without it,
	// the pre-Load BundleOutput cache hit returns empty findings.
	RequireFinalFindings bool
}

// ProjectHostState is the long-lived subset of ProjectInput: state a
// daemon (or any other long-lived host) wants to keep resident across
// calls. Every field is optional; RunProject tolerates nil and lets the
// embedded phases construct fresh state when needed.
type ProjectHostState struct {
	// Reporter routes verbose progress and warning lines.
	Reporter *diag.Reporter
	// libraryScopes builds the run's library scope once (withLibraryScopeMemo).
	libraryScopes *libraryScopeMemo
	// FindingsPostPass, when non-nil, rewrites the analysis findings after
	// every analysis phase and before FixupPhase. The daemon's analyze-
	// project verb installs the --fir pass here so `krit --daemon --fir`
	// applies the same verdict as the in-process scan. Setting it turns off
	// the bundle-output shortcuts, which would replay pre-pass bytes.
	FindingsPostPass func(ParseResult, []scanner.Finding) []scanner.Finding
	// Preparse, when set, is a background parse started while the oracle ran.
	// The parse phase uses it only when its own parse would be identical.
	Preparse *PreparseFuture
	// StartFindingsPass starts work after parsing, before Go dispatch. The
	// returned pass is finished at the FindingsPostPass boundary.
	StartFindingsPass func(context.Context, ParseResult) (PendingFindingsPass, error)
	// FirDegraded, when set, reports whether the pass StartFindingsPass
	// started lost its FIR checker; the report then carries the marker.
	FirDegraded func() *output.FirDegraded
	// FirCoverage, when set, returns the coverage of the pass
	// StartFindingsPass started, nil when it did not finish; the report then
	// carries summary.fir.
	FirCoverage func() *output.FirCoverage
	// FIRCheckBroker, when non-nil, is the rendezvous between the oracle and
	// the pass StartFindingsPass starts, so a --fir scan compiles the module
	// once for both (#810). The pass registers its check with it; the oracle
	// claims it. RunProjectAnalysis resolves it as soon as the index phase has
	// returned, whatever the oracle did, so the pass never waits on an oracle
	// that is not going to answer.
	FIRCheckBroker *firchecks.Broker
	// FIRIncrementalDir is krit-fir's persisted incremental bundle directory
	// for this request ({repo}/.krit/fir-incremental), empty under --no-cache.
	// Oracle-only daemon requests carry it so a restarted daemon serves an
	// unchanged module from the bundle (#957).
	FIRIncrementalDir string
	// Tracker, when non-nil, wraps expensive sub-phases for --perf.
	Tracker perf.Tracker
	// ParseCache, when non-nil, is consulted by ParsePhase to skip
	// tree-sitter on files whose content hash matches a previously-
	// cached FlatTree. The daemon constructs one at startup and reuses
	// it across calls.
	ParseCache *scanner.ParseCache
	// ResidentFiles, when non-nil, is the daemon's per-path *scanner.File
	// cache. ParsePhase checks it before any disk read. See
	// ParseInput.ResidentFiles.
	ResidentFiles ResidentFileCache
	// PrebuiltResolver, when non-nil, lets IndexPhase skip resolver
	// construction and reuse a daemon-resident TypeResolver. The daemon
	// keeps one resident across calls.
	PrebuiltResolver typeinfer.TypeResolver
	// PrebuiltLibraryFacts, when non-nil, is forwarded to rule
	// contexts instead of being rebuilt from detected Gradle files.
	// Highest precedence — wins over LibraryFactsCache.
	PrebuiltLibraryFacts *librarymodel.Facts
	// PrebuiltAndroidProject, when non-nil, is forwarded to IndexPhase and
	// preparse fingerprint helpers instead of redetecting Android layout.
	PrebuiltAndroidProject *android.Project
	// JavaSemanticFacts, when non-nil, supplies javac-backed facts for
	// Java rules that request them.
	JavaSemanticFacts *javafacts.Facts
	// LibraryFactsCache, when non-nil, is consulted in IndexPhase to
	// reuse a daemon-resident *librarymodel.Facts across calls. Cache
	// invalidation is the host's responsibility (the daemon's file
	// watcher fires WorkspaceState.InvalidateLibraryFacts on Gradle /
	// version-catalog edits). *WorkspaceState satisfies this interface.
	LibraryFactsCache LibraryFactsCache
	// CodeIndexCache, when non-nil, memoizes *scanner.CodeIndex across
	// calls. CrossFilePhase consults the slot before falling through to
	// the disk-backed cross-file cache (CrossFileCacheDir) and finally
	// to scanner.BuildIndex. *WorkspaceState satisfies this interface.
	CodeIndexCache CodeIndexCache
	// XMLFilesLoader, when non-nil, short-circuits the scanner's
	// disk walk for layout/manifest/navigation XMLs. The daemon
	// supplies its WorkspaceState.XMLFiles wrapped to match the
	// scanner.XMLFilesLoader signature so .xml watcher events drive
	// invalidation through WorkspaceState.BumpXMLFilesVersion.
	XMLFilesLoader scanner.XMLFilesLoader
	// ResolverCache, when non-nil, memoizes the typeinfer.TypeResolver
	// across calls. IndexPhase consults the slot before falling through
	// to a fresh resolver + IndexFilesParallel*. The slot is keyed by
	// the sorted (path, content-hash) pairs of all indexed Kotlin
	// files, so mismatches force a complete rebuild rather than a
	// stale-entry leak. *WorkspaceState satisfies this interface.
	ResolverCache ResolverCache
	// AndroidProjectCache, when non-nil, memoizes the detected
	// *android.Project across calls. IndexPhase.detectAndroidProject
	// consults the slot before falling through to android.DetectProject
	// (which walks the source tree for AndroidManifest.xml + build.gradle
	// markers — about a second on a large repo). The fingerprint is the
	// repo-root scan-path set; the watcher's InvalidateLibraryFacts hook
	// (fired on build.gradle / version-catalog edits) also drops this
	// slot. *WorkspaceState satisfies this interface.
	AndroidProjectCache AndroidProjectCache
	// DaemonCaches groups the function-typed daemon-callback hooks
	// (CodeIndexSnapshotLoader/Saver, JavaSemanticFactsLoader,
	// JavaSourceIndexCache, ResolverFingerprintCache, GradleFindingsCache,
	// BundleStatsClean/MarkBundleStatsClean, SourceMTimeVersion,
	// BundleOutput/StoreBundleOutput). Embedded anonymously so existing
	// reads (host.CodeIndexSnapshotLoader, etc.) keep working via field
	// promotion; struct-literal setters must wrap them in DaemonCaches{}.
	// CLI callers leave the embedded value zero.
	DaemonCaches
	// CrossFileCacheDir, when non-empty, enables the on-disk cross-file
	// CodeIndex cache (zstd-encoded shards under .krit/crossfile-cache).
	// Independent of CodeIndexCache: the disk cache is shared across
	// daemon restarts, while the in-memory cache survives within a
	// single daemon's lifetime.
	CrossFileCacheDir string
	// CrossFindingsCacheDir, when non-empty, enables the on-disk
	// cross-rule findings cache. RunProject can replay it on fully warm
	// analysis-cache runs without parsing source files.
	CrossFindingsCacheDir string
	// CrossFindingsCacheRepoDir is the repository whose state directory
	// holds CrossFindingsCacheDir. The daemon sets it to its fixed repo so a
	// scan whose marked root differs keys the cross-file findings cache on
	// that root (crossFindingsRuleHash); "" means the cache follows the
	// scan's root.
	CrossFindingsCacheRepoDir string
	// TypeIndexCacheDir, when non-empty, enables the per-file
	// FileTypeInfo on-disk cache so warm runs skip per-file
	// extraction for unchanged files. Empty disables the cache (the
	// CLI runner sets this from typeinfer.TypeIndexCacheDir(repoDir)
	// when --no-cache is not passed; the daemon does the same).
	TypeIndexCacheDir string
	// ResidentFileTypeInfo is the daemon's in-memory cache for
	// per-file *typeinfer.FileTypeInfo, consulted before the
	// disk-backed TypeIndexCacheDir. On a large warm baseline
	// this turns per-file disk-cache hits into map lookups (
	// much cheaper in typeIndex.perFileExtraction). Watcher's
	// Invalidate(path) drops the corresponding entry.
	// *WorkspaceState satisfies the interface.
	ResidentFileTypeInfo typeinfer.ResidentFileTypeInfoCache
	// AndroidProviders, AndroidCacheDir, and AndroidCacheWriter let CLI
	// callers keep Android project cache behavior while sharing the
	// core RunProjectAnalysis path.
	AndroidProviders   *AndroidProjectProviders
	AndroidCacheDir    string
	AndroidCacheWriter *scanner.AndroidCacheWriter
	// AndroidCacheRepoDir is the repository whose state directory holds
	// AndroidCacheDir. The daemon sets it to its fixed repo so a scan whose
	// marked root differs keys the Android findings cache on that root
	// (androidDiskRuleHash); "" means the cache follows the scan's root.
	AndroidCacheRepoDir string
	// Oracle, when non-nil, is the resident type-oracle handle.
	Oracle *oracle.Oracle
	// OracleBlobHash returns the current run's canonical per-file fact hash.
	// Nil means oracle facts are absent for this run.
	OracleBlobHash func(string) string
	// OracleDaemon, when non-nil, is the long-lived krit-fir JVM
	// daemon handle (used only when Oracle is also set).
	OracleDaemon *oracle.Daemon
	// StartCustomRuleDaemon starts or connects to the krit-fir daemon custom rules run in when no OracleDaemon is
	// set. The pipeline calls it only when the custom rules run, so a findings bundle hit starts no JVM.
	StartCustomRuleDaemon func() (*oracle.Daemon, error)
	// AnalysisCache, when non-nil, drives the incremental findings
	// cache. DispatchPhase merges new per-file findings into it and
	// saves the result to AnalysisCacheFilePath after dispatch. Nil
	// disables cache write-back entirely.
	AnalysisCache *cache.Cache
	// AnalysisCacheLoadFuture supplies AnalysisCache after a background
	// load. RunProject awaits it before IndexPhase so hosts can overlap
	// disk cache load with their own setup work.
	AnalysisCacheLoadFuture *AnalysisCacheLoadFuture
	// AnalysisCacheFilePath is where AnalysisCache is persisted on
	// dispatch write-back. Required when AnalysisCache is non-nil. The
	// daemon derives this from cache.FilePath(cacheDir, scanPaths).
	AnalysisCacheFilePath string
	// AnalysisCacheLookup, when true alongside a non-nil AnalysisCache,
	// also enables the read side: IndexPhase.runCacheLoad runs
	// cache.CheckFiles, populates CacheResult.CachedPaths, and
	// DispatchPhase skips per-file rule execution on cache hits.
	// Cached findings are merged back via mergeCachedFindings. False
	// keeps the pre-#126 write-only behavior. The daemon flips this
	// true after #126 lands. See issue #126 for the drift-risk
	// analysis (baseline/diff, MinConfidence, RuleHash drift).
	AnalysisCacheLookup bool
	// AnalysisCacheResult carries a cache lookup already performed by
	// the caller for the same paths/rules/config. CLI uses this to avoid
	// repeating the warm CheckFiles pass after oracle bootstrap.
	AnalysisCacheResult   *cache.Result
	AnalysisCacheStats    *cache.Stats
	AnalysisCacheRuleHash string
	// AnalysisCacheDirty opts the cacheCheck pass into
	// CheckFilesIncremental: only listed paths get stat'd, the rest hit
	// when an entry exists. nil = use the legacy CheckFiles path; a
	// non-nil (possibly empty) slice means "trust me, the watcher saw
	// every change." See issue #206.
	AnalysisCacheDirty []string
	// AnalysisCacheStore, when non-nil alongside AnalysisCache, keeps the
	// per-file findings in the unified store instead of the cache file
	// (KRIT_STORE_CACHE=1, #2243). Nil keeps the cache file as the backend.
	AnalysisCacheStore *store.FileStore
	// FindingsBundleStore, when non-nil, enables the whole-run findings
	// cache (#55). RunProject computes a RunFingerprint from rules +
	// config + source set + cross-file state + Android + library
	// facts; a Load hit returns the prior run's FindingColumns
	// directly and skips dispatch + cross-file work entirely. Cache
	// miss runs the full pipeline and Saves the result.
	//
	// scanner.DiskFindingsBundleStore{} satisfies this interface. nil
	// disables the bundle cache. Daemon wires this together with
	// FindingsBundleCacheRoot.
	FindingsBundleStore scanner.FindingsBundleStore
	// FindingsBundleCacheRoot is the on-disk root the bundle store
	// persists to (typically the repo dir). Empty disables the bundle
	// cache even if a store is set. The daemon supplies this from
	// scanner.FindingsBundleCacheDir's parent (the repo dir).
	FindingsBundleCacheRoot string
	// PreparseBundleShortcut lets RunProjectAnalysis serve the run from
	// the findings bundle before parsing anything, when every source
	// file's (size, mtime) and every other run input still match the
	// prior manifest. The one-shot CLI sets it; RunProjectStreaming
	// already does the same check itself before calling
	// RunProjectAnalysis. Source paths come from args.KotlinPaths /
	// args.JavaPaths (the caller's own discovery), never from the
	// manifest, so an added or removed file is always a miss.
	PreparseBundleShortcut bool
	// SourceSetClean lets a long-lived host that already tracks file
	// changes skip source discovery on a manifest-backed bundle hit.
	// False keeps RunProject conservative by re-collecting source paths.
	SourceSetClean bool
	// SourceSetDirty, when non-nil, lists the paths the host has
	// observed touched since the last analyze. preparseSourcePaths can
	// reuse the prior manifest's path list (skipping a 30-40s
	// filesystem walk on cold-OS-dentry-cache kotlin-corpus scale)
	// when every entry here also appears in the prior run's
	// ContentHashes — i.e., every dirty file is an EDIT of a known
	// path rather than an ADD or DELETE that would change the source
	// SET. Empty slice means "no edits, source set is clean"; nil
	// means "the host has no opinion, fall back to walking the
	// filesystem."
	SourceSetDirty []string
	// PriorContentHashes, PriorStructuralFPs, and PriorOracleBlobHashes,
	// when non-nil, let
	// sourceSetFingerprint / crossFileStructuralFingerprint /
	// buildManifestData skip the ~3s per-call cost of recomputing
	// per-file hashes and structural fingerprints across the 16 k+
	// files of a kotlin-corpus scan. Entries for paths NOT in
	// SourceSetDirty are reused verbatim; only dirty paths are
	// rehashed and re-fingerprinted. Daemon callers populate these
	// from the resident bundle manifest; CLI callers leave them nil
	// and pay the recompute, which is only noticeable at very large
	// repos and only when the bundle-fingerprint check needs them.
	PriorContentHashes    map[string]string
	PriorStructuralFPs    map[string]string
	PriorOracleBlobHashes map[string]string
	// PriorAbiHashes is the daemon-side hint of last-run per-file
	// public-ABI hashes. Used by buildManifestData to carry forward
	// hashes for files that were not parsed this run (cache-hit
	// path), so a warm run that parses only dirty files still
	// persists a complete manifest. nil means "no hint" — buildManifestData
	// computes fresh for every parsed Kotlin file.
	PriorAbiHashes map[string]string
	// PriorFileStats is the manifest's per-path (size, mtime) snapshot at
	// the time PriorContentHashes / PriorStructuralFPs were computed.
	// Used by augmentDirtyWithStatDrift to catch the across-session
	// staleness case where files were edited while the daemon was down,
	// so the watcher's dirty set is empty on the first analyze but the
	// stored prior hashes no longer reflect on-disk content.
	//
	// Daemon callers wire this from the prior manifest's FileStats;
	// CLI callers leave nil. nil means "trust the watcher's dirty set
	// verbatim" — no drift check is performed.
	PriorFileStats map[string]scanner.FileStat
	// FindingsBundleManifestLoader, when non-nil, overrides the disk
	// load of the prior-run manifest. Daemon callers wire this to an
	// in-memory cache so the 10.9 MB JSON file (kotlin-corpus scale)
	// isn't re-read + JSON-unmarshalled on every analyze-project
	// request — a 30-40s cold-OS-page-cache cost on kotlin. CLI callers
	// leave it nil and fall through to scanner.LoadFindingsBundleManifest.
	//
	// The loader returns (manifest, ok=true) when a manifest matching
	// the host's current scan set is available, (zero, false) when it
	// isn't (cold daemon, watcher detected a divergence, etc.).
	// Mismatches are conservative: the bundle-cache fingerprint check
	// inside preparseBundleFingerprint catches stale entries even when
	// the loader returns a value the host believes is current.
	FindingsBundleManifestLoader FindingsBundleManifestLoader
	// FindingsBundleManifestSaver, when non-nil, is called after a
	// successful disk save of a new manifest so the host can keep its
	// in-memory copy in sync. Same daemon-only motivation as
	// FindingsBundleManifestLoader. CLI callers leave nil.
	FindingsBundleManifestSaver FindingsBundleManifestSaver
}

// FindingsBundleManifestLoader resolves a manifest by its on-disk
// path. Daemon callers wire this to a process-local cache keyed by
// the manifest path so repeated analyze-project calls don't re-read
// the multi-MB JSON file from disk.
type FindingsBundleManifestLoader func(path string) (scanner.FindingsBundleManifest, bool)

// FindingsBundleManifestSaver receives the freshly persisted manifest
// so a daemon-side cache can replace its stored entry without
// re-reading from disk.
type FindingsBundleManifestSaver func(path string, manifest scanner.FindingsBundleManifest)

type warmAnalysisCachePlan struct {
	cache       *cache.Cache
	result      *cache.Result
	stats       *cache.Stats
	ruleHash    string
	filePaths   []string
	kotlinPaths []string
	javaPaths   []string
	// cross is the prior run's cross-file findings — either the full
	// bundle (set by the preview when a bundle hit is confirmed) or
	// just the cross-file subset (set by loadWarmCrossFindings when
	// the analysis-cache path infers a body-only edit). The
	// IndexPhase gates (codeIndexBuild, moduleIndex, buildBaseResolver)
	// treat both the same — they short-circuit when cross is non-nil
	// because rule execution is going to use the cached values.
	cross *scanner.FindingColumns
	// crossIsFullBundle distinguishes the two sources of cross. True
	// when the preview confirmed a stored bundle exists for the
	// current runFP — meaning warm.cross IS the complete findings the
	// downstream OutputPhase / runDispatchOrLoadBundle short-circuit
	// is allowed to serve verbatim. False (or zero-valued) when cross
	// was loaded by canSkipRunProjectParse's lexically-irrelevant
	// path: that path returns ONLY cross-file findings and needs the
	// regular dispatch + cross-file pipeline to fill in per-file
	// findings. Misreading this flag emits 0 findings on warm+ABI
	// when the analysis-cache lexically-irrelevant fallback fires.
	crossIsFullBundle bool
	// crossChecked records that the plan already ran loadWarmCrossFindings,
	// and crossAllowed its verdict: the parse phase asks again, and with
	// unchanged inputs a refusal would repeat the Java collection, the meta
	// load and the content hashing (#1850).
	crossChecked bool
	crossAllowed bool
}

// ProjectInput is the value type that drives RunProject. The split
// between Args (per-call) and Host (long-lived) makes call sites
// self-documenting: in.Args.Format is request-scoped, in.Host.ParseCache
// is daemon-resident.
//
// The CLI and daemon both adapt their request state into ProjectInput so
// parse/index/dispatch/cross-file/Android analysis share one path while
// CLI-only concerns stay outside pipeline.
type ProjectInput struct {
	Args ProjectArgs
	Host ProjectHostState
}

// ProjectResult is the value type returned from RunProject.
type ProjectResult struct {
	// JSON is the formatted output bytes (in the requested Format).
	// Populated only by RunProject; RunProjectStreaming leaves this
	// nil because the bytes are already written to the caller's
	// io.Writer. Suitable for inclusion verbatim in a daemon
	// response payload when populated.
	JSON []byte
	// FinalFindings is the set of findings actually emitted (after
	// baseline / diff / min-confidence filters).
	FinalFindings scanner.FindingColumns
	// FilesScanned is len(KotlinFiles)+len(JavaFiles) from ParseResult.
	FilesScanned int
	// FindingsCount is FinalFindings.Len().
	FindingsCount int
	// ParseErrors captures non-fatal per-file parse failures.
	ParseErrors []error
	// Stats carries the dispatcher's per-rule timing and panic counters.
	Stats rules.RunStats
	// Caches is the unified cache stats array for the run.
	Caches []cacheutil.NamedCacheStats
	// ParseHits and ParseMisses report the per-call delta against
	// ProjectInput.Host.ParseCache (when one is attached). Both stay 0 when
	// the input ran without a parse cache.
	ParseHits   int64
	ParseMisses int64
	// Fixup is the FixupPhase output for the run. Populated only when
	// the caller set one of the fix knobs in ProjectArgs (Fix,
	// FixBinary, DryRun). Zero-valued otherwise.
	Fixup FixupResult
	// FindingsBundleHit is true when the whole-run findings cache
	// (host.FindingsBundleStore) served the result without redoing
	// dispatch or cross-file analysis. False covers cache-miss runs,
	// hosts without a bundle store, and runs where the conservative
	// delta planner ran a partial dispatch instead of a full reuse.
	FindingsBundleHit bool
	// PhaseTimingsMs reports per-phase wall-time in milliseconds for
	// the run. Phases that were skipped on a bundle-cache hit (dispatch,
	// crossfile, android) report 0. Useful for diagnosing which phase
	// dominates warm-call latency without a full pprof capture.
	PhaseTimingsMs PhaseTimingsMs
	// FileTimings is the per-file dispatch timing fan-out captured when
	// ProjectArgs.ProfileDispatch is true (and DispatchPhase ran — bundle
	// hits skip it). Empty when profiling wasn't requested. Daemon callers
	// surface this through the analyze-project response so the CLI can
	// reportDispatchProfile against a daemon-served run.
	FileTimings []FileTiming
}

// ProjectAnalysisResult is the shared scan-core output before fixup and
// report formatting. CLI callers use this boundary to keep CLI-only FIR,
// baseline verbs, profile handling, and exit-code policy outside pipeline.
type ProjectAnalysisResult struct {
	ParseResult         ParseResult
	PendingFindingsPass PendingFindingsPass
	IndexResult         IndexResult
	DispatchResult      DispatchResult
	CrossFileResult     CrossFileResult
	FilesScanned        int
	ParseErrors         []error
	Stats               rules.RunStats
	ParseHits           int64
	ParseMisses         int64
	// RunFP is the canonical RunFingerprint computeRunFingerprint
	// produced for this analyze — exposed so RunProjectStreaming can
	// key BundleOutput-cache lookups on it after a post-parse bundle
	// hit. Zero-value when bundleEnabled was false (CLI path without
	// a wired FindingsBundleStore, --custom-rule-jars, etc.).
	RunFP             scanner.RunFingerprint
	FindingsBundleHit bool
	PhaseTimingsMs    PhaseTimingsMs
}

// PendingFindingsPass joins asynchronous analysis after Go findings exist.
type PendingFindingsPass interface {
	Finish([]scanner.Finding) ([]scanner.Finding, error)
	Cancel()
}

// PhaseTimingsMs carries per-phase wall-time deltas captured around
// each phase call in RunProjectStreaming. Zero values mean the phase
// was skipped (most often on a findings-bundle hit) or completed in
// under a millisecond. Sum-of-phases is less than ProjectResult's
// total because Output writes asynchronously into the caller's
// writer and phase boundaries here exclude phase wiring overhead.
type PhaseTimingsMs struct {
	Parse     int64 `json:"parse"`
	Index     int64 `json:"index"`
	Dispatch  int64 `json:"dispatch"`
	CrossFile int64 `json:"crossfile"`
	Android   int64 `json:"android"`
	Fixup     int64 `json:"fixup"`
	Output    int64 `json:"output"`
}

// gradleModelDir is the Gradle model directory the scan reads (see GradleModelDir).
func (args ProjectArgs) gradleModelDir() string {
	return GradleModelDir(args.GradleModelDir, args.NoGradleModel, firstPath(args.Paths))
}

// gradleProjects is the scan's lazy Gradle project index (see GradleProjectIndex), sharing the run's model load.
func (args ProjectArgs) gradleProjects(host ProjectHostState) func() *gradlemodel.ProjectIndex {
	return host.libraryScopes.projectIndex(args.GradleModelDir, args.NoGradleModel, firstPath(args.Paths), nil)
}

func firstPath(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}
