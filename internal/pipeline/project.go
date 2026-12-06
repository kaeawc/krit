package pipeline

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/arch"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/projectroot"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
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

// RunProject runs the core scan pipeline against the given input and
// returns the formatted output bytes alongside the parsed result.
//
// The function intentionally does not own:
//   - File enumeration: callers pass Paths; ParsePhase walks them.
//   - Configuration loading: callers pass a constructed *config.Config.
//   - Fix application, baseline-audit, FIR check: those remain CLI-only.
//   - CPU/memory profiling: those wrap RunProject at the call site.
//
// Callers that need any of the above continue to use scan.Run (the CLI
// front door) or compose the phase types directly.
func RunProject(ctx context.Context, in ProjectInput) (ProjectResult, error) {
	var buf bytes.Buffer
	res, err := RunProjectStreaming(ctx, in, &buf)
	if err != nil {
		return ProjectResult{}, err
	}
	res.JSON = buf.Bytes()
	return res, nil
}

// RunProjectStreaming is the streaming form of RunProject (#60). It runs
// the same scan pipeline but writes the OutputPhase's formatted bytes
// directly into out instead of buffering them on the heap. The returned
// ProjectResult.JSON is nil — callers that need the bytes in memory
// should wrap a bytes.Buffer (RunProject does exactly that).
//
// On the JetBrains/kotlin corpus the OutputPhase JSON is ~27 MB;
// streaming it lets the daemon write directly into the response socket
// without allocating an intermediate copy per call.
func RunProjectStreaming(ctx context.Context, in ProjectInput, out io.Writer) (ProjectResult, error) {
	// The res-dir groups decide what the resource phase scans, so a run never reuses an earlier run's (#2186).
	resDirGroupsMemo.reset()
	startTime, format, err := validateAndDefaultStreaming(ctx, in, out)
	if err != nil {
		return ProjectResult{}, err
	}
	in.Args.ActiveRules = api.ResolveActiveRulesAtDepth(in.Args.ActiveRules, in.Args.TargetedResolution)
	args := in.Args
	host := in.Host

	var phaseTimings PhaseTimingsMs
	if res, ok, err := tryLoadFindingsBundleBeforeParse(ctx, startTime, format, args, host, out, &phaseTimings); ok || err != nil {
		return res, err
	}
	analysis, err := RunProjectAnalysis(ctx, in)
	if err != nil {
		return ProjectResult{}, err
	}
	if analysis.PendingFindingsPass != nil {
		defer analysis.PendingFindingsPass.Cancel()
	}
	phaseTimings = analysis.PhaseTimingsMs

	// Post-parse BundleOutput cache shortcut. When the dispatch path
	// hit a bundle (cacheHitFullBundle, including an alias saved
	// under the current key), the FindingColumns flowing
	// out of RunProjectAnalysis is byte-identical to what the prior
	// run produced. If the host's BundleOutput cache already holds
	// the formatted bytes for analysis.RunFP, we can emit them
	// directly and skip the ~100 ms FixupPhase + OutputPhase
	// re-formatting on kotlin-corpus scale.
	//
	// Gates mirror tryLoadFindingsBundleBeforeParse so the same
	// correctness envelope applies: Fix / FixBinary / DryRun all
	// force the full FixupPhase+OutputPhase route.
	// canUseBundleOutputCache catches the remaining response-shape
	// requirements (Format=json, JSONCompact, no baseline/diff
	// filtering, no custom rule jars, etc.).
	if analysis.FindingsBundleHit && canUsePostParseBundleOutputShortcut(args, host) {
		perfTimings, caches, budget := capturePerfOutputs(args, host)
		shortcutStart := time.Now()
		res, ok, err := serveBundleHitFromOutputCache(
			&analysis.CrossFileResult.Findings, analysis.RunFP,
			analysis.ParseResult.KotlinFiles, analysis.ParseResult.JavaFiles,
			args, host, out, startTime, perfTimings, caches, budget, args.gradleProjects())
		if err != nil {
			return ProjectResult{}, err
		}
		if ok {
			phaseTimings.Output = time.Since(shortcutStart).Milliseconds()
			res.PhaseTimingsMs = phaseTimings
			res.ParseErrors = analysis.ParseErrors
			res.Stats = analysis.Stats
			res.ParseHits = analysis.ParseHits
			res.ParseMisses = analysis.ParseMisses
			res.FileTimings = analysis.DispatchResult.FileTimings
			return res, nil
		}
		// ok=false with nil error → cache build declined (degenerate
		// FindingColumns). Fall through to FixupPhase+OutputPhase for
		// correctness.
	}

	if analysis.PendingFindingsPass != nil {
		postStart := time.Now()
		post, err := analysis.PendingFindingsPass.Finish(analysis.CrossFileResult.Findings.Findings())
		if err != nil {
			return ProjectResult{}, err
		}
		analysis.CrossFileResult.Findings = scanner.CollectFindings(post)
		perf.AddEntry(host.Tracker, "findingsPostPass", time.Since(postStart))
	}
	if host.FindingsPostPass != nil {
		postStart := time.Now()
		post := host.FindingsPostPass(analysis.ParseResult, analysis.CrossFileResult.Findings.Findings())
		analysis.CrossFileResult.Findings = scanner.CollectFindings(post)
		perf.AddEntry(host.Tracker, "findingsPostPass", time.Since(postStart))
	}

	fixupStart := time.Now()
	fixupView, err := runFixupPhase(ctx, args, analysis.CrossFileResult)
	phaseTimings.Fixup = time.Since(fixupStart).Milliseconds()
	if err != nil {
		return ProjectResult{}, err
	}
	// Phase 5: output. Writes formatted bytes directly to the
	// caller-provided writer; #60 lets the daemon stream this into
	// the response socket without an intermediate 27 MB copy.
	perfTimings, caches, budget := capturePerfOutputs(args, host)
	var perfRuleStats []rules.RuleExecutionStat
	if args.PerfRules {
		perfRuleStats = rules.SortedRuleExecutionStats(analysis.DispatchResult.Stats)
	}
	// CacheStats is gated on ShowPerf so the daemon's analyze-project
	// JSON keeps omitting the "cache" key by default; auto-forwarding
	// would silently widen the daemon's wire format.
	var cacheStatsOut *cache.Stats
	if args.ShowPerf {
		cacheStatsOut = analysis.IndexResult.CacheStats
	}
	var firDegraded *output.FirDegraded
	if host.FirDegraded != nil {
		firDegraded = host.FirDegraded()
	}
	var firCoverage *output.FirCoverage
	if host.FirCoverage != nil {
		firCoverage = host.FirCoverage()
	}
	outputStart := time.Now()
	// The same model the index phase reads, for per-project report attribution (#1635).
	gradleProjects := args.gradleProjects()
	outResult, err := OutputPhase{}.Run(ctx, OutputInput{
		FixupResult:      fixupView,
		FirDegraded:      firDegraded,
		FirCoverage:      firCoverage,
		GradleProjects:   gradleProjects,
		Reporter:         host.Reporter,
		Writer:           out,
		Format:           format,
		BaselinePath:     args.BaselinePath,
		DiffRef:          args.DiffRef,
		BasePath:         args.BasePath,
		AbsolutePaths:    args.AbsolutePaths,
		StartTime:        startTime,
		Version:          args.Version,
		ExperimentNames:  args.ExperimentNames,
		WarningsAsErrors: args.WarningsAsErrors,
		MinConfidence:    args.MinConfidence,
		JSONCompact:      args.JSONCompact,
		ShowPerf:         args.ShowPerf,
		PerfTimings:      perfTimings,
		PerfRuleStats:    perfRuleStats,
		CacheStats:       cacheStatsOut,
		Caches:           caches,
		CacheBudget:      budget,
	})
	phaseTimings.Output = time.Since(outputStart).Milliseconds()
	if err != nil {
		return ProjectResult{}, fmt.Errorf("output: %w", err)
	}
	stats := analysis.Stats
	stats.FindingsInErrorRegions += outResult.FindingsInErrorRegions

	return ProjectResult{
		FinalFindings:     outResult.FinalFindings,
		FilesScanned:      analysis.FilesScanned,
		FindingsCount:     outResult.FinalFindings.Len(),
		ParseErrors:       analysis.ParseErrors,
		Stats:             stats,
		ParseHits:         analysis.ParseHits,
		ParseMisses:       analysis.ParseMisses,
		Fixup:             fixupView,
		FindingsBundleHit: analysis.FindingsBundleHit,
		PhaseTimingsMs:    phaseTimings,
		FileTimings:       analysis.DispatchResult.FileTimings,
	}, nil
}

// testHookBeforeManifestData, when set by a test, runs between the analysis
// reading the sources and buildManifestData stat-ing them.
var testHookBeforeManifestData func()

// testHookIndexInput, when set by a test, observes the IndexInput a project
// run hands IndexPhase.
var testHookIndexInput func(IndexInput)

func runTestHookIndexInput(in IndexInput) {
	if testHookIndexInput != nil {
		testHookIndexInput(in)
	}
}

func runTestHookBeforeManifestData() {
	if testHookBeforeManifestData != nil {
		testHookBeforeManifestData()
	}
}

// analysisReadBound returns a time no source of the run was read before: the
// caller's start time when it is set and earlier than now, otherwise now.
// buildManifestData's racily-clean check keys off it.
func analysisReadBound(start time.Time) time.Time {
	now := time.Now()
	if !start.IsZero() && start.Before(now) {
		return start
	}
	return now
}

// RunProjectAnalysis runs the shared parse/index/dispatch/cross-file/Android
// core and returns findings before fixup and output formatting.
func RunProjectAnalysis(ctx context.Context, in ProjectInput) (ProjectAnalysisResult, error) {
	if _, _, err := validateAndDefaultStreaming(ctx, in, io.Discard); err != nil {
		return ProjectAnalysisResult{}, err
	}
	readBound := analysisReadBound(in.Args.StartTime)
	// One scan sees one read of each XML and Gradle file it anchors findings in (#1882).
	api.ResetXMLLineCache()
	in.Args.ActiveRules = api.ResolveActiveRulesAtDepth(in.Args.ActiveRules, in.Args.TargetedResolution)
	args := in.Args
	args.customRuleJarTokens = customRuleJarTokens(args.CustomRuleJars)
	args.customRulesFP = pinnedCustomRulesFingerprint(args, in.Host)
	if in.Host.PreparseBundleShortcut {
		if res, ok := preparseBundleAnalysis(args, in.Host); ok {
			return res, nil
		}
	}
	host := awaitAnalysisCacheFuture(in.Host)
	hits0, misses0 := parseCacheCounters(host.ParseCache)
	warmPlan := buildWarmAnalysisCachePlan(args, host)
	if warmPlan.cache != nil {
		host.AnalysisCache = warmPlan.cache
	}

	var phaseTimings PhaseTimingsMs
	parseStart := time.Now()
	parseResult, err := runProjectParsePhase(ctx, args, host, warmPlan)
	phaseTimings.Parse = time.Since(parseStart).Milliseconds()
	if err != nil {
		return ProjectAnalysisResult{}, fmt.Errorf("parse: %w", err)
	}
	pending, err := startPendingFindingsPass(ctx, host.StartFindingsPass, parseResult)
	if err != nil {
		return ProjectAnalysisResult{}, err
	}
	completed := false
	defer cancelPendingUnlessComplete(pending, &completed)
	// Every return below, including the early bundle hits that never reach
	// the oracle, ends the pass's wait for the oracle's decision.
	defer host.FIRCheckBroker.Done("analysis returned")

	// Augment the watcher's dirty set with paths whose on-disk stat has
	// drifted from the prior manifest's recorded FileStats. Moved ahead
	// of IndexPhase so previewPostParseBundleHit (below) sees the same
	// dirty set computeRunFingerprint will see later — both must hash
	// the same parsed contents through priorOrCompute, otherwise the
	// preview's runFP diverges from the canonical one.
	host.SourceSetDirty = augmentDirtyWithStatDrift(host, parseResult)

	// Early post-parse bundle check. When the canonical runFP we'd
	// compute after IndexPhase already matches a stored bundle, the
	// IndexPhase's codeIndexBuild + buildBaseResolver + module index
	// work is pure overhead — the bundle's FindingColumns is the only
	// output we need. Populate warmPlan.cross with the cached bundle
	// so runProjectIndexPhase's `buildCodeIndex := hasIndexBackedCrossFileRule
	// && warm.cross == nil` gate flips false and codeIndexBuild is
	// skipped. The post-IndexPhase runDispatchOrLoadBundle still calls
	// Load with the same key and short-circuits dispatch via the
	// existing cacheHitFullBundle paths.
	earlyBundle := previewBundleUnlessRepair(args, host, parseResult, warmPlan.result)
	if earlyBundle != nil {
		warmPlan.cross = earlyBundle
		// Mark warm.cross as the FULL bundle so #605's
		// runDispatchOrLoadBundle preloaded short-circuit fires
		// (saving the redundant disk Load). The analysis-cache path
		// in canSkipRunProjectParse leaves this false because it
		// only populates cross with cross-file findings — the
		// downstream still needs to run dispatch for per-file rules.
		warmPlan.crossIsFullBundle = true
	}

	indexStart := time.Now()
	indexResult, err := runProjectIndexPhase(ctx, args, host, warmPlan, parseResult)
	phaseTimings.Index = time.Since(indexStart).Milliseconds()
	// The oracle has said everything it will say. Resolving here, not only at
	// return, matters: the pass is joined after the analysis and must not wait
	// on a decision the index phase skipped or abandoned.
	host.FIRCheckBroker.Done("index phase returned")
	if err != nil {
		return ProjectAnalysisResult{}, fmt.Errorf("index: %w", err)
	}
	// Oracle facts are produced inside IndexPhase for daemon/input-types
	// project runs. Make the current lookup available to the bundle manifest
	// builder that runs immediately afterward.
	host.OracleBlobHash = runOracleBlobLookup(args, host, warmPlan, &indexResult)
	defer endProjectAnalysisTrackers(indexResult)
	if err := loadJavaSemanticFacts(ctx, args, host, parseResult.JavaFiles, &indexResult); err != nil {
		return ProjectAnalysisResult{}, err
	}
	// The post-index glue below runs while the "crossFileAnalysis" scope
	// is open but is not cross-file work, so without these leaves the
	// time lands in crossFileAnalysis's untracked self-gap. Record each
	// as a top-level sibling on host.Tracker so warm+ABI attribution is
	// legible. (loadJavaSemanticFacts already emits "javaSemanticFacts"
	// from the loader; dispatch/android emit their own spans.)
	targetedStart := time.Now()
	perf.AddEntry(host.Tracker, "targetedResolution", time.Since(targetedStart))

	fpStart := time.Now()
	sourceInputs := fingerprintSourceInputs(parseResult, indexResult)
	host.SourceSetDirty = augmentDirtyWithAddedJavaDrift(host, parseResult, sourceInputs)
	runFP, bundleEnabled := computeRunFingerprint(args, host, sourceInputs, indexResult)
	perf.AddEntry(host.Tracker, "computeRunFingerprint", time.Since(fpStart))

	manifestStart := time.Now()
	runTestHookBeforeManifestData()
	manifestData := buildManifestData(args, host, sourceInputs, readBound, bundleEnabled)
	perf.AddEntry(host.Tracker, "buildManifestData", time.Since(manifestStart))

	var early *earlyAndroid
	dispatchResult, crossFileResult, bundleHit, dispatchTimes, err := runDispatchOrLoadBundle(ctx, args, host, indexResult, parseResult, runFP, bundleEnabled, manifestData, &early)
	if err != nil {
		_, _, _ = early.wait() // drain the early Android phase; the dispatch error wins
		return ProjectAnalysisResult{}, err
	}
	phaseTimings.Dispatch = dispatchTimes.dispatchMs
	phaseTimings.CrossFile = dispatchTimes.crossFileMs

	androidStart := time.Now()
	if err := runAndroidPhaseAndMerge(ctx, args, host, indexResult, &crossFileResult, bundleHit, early); err != nil {
		return ProjectAnalysisResult{}, err
	}
	emitProjectAnalysisDiagnostics(host.Reporter, crossFileResult.Stats.Errors, dispatchResult.Stats.Errors, parseResult.ParseErrors)
	kotlinPluginStart := time.Now()
	pluginSkip, err := runKotlinPluginRulesAndMerge(ctx, args, host, indexResult, &crossFileResult, bundleHit)
	if err != nil {
		return ProjectAnalysisResult{}, err
	}
	perf.AddEntry(host.Tracker, "kotlinPluginRules", time.Since(kotlinPluginStart))
	phaseTimings.Android = time.Since(androidStart).Milliseconds()
	filteredFindings, findingsInErrorRegions := filterColumnsByParsedErrorRegions(
		&crossFileResult.Findings,
		parseResult.KotlinFiles,
		parseResult.JavaFiles,
	)
	crossFileResult.Findings = filteredFindings
	crossFileResult.Stats.FindingsInErrorRegions += findingsInErrorRegions
	if crossFileResult.Stats.FindingsInErrorRegions > 0 {
		host.Reporter.Verbosef(
			"verbose: %d finding(s) dropped: anchored inside a parse-error region\n",
			crossFileResult.Stats.FindingsInErrorRegions,
		)
	}

	if bundleEnabled {
		bundleSaveStart := time.Now()
		bundleKey := scanner.FindingsBundleKey(runFP)
		manifestData.declHashes = bundleManifestDeclHashes(&indexResult, manifestData, bundleHit, func(key string) (scanner.FindingsBundleManifest, bool) {
			return loadBundleManifest(host, key)
		})
		manifest := buildDeltaManifest(manifestData, runFP)
		skipReason := bundleSaveSkipReason(len(crossFileResult.Stats.Errors), pluginSkip)
		findingsCacheable := skipReason == ""
		// Update the in-memory mirrors synchronously so the next analyze
		// reuses them no matter when the disk write lands. The disk write
		// itself is the slow part (~300 ms on kotlin-corpus), so defer it
		// to the daemon's background-save worker; correctness holds because
		// a not-yet-flushed disk write only costs a recompute on a daemon
		// restart, never a stale read (the resident bundle is keyed by the
		// content-addressed FindingsBundleKey).
		//
		// The resident mirror and the background save get their own
		// sorted snapshot rather than &crossFileResult.Findings: the
		// returned result shares that backing storage, and OutputPhase
		// sorts it in place while the save goroutine is still gob-
		// encoding it (#770). Pre-sorting makes the stable in-place sort
		// a no-write identity pass when a later warm hit replays the
		// resident snapshot.
		var bundleSnapshot *scanner.FindingColumns
		if !bundleHit && findingsCacheable {
			snapshot := crossFileResult.Findings.Clone()
			snapshot.SortByFileLine()
			bundleSnapshot = &snapshot
			residentBundleStash(host, bundleKey, bundleSnapshot)
		}
		if !findingsCacheable && host.Reporter != nil {
			host.Reporter.Verbosef("verbose: Findings bundle cache: save skipped after %s\n", skipReason)
		}
		storeDeltaManifestResident(host, manifestData, manifest)
		runBackgroundSave(host, func() {
			if bundleSnapshot != nil {
				_ = host.FindingsBundleStore.Save(host.FindingsBundleCacheRoot, runFP, bundleSnapshot)
			}
			_ = saveDeltaManifestDisk(host, manifestData, manifest)
		})
		perf.AddEntry(host.Tracker, "bundleSave", time.Since(bundleSaveStart))
	}

	hits1, misses1 := parseCacheCounters(host.ParseCache)
	completed = true
	return ProjectAnalysisResult{
		ParseResult:         parseResult,
		PendingFindingsPass: pending,
		IndexResult:         indexResult,
		DispatchResult:      dispatchResult,
		CrossFileResult:     crossFileResult,
		FilesScanned:        len(parseResult.KotlinFiles) + len(parseResult.JavaFiles),
		ParseErrors:         parseResult.ParseErrors,
		Stats:               crossFileResult.Stats,
		ParseHits:           hits1 - hits0,
		ParseMisses:         misses1 - misses0,
		RunFP:               runFP,
		FindingsBundleHit:   bundleHit,
		PhaseTimingsMs:      phaseTimings,
	}, nil
}

// bundleSaveSkipReason names why a run's findings must not be saved to the findings bundle, "" when they may be:
// a recovered rule panic leaves them partial, and pluginSkip is runKotlinPluginRulesAndMerge's reason.
func bundleSaveSkipReason(ruleErrors int, pluginSkip string) string {
	if ruleErrors > 0 {
		return "recovered rule panic"
	}
	return pluginSkip
}

func startPendingFindingsPass(ctx context.Context, start func(context.Context, ParseResult) (PendingFindingsPass, error), parsed ParseResult) (PendingFindingsPass, error) {
	if start == nil {
		return nil, nil
	}
	pending, err := start(ctx, parsed)
	if err != nil {
		if pending != nil {
			pending.Cancel()
		}
		return nil, fmt.Errorf("start findings pass: %w", err)
	}
	return pending, nil
}

func cancelPendingUnlessComplete(pending PendingFindingsPass, completed *bool) {
	if !*completed && pending != nil {
		pending.Cancel()
	}
}

// capturePerfOutputs snapshots the host tracker plus the global
// cacheutil stats so OutputPhase can emit them in the JSON header.
// Returns (nil, nil, nil) when args.ShowPerf is false.
func capturePerfOutputs(args ProjectArgs, host ProjectHostState) ([]perf.TimingEntry, []cacheutil.NamedCacheStats, *cacheutil.BudgetReport) {
	if !args.ShowPerf {
		return nil, nil, nil
	}
	var timings []perf.TimingEntry
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		timings = host.Tracker.GetTimings()
	}
	capBytes := args.ParseCacheCapBytes
	if capBytes == 0 {
		capBytes = cacheutil.DefaultParseCacheCapBytes
	}
	caches := cacheutil.AllStats()
	b := cacheutil.Budget(capBytes)
	return timings, caches, &b
}

func awaitAnalysisCacheFuture(host ProjectHostState) ProjectHostState {
	if host.AnalysisCache != nil || host.AnalysisCacheLoadFuture == nil {
		return host
	}
	host.AnalysisCache = host.AnalysisCacheLoadFuture.Await()
	if host.AnalysisCache == nil && host.AnalysisCacheFilePath != "" {
		host.AnalysisCache = cache.Load(host.AnalysisCacheFilePath)
	}
	if host.Tracker != nil {
		perf.AddEntry(host.Tracker, "cacheLoadAsync", host.AnalysisCacheLoadFuture.Duration())
	}
	host.AnalysisCacheLoadFuture = nil
	return host
}

// customRulesMayNeedCodeIndex reports whether a Kotlin custom rule could read
// the code index. The rules' capabilities are known only after the index
// phase, so any custom rule jar counts when the scope filter admits
// cross-file rules (rules.PluginRuleScope).
func customRulesMayNeedCodeIndex(args ProjectArgs) bool {
	return len(args.CustomRuleJars) > 0 && rules.ScopeAdmits(args.OnlyScope, args.ExcludeScope, api.ScopeCrossFile)
}

func runProjectIndexPhase(ctx context.Context, args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, parseResult ParseResult) (IndexResult, error) {
	hasIndexBackedCrossFileRule, hasParsedFilesRule, hasModuleAwareRule := ClassifyCrossFileNeeds(args.ActiveRules)
	// IndexPhase's runCodeIndexBuild and runModuleIndexBuild treat a
	// nil parent tracker as "this phase is disabled" and early-return
	// without producing CodeIndex / Graph / ModuleIndex. That coupling
	// is correct when perf timing is the only consumer, but it silently
	// drops cross-file / module-aware findings when callers (like the
	// daemon, which sets host.Tracker to a nil interface unless --perf
	// is requested) leave host.Tracker unset. Fall back to a no-op
	// tracker so the IndexPhase steps still execute. Issue: warm-path
	// daemon returns ~31k fewer findings than in-process on Signal-
	// Android because ModuleDeadCode / cross-file rules see nil Graph
	// / CodeIndex.
	hostTracker := host.Tracker
	if hostTracker == nil {
		hostTracker = perf.New(false)
	}
	var crossTracker perf.Tracker
	if hasIndexBackedCrossFileRule || hasParsedFilesRule {
		crossTracker = hostTracker.Serial("crossFileAnalysis")
	}
	// Mirror the bundle-hit gate for moduleAwareAnalysis: when
	// warm.cross is non-nil the module phase is skipped, so opening
	// the parent scope just produces a wall-clock measurement of
	// "everything else after parse" with no useful children.
	var moduleTracker perf.Tracker
	if hasModuleAwareRule && warm.cross == nil {
		moduleTracker = hostTracker.Serial("moduleAwareAnalysis")
	}
	scanRoot := "."
	if len(args.Paths) > 0 {
		scanRoot = args.Paths[0]
	}
	moduleNeeds := rules.CollectModuleAwareNeeds(args.ActiveRules)
	// When warm.cross is non-nil, the early bundle preview has
	// confirmed a stored
	// bundle that runDispatchOrLoadBundle will Load with the same
	// runFP. Both DispatchPhase and CrossFilePhase short-circuit on
	// the bundle hit, and runAndroidPhaseAndMerge /
	// runKotlinPluginRulesAndMerge skip when bundleHit=true. Module-
	// aware rules run through the same dispatch+crossfile path, so
	// they also won't fire. Skipping the module-index build here
	// avoids ~300-400 ms of crossFileAnalysis time on kotlin-corpus
	// warm+ABI.
	buildModuleIndex := hasModuleAwareRule && warm.cross == nil
	buildCodeIndex := warm.cross == nil &&
		(hasIndexBackedCrossFileRule || moduleNeeds.NeedsIndex || customRulesMayNeedCodeIndex(args))
	indexInput := IndexInput{
		CustomRuleJars:           len(args.CustomRuleJars) > 0,
		ParseResult:              parseResult,
		Preparse:                 host.Preparse,
		PrebuiltResolver:         host.PrebuiltResolver,
		PrebuiltLibraryFacts:     host.PrebuiltLibraryFacts,
		PrebuiltAndroidProject:   host.PrebuiltAndroidProject,
		LibraryFactsCache:        host.LibraryFactsCache,
		CodeIndexCache:           host.CodeIndexCache,
		CodeIndexSnapshotLoader:  host.CodeIndexSnapshotLoader,
		CodeIndexSnapshotSaver:   host.CodeIndexSnapshotSaver,
		XMLFilesLoader:           host.XMLFilesLoader,
		JavaSourceIndexCache:     host.JavaSourceIndexCache,
		ResolverCache:            host.ResolverCache,
		ResolverFingerprintCache: host.ResolverFingerprintCache,
		AndroidProjectCache:      host.AndroidProjectCache,
		CrossFileCacheDir:        host.CrossFileCacheDir,
		CrossFindingsCacheDir:    host.CrossFindingsCacheDir,
		CrossFindingsRootKey:     cacheRootKey(host.CrossFindingsCacheRepoDir, args.Paths),
		TypeIndexCacheDir:        host.TypeIndexCacheDir,
		ResidentFileTypeInfo:     host.ResidentFileTypeInfo,
		Reporter:                 host.Reporter,
		Tracker:                  host.Tracker,
		Verbose:                  host.Reporter.VerboseEnabled(),
		FIRCheckBroker:           host.FIRCheckBroker,
		FIRIncrementalDir:        host.FIRIncrementalDir,
		BuildCodeIndex:           buildCodeIndex,
		CrossFileParentTracker:   crossTracker,
		CrossFileJobsFlag:        args.Workers,
		CrossFileJavaPaths:       args.JavaPaths,
		GeneratedSourceDirs:      args.GeneratedSourceDirs,
		IncludeGenerated:         args.IncludeGenerated,
		ParseCache:               host.ParseCache,
		BuildModuleIndex:         buildModuleIndex,
		// Skip buildBaseResolver on bundle-hit candidates: the early
		// preview has already proved a stored bundle will hit, so
		// result.Resolver is never read by the downstream dispatch /
		// cross-file / Android / kotlin-plugin work (all gated on
		// bundleHit). Saves ~128 ms on kotlin-corpus warm+ABI.
		SkipBaseResolver:    warm.cross != nil,
		ModuleParentTracker: moduleTracker,
		ModuleScanRoot:      scanRoot,
		ModuleJobsFlag:      args.Workers,
		ModuleHasAwareRule:  hasModuleAwareRule,
		GradleModelDir:      args.GradleModelDir,
		NoGradleModel:       args.NoGradleModel,
		ModuleGraphModel:    args.ModuleGraphModel,
		InputTypesPath:      args.InputTypesPath,
		OracleClasspath:     args.OracleClasspath,
		OracleSourceDirs:    args.OracleSourceDirs,
		OracleJvmTarget:     args.OracleJvmTarget,
		OracleKotlin:        args.OracleKotlin,
		NoCacheOracle:       args.NoCacheOracle,
		Thorough:            args.TargetedResolution,
	}
	wireOracleHandles(&indexInput, args, host)
	if warm.result == nil {
		wireAnalysisCacheLookup(&indexInput, args, host)
	}
	wireRuleHashInputs(&indexInput, args, host)
	runTestHookIndexInput(indexInput)
	indexResult, err := IndexPhase{Workers: args.Workers}.Run(ctx, indexInput)
	if err != nil {
		return IndexResult{}, err
	}
	if moduleTracker != nil && (indexResult.Graph == nil || len(indexResult.Graph.Modules) == 0) {
		moduleTracker.End()
		moduleTracker = nil
	}
	indexResult.CrossFileParentTracker = crossTracker
	indexResult.ModuleParentTracker = moduleTracker
	completeRunProjectIndexResult(args, host, warm, &indexResult)
	if n := invalidateResolverDependents(&indexResult); n > 0 && host.Reporter != nil {
		host.Reporter.Verbosef("verbose: analysis cache: re-analyzing %d cached files whose resolver facts changed\n", n)
	}
	if n := invalidateBundleResolverDependents(&indexResult, priorBundleManifestLoader(args, host)); n > 0 && host.Reporter != nil {
		host.Reporter.Verbosef("verbose: findings bundle: %d files resolve through declarations changed since the bundle was saved\n", n)
	}
	return indexResult, nil
}

func endProjectAnalysisTrackers(indexResult IndexResult) {
	if indexResult.CrossFileParentTracker != nil {
		indexResult.CrossFileParentTracker.End()
	}
	if indexResult.ModuleParentTracker != nil {
		indexResult.ModuleParentTracker.End()
	}
}

func completeRunProjectIndexResult(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult *IndexResult) {
	if host.Oracle != nil && indexResult.Oracle == nil {
		indexResult.Oracle = host.Oracle
	}
	if host.OracleBlobHash != nil && indexResult.OracleBlobHash == nil {
		indexResult.OracleBlobHash = host.OracleBlobHash
	}
	if host.OracleDaemon != nil && indexResult.Daemon == nil {
		indexResult.Daemon = host.OracleDaemon
	}
	indexResult.Cache = host.AnalysisCache
	indexResult.CacheBackgroundSave = host.BackgroundSave
	indexResult.Jobs = args.Workers
	indexResult.ProfileDispatch = args.ProfileDispatch
	indexResult.EmitPerFileStats = args.EmitPerFileStats
	indexResult.SkipRuleTiming = !args.ShowPerf && !args.PerfRules && !args.ProfileDispatch && (host.Tracker == nil || !host.Tracker.IsEnabled())
	indexResult.Reporter = host.Reporter
	indexResult.Tracker = host.Tracker
	// WarmCrossFindings carries the pre-loaded findings forward to
	// runDispatchOrLoadBundle so it can short-circuit the disk Load
	// when previewPostParseBundleHit already produced the bundle.
	// Lifted out of the warm.result branch (which gates on the
	// analysis-cache hit) because the early bundle preview runs
	// independently and may populate warm.cross even when warm.result
	// is nil. Without this lift, warm+ABI on a cold-analysis-cache
	// daemon would Load the bundle twice — once in the preview, once
	// in runDispatchOrLoadBundle's cacheHitFullBundle path.
	if warm.cross != nil {
		indexResult.WarmCrossFindings = warm.cross
		indexResult.WarmCrossFindingsAreBundle = warm.crossIsFullBundle
	}
	if warm.result != nil {
		indexResult.CacheResult = warm.result
		indexResult.RuleHash = warm.ruleHash
		indexResult.CacheFilePath = host.AnalysisCacheFilePath
		indexResult.CacheStats = warm.stats
	}
	if host.AnalysisCache == nil {
		return
	}
	indexResult.CacheFilePath = host.AnalysisCacheFilePath
	indexResult.CacheScanPaths = args.Paths
	indexResult.Version = args.Version
	if indexResult.RuleHash == "" {
		indexResult.RuleHash = projectAnalysisCacheRuleHash(args, host, false)
	}
}

func loadJavaSemanticFacts(ctx context.Context, args ProjectArgs, host ProjectHostState, javaFiles []*scanner.File, indexResult *IndexResult) error {
	if host.JavaSemanticFacts != nil {
		indexResult.JavaSemanticFacts = host.JavaSemanticFacts
		return nil
	}
	if host.JavaSemanticFactsLoader == nil || !api.NeedsJavaFacts(args.ActiveRules) || len(javaFiles) == 0 {
		return nil
	}
	facts, warning, err := host.JavaSemanticFactsLoader(ctx, args.Paths, javaFiles, indexResult.LibraryFacts, host.Tracker)
	if err != nil {
		return fmt.Errorf("java semantic facts: %w", err)
	}
	if warning != "" {
		host.Reporter.Warnf("warning: %s\n", warning)
	} else if facts != nil {
		host.Reporter.Verbosef("verbose: Java semantic facts loaded (%d calls, %d classes)\n", len(facts.Calls), len(facts.Classes))
	}
	indexResult.JavaSemanticFacts = facts
	return nil
}

func runProjectParsePhase(ctx context.Context, args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (ParseResult, error) {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		kotlinPaths = warm.kotlinPaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		javaPaths = warm.javaPaths
	}
	if canSkipRunProjectParse(args, host, warm) {
		host.Reporter.Verbosef("verbose: Skipped parse; findings cache covers %d files and no active phase needs parsed sources\n", len(warm.filePaths))
		if host.Tracker != nil {
			host.Tracker.TrackVoid("parse", func() {})
		}
		return ParseResult{
			Config:      args.Config,
			ActiveRules: args.ActiveRules,
			KotlinFiles: filesForPaths(kotlinPaths, scanner.LangKotlin),
			KotlinPaths: append([]string(nil), kotlinPaths...),
			JavaFiles:   filesForPaths(javaPaths, scanner.LangJava),
			Paths:       args.Paths,

			PartialSources: true,
		}, nil
	}
	allowCrossFile := warm.cross != nil
	if !allowCrossFile {
		allowCrossFile, _ = warmCrossVerdict(args, host, warm)
	}
	allowResourceSource := allowWarmResourceSourceDelta(args, host, warm)
	missOnly := CanParseOnlyCacheMisses(args.ActiveRules, warm.result, warm.result != nil, allowCrossFile, allowResourceSource)
	if missOnly {
		kotlinPaths = CacheMissPaths(kotlinPaths, warm.result)
		javaPaths = CacheMissPaths(javaPaths, warm.result)
		host.Reporter.Verbosef("verbose: Parsing %d cache-miss files; findings cache covers %d/%d files\n", len(kotlinPaths), warm.result.TotalCached, warm.result.TotalFiles)
	} else if warm.result != nil && warm.result.TotalCached > 0 {
		host.Reporter.Verbosef("verbose: Parse miss-only unavailable: %s (cross=%t resourceSource=%t)\n",
			ParsedSourceBlockReason(args.ActiveRules, allowCrossFile, allowResourceSource), allowCrossFile, allowResourceSource)
	}
	// The cross-file phase collects Java on its own, after the resolver is
	// built; a rule that needs Java before dispatch (the resolver indexes
	// Java classes, #1885) needs it from the parse phase.
	skipJavaCollection := len(javaPaths) == 0 && allowCrossFile && !NeedsJavaBeforeDispatch(args.ActiveRules)
	parseInput := projectParseInput(args, host, kotlinPaths, javaPaths, skipJavaCollection)
	parsed, ok := host.Preparse.Take(parseInput)
	if !ok {
		var err error
		if parsed, err = (ParsePhase{Workers: args.Workers}).Run(ctx, parseInput); err != nil {
			return parsed, err
		}
	}
	// Only the misses parsed: hashing this result would key the bundle on
	// the misses alone, so a later state whose misses match loads this
	// state's findings although other files changed since.
	parsed.PartialSources = parsed.PartialSources || missOnly
	return parsed, nil
}

// projectParseInput is the parse phase input for the given paths. The background parse
// (StartPreparse) builds its input here too, so the two cannot drift apart.
func projectParseInput(args ProjectArgs, host ProjectHostState, kotlinPaths, javaPaths []string, skipJavaCollection bool) ParseInput {
	return ParseInput{
		Config:              args.Config,
		Paths:               args.Paths,
		ActiveRules:         args.ActiveRules,
		IncludeGenerated:    args.IncludeGenerated,
		GeneratedSourceDirs: args.GeneratedSourceDirs,
		KotlinPaths:         kotlinPaths,
		JavaPaths:           javaPaths,
		Workers:             args.Workers,
		SkipJavaCollection:  skipJavaCollection,
		Reporter:            host.Reporter,
		Tracker:             host.Tracker,
		ParseCache:          host.ParseCache,
		ResidentFiles:       host.ResidentFiles,
	}
}

func allowWarmResourceSourceDelta(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) bool {
	if !HasResourceSourceRules(args.ActiveRules) || warm.result == nil || len(warm.filePaths) == 0 {
		return true
	}
	if host.AndroidCacheDir == "" || warm.ruleHash == "" {
		return false
	}
	project := host.PrebuiltAndroidProject
	if project == nil {
		project = cachedDetectAndroidProject(args, host)
	}
	if project == nil || project.IsEmpty() || len(project.ResDirs) == 0 {
		return false
	}
	_, libraryFactsFP := preparseProjectFingerprints(args, host)
	if len(warm.result.CachedHashes) > 0 {
		return true
	}
	ruleHash := androidDiskRuleHash(warm.ruleHash, args, host)
	if EnsureWarmResourceSourceBundleWithHashes(
		host.AndroidCacheDir,
		warm.filePaths,
		project.ResDirs,
		warm.result.CachedHashes,
		ruleHash,
		libraryFactsFP,
		host.JavaSemanticFacts.Fingerprint(),
	) {
		return true
	}
	return HasWarmResourceSourceBundleManifest(
		host.AndroidCacheDir,
		warm.filePaths,
		project.ResDirs,
		ruleHash,
		libraryFactsFP,
		host.JavaSemanticFacts.Fingerprint(),
	)
}

func buildWarmAnalysisCachePlan(args ProjectArgs, host ProjectHostState) warmAnalysisCachePlan {
	if host.AnalysisCache == nil || !host.AnalysisCacheLookup {
		return warmAnalysisCachePlan{}
	}
	// Project-hosted oracle runs refresh facts inside IndexPhase. A findings
	// lookup before that refresh would key on prior facts and could skip parsing
	// a dependent whose semantics changed, so defer lookup to IndexPhase.
	if args.OracleEnabled {
		return warmAnalysisCachePlan{}
	}
	kotlinPaths, javaPaths := warmSourcePaths(args)
	filePaths := warmCacheFilePaths(args, kotlinPaths, javaPaths)
	ruleHash := projectAnalysisCacheRuleHash(args, host, args.EditorConfigEnabled)
	result, stats := warmAnalysisCacheResult(args, host, filePaths, ruleHash)
	plan := warmAnalysisCachePlan{
		cache:       host.AnalysisCache,
		result:      result,
		stats:       stats,
		ruleHash:    ruleHash,
		filePaths:   filePaths,
		kotlinPaths: kotlinPaths,
		javaPaths:   javaPaths,
	}
	ok, cols := loadWarmCrossFindings(args, host, plan)
	plan.crossChecked, plan.crossAllowed = true, ok
	if ok {
		plan.cross = cols
	}
	return plan
}

// warmCrossVerdict is loadWarmCrossFindings for warm, reusing the verdict the
// plan recorded when it has one.
func warmCrossVerdict(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (bool, *scanner.FindingColumns) {
	if warm.crossChecked {
		return warm.crossAllowed, warm.cross
	}
	return loadWarmCrossFindings(args, host, warm)
}

func warmAnalysisCacheResult(args ProjectArgs, host ProjectHostState, filePaths []string, ruleHash string) (*cache.Result, *cache.Stats) {
	if host.AnalysisCacheResult != nil && host.AnalysisCacheRuleHash == ruleHash && host.AnalysisCacheResult.TotalFiles == len(filePaths) {
		stats := host.AnalysisCacheStats
		if stats == nil {
			stats = &cache.Stats{
				Cached:    host.AnalysisCacheResult.TotalCached,
				Total:     host.AnalysisCacheResult.TotalFiles,
				LoadDurMs: 0,
			}
			if stats.Total > 0 {
				stats.HitRate = float64(stats.Cached) / float64(stats.Total)
			}
		}
		host.Reporter.Verbosef("verbose: Cache: %d/%d files cached (%d%% hit rate, reused)\n",
			host.AnalysisCacheResult.TotalCached, host.AnalysisCacheResult.TotalFiles, cacheHitPercent(host.AnalysisCacheResult))
		return host.AnalysisCacheResult, stats
	}
	start := time.Now()
	var result *cache.Result
	if host.AnalysisCacheDirty != nil {
		result = host.AnalysisCache.CheckFilesIncrementalWithOracle(filePaths, host.AnalysisCacheDirty, ruleHash, host.OracleBlobHash, args.Paths...)
	} else {
		result = host.AnalysisCache.CheckFilesWithOracle(filePaths, ruleHash, host.OracleBlobHash, args.Paths...)
	}
	stats := &cache.Stats{
		Cached:    result.TotalCached,
		Total:     result.TotalFiles,
		LoadDurMs: 0,
	}
	if result.TotalFiles > 0 {
		stats.HitRate = float64(result.TotalCached) / float64(result.TotalFiles)
	}
	host.Reporter.Verbosef("verbose: Cache: %d/%d files cached (%d%% hit rate)\n",
		result.TotalCached, result.TotalFiles, cacheHitPercent(result))
	if host.Tracker != nil {
		perf.AddEntry(host.Tracker, "cacheCheck", time.Since(start))
	}
	return result, stats
}

func cacheHitPercent(result *cache.Result) int {
	if result == nil || result.TotalFiles == 0 {
		return 0
	}
	return 100 * result.TotalCached / result.TotalFiles
}

func warmSourcePaths(args ProjectArgs) ([]string, []string) {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		if collected, err := scanner.CollectKotlinFiles(args.Paths, nil); err == nil {
			kotlinPaths = collected
		}
	}
	kotlinPaths = filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	javaPaths := args.JavaPaths
	if javaPaths == nil && NeedsJavaBeforeDispatch(args.ActiveRules) {
		if collected, err := scanner.CollectJavaFiles(args.Paths, nil); err == nil {
			javaPaths = collected
		}
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	return kotlinPaths, javaPaths
}

func warmCacheFilePaths(args ProjectArgs, kotlinPaths, javaPaths []string) []string {
	filePaths := make([]string, 0, len(kotlinPaths)+len(javaPaths))
	filePaths = append(filePaths, kotlinPaths...)
	if NeedsJavaBeforeDispatch(args.ActiveRules) {
		filePaths = append(filePaths, javaPaths...)
	}
	return filePaths
}

func canSkipRunProjectParse(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) bool {
	if warm.result == nil || warm.result.TotalFiles == 0 || warm.result.TotalCached != warm.result.TotalFiles {
		return false
	}
	if len(warm.result.CachedPaths) != len(warm.filePaths) {
		return false
	}
	allowCrossFile := warm.cross != nil
	if !allowCrossFile {
		var loaded *scanner.FindingColumns
		allowCrossFile, loaded = warmCrossVerdict(args, host, warm)
		warm.cross = loaded
	}
	allowResourceSource := allowWarmResourceSourceDelta(args, host, warm)
	if RulesNeedParsedSource(args.ActiveRules, allowCrossFile, allowResourceSource) {
		host.Reporter.Verbosef("verbose: Parse skip unavailable: active rule requires parsed source: %s\n", ParsedSourceBlockReason(args.ActiveRules, allowCrossFile, allowResourceSource))
		return false
	}
	return true
}

// testHookLoadWarmCrossFindings, when set by a test, runs on every
// loadWarmCrossFindings call.
var testHookLoadWarmCrossFindings func()

func loadWarmCrossFindings(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) (bool, *scanner.FindingColumns) {
	if testHookLoadWarmCrossFindings != nil {
		testHookLoadWarmCrossFindings()
	}
	if !RulesNeedCrossOrParsedFiles(args.ActiveRules) {
		return true, nil
	}
	if host.CrossFileCacheDir == "" || host.CrossFindingsCacheDir == "" || warm.ruleHash == "" {
		return false, nil
	}
	crossRuleHash := crossFindingsRuleHash(warm.ruleHash, cacheRootKey(host.CrossFindingsCacheRepoDir, args.Paths))
	meta, ok := scanner.LoadCurrentCrossFileCacheMeta(host.CrossFileCacheDir)
	if !ok {
		return false, nil
	}
	// Cross findings are only valid for the files the index was built from.
	// After a delete or rename every remaining file can still be a per-file
	// cache hit (or a lexically irrelevant miss), and so can a file returned
	// to an earlier version (#1820), so compare the indexed Kotlin/Java paths
	// and contents with the current ones before any reuse.
	sourcePaths := crossIndexSourcePaths(args, warm)
	if !coversWarmSources(meta, sourcePaths, warm) {
		return false, nil
	}
	// XML layouts, manifests and navigation graphs feed class references into
	// the same index, and an XML edit leaves every Kotlin/Java per-file cache
	// entry valid. Compare their content hashes too. The daemon's resident
	// XML loader makes this free until a watcher event bumps its version.
	if !meta.CoversXMLFiles(warmXMLFiles(host, warm)) {
		return false, nil
	}
	if warm.result != nil && warm.result.TotalFiles > 0 && warm.result.TotalCached != warm.result.TotalFiles {
		missPaths := CacheMissPaths(warm.filePaths, warm.result)
		// The last-value slot is read without its key, so its reuse key must
		// show the same rules and tag meaning (#1893).
		if cols, tags, reuseKey, ok := scanner.LoadLastCrossFindings(host.CrossFindingsCacheDir); ok && reuseKey == lexicalReuseKey(crossRuleHash) && canReuseCrossFindingsForLexicallyIrrelevantMisses(args.ActiveRules, missPaths, tags) {
			return true, &cols
		}
		return false, nil
	}
	cols, ok := scanner.LoadCrossFindings(host.CrossFindingsCacheDir, scanner.CrossFindingsKey(meta.Fingerprint, crossRuleHash))
	if !ok {
		return false, nil
	}
	return true, &cols
}

// runFixupPhase invokes FixupPhase when one of the fix knobs is set.
// Fixup runs after Android merge so cached/delta findings paths
// receive on-disk fixes too — symmetric with the CLI's ordering.
func runFixupPhase(ctx context.Context, args ProjectArgs, crossFile CrossFileResult) (FixupResult, error) {
	if !args.Fix && !args.FixBinary && !args.DryRun {
		return FixupResult{CrossFileResult: crossFile}, nil
	}
	res, err := FixupPhase{}.Run(ctx, FixupInput{
		CrossFileResult: crossFile,
		Apply:           args.Fix && !args.DryRun,
		ApplyBinary:     args.FixBinary,
		Suffix:          args.FixSuffix,
		MaxFixLevel:     args.MaxFixLevel,
		DryRunBinary:    args.DryRun,
		CountOnly:       args.DryRun,
	})
	if err != nil {
		return FixupResult{}, fmt.Errorf("fixup: %w", err)
	}
	return res, nil
}

// validateAndDefaultStreaming checks RunProjectStreaming's preconditions
// and resolves the StartTime / Format defaults. Extracted to keep the
// orchestrator under the gocyclo budget.
func validateAndDefaultStreaming(ctx context.Context, in ProjectInput, out io.Writer) (time.Time, string, error) {
	if out == nil {
		return time.Time{}, "", fmt.Errorf("RunProjectStreaming: out writer is nil")
	}
	if err := ctx.Err(); err != nil {
		return time.Time{}, "", err
	}
	args := in.Args
	if args.Config == nil {
		return time.Time{}, "", fmt.Errorf("RunProject: Config is required")
	}
	if len(args.ActiveRules) == 0 {
		return time.Time{}, "", fmt.Errorf("RunProject: ActiveRules is empty")
	}
	if len(args.Paths) == 0 {
		return time.Time{}, "", fmt.Errorf("RunProject: Paths is empty")
	}
	startTime := args.StartTime
	if startTime.IsZero() {
		startTime = time.Now()
	}
	format := args.Format
	if format == "" {
		format = "json"
	}
	return startTime, format, nil
}

// parseCacheCounters extracts the cumulative Hits/Misses pair from a
// *scanner.ParseCache. nil pc returns (0, 0). RunProject snaps these
// before and after the run so the delta is the per-call accounting.
func parseCacheCounters(pc *scanner.ParseCache) (int64, int64) {
	if pc == nil {
		return 0, 0
	}
	s := pc.Stats()
	return s.Hits, s.Misses
}

// projectRuleHash mirrors IndexPhase.computeRuleHash for the daemon's
// AnalysisCache write-back path. RuleHash is set on the saved cache so
// subsequent CLI lookups reject the cache when the rule set / config
// has drifted.
func projectRuleHash(activeRules []*api.Rule, cfg *config.Config) string {
	return projectRuleHashWithEditorConfig(activeRules, cfg, false)
}

func projectRuleHashWithEditorConfig(activeRules []*api.Rule, cfg *config.Config, editorConfigEnabled bool) string {
	return withOracleIdentity(cache.ComputeCacheKeyHash(cacheRuleNames(activeRules, false), cfg, editorConfigEnabled), nil)
}

// withOracleIdentity folds the krit-fir jar and oracle schema identity into a
// rule hash, so oracle-derived findings never replay across a jar upgrade.
func withOracleIdentity(ruleHash string, scanPaths []string) string {
	return hashutil.HashHex([]byte(ruleHash + "|" + oracle.CacheIdentity(scanPaths)))[:16]
}

// withProjectRootIdentity folds whether scanPaths lie under a marked project
// root into a rule hash. Under one, rules read paths relative to it
// (projectPath, rule excludes); without one, absolute paths. Adding or
// removing a marker therefore changes verdicts, and the per-file, cross-file
// and Android caches keyed on the rule hash must miss (#1834). Only the
// marker's presence counts, so a checkout moved whole keeps its hash and its
// relocated cache (#1814).
func withProjectRootIdentity(ruleHash string, scanPaths []string) string {
	if _, marked := projectroot.FindMarked(scanPaths); marked {
		return hashutil.HashHex([]byte(ruleHash + "|root=marked"))[:16]
	}
	return ruleHash
}

// markedRoot returns the marked project root of scanPaths, or "" when it is
// unmarked. Like projectroot.Find it looks at the first scan path only.
func markedRoot(scanPaths []string) string {
	root, _ := projectroot.FindMarked(scanPaths)
	return root
}

// cacheRootKey spells the marked root of scanPaths for a disk cache kept in
// repo's state directory: "" when the root is unmarked or is repo, otherwise
// the root relative to repo (absolute outside it). The daemon keeps its
// caches under a fixed repo while a nested marker can move the root that
// rule excludes match against, so those caches must key on it (#1855); a
// checkout moved whole keeps the relative spelling (#1814).
func cacheRootKey(repo string, scanPaths []string) string {
	root := markedRoot(scanPaths)
	if root == "" || repo == "" {
		return ""
	}
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	if root == repo {
		return ""
	}
	if rel, err := filepath.Rel(repo, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return root
}

// androidDiskRuleHash is the Android phase's rule hash, keyed on the marked
// root when AndroidCacheDir lives under another repo (cacheRootKey). Every
// Android disk entry, the project and Gradle bundles included, keys on it.
func androidDiskRuleHash(ruleHash string, args ProjectArgs, host ProjectHostState) string {
	return withCacheRootKey(ruleHash, cacheRootKey(host.AndroidCacheRepoDir, args.Paths))
}

// withCacheRootKey folds a cacheRootKey into ruleHash; an empty key or rule
// hash leaves it unchanged.
func withCacheRootKey(ruleHash, rootKey string) string {
	if rootKey == "" || ruleHash == "" {
		return ruleHash
	}
	return hashutil.HashHex([]byte(ruleHash + "|cacheroot=" + rootKey))[:16]
}

// crossFindingsRuleHash is the cross-file findings cache's rule hash, keyed
// on the marked root when that cache lives under another repo (#2238).
func crossFindingsRuleHash(ruleHash, rootKey string) string {
	return withCacheRootKey(ruleHash, rootKey)
}

// bundleRulesHash is the findings-bundle RunFingerprint's rule hash, keyed
// on the marked root when the bundle lives under another repo (cacheRootKey).
func bundleRulesHash(args ProjectArgs, host ProjectHostState) string {
	rulesHash := projectRuleHashForArgs(args, false)
	if key := cacheRootKey(host.FindingsBundleCacheRoot, args.Paths); key != "" {
		return hashutil.HashHex([]byte(rulesHash + "|cacheroot=" + key))[:16]
	}
	return rulesHash
}

// noTypeOracleCacheMarker is folded into the rule-name list of a
// --no-type-oracle run. Findings produced without oracle facts differ from
// oracle-backed ones, so the two must never share a cache entry.
const noTypeOracleCacheMarker = "\x00mode:no-type-oracle"

func cacheRuleNames(activeRules []*api.Rule, noTypeOracle bool) []string {
	ruleNames := make([]string, 0, len(activeRules)+1)
	for _, r := range activeRules {
		if r != nil {
			ruleNames = append(ruleNames, r.ID)
		}
	}
	if noTypeOracle {
		ruleNames = append(ruleNames, noTypeOracleCacheMarker)
	}
	// The default SDK levels (krit --min-sdk / --target-sdk) change what
	// SDK-dependent rules report on files whose build declares none, with
	// or without an Android project to fingerprint.
	if def := android.DefaultSDKLevels(); !def.IsZero() {
		ruleNames = append(ruleNames, fmt.Sprintf("%s%d/%d", defaultSDKLevelsCacheMarker, def.MinSdk, def.TargetSdk))
	}
	return ruleNames
}

// defaultSDKLevelsCacheMarker prefixes the default SDK levels in the cache rule names.
const defaultSDKLevelsCacheMarker = "\x00default-sdk-levels:"

// projectRuleHashForArgs is projectRuleHashWithEditorConfig for a hosted run:
// it additionally separates --no-type-oracle runs from oracle-backed ones.
func projectRuleHashForArgs(args ProjectArgs, editorConfigEnabled bool) string {
	return withPerFileModuleGraph(withProjectRootIdentity(withOracleIdentity(cache.ComputeCacheKeyHash(cacheRuleNames(args.ActiveRules, args.NoTypeOracle), args.Config, editorConfigEnabled), args.Paths), args.Paths), args.ActiveRules, args.Paths, args.ModuleGraphModel)
}

// projectAnalysisCacheRuleHash is the rule hash that keys the per-file analysis cache. It matches what IndexPhase
// computes, so it adds the project's SDK levels and library facts on top of projectRuleHashForArgs.
func projectAnalysisCacheRuleHash(args ProjectArgs, host ProjectHostState, editorConfigEnabled bool) string {
	project := preparseAndroidProject(args, host)
	if project == nil {
		return projectRuleHashForArgs(args, editorConfigEnabled)
	}
	_, libraryFactsFP := preparseProjectFingerprints(args, host)
	return withProjectFacts(projectRuleHashForArgs(args, editorConfigEnabled), project, libraryFactsFP, args.Paths)
}

// wireAnalysisCacheLookup turns on IndexPhase.runCacheLoad when the
// host opted into lookup mode. runCacheLoad populates CacheResult so
// DispatchPhase can skip per-file rule execution on hits; the
// existing post-IndexPhase write-back wiring stays unchanged.
//
// Cache-config fields are derived from args here (rule names from
// ActiveRules, config from args.Config, scan paths from args.Paths)
// to match how the CLI runner populates the same IndexInput slots.
// RuleHash drift between daemon and CLI is the load-bearing risk
// flagged in #126 — feeding both code paths through identical inputs
// keeps the hash byte-stable.
func wireAnalysisCacheLookup(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if host.AnalysisCache == nil || !host.AnalysisCacheLookup {
		return
	}
	in.CacheEnabled = true
	in.PreloadedAnalysisCache = host.AnalysisCache
	in.CacheFilePath = host.AnalysisCacheFilePath
	in.CacheScanPaths = args.Paths
	in.CacheConfig = args.Config
	in.CacheEditorConfigEnabled = args.EditorConfigEnabled
	in.CacheRuleNames = cacheRuleNames(args.ActiveRules, args.NoTypeOracle)
	in.CacheDirty = host.AnalysisCacheDirty
}

// wireRuleHashInputs fills the fields IndexPhase derives RuleHash from when
// no cache lookup is wired. RuleHash still keys the cross-file findings
// cache, and a hash without the config would replay findings across config
// changes (#1893). Same inputs as wireAnalysisCacheLookup.
func wireRuleHashInputs(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if in.CacheRuleNames != nil || (!args.NoTypeOracle && host.CrossFindingsCacheDir == "") {
		return
	}
	in.CacheRuleNames = cacheRuleNames(args.ActiveRules, args.NoTypeOracle)
	in.CacheConfig = args.Config
	in.CacheEditorConfigEnabled = args.EditorConfigEnabled
}

// wireOracleHandles fills in the oracle-related IndexInput fields when
// the caller opted in via args.OracleEnabled and the host supplied a
// daemon handle. Extracted from RunProject to keep its cyclomatic
// complexity manageable.
func wireOracleHandles(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if !args.OracleEnabled {
		return
	}
	// --input-types points at a prebuilt oracle JSON; skip the JVM
	// daemon entirely so runOracle takes the auto-detect path that
	// honours InputTypesPath. The user-supplied dump is the source of
	// truth for this call — burning JVM time would be wasted work and
	// would also lose any oracle deltas the dump captured.
	if args.InputTypesPath != "" {
		in.OracleEnabled = true
		in.OracleScanPaths = args.Paths
		return
	}
	if host.OracleDaemon == nil {
		return
	}
	in.OracleEnabled = true
	in.UseDaemon = true
	in.PrebuiltOracleDaemon = host.OracleDaemon
	in.OracleScanPaths = args.Paths
}

// deltaManifestData carries the precomputed per-file inputs the delta
// planner needs. Populated by buildManifestData before dispatch so
// runDispatchOrLoadBundle can quickly compare against the prior run.
type deltaManifestData struct {
	enabled          bool
	manifestKey      string
	contentHashes    map[string]string
	structuralFPs    map[string]string
	oracleBlobHashes map[string]string
	fileStats        map[string]scanner.FileStat
	// abiHashes is per-file public-ABI hash (Kotlin files only).
	// Computed lazily by buildManifestData and persisted in
	// FindingsBundleManifest.AbiHashes. The oracle freshness gate
	// uses (eventually) this map to distinguish body-only edits from
	// public-API edits; v1 only records the data.
	abiHashes map[string]string
	// declHashes is per-file resolver-visible declaration hash (see
	// scanner.FindingsBundleManifest.DeclHashes). Unlike the other maps it is
	// filled when the manifest is saved.
	declHashes map[string]string
}

// buildManifestData prepares per-file content + structural fingerprints
// for the delta planner. Returns the inputs whether or not the bundle
// cache is enabled — callers gate on enabled before persisting.
//
// On warm runs that parse only cache misses (runProjectParsePhase's
// CanParseOnlyCacheMisses path), parseResult.{Kotlin,Java}Files holds
// just the dirty files. The cached-but-unparsed paths still belong in
// the persisted manifest — otherwise the next analyze's
// prepopulatedSourcePaths reads a manifest that knows about only the
// last-edited file and the source set collapses to a single path
// (issue #254). We carry those entries forward from the prior
// manifest's ContentHashes / StructuralFPs maps, which are stable for
// any non-dirty cached file by construction (cached == content hash
// unchanged).
//
// readBound is a time no later than the first source read of this run. A
// file whose mtime is not safely before it may have been written while the
// run was reading it, so its stat is recorded racily clean (see
// racyCleanStat) and can never vouch for the content this run analyzed. A
// zero readBound disables the check.
func buildManifestData(args ProjectArgs, host ProjectHostState, parseResult ParseResult, readBound time.Time, bundleEnabled bool) deltaManifestData {
	if !bundleEnabled {
		return deltaManifestData{}
	}
	parsedByPath := make(map[string]*scanner.File, len(parseResult.KotlinFiles)+len(parseResult.JavaFiles))
	for _, f := range parseResult.KotlinFiles {
		if f != nil {
			parsedByPath[f.Path] = f
		}
	}
	for _, f := range parseResult.JavaFiles {
		if f != nil {
			parsedByPath[f.Path] = f
		}
	}
	total := len(parsedByPath) + len(host.PriorContentHashes)
	contentHashes := make(map[string]string, total)
	structuralFPs := make(map[string]string, total)
	var oracleBlobHashes map[string]string
	if host.OracleBlobHash != nil {
		oracleBlobHashes = make(map[string]string, total)
	}
	fileStats := make(map[string]scanner.FileStat, total)
	abiHashes := make(map[string]string, len(parseResult.KotlinFiles))
	dirty := dirtyPathSet(host.SourceSetDirty)
	priorAbi := host.PriorAbiHashes
	prewarmStructuralFingerprints(host.PriorStructuralFPs, dirty, parseResult.KotlinFiles, parseResult.JavaFiles)
	for path, f := range parsedByPath {
		contentHashes[path] = priorOrCompute(host.PriorContentHashes, dirty, path, func() string {
			return hashutil.Default().HashContent(path, f.Content)
		})
		structuralFPs[path] = priorOrCompute(host.PriorStructuralFPs, dirty, path, func() string {
			return scanner.FileStructuralFingerprint(f)
		})
		recordOracleBlobHash(oracleBlobHashes, host.PriorOracleBlobHashes, dirty, path, host.OracleBlobHash)
		if st, ok := statForPathRacy(path, readBound); ok {
			fileStats[path] = st
		}
		if f != nil && f.Language == scanner.LangKotlin {
			abiHashes[path] = priorOrCompute(priorAbi, dirty, path, func() string {
				return arch.HashAbiSignatures(arch.ExtractAbiSignatures([]*scanner.File{f}))
			})
		}
	}
	for path, hash := range host.PriorContentHashes {
		if _, parsed := parsedByPath[path]; parsed {
			continue
		}
		if dirty != nil && dirty[path] {
			// Dirty AND not parsed — the file was likely deleted or
			// became unreadable. Dropping the entry here prevents a
			// ghost path from haunting the next manifest read.
			continue
		}
		contentHashes[path] = hash
		if fp, ok := host.PriorStructuralFPs[path]; ok {
			structuralFPs[path] = fp
		}
		recordOracleBlobHash(oracleBlobHashes, host.PriorOracleBlobHashes, dirty, path, host.OracleBlobHash)
		// Reuse host.PriorFileStats for carry-forward when populated
		// (daemon path post-#590). By construction these files are
		// NOT in the dirty set — neither the watcher saw an event
		// nor augmentDirtyWithStatDrift detected a stat change — so
		// the on-disk stat is unchanged from the prior manifest.
		// Calling os.Stat here would re-confirm the same stat at
		// ~one syscall per file, a large pure
		// overhead on large-repo warm runs. Fall back to
		// statForPath when PriorFileStats is nil (CLI path / cold
		// daemon session — no prior manifest, so no carry-forward
		// either).
		if priorStat, ok := host.PriorFileStats[path]; ok {
			fileStats[path] = priorStat
		} else if st, ok := statForPathRacy(path, readBound); ok {
			fileStats[path] = st
		}
		if priorAbi != nil {
			if a, ok := priorAbi[path]; ok {
				abiHashes[path] = a
			}
		}
	}
	return deltaManifestData{
		enabled:          true,
		manifestKey:      scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths),
		contentHashes:    contentHashes,
		structuralFPs:    structuralFPs,
		oracleBlobHashes: oracleBlobHashes,
		fileStats:        fileStats,
		abiHashes:        abiHashes,
	}
}

// racyCleanWindow is how far before the run's first source read a file's
// mtime must lie for its stat to vouch for the content the run read. It
// covers filesystems with one-second mtimes and kernels that stamp mtimes
// from a coarse clock, where a write just after the read can carry an mtime
// slightly earlier than the read.
const racyCleanWindow = time.Second

// racyCleanStat returns st, or a stat no file can have when st's mtime is
// within racyCleanWindow of readBound or later: the file may have been
// rewritten while the run was reading it (git's "racily clean" index entry),
// and the stat taken after the analysis would then pair the new mtime with
// findings for the old content. The impossible stat fails every later
// comparison (pre-parse fileStatsMatch, augmentDirtyWithStatDrift, the oracle
// freshness gate), so the file is re-read and the next full run records its
// real stat.
// statForPathRacy is statForPath with racyCleanStat applied.
func statForPathRacy(path string, readBound time.Time) (scanner.FileStat, bool) {
	st, ok := statForPath(path)
	if !ok {
		return st, false
	}
	return racyCleanStat(st, readBound), true
}

func racyCleanStat(st scanner.FileStat, readBound time.Time) scanner.FileStat {
	if readBound.IsZero() || st.ModTimeUnixNano < readBound.Add(-racyCleanWindow).UnixNano() {
		return st
	}
	return scanner.FileStat{Size: -1, ModTimeUnixNano: st.ModTimeUnixNano}
}

func recordOracleBlobHash(
	oracleBlobHashes map[string]string,
	priorOracleBlobHashes map[string]string,
	dirty map[string]bool,
	path string,
	oracleBlobHash func(string) string,
) {
	if oracleBlobHashes == nil || oracleBlobHash == nil {
		return
	}
	oracleBlobHashes[path] = priorOrCompute(priorOracleBlobHashes, dirty, path, func() string {
		return oracleBlobHash(path)
	})
}

// buildDeltaManifest assembles the manifest struct for the current run
// from the per-request immutable delta data. The result is safe to hand
// to a background save closure — none of its fields alias daemon-shared
// mutable state.
func buildDeltaManifest(m deltaManifestData, runFP scanner.RunFingerprint) scanner.FindingsBundleManifest {
	return scanner.FindingsBundleManifest{
		BundleKey:        scanner.FindingsBundleKey(runFP),
		Fingerprint:      runFP,
		ContentHashes:    m.contentHashes,
		StructuralFPs:    m.structuralFPs,
		OracleBlobHashes: m.oracleBlobHashes,
		FileStats:        m.fileStats,
		AbiHashes:        m.abiHashes,
		DeclHashes:       m.declHashes,
	}
}

// storeDeltaManifestResident updates the daemon's in-memory manifest
// cache synchronously so the next analyze-project call doesn't pay the
// multi-MB JSON re-parse, regardless of when the disk write lands.
// No-op when manifests are disabled or the host left the saver nil.
func storeDeltaManifestResident(host ProjectHostState, m deltaManifestData, manifest scanner.FindingsBundleManifest) {
	if !m.enabled || m.manifestKey == "" || host.FindingsBundleManifestSaver == nil {
		return
	}
	host.FindingsBundleManifestSaver(scanner.FindingsBundleManifestPath(host.FindingsBundleCacheRoot, m.manifestKey), manifest)
}

// saveDeltaManifestDisk persists the current run's manifest entry so a
// future run (or a restarted daemon) can detect single-file changes for
// the delta path. Best-effort — manifest write failures don't fail the
// verb. The in-memory mirror is updated separately and synchronously by
// storeDeltaManifestResident, so this disk write is safe to background.
func saveDeltaManifestDisk(host ProjectHostState, m deltaManifestData, manifest scanner.FindingsBundleManifest) error {
	if !m.enabled || m.manifestKey == "" {
		return nil
	}
	return scanner.SaveFindingsBundleManifest(host.FindingsBundleCacheRoot, m.manifestKey, manifest)
}

// loadBundleManifest reads the prior-run manifest, preferring the
// host-supplied in-memory loader (daemon) when available. Falls back
// to scanner.LoadFindingsBundleManifest so CLI callers see the
// existing behaviour.
func loadBundleManifest(host ProjectHostState, key string) (scanner.FindingsBundleManifest, bool) {
	if host.FindingsBundleManifestLoader != nil {
		path := scanner.FindingsBundleManifestPath(host.FindingsBundleCacheRoot, key)
		if path != "" {
			if m, ok := host.FindingsBundleManifestLoader(path); ok {
				return m, true
			}
		}
	}
	return scanner.LoadFindingsBundleManifest(host.FindingsBundleCacheRoot, key)
}

// runAndroidPhaseAndMerge runs AndroidPhase against the detected
// project (if any) and folds its findings into crossFileResult.Findings.
// A nil/empty project, no Android-needing rules, or a dispatcher-less
// run returns without mutating the findings. Mirrors the CLI runner's
// androidPhase step.
func runAndroidPhaseAndMerge(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult, crossFileResult *CrossFileResult, bundleHit bool, early *earlyAndroid) error {
	if bundleHit {
		_, _, _ = early.wait() // drain the early Android phase; the dispatch error wins
		return nil
	}
	if early.started() {
		res, ran, err := early.wait()
		if err != nil || !ran {
			return err
		}
		mergeAndroidResult(args, crossFileResult, res)
		return nil
	}
	res, ran, err := runAndroidPhase(ctx, args, host, indexResult)
	if err != nil || !ran {
		return err
	}
	mergeAndroidResult(args, crossFileResult, res)
	return nil
}

// earlyAndroid runs the Android phase on its own goroutine while dispatch and
// cross-file analysis run, since it only reads the index result. A nil value
// means the phase runs afterwards as usual.
type earlyAndroid struct {
	done chan struct{}
	res  AndroidResult
	ran  bool
	err  error
}

// startEarlyAndroid starts the phase and returns a handle to wait on.
func startEarlyAndroid(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult) *earlyAndroid {
	e := &earlyAndroid{done: make(chan struct{})}
	go func() {
		defer close(e.done)
		e.res, e.ran, e.err = runAndroidPhase(ctx, args, host, indexResult)
	}()
	return e
}

func (e *earlyAndroid) started() bool { return e != nil && e.done != nil }

// wait blocks until the phase finishes. It is a no-op on a nil handle.
func (e *earlyAndroid) wait() (AndroidResult, bool, error) {
	if !e.started() {
		return AndroidResult{}, false, nil
	}
	<-e.done
	return e.res, e.ran, e.err
}

// runAndroidPhase runs AndroidPhase and reports whether it ran at all.
func runAndroidPhase(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult) (AndroidResult, bool, error) {
	project := indexResult.AndroidProject
	if project == nil || project.IsEmpty() {
		return AndroidResult{}, false, nil
	}
	dispatcher := rules.NewDispatcher(args.ActiveRules, indexResult.Resolver)
	SetDispatcherProjectRoot(dispatcher, args.Paths)
	dispatcher.SetLibraryFacts(indexResult.LibraryFacts)
	dispatcher.SetJavaSemanticFacts(indexResult.JavaSemanticFacts)
	// Hand AndroidPhase a child tracker so its gradleAnalysis /
	// manifestAnalysis / resourceAnalysis sub-scopes nest under
	// "androidPhase" in the --perf tree. Without this the sub-scopes
	// would sit at the top level alongside crossFileAnalysis (or vanish
	// entirely when in.Tracker is nil) — on a large monorepo
	// that is a lot of otherwise-invisible time.
	var androidTracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		androidTracker = host.Tracker.Serial("androidPhase")
	}
	// A resource rule that reads the sources (OnClick) has the files a
	// skipped parse left out parsed on demand.
	parseSources := func(paths []string) ([]*scanner.File, error) {
		kotlin, java := splitSourcePaths(paths)
		kt, jv, err := parseFilesByPath(ctx, args, host, kotlin, java)
		return append(kt, jv...), err
	}
	res, err := (AndroidPhase{}).Run(ctx, AndroidInput{
		Project:             project,
		ActiveRules:         args.ActiveRules,
		Dispatcher:          dispatcher,
		SourceFiles:         indexResult.SourceFiles(),
		SourcePaths:         androidSourcePaths(args, indexResult),
		SourceHashes:        CachedHashesOrNil(indexResult.CacheResult),
		ParseSources:        parseSources,
		Providers:           host.AndroidProviders,
		RuleHash:            androidDiskRuleHash(indexResult.RuleHash, args, host),
		LibraryFactsFP:      indexResult.LibraryFacts.Fingerprint(),
		JavaSemanticFactsFP: indexResult.JavaSemanticFacts.Fingerprint(),
		CacheDir:            host.AndroidCacheDir,
		CacheWriter:         host.AndroidCacheWriter,
		GradleFindingsCache: host.GradleFindingsCache,
		MarkedRoot:          markedRoot(args.Paths),
		BackgroundSave:      host.BackgroundSave,

		ResidentResourceSourceManifest:      host.ResidentResourceSourceManifest,
		StoreResidentResourceSourceManifest: host.StoreResidentResourceSourceManifest,
		Tracker:                             androidTracker,
	})
	if androidTracker != nil {
		androidTracker.End()
	}
	if err != nil {
		return AndroidResult{}, true, fmt.Errorf("android: %w", err)
	}
	return res, true, nil
}

func mergeAndroidResult(args ProjectArgs, crossFileResult *CrossFileResult, res AndroidResult) {
	crossFileResult.Stats.Errors = append(crossFileResult.Stats.Errors, res.Stats.Errors...)
	rules.SortDispatchErrors(crossFileResult.Stats.Errors)
	// Replace, don't append: on the delta / affected-set replay paths the prior
	// findings bundle is carried forward (ApplyDelta) and already holds the last
	// run's Android findings. Drop this phase's own rules' prior rows before
	// adding the freshly regenerated set so the two copies don't double-count.
	// A no-op on the cold path (no Android rows present yet) and when res is
	// empty but a stale prior copy must still be cleared.
	base := dropFindingsByRule(crossFileResult.Findings, androidPhaseRuleIDs(args.ActiveRules))
	merged := scanner.NewFindingCollector(base.Len() + res.Findings.Len())
	merged.AppendColumns(&base)
	merged.AppendColumns(&res.Findings)
	crossFileResult.Findings = *merged.Columns()
}

// emitProjectAnalysisDiagnostics reports failures that happen after the
// DispatchPhase boundary, whose own panic diagnostic has already run.
func emitProjectAnalysisDiagnostics(reporter *diag.Reporter, allErrors, dispatchErrors []rules.DispatchError, parseErrors []error) {
	if reporter == nil {
		return
	}
	if len(allErrors) > 0 {
		seen := make(map[string]int, len(dispatchErrors))
		for _, de := range dispatchErrors {
			seen[de.Error()]++
		}
		phaseErrors := make([]rules.DispatchError, 0, len(allErrors))
		for _, de := range allErrors {
			key := de.Error()
			if seen[key] > 0 {
				seen[key]--
				continue
			}
			phaseErrors = append(phaseErrors, de)
		}
		if len(phaseErrors) > 0 {
			rules.SortDispatchErrors(phaseErrors)
			for _, de := range phaseErrors {
				reporter.Warnf("%s\n", de.Error())
			}
			reporter.Warnf("krit: %d rule panic(s) during project analysis\n", len(phaseErrors))
		}
	}
	if len(parseErrors) > 0 {
		reporter.Warnf("krit: %d file(s) failed to parse\n", len(parseErrors))
	}
}

func androidSourcePaths(args ProjectArgs, indexResult IndexResult) []string {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		kotlinPaths = indexResult.KotlinPaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		for _, f := range indexResult.JavaFiles {
			if f != nil {
				javaPaths = append(javaPaths, f.Path)
			}
		}
	}
	return warmCacheFilePaths(args, kotlinPaths, javaPaths)
}

// dispatchTimings is the per-phase wall-time slice returned from
// runDispatchOrLoadBundle so RunProjectStreaming can populate
// PhaseTimingsMs even on the bundle/delta paths where the phase
// boundaries are inside this helper.
type dispatchTimings struct {
	dispatchMs  int64
	crossFileMs int64
}

// runDispatchOrLoadBundle resolves dispatch + cross-file findings via
// three cache layers, tried from most-precise to fall-through:
//
//  1. cacheHitFullBundle: RunFingerprint identical to a prior run.
//     The findings-bundle store has bytes for this exact key, so we
//     replay them and skip dispatch + cross-file entirely.
//  2. cacheHitDeltaBundle: the planner believes a single-file delta is
//     safe (e.g. a body-only edit, #823). Dispatch
//     runs only on the changed file, cross-file re-runs, the
//     replacement is filtered to the changed path, and ApplyDelta
//     merges against the prior bundle. Bundle "hit" is false because
//     we paid dispatch work, even though most findings come from cache.
//  3. cacheMissFullDispatch: no cache layer applies. Normal
//     DispatchPhase + CrossFilePhase.
func runDispatchOrLoadBundle(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	bundleEnabled bool,
	manifest deltaManifestData,
	early **earlyAndroid,
) (DispatchResult, CrossFileResult, bool, dispatchTimings, error) {
	// Each bundle-cache layer gets its own perf scope so --perf can
	// show where a warm "nothing structurally changed" analyze spends
	// its 100-300 ms — most of it is the disk-backed bundle Load.
	// Without these scopes the post-parse bundle hit shows up as
	// unattributed time under crossFileAnalysis (the parent scope
	// opened in runProjectIndexPhase wraps the entire IndexPhase +
	// dispatch flow, so a bundle hit halfway through leaves a "gap"
	// with no children for the user to investigate).
	tracker := host.Tracker
	// recordDispatchPath emits a single "dispatchPath" perf entry with the
	// outcome label so a one-glance read of the perf JSON answers
	// "which layer fired" without cross-referencing the presence /
	// absence of the per-layer scopes. Mirrors the per-layer hit/miss
	// attribute pattern from tryBundleLayer.
	recordDispatchPath := func(path string) {
		perf.AddEntryDetails(tracker, "dispatchPath", 0, nil, map[string]string{"path": path})
	}
	if bundleEnabled {
		// Pre-loaded bundle from previewPostParseBundleHit: when the
		// preview already Loaded (and possibly aliased) the bundle
		// under runFP, indexResult.WarmCrossFindings carries the
		// decoded FindingColumns. Skipping the redundant
		// FindingsBundleStore.Load saves ~90 ms of zstd+gob decode on
		// kotlin-corpus scale.
		//
		// CRITICAL: only short-circuit when WarmCrossFindingsAreBundle
		// is true — i.e. the preview confirmed a stored bundle hit
		// and these are the COMPLETE findings. When WarmCrossFindings
		// came from canSkipRunProjectParse's lexically-irrelevant
		// fallback (cold's cross-file findings only, not per-file),
		// short-circuiting here drops every per-file finding and
		// emits the cross-file subset alone — observed as 0 findings
		// on warm+ABI on kotlin-corpus when the analysis-cache path
		// fires for an irrelevant single-file edit.
		if indexResult.WarmCrossFindings != nil && indexResult.WarmCrossFindingsAreBundle {
			perf.AddEntryDetails(tracker, "dispatchBundleLoad", 0, nil, map[string]string{"outcome": "preloaded"})
			d := DispatchResult{IndexResult: indexResult, Findings: *indexResult.WarmCrossFindings}
			recordDispatchPath("cacheHitFullBundle")
			return d, CrossFileResult{DispatchResult: d}, true, dispatchTimings{}, nil
		}
		// cacheHitFullBundle: RunFingerprint matches a prior run
		// exactly; the prior bytes are guaranteed correct for this
		// request.
		d, c, hit := tryBundleLayer(tracker, indexResult, func() (*scanner.FindingColumns, bool) {
			cached, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, runFP)
			return cached, found
		})
		if hit && !perFileCacheMissesEntries(indexResult.CacheResult) {
			recordDispatchPath("cacheHitFullBundle")
			return d, c, true, dispatchTimings{}, nil
		}
		if hit {
			// The bundle matches, so every file is unchanged since it was
			// saved, yet the per-file cache lacks some of them: a save was
			// lost (a concurrent writer, a failed or dropped write). Every
			// later run would hit the bundle and never write those entries
			// back (#1996). Dispatch the misses once; the per-file cache and
			// the bundle are saved again afterwards.
			recordDispatchPath("perFileCacheRepair")
			goto dispatch
		}
		reportFindingsBundleMiss(host, manifest, runFP)
		// cacheHitDeltaBundle: no bundle replay possible, but the
		// conservative delta planner still believes single-file
		// dispatch + ApplyDelta against the prior bundle is safe.
		deltaStart := time.Now()
		deltaD, deltaC, deltaReason, deltaTimes, deltaErr := tryDeltaDispatch(ctx, args, host, indexResult, parseResult, runFP, manifest)
		deltaOK := deltaReason == replayHit
		deltaOutcome := "miss"
		if deltaOK {
			deltaOutcome = "hit"
		}
		// reason names why a miss fell back, as dispatchAffectedSetPath's does.
		perf.AddEntryDetails(tracker, "dispatchDeltaPath", time.Since(deltaStart), nil, map[string]string{"outcome": deltaOutcome, "reason": deltaReason})
		if deltaErr != nil {
			return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, deltaErr
		}
		if deltaOK {
			recordDispatchPath("cacheHitDeltaBundle")
			return deltaD, deltaC, false, deltaTimes, nil
		}
		// cacheHitAffectedSetBundle: the single-file delta planner declined
		// (multi-file edit, or an ABI change that drifts the CrossFile
		// fingerprint), but the reference-level reverse-dependency index can
		// still bound the work. Re-run the per-file rules on the #608-safe
		// affected set and the project-scope rules on the whole project, then
		// ApplyDelta against the prior bundle. On by default
		// (KRIT_AFFECTED_SET_REPLAY=0 turns it off) and #608 gated inside.
		asStart := time.Now()
		asD, asC, asReason, asErr := tryAffectedSetDispatchXMLStable(ctx, args, host, indexResult, parseResult, runFP, manifest)
		// reason is "hit" when the path fired, else the bail label explaining
		// why it fell back to full dispatch — self-explaining in the perf JSON
		// (hit vs miss is derivable from reason == replayHit).
		perf.AddEntryDetails(tracker, "dispatchAffectedSetPath", time.Since(asStart), nil, map[string]string{"reason": asReason})
		if asErr != nil {
			return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, asErr
		}
		if asReason == replayHit {
			recordDispatchPath("cacheHitAffectedSetBundle")
			return asD, asC, false, dispatchTimings{}, nil
		}
	}
dispatch:
	if early != nil {
		*early = startEarlyAndroid(ctx, args, host, indexResult)
	}
	dispatchStart := time.Now()
	d, err := DispatchPhase{}.Run(ctx, indexResult)
	dispatchMs := time.Since(dispatchStart).Milliseconds()
	perf.AddEntry(tracker, "dispatchPhaseRun", time.Since(dispatchStart))
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, fmt.Errorf("dispatch: %w", err)
	}
	crossStart := time.Now()
	c, err := CrossFilePhase{Workers: args.Workers}.Run(ctx, d)
	crossMs := time.Since(crossStart).Milliseconds()
	perf.AddEntry(tracker, "crossFilePhaseRun", time.Since(crossStart))
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, fmt.Errorf("crossfile: %w", err)
	}
	recordDispatchPath("cacheMissFullDispatch")
	return d, c, false, dispatchTimings{dispatchMs: dispatchMs, crossFileMs: crossMs}, nil
}

// tryBundleLayer wraps a single bundle-cache lookup in its own perf
// scope and packages the (cached → DispatchResult/CrossFileResult)
// adaptation that the full-fingerprint bundle
// layer needs. Returns (_, _, false) when the layer misses (caller
// falls through to the next layer); returns (d, c, true) when the
// cached FindingColumns is non-nil and the caller should short-return
// with bundleHit=true.
func tryBundleLayer(
	tracker perf.Tracker,
	indexResult IndexResult,
	load func() (*scanner.FindingColumns, bool),
) (DispatchResult, CrossFileResult, bool) {
	var cached *scanner.FindingColumns
	var ok bool
	// Time the load manually so we can emit a perf entry tagged with
	// hit/miss outcome. The historical tracker.TrackVoid path only
	// timed the scope, leaving the hit/miss distinction implicit in
	// "was the next layer's scope also emitted" — which is fragile
	// for the daemon path where we genuinely want to know which
	// bundle layer fired (cacheHitFullBundle
	// / cacheHitDeltaBundle / cacheMissFullDispatch). With explicit
	// hit attrs the perf JSON answers that question on every call.
	start := time.Now()
	cached, ok = load()
	dur := time.Since(start)
	outcome := "miss"
	if ok && cached != nil {
		outcome = "hit"
	}
	perf.AddEntryDetails(tracker, "dispatchBundleLoad", dur, nil, map[string]string{"outcome": outcome})
	if !ok || cached == nil {
		return DispatchResult{}, CrossFileResult{}, false
	}
	d := DispatchResult{IndexResult: indexResult, Findings: *cached}
	return d, CrossFileResult{DispatchResult: d}, true
}

func reportFindingsBundleMiss(host ProjectHostState, manifest deltaManifestData, runFP scanner.RunFingerprint) {
	if host.Reporter == nil || !host.Reporter.VerboseEnabled() || !manifest.enabled || manifest.manifestKey == "" {
		return
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (no prior manifest)\n")
		return
	}
	changed := runFingerprintDiffFields(prior.Fingerprint, runFP)
	if len(changed) == 0 {
		host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (prior bundle missing)\n")
		return
	}
	host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (changed: %s)\n", strings.Join(changed, ","))
}

func runFingerprintDiffFields(prior, current scanner.RunFingerprint) []string {
	var changed []string
	add := func(name, a, b string) {
		if a != b {
			changed = append(changed, name)
		}
	}
	add("version", prior.Version, current.Version)
	add("rules", prior.Rules, current.Rules)
	add("config", prior.Config, current.Config)
	add("sourceSet", prior.SourceSet, current.SourceSet)
	add("crossFile", prior.CrossFile, current.CrossFile)
	add("oracleFacts", prior.OracleFacts, current.OracleFacts)
	add("android", prior.Android, current.Android)
	add("libraryFacts", prior.LibraryFacts, current.LibraryFacts)
	add("compilerSettings", prior.CompilerSettings, current.CompilerSettings)
	add("xmlInputs", prior.XMLInputs, current.XMLInputs)
	add("moduleGraph", prior.ModuleGraph, current.ModuleGraph)
	add("customRules", prior.CustomRules, current.CustomRules)
	return changed
}

// preParseBundleShortcutAllowed reports whether the pre-parse bundle hit may
// serve the run. Fix / FixBinary / DryRun / a findings post pass all change
// the post-pipeline column set the bundle cannot replay. Custom rule findings
// are part of the bundle, keyed by RunFingerprint.CustomRules (#2141).
func preParseBundleShortcutAllowed(args ProjectArgs, host ProjectHostState) bool {
	if args.Fix || args.FixBinary || args.DryRun || host.FindingsPostPass != nil || host.StartFindingsPass != nil {
		return false
	}
	return host.FindingsBundleStore != nil && host.FindingsBundleCacheRoot != ""
}

// recordBundleOutcome marks the "bundleHit" perf scope as a real hit or a
// miss. The scope is opened before the lookup, so its presence alone does not
// mean the bundle served the run; benchmarks read this entry.
func recordBundleOutcome(t perf.Tracker, hit bool) {
	if t == nil {
		return
	}
	outcome := "miss"
	if hit {
		outcome = "hit"
	}
	perf.AddEntryDetails(t, "bundleOutcome", 0, nil, map[string]string{"outcome": outcome})
}

func tryLoadFindingsBundleBeforeParse(
	ctx context.Context,
	startTime time.Time,
	format string,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	phaseTimings *PhaseTimingsMs,
) (ProjectResult, bool, error) {
	if !preParseBundleShortcutAllowed(args, host) {
		return ProjectResult{}, false, nil
	}
	start := time.Now()
	// Wrap the warm-path bundle work in a serial tracker scope so
	// --perf surfaces the warm-baseline cost ("manifestLoad",
	// "fileStatsMatch", "bundleLoad", ...) as nested children of
	// "bundleHit" — sibling scopes would double-count against the
	// top-level total.
	var bundleTracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		bundleTracker = host.Tracker.Serial("bundleHit")
	}
	fp, kotlinFiles, javaFiles, ok := preparseBundleFingerprintTracked(args, host, bundleTracker)
	if phaseTimings != nil {
		phaseTimings.Parse = time.Since(start).Milliseconds()
	}
	if !ok {
		recordBundleOutcome(bundleTracker, false)
		if bundleTracker != nil {
			bundleTracker.End()
		}
		return ProjectResult{}, false, nil
	}

	// cacheHitBundleOutput (pre-Load): when the formatted-output cache
	// already has bytes for this fingerprint we can skip the 30 MB
	// FindingsBundleStore.Load entirely (~11 ms zstd+gob decode). The
	// cached bytes are a pure function of the (FindingColumns, active
	// rules) pair that the fingerprint already encodes, so by
	// definition they're valid for this request. Eligibility mirrors
	// the post-Load BundleOutput cache hit below.
	if canUseBundleOutputCache(args, host) {
		if cachedOut := host.BundleOutput(bundleOutputKey(fp, args)); cachedOut != nil {
			if bundleTracker != nil {
				bundleTracker.TrackVoid("bundleLoadSkipped", func() {})
				recordBundleOutcome(bundleTracker, true)
				bundleTracker.End()
			}
			return emitBundleHitOutput(ctx, args, host, out, format, startTime, phaseTimings,
				fp, nil, kotlinFiles, javaFiles)
		}
	}

	// Resident copy first: the daemon stashes the bundle in memory as
	// soon as an analyze finishes but writes it to disk on the
	// background-save worker, so a warm call that arrives before that
	// write lands would otherwise miss here and fall through to a full
	// parse.
	fpKey := scanner.FindingsBundleKey(fp)
	cached := residentBundleLookup(host, fpKey)
	loadFn := func() {
		if cached != nil {
			return
		}
		c, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp)
		if found && c != nil {
			cached = c
			residentBundleStash(host, fpKey, c)
		} else {
			ok = false
		}
	}
	if bundleTracker != nil {
		bundleTracker.TrackVoid("bundleLoad", loadFn)
	} else {
		loadFn()
	}
	recordBundleOutcome(bundleTracker, ok && cached != nil)
	if bundleTracker != nil {
		bundleTracker.End()
	}
	if !ok || cached == nil {
		return ProjectResult{}, false, nil
	}

	return emitBundleHitOutput(ctx, args, host, out, format, startTime, phaseTimings,
		fp, cached, kotlinFiles, javaFiles)
}

// emitBundleHitOutput dispatches the bundle-hit response: cached
// findings bytes via serveBundleHitFromOutputCache when eligible,
// otherwise the full OutputPhase route. Extracted so
// tryLoadFindingsBundleBeforeParse stays under the cyclomatic-
// complexity gate.
func emitBundleHitOutput(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	format string,
	startTime time.Time,
	phaseTimings *PhaseTimingsMs,
	fp scanner.RunFingerprint,
	cached *scanner.FindingColumns,
	kotlinFiles, javaFiles []*scanner.File,
) (ProjectResult, bool, error) {
	perfTimings, caches, budget := capturePerfOutputs(args, host)
	outputStart := time.Now()

	gradleProjects := args.gradleProjects()
	if canUseBundleOutputCache(args, host) {
		res, fastOK, fastErr := serveBundleHitFromOutputCache(
			cached, fp, kotlinFiles, javaFiles, args, host, out,
			startTime, perfTimings, caches, budget, gradleProjects)
		if fastOK || fastErr != nil {
			if phaseTimings != nil {
				phaseTimings.Output = time.Since(outputStart).Milliseconds()
			}
			return res, fastOK, fastErr
		}
		// fastOK=false with nil error means the cache build path
		// declined (e.g. degenerate FindingColumns) — fall through
		// to OutputPhase for correctness.
	}
	outResult, err := OutputPhase{}.Run(ctx, OutputInput{
		FixupResult: FixupResult{
			CrossFileResult: CrossFileResult{
				DispatchResult: DispatchResult{
					IndexResult: IndexResult{
						ParseResult: ParseResult{
							KotlinFiles: kotlinFiles,
							JavaFiles:   javaFiles,
							Paths:       args.Paths,
							ActiveRules: args.ActiveRules,
						},
					},
					Findings: *cached,
				},
			},
		},
		Reporter:         host.Reporter,
		GradleProjects:   gradleProjects,
		Writer:           out,
		Format:           format,
		BaselinePath:     args.BaselinePath,
		DiffRef:          args.DiffRef,
		BasePath:         args.BasePath,
		AbsolutePaths:    args.AbsolutePaths,
		StartTime:        startTime,
		Version:          args.Version,
		ExperimentNames:  args.ExperimentNames,
		WarningsAsErrors: args.WarningsAsErrors,
		MinConfidence:    args.MinConfidence,
		JSONCompact:      args.JSONCompact,
		ShowPerf:         args.ShowPerf,
		PerfTimings:      perfTimings,
		Caches:           caches,
		CacheBudget:      budget,
	})
	if phaseTimings != nil {
		phaseTimings.Output = time.Since(outputStart).Milliseconds()
	}
	if err != nil {
		return ProjectResult{}, true, fmt.Errorf("output: %w", err)
	}
	return ProjectResult{
		FinalFindings: outResult.FinalFindings,
		FilesScanned:  len(kotlinFiles) + len(javaFiles),
		FindingsCount: outResult.FinalFindings.Len(),
		Stats: rules.RunStats{
			FindingsInErrorRegions: outResult.FindingsInErrorRegions,
		},
		FindingsBundleHit: true,
		PhaseTimingsMs:    *phaseTimings,
	}, true, nil
}

// canUseBundleOutputCache reports whether the BundleOutput cache
// (cached findings JSON + handwritten envelope) is safe to consult
// for this request. The cached bytes are a pure function of the
// FindingColumns + active rules — anything that mutates the
// post-bundle column set (baseline filter, diff filter, severity
// promotion, min-confidence threshold) makes them incorrect, so
// those cases fall back to the regular OutputPhase route. Custom rules
// are not active rules, so a run that loads them falls back too.
// canUsePostParseBundleOutputShortcut reports whether the post-parse
// BundleOutput shortcut is safe to take. Mirrors the Fix-related gate
// in tryLoadFindingsBundleBeforeParse (the pre-parse path) so the
// same correctness envelope applies to both bundle-hit routes — both
// skip FixupPhase, so both must refuse when Fix / FixBinary / DryRun
// would change the post-pipeline column set.
//
// Layered on top of canUseBundleOutputCache (which handles the
// response-shape requirements: Format=json, JSONCompact, no
// baseline/diff filtering, no severity promotion).
func canUsePostParseBundleOutputShortcut(args ProjectArgs, host ProjectHostState) bool {
	if args.Fix || args.FixBinary || args.DryRun {
		return false
	}
	if host.FindingsPostPass != nil || host.StartFindingsPass != nil {
		return false
	}
	return canUseBundleOutputCache(args, host)
}

func canUseBundleOutputCache(args ProjectArgs, host ProjectHostState) bool {
	if host.BundleOutput == nil || host.StoreBundleOutput == nil {
		return false
	}
	if len(args.CustomRuleJars) > 0 {
		return false
	}
	if args.Format != "json" || !args.JSONCompact {
		return false
	}
	if args.BaselinePath != "" || args.DiffRef != "" {
		return false
	}
	if args.WarningsAsErrors || args.MinConfidence > 0 {
		return false
	}
	// RequireFinalFindings means the caller (daemon w/ IncludeColumns)
	// needs the post-pipeline FindingColumns alongside the formatted
	// bytes. The pre-Load BundleOutput cache path skips
	// FindingsBundleStore.Load and leaves FinalFindings empty, which
	// would ship empty columns on the wire — fall through to the bundle
	// load + OutputPhase route so FinalFindings is populated.
	if args.RequireFinalFindings {
		return false
	}
	return true
}

// serveBundleHitFromOutputCache emits the bundle-hit response using
// pre-formatted findings bytes when available, or formats once and
// caches the result. Returns (result, true, nil) on success,
// (zero, false, nil) on a soft-fall-through (e.g. cache infrastructure
// gave us a nil cache entry on miss-store), or (zero, true, err) on
// a hard write error.
func serveBundleHitFromOutputCache(
	cached *scanner.FindingColumns,
	fp scanner.RunFingerprint,
	kotlinFiles, javaFiles []*scanner.File,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	startTime time.Time,
	perfTimings []perf.TimingEntry,
	caches []cacheutil.NamedCacheStats,
	cacheBudget *cacheutil.BudgetReport,
	gradleProjects func() *gradlemodel.ProjectIndex,
) (ProjectResult, bool, error) {
	if scanner.FindingsBundleKey(fp) == "" {
		return ProjectResult{}, false, nil
	}
	key := bundleOutputKey(fp, args)
	out2 := host.BundleOutput(key)
	if out2 == nil {
		// Cache miss: must have the decoded FindingColumns to
		// build the formatted bytes. Caller is responsible for
		// loading the bundle before calling on a cache miss.
		if cached == nil {
			return ProjectResult{}, false, nil
		}
		built, ok := buildCachedBundleOutput(cached, args.ActiveRules, ReportPathFunc(reportBasePath(args.BasePath, args.Paths), args.AbsolutePaths), gradleProjects)
		if !ok {
			return ProjectResult{}, false, nil
		}
		host.StoreBundleOutput(key, built)
		out2 = built
	}

	durationMs := time.Since(startTime).Milliseconds()
	summary := JSONSummary{
		Total:     out2.Total,
		ByRuleSet: out2.ByRuleSet,
		ByRule:    out2.ByRule,
		Fixable:   out2.FixableCount,
		ByProject: out2.ByProject,
	}
	if err := writeBundleHitCompactJSON(out, args, len(kotlinFiles)+len(javaFiles), len(args.ActiveRules),
		durationMs, summary, out2.FindingsBytes, perfTimings, caches, cacheBudget); err != nil {
		return ProjectResult{}, true, fmt.Errorf("output: %w", err)
	}
	// FinalFindings carries the decoded columns when available
	// (cache miss path that just built them). On the pre-Load
	// BundleOutput cache hit where we skipped the bundle Load, the
	// caller doesn't need the column data — only FindingsCount,
	// which we read from out2.Total.
	var finalFindings scanner.FindingColumns
	if cached != nil {
		finalFindings = *cached
	}
	return ProjectResult{
		FinalFindings:     finalFindings,
		FilesScanned:      len(kotlinFiles) + len(javaFiles),
		FindingsCount:     out2.Total,
		FindingsBundleHit: true,
	}, true, nil
}

// bundleOutputKey keys formatted bundle output by the findings, the path
// spelling the report uses (so one scan root never serves another's paths), and
// the Gradle model whose project attribution the output carries (#1635).
func bundleOutputKey(fp scanner.RunFingerprint, args ProjectArgs) string {
	return fmt.Sprintf("%s|paths=%s|abs=%t|model=%s", scanner.FindingsBundleKey(fp), reportBasePath(args.BasePath, args.Paths),
		args.AbsolutePaths, gradleModelIdentity(args.gradleModelDir()))
}

// buildCachedBundleOutput formats the bundle's findings into a
// reusable byte buffer + summary. Mirrors what FormatJSONColumnsCompact
// does for the findings array, but exposes the bytes so the daemon
// can stash them on WorkspaceState. ok=false on degenerate input
// so the caller can fall back to OutputPhase.
func buildCachedBundleOutput(cached *scanner.FindingColumns, activeRules []*api.Rule, reportPath func(string) string, gradleProjects func() *gradlemodel.ProjectIndex) (*CachedBundleOutput, bool) {
	if cached == nil {
		return nil, false
	}
	absolute := cached
	if reportPath != nil {
		rewritten := cached.RewriteFiles(reportPath)
		cached = &rewritten
	}
	projects := projectAttribution(absolute, cached, gradleProjects)
	fixLevels := make(map[string]string)
	efforts := make(map[string]string)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if lvl, ok := rules.GetV2FixLevel(r); ok {
			fixLevels[r.ID] = lvl.String()
		}
		if e := rules.V2RuleEffort(r); e != api.EffortUnset {
			efforts[r.ID] = e.String()
		}
	}
	byRuleSet := make(map[string]int)
	byRule := make(map[string]int)
	fixableCount := 0
	findingsBytes := output.BuildFindingsArrayCompactWithProjects(cached, fixLevels, efforts, byRuleSet, byRule, &fixableCount, projects)
	return &CachedBundleOutput{
		FindingsBytes: findingsBytes,
		Total:         cached.Len(),
		ByRuleSet:     byRuleSet,
		ByRule:        byRule,
		FixableCount:  fixableCount,
		ByProject:     projects.ByProject(cached),
	}, true
}

// writeBundleHitCompactJSON emits the report envelope using the
// pre-formatted findingsBytes verbatim. Mirrors
// output.writeCompactReport's shape so the wire format is identical
// to the OutputPhase route a non-cacheable request would take.
func writeBundleHitCompactJSON(
	w io.Writer,
	args ProjectArgs,
	fileCount, ruleCount int,
	durationMs int64,
	summary JSONSummary,
	findingsBytes []byte,
	perfTimings []perf.TimingEntry,
	caches []cacheutil.NamedCacheStats,
	cacheBudget *cacheutil.BudgetReport,
) error {
	return output.WriteCompactReport(w, output.CompactReport{
		Success:      summary.Total == 0,
		Version:      args.Version,
		DurationMs:   durationMs,
		FileCount:    fileCount,
		RuleCount:    ruleCount,
		Experiments:  args.ExperimentNames,
		FindingsJSON: findingsBytes,
		Summary:      summary,
		Caches:       caches,
		CacheBudget:  cacheBudget,
		PerfTimings:  perfTimings,
	})
}

// JSONSummary mirrors output.JSONSummary so the bundle-hit fast
// path can construct one without an import cycle. Use a type alias
// to keep semantics in sync — any future field added to the output
// package's struct surfaces automatically here.
type JSONSummary = output.JSONSummary

// preparseBundleFingerprintTracked computes the bundle fingerprint
// used to decide whether the warm findings-bundle path can serve the
// request. When tracker is non-nil, sub-steps record their
// wall-clock under "manifestLoad", "sourcePaths", "fileStatsMatch",
// and "projectFingerprints" so --perf can show where warm-path
// bundle fingerprinting spends time. tracker may be nil (CLI path /
// non-perf calls), in which case the scopes are elided to keep the
// hot path zero-overhead.
func preparseBundleFingerprintTracked(args ProjectArgs, host ProjectHostState, tracker perf.Tracker) (scanner.RunFingerprint, []*scanner.File, []*scanner.File, bool) {
	return preparseBundleFingerprintWithPaths(args, host, tracker, func(prior scanner.FindingsBundleManifest) ([]string, []string, bool) {
		return preparseSourcePaths(args, host, prior)
	}, priorOracleFacts)
}

// priorOracleFacts is the daemon pre-parse check's OracleFacts component: the
// oracle has not run yet when the daemon checks, so it can only reuse the
// facts the prior manifest recorded.
func priorOracleFacts(prior scanner.FindingsBundleManifest, _, _ []*scanner.File) string {
	return fingerprintOptionalPathHashMap(prior.OracleBlobHashes)
}

// preparseBundleFingerprintWithPaths computes the pre-parse bundle
// fingerprint. sourcePaths supplies the source set and oracleFacts the
// OracleFacts component. Every other component is recomputed from current
// inputs except SourceSet and CrossFile, which the prior manifest's
// per-file hashes supply once every file's recorded (size, mtime) matches.
func preparseBundleFingerprintWithPaths(
	args ProjectArgs,
	host ProjectHostState,
	tracker perf.Tracker,
	sourcePaths func(scanner.FindingsBundleManifest) ([]string, []string, bool),
	oracleFacts func(prior scanner.FindingsBundleManifest, kotlinFiles, javaFiles []*scanner.File) string,
) (scanner.RunFingerprint, []*scanner.File, []*scanner.File, bool) {
	track := func(name string, fn func()) {
		if tracker == nil {
			fn()
			return
		}
		tracker.TrackVoid(name, fn)
	}

	key := scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths)
	if key == "" {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	var (
		prior scanner.FindingsBundleManifest
		ok    bool
	)
	track("manifestLoad", func() { prior, ok = loadBundleManifest(host, key) })
	if !ok || len(prior.StructuralFPs) == 0 {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	// A source file the watcher reports as changed is never vouched for by the
	// manifest's recorded (size, mtime): a call that raced the event can have
	// recorded the new stat against content it analyzed before the edit, and
	// the stat then matches while the recorded content hash is the old one.
	// The post-parse path rehashes dirty files, so it is the one that decides.
	if hasDirtySourcePath(host.SourceSetDirty) {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	var kotlinPaths, javaPaths []string
	track("sourcePaths", func() {
		kotlinPaths, javaPaths, ok = sourcePaths(prior)
	})
	if !ok {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	paths := append(append([]string(nil), kotlinPaths...), javaPaths...)
	// Snapshot the watcher's version BEFORE the (potentially skipped)
	// stat sweep so a concurrent watcher event between the snapshot
	// and a successful match invalidates the resulting memo on its
	// own — we never store a "clean" record under a stale version.
	var preStatVersion uint64
	if host.SourceMTimeVersion != nil {
		preStatVersion = host.SourceMTimeVersion()
	}
	var statsOK bool
	track("fileStatsMatch", func() {
		// BundleStatsClean cache hit: when the watcher hasn't seen a
		// source-path event since the last successful sweep AND the
		// cache records a clean version for this manifest, the sweep
		// result is necessarily true — every file stat we would
		// re-check is still the one the prior sweep verified. Skip
		// the 18k os.Stat calls.
		if host.BundleStatsClean != nil && host.BundleStatsClean(key) {
			statsOK = true
			return
		}
		statsOK = fileStatsMatch(paths, prior.FileStats)
	})
	if !statsOK {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	if host.MarkBundleStatsClean != nil {
		host.MarkBundleStatsClean(key, preStatVersion)
	}
	rulesHash := bundleRulesHash(args, host)
	var androidFP, libraryFactsFP string
	track("projectFingerprints", func() {
		androidFP, libraryFactsFP = preparseProjectFingerprints(args, host)
	})
	var xmlFP string
	track("xmlInputs", func() {
		xmlFP = xmlInputsFingerprint(host, withScanModuleScripts(preparseAndroidProject(args, host), args.Paths), kotlinPaths, buildFileReadersOf(args.ActiveRules))
	})
	kotlinFiles := filesForPaths(kotlinPaths, scanner.LangKotlin)
	javaFiles := filesForPaths(javaPaths, scanner.LangJava)
	oracleFP := oracleFacts(prior, kotlinFiles, javaFiles)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        fingerprintPathHashMap(prior.ContentHashes),
		CrossFile:        fingerprintPathHashMap(prior.StructuralFPs),
		OracleFacts:      oracleFP,
		Android:          androidFP,
		LibraryFacts:     libraryFactsFP,
		CompilerSettings: args.OracleKotlin.Identity(),
		XMLInputs:        xmlFP,
		ModuleGraph:      modelModuleGraphFingerprint(args),
		CustomRules:      customRulesFingerprint(args),
	}
	if fp != prior.Fingerprint {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	return fp, kotlinFiles, javaFiles, true
}

// hasDirtySourcePath reports whether dirty names a Kotlin, Kotlin script or
// Java file.
func hasDirtySourcePath(dirty []string) bool {
	for _, p := range dirty {
		switch filepath.Ext(p) {
		case ".kt", ".kts", ".java":
			return true
		}
	}
	return false
}

func preparseSourcePaths(args ProjectArgs, host ProjectHostState, prior scanner.FindingsBundleManifest) ([]string, []string, bool) {
	if host.SourceSetClean || dirtyPathsAllInManifest(host.SourceSetDirty, prior.ContentHashes, args.Paths) {
		kotlinPaths, javaPaths := pathsFromManifest(prior.ContentHashes)
		return filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...),
			filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...), true
	}
	kotlinPaths, err := scanner.CollectKotlinFiles(args.Paths, nil)
	if err != nil {
		return nil, nil, false
	}
	kotlinPaths = filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	javaPaths, err := collectJavaPathsForFingerprint(args)
	if err != nil {
		return nil, nil, false
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	return kotlinPaths, javaPaths, true
}

// callerSourcePaths is the source set the parse phase would build from the
// caller's own discovery (args.KotlinPaths / args.JavaPaths): the same
// generated-source filter, and Java only when an active rule needs it.
// Any difference from the set the prior manifest recorded (an allowlisted
// generated file, a file that failed to read, an exclude the fallback
// collection does not apply) makes fileStatsMatch fail, so it can only
// cost a miss, never a stale hit.
func callerSourcePaths(args ProjectArgs) ([]string, []string, bool) {
	if args.KotlinPaths == nil {
		return nil, nil, false
	}
	kotlinPaths := filterGeneratedSourcePaths(args.KotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	var javaPaths []string
	caps := unionNeeds(args.ActiveRules)
	if caps.Has(api.NeedsCrossFile) || caps.Has(api.NeedsParsedFiles) || NeedsJavaSourceDispatch(args.ActiveRules) {
		if args.JavaPaths == nil {
			return nil, nil, false
		}
		javaPaths = filterGeneratedSourcePaths(args.JavaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	}
	return kotlinPaths, javaPaths, true
}

// preparseBundleAnalysis is RunProjectAnalysis's pre-parse findings-bundle
// hit: when every source file's stat and every other run input match the
// prior manifest, the stored bundle is exactly what the post-parse path
// would load, so the run skips parsing, indexing and dispatch. It returns
// the same shape a post-parse bundle hit produces; the files carry paths
// only, which is all a bundle-hit consumer reads.
func preparseBundleAnalysis(args ProjectArgs, host ProjectHostState) (ProjectAnalysisResult, bool) {
	if !preParseBundleShortcutAllowed(args, host) || host.Preparse != nil {
		return ProjectAnalysisResult{}, false
	}
	var tracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		tracker = host.Tracker.Serial("bundleHit")
	}
	start := time.Now()
	// The CLI loads the oracle before the analysis starts, so the current
	// run's facts are known here: hash them exactly as computeRunFingerprint
	// does on the CLI path (no prior maps, no dirty set) rather than trusting
	// the prior manifest's. A different --input-types dump, an oracle run
	// after a no-oracle one, or the reverse then cannot replay the other
	// run's findings.
	currentOracleFacts := func(_ scanner.FindingsBundleManifest, kotlinFiles, javaFiles []*scanner.File) string {
		return oracleFactsFingerprint(kotlinFiles, javaFiles, nil, nil, nil, host.OracleBlobHash)
	}
	fp, kotlinFiles, javaFiles, ok := preparseBundleFingerprintWithPaths(args, host, tracker, func(scanner.FindingsBundleManifest) ([]string, []string, bool) {
		return callerSourcePaths(args)
	}, currentOracleFacts)
	var cached *scanner.FindingColumns
	if ok {
		load := func() {
			c, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp)
			if found && c != nil {
				cached = c
			}
		}
		if tracker != nil {
			tracker.TrackVoid("bundleLoad", load)
		} else {
			load()
		}
	}
	recordBundleOutcome(tracker, cached != nil)
	if tracker != nil {
		tracker.End()
	}
	if cached == nil {
		return ProjectAnalysisResult{}, false
	}
	parseResult := ParseResult{
		KotlinFiles: kotlinFiles,
		JavaFiles:   javaFiles,
		Paths:       args.Paths,
		ActiveRules: args.ActiveRules,
	}
	// Report the incremental analysis cache the way the post-parse path
	// does (its stats appear in the JSON report), from the same lookup.
	var indexResult IndexResult
	if host = awaitAnalysisCacheFuture(host); host.AnalysisCache != nil && host.AnalysisCacheLookup && !args.OracleEnabled {
		warmKotlin, warmJava := warmSourcePaths(args)
		filePaths := warmCacheFilePaths(args, warmKotlin, warmJava)
		ruleHash := projectAnalysisCacheRuleHash(args, host, args.EditorConfigEnabled)
		indexResult.CacheResult, indexResult.CacheStats = warmAnalysisCacheResult(args, host, filePaths, ruleHash)
		indexResult.Cache = host.AnalysisCache
		indexResult.RuleHash = ruleHash
	}
	return ProjectAnalysisResult{
		ParseResult:       parseResult,
		IndexResult:       indexResult,
		CrossFileResult:   CrossFileResult{Findings: *cached},
		FilesScanned:      len(kotlinFiles) + len(javaFiles),
		RunFP:             fp,
		FindingsBundleHit: true,
		PhaseTimingsMs:    PhaseTimingsMs{Parse: time.Since(start).Milliseconds()},
	}, true
}

// dirtyPathsAllInManifest reports whether every path in dirty is also
// a key in the prior manifest's ContentHashes — i.e., every recent
// edit is an UPDATE of a previously-indexed file rather than an ADD
// or DELETE that would change the source set. When that holds the
// caller can reuse the prior manifest's path list and skip a fresh
// filesystem walk, which costs 30-40s on kotlin-corpus scale when the
// OS dentry cache is cold.
//
// scanRoots threads through the analyze call's args.Paths so the
// comparison is robust to a path-convention mismatch between dirty and
// manifest. The watcher always Touches with absolute paths (fsnotify
// reports them as registered, and the daemon registers an absolute
// root), but the manifest stores paths exactly as scanner.CollectKotlinFiles
// emits them — relative when the CLI passes "." (the common case), or
// absolute when the CLI passes an absolute path. Without a fallback,
// a one-file ABI edit on kotlin-corpus drops the warm path into a
// 30-40s CollectKotlinFiles walk every time.
//
// nil dirty means "host has no opinion" and we return false so the
// caller falls back to walking. Empty dirty is a clean source set,
// also acceptable.
func dirtyPathsAllInManifest(dirty []string, manifest map[string]string, scanRoots []string) bool {
	if dirty == nil {
		return false
	}
	if len(manifest) == 0 {
		return len(dirty) == 0
	}
	absRoots := make([]string, 0, len(scanRoots))
	for _, r := range scanRoots {
		if r == "" {
			continue
		}
		if abs, err := filepath.Abs(r); err == nil {
			absRoots = append(absRoots, abs)
		}
	}
	for _, p := range dirty {
		if pathInManifest(p, manifest, absRoots) {
			continue
		}
		return false
	}
	return true
}

// pathInManifest reports whether p resolves to a manifest key under any
// reasonable path-convention reading of p:
//
//   - Direct hit on the raw path (covers manifest and dirty both using
//     the same convention — relative-relative or absolute-absolute).
//   - Relativized against each scan root (covers absolute dirty path
//     against relative manifest).
//   - Joined under each scan root (covers relative dirty against
//     absolute manifest).
//
// The double-check is cheap (a couple of filepath.Rel calls per dirty
// entry, dirty is typically O(1) per analyze) and lets the fast path
// fire regardless of which side normalized.
func pathInManifest(p string, manifest map[string]string, absRoots []string) bool {
	if _, ok := manifest[p]; ok {
		return true
	}
	for _, root := range absRoots {
		if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
			if _, ok := manifest[rel]; ok {
				return true
			}
		}
		joined := filepath.Join(root, p)
		if _, ok := manifest[joined]; ok {
			return true
		}
	}
	return false
}

func pathsFromManifest(hashes map[string]string) ([]string, []string) {
	var kotlinPaths, javaPaths []string
	for path := range hashes {
		if strings.HasSuffix(path, ".java") {
			javaPaths = append(javaPaths, path)
		} else {
			kotlinPaths = append(kotlinPaths, path)
		}
	}
	sort.Strings(kotlinPaths)
	sort.Strings(javaPaths)
	return kotlinPaths, javaPaths
}

func collectJavaPathsForFingerprint(args ProjectArgs) ([]string, error) {
	caps := unionNeeds(args.ActiveRules)
	if !caps.Has(api.NeedsCrossFile) && !caps.Has(api.NeedsParsedFiles) && !NeedsJavaSourceDispatch(args.ActiveRules) {
		return nil, nil
	}
	return scanner.CollectJavaFiles(args.Paths, nil)
}

// filterGeneratedSourcePaths drops generated sources, reading the
// "/generated/" folder check below roots (GeneratedPathRoots) so the path set
// matches what the parse phase analyses (#2242).
func filterGeneratedSourcePaths(paths []string, includeGenerated bool, roots []string, generatedDirs ...string) []string {
	if includeGenerated {
		return paths
	}
	// Allocate a fresh slice — callers pass args.KotlinPaths /
	// args.JavaPaths whose backing arrays are owned by the CLI runner.
	// A paths[:0] in-place rewrite would mutate those caller slices
	// and leave duplicate entries in their tails, causing parse and
	// dispatch to process the same files multiple times.
	filtered := make([]string, 0, len(paths))
	for _, path := range paths {
		if !IsGeneratedSourcePathUnder(path, roots, generatedDirs) {
			filtered = append(filtered, path)
		}
	}
	return filtered
}

func fileStatsMatch(paths []string, prior map[string]scanner.FileStat) bool {
	if len(paths) != len(prior) {
		return false
	}
	for _, path := range paths {
		current, ok := statForPath(path)
		if !ok || prior[path] != current {
			return false
		}
	}
	return true
}

func statForPath(path string) (scanner.FileStat, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return scanner.FileStat{}, false
	}
	return scanner.FileStat{
		Size:            info.Size(),
		ModTimeUnixNano: info.ModTime().UnixNano(),
	}, true
}

func filesForPaths(paths []string, lang scanner.Language) []*scanner.File {
	files := make([]*scanner.File, 0, len(paths))
	for _, path := range paths {
		files = append(files, &scanner.File{Path: path, Language: lang})
	}
	return files
}

// cachedDetectAndroidProject routes the project-fingerprint and
// resource-source paths through the same daemon-resident
// AndroidProjectCache that IndexPhase.detectAndroidProject uses, so
// preparseBundleFingerprint doesn't pay the ~1s DetectProject tree walk
// twice per analyze. Falls back to a fresh DetectProject when the host
// has no cache wired (CLI path).
func cachedDetectAndroidProject(args ProjectArgs, host ProjectHostState) *android.Project {
	if host.AndroidProjectCache == nil {
		return android.DetectProject(args.Paths)
	}
	return host.AndroidProjectCache(androidProjectFingerprint(args.Paths), func() *android.Project {
		return android.DetectProject(args.Paths)
	})
}

// preparseAndroidProject returns the Android project the pre-parse
// fingerprints are computed from, resolved the way preparseProjectFingerprints
// does.
func preparseAndroidProject(args ProjectArgs, host ProjectHostState) *android.Project {
	if host.PrebuiltAndroidProject != nil {
		return host.PrebuiltAndroidProject
	}
	return cachedDetectAndroidProject(args, host)
}

func fileSetPaths(files []*scanner.File) []string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		if f != nil {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// xmlInputsFingerprint hashes the XML inputs that feed cross-file and Android
// rules, so the findings bundle cannot outlive an XML-only edit (layouts,
// manifests and navigation graphs contribute class references to the code
// index; manifests and res/ directories feed the Android rules), plus the
// build scripts and version catalogs the manifest rules read next to them
// (reads says which), and the module SDK levels. It returns "" when the
// project has no XML, build script or SDK level, which keeps the bundle key
// unchanged for such projects. A library module may have no manifest, so its
// build script alone still keys the bundle (#1856).
//
// The class-reference XML set comes from the host's resident XMLFilesLoader
// when wired, so a warm daemon run re-reads nothing until the watcher bumps
// the XML version. The manifests, res/ directories and build scripts are
// hashed through the stat-keyed hashutil memo, which re-reads only files
// whose size or mtime moved. kotlinPaths only locates the module roots for the XML walk. Callers pass the project
// through withScanModuleScripts, so a scan below a module root keys the bundle on that module's build script too.
func xmlInputsFingerprint(host ProjectHostState, project *android.Project, kotlinPaths []string, reads buildFileReaders) string {
	build := func() []*scanner.XMLCacheFile {
		return scanner.LoadXMLFilesForCache(filesForPaths(kotlinPaths, scanner.LangKotlin))
	}
	var xmlFiles []*scanner.XMLCacheFile
	if host.XMLFilesLoader != nil {
		xmlFiles = host.XMLFilesLoader(build)
	} else {
		xmlFiles = build()
	}
	var manifests, resDirs []string
	if project != nil {
		manifests = append(manifests, project.ManifestPaths...)
		resDirs = project.ResDirs
	}
	sdkLevels := sdkLevelsFingerprint(project)
	hasBuildFiles := readsBuildFiles(project, reads)
	if len(xmlFiles) == 0 && len(manifests) == 0 && len(resDirs) == 0 && sdkLevels == "" && !hasBuildFiles {
		return ""
	}
	if reads.moduleGraph && project != nil {
		// Reads each manifest once for both its hash and the module-graph check below.
		projectBuildGraphs(project)
	}
	h := hashutil.Hasher().New()
	for _, f := range xmlFiles {
		if f == nil {
			continue
		}
		_, _ = h.Write([]byte(f.Path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(f.Hash))
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte{1})
	if len(manifests) > 0 {
		sort.Strings(manifests)
		_, _ = h.Write([]byte(AndroidPhase{}.manifestBundleFingerprint(manifests)))
	}
	_, _ = h.Write([]byte{2})
	if len(resDirs) > 0 {
		_, _ = h.Write([]byte(mergedResourceIndexFingerprint(resDirs)))
	}
	// Module SDK levels come from build scripts the hashes above do not cover, and so do the plugin ids their
	// version-catalog aliases resolve to, which a scan below the module root holds no catalog for (#1982).
	_, _ = h.Write([]byte{3})
	_, _ = h.Write([]byte(sdkLevels))
	_, _ = h.Write([]byte("|plugins=" + modulePluginsFingerprint(project)))
	// Manifest rules read the res of every source set of a manifest's module (and a flat module's res), which
	// project detection may not list in ResDirs.
	_, _ = h.Write([]byte{4})
	var moduleRes resDirFingerprints
	for _, m := range manifests {
		_, _ = h.Write([]byte(AndroidInput{Project: project}.manifestModuleFP(m, &moduleRes)))
		_, _ = h.Write([]byte{0})
	}
	// Manifest and manifest-source rules also read the build scripts themselves (plugins, namespace, project
	// dependencies), the version catalogs their aliases resolve through, and the module graph of each manifest's
	// build, settings file included, which can lie outside the scan paths. A Groovy build.gradle is not a source file
	// the SourceSet hash covers (#1625, #1800, #1853).
	if hasBuildFiles {
		_, _ = h.Write([]byte{5})
		if fp, ok := buildFilesFingerprint(project, reads); ok {
			_, _ = h.Write([]byte(fp))
		} else {
			_, _ = h.Write([]byte("err"))
		}
		// gradle.properties files and version catalogs next to the scripts the scan holds (#1975).
		_, _ = h.Write([]byte{6})
		_, _ = h.Write([]byte(gradleFilesFingerprint(project)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// readsBuildFiles reports whether the rules can read build files for the project: its scanned build scripts, the
// build script and catalogs of each manifest, and, for a resource rule that reads build files, those beside each res
// directory, which a scan of only res directories doesn't hold (#1883).
func readsBuildFiles(project *android.Project, reads buildFileReaders) bool {
	if project == nil {
		return false
	}
	return len(project.GradlePaths) > 0 || len(project.ManifestPaths) > 0 || (reads.resources != nil && len(project.ResDirs) > 0)
}

func preparseProjectFingerprints(args ProjectArgs, host ProjectHostState) (string, string) {
	project := host.PrebuiltAndroidProject
	if host.PrebuiltLibraryFacts != nil {
		androidFP := ""
		if project != nil {
			androidFP = libraryFactsFingerprint(project.LibraryInputPaths())
		}
		return androidFP, host.PrebuiltLibraryFacts.Fingerprint()
	}
	if project == nil {
		project = cachedDetectAndroidProject(args, host)
	}
	if project == nil {
		return "", ""
	}
	gradle := project.LibraryInputPaths()
	build := func() *librarymodel.Facts {
		return librarymodel.FactsForProfile(librarymodel.ProfileFromPaths(gradle))
	}
	if host.LibraryFactsCache != nil && len(gradle) > 0 {
		androidFP := libraryFactsFingerprint(gradle)
		return androidFP, host.LibraryFactsCache(androidFP, build).Fingerprint()
	}
	return libraryFactsFingerprint(gradle), build().Fingerprint()
}

func fingerprintPathHashMap(values map[string]string) string {
	entries := make([]string, 0, len(values))
	for path, hash := range values {
		entries = append(entries, path+"\x00"+hash)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

func fingerprintOptionalPathHashMap(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	return fingerprintPathHashMap(values)
}

func oracleFactsFingerprint(
	kotlinFiles, javaFiles []*scanner.File,
	priorSources, priorBlobs map[string]string,
	dirty map[string]bool,
	lookup func(string) string,
) string {
	if lookup == nil {
		return ""
	}
	parsed := make(map[string]bool, len(kotlinFiles)+len(javaFiles))
	values := make(map[string]string, len(kotlinFiles)+len(javaFiles)+len(priorSources))
	addParsed := func(files []*scanner.File) {
		for _, file := range files {
			if file == nil {
				continue
			}
			parsed[file.Path] = true
			values[file.Path] = priorOrCompute(priorBlobs, dirty, file.Path, func() string {
				return lookup(file.Path)
			})
		}
	}
	addParsed(kotlinFiles)
	addParsed(javaFiles)
	for path := range priorSources {
		if parsed[path] || (dirty != nil && dirty[path]) {
			continue
		}
		values[path] = priorOrCompute(priorBlobs, dirty, path, func() string {
			return lookup(path)
		})
	}
	return fingerprintPathHashMap(values)
}

// tryDeltaDispatch attempts the ConservativeDeltaPlanner's single-file
// delta path. Returns (_, _, false, nil) when the prior manifest is
// missing, the planner refuses (multi-file change, non-SourceSet
// fingerprint drift, etc.), or any other safety check fails. The
// caller falls back to full dispatch in that case.
//
// On a successful delta:
//   - DispatchPhase runs against an IndexResult scoped to just the
//     changed file. Per-file rules see only the dirty file.
//   - CrossFilePhase runs against the FULL IndexResult (complete parse
//     set, CodeIndex, module index) because project-scope rules
//     (NeedsCrossFile / NeedsParsedFiles / NeedsModuleIndex) may report
//     on any file. All of their prior rows are dropped and replaced
//     by the regenerated set; per-file rows are replaced for the
//     changed path only.
//   - scanner.ApplyDelta(prior, replacement, [changedPath]) produces
//     the merged FindingColumns.
//
// The reason is replayHit when the path fired, else why it declined; the
// caller reports it on the dispatchDeltaPath perf entry.
func tryDeltaDispatch(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, dispatchTimings, error) {
	if !manifest.enabled || manifest.manifestKey == "" {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, dispatchTimings{}, nil
	}
	if len(indexResult.ResolverInvalidated) > 0 {
		// A declaration change in the edited file reaches other files'
		// resolver-backed findings; replaying their prior verdicts would
		// serve them stale (#1778).
		return DispatchResult{}, CrossFileResult{}, deltaBailResolverInvalidated, dispatchTimings{}, nil
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, dispatchTimings{}, nil
	}
	changedPaths := diffContentHashes(prior.ContentHashes, manifest.contentHashes)
	plan := scanner.ConservativeDeltaPlanner{}.Plan(prior.Fingerprint, runFP, changedPaths)
	if !plan.ReusePrevious || len(plan.ChangedPaths) != 1 {
		return DispatchResult{}, CrossFileResult{}, deltaBailPlannerDeclined, dispatchTimings{}, nil
	}
	priorKey := scanner.FindingsBundleKey(prior.Fingerprint)
	priorBundle := residentBundleLookup(host, priorKey)
	if priorBundle == nil {
		loaded, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, prior.Fingerprint)
		if !ok || loaded == nil {
			return DispatchResult{}, CrossFileResult{}, replayBailNoBundle, dispatchTimings{}, nil
		}
		priorBundle = loaded
		residentBundleStash(host, priorKey, priorBundle)
	}

	changedPath := plan.ChangedPaths[0]
	changedFile := findFileByPath(parseResult, changedPath)
	if changedFile == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailParseIncomplete, dispatchTimings{}, nil
	}
	// Checked before dispatching, so a decline wastes no per-file run.
	if reason := replayPartialParseBail(args, host, "delta", indexResult, manifest.contentHashes); reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, dispatchTimings{}, nil
	}

	// Per-file rules run on the edited file only.
	scoped := indexResult
	scoped.ParseResult = scopeParseResult(parseResult, changedFile)
	dispatchStart := time.Now()
	d, err := DispatchPhase{}.Run(ctx, scoped)
	dispatchMs := time.Since(dispatchStart).Milliseconds()
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, "", dispatchTimings{}, fmt.Errorf("dispatch (delta): %w", err)
	}
	d, c, crossMs, reason, err := replayProjectScope(ctx, args, host, "delta", indexResult, d, priorBundle, []string{changedPath})
	if err != nil || reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, dispatchTimings{}, err
	}
	return d, c, replayHit, dispatchTimings{dispatchMs: dispatchMs, crossFileMs: crossMs}, nil
}

// replayPartialParseBail returns replayBailPartialParse when project-scope
// rules would replay over a parse that misses part of the project, else "".
// Those rules are promised the complete project. With warm cross findings
// they do not run on the parse at all. A miss-only parse (PartialSources)
// keys no findings bundle, so no replay should meet one; the check also
// compares the parse with the files the manifest tracks, which catches a
// partial parse the flag does not mark. Callers check before dispatching.
func replayPartialParseBail(args ProjectArgs, host ProjectHostState, label string, indexResult IndexResult, tracked map[string]string) string {
	if len(projectScopeRuleIDs(args.ActiveRules)) == 0 || indexResult.WarmCrossFindings != nil {
		return ""
	}
	if indexResult.PartialSources || !parseCoversTracked(indexResult.ParseResult, tracked) {
		host.Reporter.Verbosef("verbose: %s replay declined: project-scope rules need every file parsed\n", label)
		return replayBailPartialParse
	}
	return ""
}

// replayProjectScope finishes a delta or affected-set replay once the per-file
// rules have run on the replaced files (d is scoped to them). Project-scope
// rules (cross-file, parsed-files, module-index) are promised the complete
// project and may report on any file, so they run against the full index and
// parse set and replace all of their prior rows; a verdict on a replaced file
// can rest on a file outside the set (#1817). Per-file rows are replaced for
// the replaced files only.
//
// Callers first check replayPartialParseBail. The reason is "" when the
// merge succeeded, else why the replay declines: a rule panicked, which
// leaves its regenerated rows missing while the prior ones are dropped. The
// full path then reports the error and skips the bundle save instead of
// caching the loss.
func replayProjectScope(ctx context.Context, args ProjectArgs, host ProjectHostState, label string, indexResult IndexResult, d DispatchResult, prior *scanner.FindingColumns, replaced []string) (DispatchResult, CrossFileResult, int64, string, error) {
	projectScopeIDs := projectScopeRuleIDs(args.ActiveRules)
	replacedSet := make(map[string]bool, len(replaced))
	for _, p := range replaced {
		replacedSet[p] = true
	}
	perFile := dropFindingsByRule(scanner.FilterColumnsByFilePaths(&d.Findings, replacedSet), projectScopeIDs)
	full := d
	full.IndexResult = indexResult
	full.Findings = scanner.FindingColumns{}
	crossStart := time.Now()
	c, err := CrossFilePhase{Workers: args.Workers}.Run(ctx, full)
	crossMs := time.Since(crossStart).Milliseconds()
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, 0, "", fmt.Errorf("crossfile (%s): %w", label, err)
	}
	if len(d.Stats.Errors) > 0 || len(c.Stats.Errors) > 0 {
		host.Reporter.Verbosef("verbose: %s replay declined: rule panic in %s; running full dispatch\n", label, panickedRules(d.Stats.Errors, c.Stats.Errors))
		return DispatchResult{}, CrossFileResult{}, 0, replayBailRuleError, nil
	}

	replacement := scanner.NewFindingCollector(perFile.Len() + c.Findings.Len())
	replacement.AppendColumns(&perFile)
	replacement.AppendColumns(&c.Findings)
	base := dropFindingsByRule(*prior, projectScopeIDs)
	merged := scanner.ApplyDelta(&base, replacement.Columns(), replaced)

	d.IndexResult = indexResult
	d.Findings = merged
	c.DispatchResult = d
	c.Findings = merged
	return d, c, crossMs, "", nil
}

// parseCoversTracked reports whether every file the manifest tracks is in p.
// The manifest records parsed files under their own paths and carries the
// unparsed ones forward from the prior run, so a warm parse that holds only
// cache misses leaves some tracked paths out.
func parseCoversTracked(p ParseResult, tracked map[string]string) bool {
	parsed := parsedPathSet(p)
	for path := range tracked {
		if !parsed[path] {
			return false
		}
	}
	return true
}

// panickedRules names the rules behind the recorded dispatch errors.
func panickedRules(errs ...[]rules.DispatchError) string {
	seen := map[string]bool{}
	var names []string
	for _, list := range errs {
		for _, e := range list {
			if e.RuleName != "" && !seen[e.RuleName] {
				seen[e.RuleName] = true
				names = append(names, e.RuleName)
			}
		}
	}
	if len(names) == 0 {
		return "an unnamed rule"
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// projectScopeRuleIDs returns the IDs of rules the cross-file phase runs
// against project-wide inputs (cross-file index, complete parsed set or
// module index). Their findings are regenerated in full on the delta path.
func projectScopeRuleIDs(activeRules []*api.Rule) map[string]bool {
	ids := make(map[string]bool)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if r.Needs.Has(api.NeedsCrossFile) || r.Needs.Has(api.NeedsParsedFiles) || r.Needs.Has(api.NeedsModuleIndex) {
			ids[r.ID] = true
		}
	}
	return ids
}

// diffContentHashes returns the sorted list of paths where the
// current content hash differs from the prior, OR where a file
// exists in only one side (treated as a change). Empty if the two
// maps describe an identical file set with matching hashes.
func diffContentHashes(prior, current map[string]string) []string {
	seen := make(map[string]bool, len(prior)+len(current))
	for path := range prior {
		seen[path] = true
	}
	for path := range current {
		seen[path] = true
	}
	changed := make([]string, 0)
	for path := range seen {
		if prior[path] != current[path] {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

func findFileByPath(p ParseResult, path string) *scanner.File {
	for _, f := range p.KotlinFiles {
		if f != nil && f.Path == path {
			return f
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil && f.Path == path {
			return f
		}
	}
	return nil
}

// scopeParseResult returns a copy of p with KotlinFiles + JavaFiles
// narrowed to the single supplied file. The narrowed result feeds
// DispatchPhase + CrossFilePhase in the delta path so per-file rules
// only run on the dirty file. IndexResult.CodeIndex retains the full
// project index (cross-file rules need the aggregate view).
func scopeParseResult(p ParseResult, only *scanner.File) ParseResult {
	scoped := p
	scoped.KotlinFiles = nil
	scoped.JavaFiles = nil
	if only == nil {
		return scoped
	}
	if only.Language == scanner.LangJava {
		scoped.JavaFiles = []*scanner.File{only}
	} else {
		scoped.KotlinFiles = []*scanner.File{only}
	}
	return scoped
}

// scopeParseResultMulti returns a copy of p with KotlinFiles + JavaFiles
// narrowed to those present in paths. It is the multi-file companion of
// scopeParseResult, used by the affected-set replay path: per-file rules
// re-run for every affected file (changed files plus their reverse-dependency
// declarers/referrers) so the regenerated findings are complete for the set
// ApplyDelta replaces. IndexResult.CodeIndex retains the full project index.
func scopeParseResultMulti(p ParseResult, paths map[string]bool) ParseResult {
	scoped := p
	scoped.KotlinFiles = nil
	scoped.JavaFiles = nil
	if len(paths) == 0 {
		return scoped
	}
	for _, f := range p.KotlinFiles {
		if f != nil && paths[f.Path] {
			scoped.KotlinFiles = append(scoped.KotlinFiles, f)
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil && paths[f.Path] {
			scoped.JavaFiles = append(scoped.JavaFiles, f)
		}
	}
	return scoped
}

// parsedPathSet returns the set of file paths present in p's Kotlin or Java
// files (skipping nils).
func parsedPathSet(p ParseResult) map[string]bool {
	parsed := make(map[string]bool, len(p.KotlinFiles)+len(p.JavaFiles))
	for _, f := range p.KotlinFiles {
		if f != nil {
			parsed[f.Path] = true
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil {
			parsed[f.Path] = true
		}
	}
	return parsed
}

// mergeParsedFiles returns a copy of p with the supplied Kotlin and Java files
// appended. Callers pass files that were not already in p (the missing
// affected dependents), so no de-duplication is needed.
func mergeParsedFiles(p ParseResult, kotlin, java []*scanner.File) ParseResult {
	merged := p
	if len(kotlin) > 0 {
		merged.KotlinFiles = make([]*scanner.File, 0, len(p.KotlinFiles)+len(kotlin))
		merged.KotlinFiles = append(append(merged.KotlinFiles, p.KotlinFiles...), kotlin...)
	}
	if len(java) > 0 {
		merged.JavaFiles = make([]*scanner.File, 0, len(p.JavaFiles)+len(java))
		merged.JavaFiles = append(append(merged.JavaFiles, p.JavaFiles...), java...)
	}
	return merged
}

// materializeAffectedFiles ensures every affected file has a parsed
// *scanner.File available for re-dispatch (invariant 2 of
// tryAffectedSetDispatch). The warm parse holds only dirty files, so affected
// reverse-dependency source files that were not edited are parsed on demand
// and merged into a copy of parseResult.
//
// It returns a non-empty bail reason (caller falls back to full dispatch) when
// an affected file cannot be re-dispatched: a non-source, non-XML file, a
// parse failure, or a source file that is gone (e.g. deleted) and so never
// comes back parsed. Full dispatch handles all of those correctly. Affected
// XML referrers are allowed through unparsed — the Android phase regenerates
// their findings. An empty reason means success.
func materializeAffectedFiles(ctx context.Context, args ProjectArgs, host ProjectHostState, parseResult ParseResult, affected []string) (ParseResult, string) {
	parsed := parsedPathSet(parseResult)
	var missingKotlin, missingJava []string
	for _, f := range affected {
		if parsed[f] {
			continue
		}
		switch {
		case strings.HasSuffix(f, ".kt") || strings.HasSuffix(f, ".kts"):
			missingKotlin = append(missingKotlin, f)
		case strings.HasSuffix(f, ".java"):
			missingJava = append(missingJava, f)
		case strings.HasSuffix(f, ".xml"):
			// XML findings are produced solely by the Android phase, which
			// re-runs and replaces its own rows on every bundleHit=false run
			// (replace-not-append). So an affected XML referrer needs no parse
			// or dispatch here: leave it in the affected set — ApplyDelta drops
			// its prior rows and the Android phase re-adds the fresh ones. No
			// dispatch/cross-file rule ever attributes a finding to an .xml
			// path, so nothing is lost.
			continue
		default:
			return ParseResult{}, replayBailNonSource
		}
	}
	if len(missingKotlin) == 0 && len(missingJava) == 0 {
		// Every affected file was already parsed (the classification loop
		// proved it); nothing to materialize.
		return parseResult, ""
	}
	kt, jv, err := parseFilesByPath(ctx, args, host, missingKotlin, missingJava)
	if err != nil {
		return ParseResult{}, replayBailParseFailed
	}
	// parseFilesByPath silently drops paths it cannot read (e.g. a deleted
	// source file). Confirm every requested dependent actually came back, or
	// bail so full dispatch handles the gap.
	got := make(map[string]bool, len(kt)+len(jv))
	for _, f := range kt {
		if f != nil {
			got[f.Path] = true
		}
	}
	for _, f := range jv {
		if f != nil {
			got[f.Path] = true
		}
	}
	for _, f := range missingKotlin {
		if !got[f] {
			return ParseResult{}, replayBailParseIncomplete
		}
	}
	for _, f := range missingJava {
		if !got[f] {
			return ParseResult{}, replayBailParseIncomplete
		}
	}
	return mergeParsedFiles(parseResult, kt, jv), ""
}

// Affected-set replay outcome labels, emitted as the "reason" detail on the
// dispatchAffectedSetPath perf entry. "hit" means the path fired; every other
// value is a bail reason that explains why the run fell back to full dispatch,
// so the perf JSON answers "why didn't replay fire?" without code-reading.
const (
	replayHit                 = "hit"
	replayBailDisabled        = "disabled"         // flag off
	replayBailNoManifest      = "no_manifest"      // manifest disabled / key empty / load miss
	replayBailNoIndex         = "no_index"         // current CodeIndex nil
	replayBailFullBuild       = "full_build"       // no removed-edge data (#608 nil gate)
	replayBailNoChanges       = "no_changes"       // diffContentHashes empty
	replayBailNoBundle        = "no_bundle"        // prior findings bundle missing
	replayBailEmptyAffected   = "empty_affected"   // affected set empty
	replayBailTooLarge        = "too_large"        // affected set fails the ratio gate
	replayBailNonSource       = "non_source"       // affected file is not Kotlin/Java/XML
	replayBailParseFailed     = "parse_failed"     // parseFilesByPath errored
	replayBailParseIncomplete = "parse_incomplete" // a dependent never came back parsed
	replayBailXMLChanged      = "xml_changed"      // XML inputs differ from the prior run
	replayBailGraphChanged    = "graph_changed"    // the model-derived module graph differs from the prior run's
	replayBailCustomRules     = "custom_changed"   // the custom rule jars, their config or krit-fir differ from the prior run's
	replayBailVersionChanged  = "version_changed"  // the binary differs from the prior run's
	replayBailRulesChanged    = "rules_changed"    // the rule hash differs from the prior run's
	replayBailConfigChanged   = "config_changed"   // the config hash differs from the prior run's
	replayBailAndroidChanged  = "android_changed"  // the Gradle library inputs differ from the prior run's
	replayBailLibraryChanged  = "library_changed"  // the library facts differ from the prior run's
	replayBailCompilerChanged = "compiler_changed" // the Kotlin compiler settings differ from the prior run's
	replayBailRuleError       = "rule_error"       // a rule panicked during the replay
	replayBailPartialParse    = "partial_parse"    // project-scope rules would run on a partial parse
)

// Delta-path decline labels, on the dispatchDeltaPath perf entry's "reason"
// next to the replay labels the two paths share.
const (
	deltaBailResolverInvalidated = "resolver_invalidated" // a declaration change reaches other files' findings (#1778)
	deltaBailPlannerDeclined     = "planner_declined"     // not a single-file, structurally stable edit
)

// affectedSetReplayEnabled reports whether the affected-set replay dispatch
// path is turned on. Default ON: the path is #608-gated and has soaked behind
// the flag, so it now runs by default and KRIT_AFFECTED_SET_REPLAY is an
// opt-out kill switch. Any of 0/false/off/no (case-insensitive) disables it.
func affectedSetReplayEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KRIT_AFFECTED_SET_REPLAY"))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// androidPhaseRuleIDs returns the IDs of rules whose findings are produced by
// the Android phase (manifest / resources / icons / gradle), identified by an
// Android capability or any AndroidDeps bit.
func androidPhaseRuleIDs(activeRules []*api.Rule) map[string]bool {
	ids := make(map[string]bool)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if r.Needs.Has(api.NeedsManifest) || r.Needs.Has(api.NeedsResources) ||
			r.Needs.Has(api.NeedsGradle) || rules.AndroidDataDependency(r.AndroidDeps) != 0 {
			ids[r.ID] = true
		}
	}
	return ids
}

// dropFindingsByRule returns fc with every row whose rule is in ruleIDs
// removed. It backs the replace-not-append behavior of the post-dispatch merge
// phases (Android, Kotlin plugin): on the delta and affected-set replay paths a
// prior findings bundle is carried forward via ApplyDelta, so it already
// contains the previous run's copies of those rules' findings. Each merge phase
// drops its own rules' prior rows before appending the freshly regenerated set,
// so the carry-forward plus the re-run don't double-count. A no-op on the cold
// full-dispatch path, where those rules' findings aren't present yet.
func dropFindingsByRule(fc scanner.FindingColumns, ruleIDs map[string]bool) scanner.FindingColumns {
	if len(ruleIDs) == 0 {
		return fc
	}
	return fc.FilterRows(func(row int) bool {
		return !ruleIDs[fc.RuleAt(row)]
	})
}

// tryAffectedSetDispatchXMLStable runs tryAffectedSetDispatch only when every
// run-wide input matches the prior run's. The affected set is derived from
// Kotlin and Java edits, so an XML edit made alongside them could change
// findings of a file outside it, and the prior bundle would carry the stale
// rows forward. The manifest key names only the repo and scan paths, so the
// same holds for a new binary, rule set, config, Gradle library inputs,
// library facts or compiler settings (#2212).
func tryAffectedSetDispatchXMLStable(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, error) {
	if manifest.enabled && manifest.manifestKey != "" {
		if prior, ok := loadBundleManifest(host, manifest.manifestKey); ok {
			if reason := replayRunInputsBail(prior.Fingerprint, runFP); reason != "" {
				return DispatchResult{}, CrossFileResult{}, reason, nil
			}
		}
	}
	return tryAffectedSetDispatch(ctx, args, host, indexResult, parseResult, manifest)
}

// replayRunInputsBail returns the bail reason for the first run-wide input that
// differs between the prior bundle and this run, else "". Each of these can
// change the findings of a file outside the affected set. SourceSet and
// CrossFile are left out: they move on every edit, and the content-hash diff
// and the reverse-dependency index bound what that edit reaches. OracleFacts
// is left out too: it moves whenever an edited file's own facts change, and
// the files a declaration edit reaches through the resolver join the affected
// set (#1778).
func replayRunInputsBail(prior, current scanner.RunFingerprint) string {
	switch {
	case prior.Version != current.Version:
		return replayBailVersionChanged
	case prior.Rules != current.Rules:
		return replayBailRulesChanged
	case prior.Config != current.Config:
		return replayBailConfigChanged
	case prior.Android != current.Android:
		return replayBailAndroidChanged
	case prior.LibraryFacts != current.LibraryFacts:
		return replayBailLibraryChanged
	case prior.CompilerSettings != current.CompilerSettings:
		return replayBailCompilerChanged
	case prior.XMLInputs != current.XMLInputs:
		return replayBailXMLChanged
	case prior.ModuleGraph != current.ModuleGraph:
		return replayBailGraphChanged
	case prior.CustomRules != current.CustomRules:
		return replayBailCustomRules
	}
	return ""
}

// unionAffected adds the paths in extra that affected does not already name,
// as spelled or absolute.
func unionAffected(affected []string, extra map[string]bool) []string {
	if len(extra) == 0 {
		return affected
	}
	have := make(map[string]bool, len(affected)*2)
	for _, p := range affected {
		have[p] = true
		have[absOrSelf(p)] = true
	}
	for p := range extra {
		if !have[p] && !have[absOrSelf(p)] {
			affected = append(affected, p)
			have[p] = true
		}
	}
	sort.Strings(affected)
	return affected
}

// tryAffectedSetDispatch generalizes tryDeltaDispatch from a single changed
// file to the multi-file warm+ABI regime. The conservative delta planner only
// fires for exactly one changed file with every fingerprint stable; an ABI
// edit drifts the CrossFile fingerprint, so delta misses and we would
// otherwise pay a full DispatchPhase. Instead we compute a #608-safe affected
// set from the reference-level reverse-dependency index, re-run the per-file
// rules on only those files and the project-scope rules on the whole project
// (replayProjectScope), and merge against the prior findings bundle with
// ApplyDelta.
//
// Correctness rests on three invariants:
//
//  1. AffectedSetIncremental returns a true superset of every file whose
//     per-file findings can change. That requires the prior edges the edit removed,
//     captured on the current index by the incremental overlay build
//     (LastRemovedContributions). When the index did not go through that path
//     (full build) LastRemovedContributions is nil and we must not run — a
//     removed reference would be invisible and we could drop a declaring
//     file's flipped finding. The nil gate below enforces this.
//
//  2. Every affected file is re-dispatched, so its regenerated findings fully
//     replace the prior rows ApplyDelta drops. On the warm daemon path
//     parseResult holds only the dirty (cache-miss) files, so an affected
//     reverse-dependency declarer/referrer that was not edited has no parsed
//     file — yet ApplyDelta would still drop its prior rows, silently losing
//     findings (#608). Those missing Kotlin/Java dependents are parsed on
//     demand (parseFilesByPath) and merged into the dispatch input. Anything
//     that still cannot be re-dispatched — a non-source, non-XML affected file
//     or a source file that failed to parse (e.g. it was deleted) — forces a
//     bail to full dispatch, which handles those cases correctly. An affected
//     XML referrer needs no dispatch: only the Android phase reports on XML,
//     and it regenerates its own rows.
//
//  3. Project-scope rules see the whole project: their verdict on an affected
//     file can rest on a file outside the affected set (#1817), so they run on
//     the full parse set and replace all of their prior rows.
func tryAffectedSetDispatch(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, error) {
	if !affectedSetReplayEnabled() {
		return DispatchResult{}, CrossFileResult{}, replayBailDisabled, nil
	}
	if !manifest.enabled || manifest.manifestKey == "" {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, nil
	}
	current := indexResult.CodeIndex
	if current == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailNoIndex, nil
	}
	// #608 gate: only safe when the current index carries the edges the edit
	// removed. A nil here means a full build (no overlay), where a removed
	// reference is unrecoverable and the affected set could miss a flip.
	removed := current.LastRemovedContributions()
	if removed == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailFullBuild, nil
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, nil
	}
	changedPaths := diffContentHashes(prior.ContentHashes, manifest.contentHashes)
	if len(changedPaths) == 0 {
		return DispatchResult{}, CrossFileResult{}, replayBailNoChanges, nil
	}
	priorBundle, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, prior.Fingerprint)
	if !ok || priorBundle == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailNoBundle, nil
	}

	affected := scanner.AffectedSetIncremental(current, changedPaths, removed)
	// The reference hop above misses files that resolve through an
	// unchanged file (MyView : MidView : BaseView) and new subtypes of a
	// sealed or abstract type; the resolver pass found those (#1778).
	affected = unionAffected(affected, indexResult.ResolverInvalidated)
	if len(affected) == 0 {
		return DispatchResult{}, CrossFileResult{}, replayBailEmptyAffected, nil
	}
	// Perf gate: if the affected set spans most of the project, full dispatch
	// is about as cheap. Use the prior manifest's file set as the denominator
	// (warm parseResult holds only dirty files).
	total := len(prior.ContentHashes)
	if total == 0 || len(affected)*2 > total {
		return DispatchResult{}, CrossFileResult{}, replayBailTooLarge, nil
	}

	affectedSet := make(map[string]bool, len(affected))
	for _, f := range affected {
		affectedSet[f] = true
	}

	// Invariant 2: materialize any affected files the warm parse skipped, or
	// bail to full dispatch if the full affected set cannot be re-dispatched.
	dispatchParse, bail := materializeAffectedFiles(ctx, args, host, parseResult, affected)
	if bail != "" {
		return DispatchResult{}, CrossFileResult{}, bail, nil
	}
	// Checked before dispatching, so a decline wastes no per-file run.
	if reason := replayPartialParseBail(args, host, "affected-set", indexResult, manifest.contentHashes); reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, nil
	}

	scoped := indexResult
	scoped.ParseResult = scopeParseResultMulti(dispatchParse, affectedSet)
	d, err := DispatchPhase{}.Run(ctx, scoped)
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, "", fmt.Errorf("dispatch (affected-set): %w", err)
	}
	d, c, _, reason, err := replayProjectScope(ctx, args, host, "affected-set", indexResult, d, priorBundle, affected)
	if err != nil || reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, err
	}
	return d, c, replayHit, nil
}

// computeRunFingerprint builds a scanner.RunFingerprint from the run's
// inputs so the whole-run findings cache can key on it. Returns a
// (fingerprint, enabled) pair: enabled is false when the host didn't
// wire a store + root, so callers can skip the cache plumbing.
//
// Every field that affects rule output flows in:
//
//   - Version: args.Version (the binary's release identifier; bumps
//     after the wire format / output shape changes).
//   - Rules: cache.ComputeCacheKeyHash over the active rule IDs + Config.
//     Drift in either invalidates the bundle.
//   - Config: same hash as Rules today; kept separate so a future
//     split (e.g. rule-set hash vs. user-tunable knobs) doesn't
//     require a fingerprint shape change.
//   - SourceSet: sorted (path, content-hash) pairs of every Kotlin
//     and Java file in the parse result.
//   - CrossFile: indexResult.CodeIndex.Fingerprint when present;
//     captures the cross-file symbol/reference index.
//   - Android: sorted Gradle paths from the detected Android project.
//   - LibraryFacts: indexResult.LibraryFacts.Fingerprint when present.
//
// The byte-level SourceSet keeps direct bundle loads precise for
// identical input. Body-only Kotlin edits that move SourceSet but keep
// CrossFile stable are handled by runDispatchOrLoadBundle's structural
// reuse path.
// previewPostParseBundleHit computes the canonical runFP from the parsed
// files + a lightweight Android/LibraryFacts probe and tries to load a
// stored bundle keyed by it. When a bundle hits, the caller assigns the
// returned columns to warmPlan.cross so runProjectIndexPhase's
// `buildCodeIndex := hasIndexBackedCrossFileRule && warm.cross == nil`
// gate skips codeIndexBuild and module-index build — savings observed
// on kotlin-corpus warm+ABI: ~409ms of codeIndexBuild plus the
// indirect saving from buildBaseResolver no longer being demanded by
// downstream consumers.
//
// Returns nil when:
//   - the bundle cache is disabled (no store / no root)
//   - the parse covered part of the source set (computeRunFingerprint
//     refuses fingerprinting in that case, so we mirror)
//   - the Load misses (genuinely fresh combination of inputs)
//
// The runFP computation must match computeRunFingerprint byte-for-byte
// — otherwise the Load returns nil here but succeeds later, and we
// silently skip the optimization on every call. The helper shares
// every input (rulesHash, dirty set, file-list hashing) with the
// canonical implementation and uses preparseProjectFingerprints for
// the Android/LibraryFacts pair (the same helper preparseBundleFingerprint
// already trusts on the warm pre-parse fast path).
// unknownOracleBlob is what priorOracleBlobLookup returns for a path the
// prior run recorded no facts for. No computed fact hash equals it, so a
// fingerprint that needed such a path cannot match a stored one.
const unknownOracleBlob = "oracle-facts-unknown"

// priorOracleBlobLookup serves the prior run's per-file oracle fact hashes,
// or nil when it recorded none.
func priorOracleBlobLookup(prior map[string]string) func(string) string {
	if len(prior) == 0 {
		return nil
	}
	return func(path string) string {
		if hash, ok := prior[path]; ok {
			return hash
		}
		return unknownOracleBlob
	}
}

// previewOracleBlobLookup is the oracle-facts lookup the post-parse bundle
// preview fingerprints with. The daemon resolves oracle facts inside
// IndexPhase, after the preview, so it has no current lookup; for an oracle
// run the preview then uses the prior run's facts. That is what the
// canonical fingerprint uses for every clean file (priorOrCompute), and a
// dirty or new file changes SourceSet anyway. Without it the preview's
// OracleFacts was always "" and never matched, so every warm no-edit call
// ran the oracle's jvmAnalyze before hitting the full bundle (#974).
func previewOracleBlobLookup(args ProjectArgs, host ProjectHostState) func(string) string {
	if host.OracleBlobHash != nil {
		return host.OracleBlobHash
	}
	if !args.OracleEnabled {
		return nil
	}
	return priorOracleBlobLookup(host.PriorOracleBlobHashes)
}

// skippedOracleBlobLookup returns the lookup the run's fingerprint and
// manifest use when a confirmed bundle preview skipped the oracle: the same
// prior facts the preview keyed on, so the run keeps the bundle's
// fingerprint and the next manifest keeps the facts. Nil when the oracle ran
// or the run did not depend on the preview.
func skippedOracleBlobLookup(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult IndexResult) func(string) string {
	if indexResult.OracleBlobHash != nil || !warm.crossIsFullBundle || !args.OracleEnabled {
		return nil
	}
	return priorOracleBlobLookup(host.PriorOracleBlobHashes)
}

// runOracleBlobLookup returns the oracle-facts lookup the rest of the run
// (fingerprint, manifest) uses, storing it in indexResult: the oracle's own,
// or the prior facts when a confirmed bundle preview skipped the oracle.
func runOracleBlobLookup(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult *IndexResult) func(string) string {
	if lookup := skippedOracleBlobLookup(args, host, warm, *indexResult); lookup != nil {
		indexResult.OracleBlobHash = lookup
	}
	return indexResult.OracleBlobHash
}

func previewPostParseBundleHit(args ProjectArgs, host ProjectHostState, parseResult ParseResult) *scanner.FindingColumns {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return nil
	}
	if parseResult.PartialSources {
		return nil
	}
	// Cold runs (no prior manifest residing in the host) cannot hit
	// the bundle by construction — Load with a freshly-computed runFP
	// has no stored predecessor to match. Skip the wasted Load: the
	// regular post-IndexPhase path will populate the bundle for next
	// time. This also preserves the existing test contract that
	// counts Load calls — one Load per analyze, not two.
	if len(host.PriorContentHashes) == 0 {
		return nil
	}
	rulesHash := bundleRulesHash(args, host)
	dirty := dirtyPathSet(host.SourceSetDirty)
	androidFP, libraryFactsFP := preparseProjectFingerprints(args, host)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        sourceSetFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, dirty),
		CrossFile:        crossFileStructuralFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorStructuralFPs, dirty),
		OracleFacts:      oracleFactsFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, host.PriorOracleBlobHashes, dirty, previewOracleBlobLookup(args, host)),
		Android:          androidFP,
		LibraryFacts:     libraryFactsFP,
		CompilerSettings: args.OracleKotlin.Identity(),
		XMLInputs:        xmlInputsFingerprint(host, withScanModuleScripts(preparseAndroidProject(args, host), args.Paths), fileSetPaths(parseResult.KotlinFiles), buildFileReadersOf(args.ActiveRules)),
		ModuleGraph:      modelModuleGraphFingerprint(args),
		CustomRules:      customRulesFingerprint(args),
	}
	// Look up the prior manifest once — daemon callers wire
	// FindingsBundleManifestLoader to an in-memory cache so this is
	// effectively free (~0 ms). When fp != prior.Fingerprint the bundle
	// can't be stored under fp (no analyze ever produced it), so the
	// full-bundle Load would deterministically miss and is skipped.
	manifestKey := scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths)
	prior, priorOK := loadBundleManifest(host, manifestKey)

	// cacheHitFullBundle: exact runFP match — the bytes we just hashed
	// already live in the store under this key. Only try when the
	// prior manifest's recorded fingerprint matches — otherwise no
	// analyze has ever produced a bundle keyed on this fp, so the
	// Load would miss.
	if priorOK && fp == prior.Fingerprint {
		fpKey := scanner.FindingsBundleKey(fp)
		if cached := residentBundleLookup(host, fpKey); cached != nil {
			return cached
		}
		if cached, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp); ok && cached != nil {
			residentBundleStash(host, fpKey, cached)
			return cached
		}
	}
	// A body-only edit to a single file (same structural fingerprint) is
	// NOT replayed from the prior bundle: the edited file's own findings
	// can differ (#823). It falls through to the delta path, which
	// re-dispatches that file and merges against the prior bundle.
	return nil
}

// residentBundleLookup consults host.ResidentBundle when wired, nil-
// safe otherwise. The lookup is keyed on FindingsBundleKey(runFP);
// content-addressed keys mean any input change rotates the key, so
// stale entries naturally become unreachable rather than returning
// the wrong findings. Emits a perf entry tagged with hit/miss
// outcome so --perf surfaces the cache's effectiveness on every
// analyze.
func residentBundleLookup(host ProjectHostState, key string) *scanner.FindingColumns {
	if host.ResidentBundle == nil || key == "" {
		return nil
	}
	cached := host.ResidentBundle(key)
	outcome := "miss"
	if cached != nil {
		outcome = "hit"
	}
	perf.AddEntryDetails(host.Tracker, "residentBundleLookup", 0, nil, map[string]string{"outcome": outcome})
	return cached
}

// residentBundleStash mirrors a freshly loaded or saved bundle into
// host.StoreResidentBundle when wired. No-op otherwise. The bounded-
// capacity FIFO inside *WorkspaceState guards against unbounded
// daemon memory growth.
func residentBundleStash(host ProjectHostState, key string, cols *scanner.FindingColumns) {
	if host.StoreResidentBundle == nil || key == "" || cols == nil {
		return
	}
	host.StoreResidentBundle(key, cols)
}

// runBackgroundSave hands fn to the daemon's background-save worker when
// the host wired one (daemon mode), taking the disk write off the warm
// analyze critical path. CLI callers leave BackgroundSave nil, so fn
// runs inline and keeps the previous synchronous behavior.
func runBackgroundSave(host ProjectHostState, fn func()) {
	if host.BackgroundSave != nil {
		host.BackgroundSave(fn)
		return
	}
	fn()
}

// fingerprintSourceInputs returns the parse result the findings bundle key
// and its manifest hash. When no rule needs Java before dispatch the parse
// phase carries none, and IndexPhase parses the Java files the cross-file
// index reads on its own; those decide cross-file findings too, so a Java
// edit must move the key. Without them a Java-only edit kept the key and
// the daemon served the bundle of the pre-edit state (#1843).
func fingerprintSourceInputs(parseResult ParseResult, indexResult IndexResult) ParseResult {
	if len(parseResult.JavaFiles) > 0 || len(indexResult.JavaFiles) == 0 {
		return parseResult
	}
	withJava := parseResult
	withJava.JavaFiles = indexResult.JavaFiles
	return withJava
}

func computeRunFingerprint(args ProjectArgs, host ProjectHostState, parseResult ParseResult, indexResult IndexResult) (scanner.RunFingerprint, bool) {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return scanner.RunFingerprint{}, false
	}
	// Over part of the source set, SourceSet hashes only that part (paths
	// only, after a skipped parse), so a later state that shares it would
	// load this state's bundle.
	if parseResult.PartialSources {
		return scanner.RunFingerprint{}, false
	}
	rulesHash := bundleRulesHash(args, host)
	dirty := dirtyPathSet(host.SourceSetDirty)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        sourceSetFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, dirty),
		CompilerSettings: args.OracleKotlin.Identity(),
	}
	fp.CrossFile = crossFileStructuralFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorStructuralFPs, dirty)
	fp.OracleFacts = oracleFactsFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, host.PriorOracleBlobHashes, dirty, indexResult.OracleBlobHash)
	if indexResult.AndroidProject != nil {
		fp.Android = libraryFactsFingerprint(indexResult.AndroidProject.LibraryInputPaths())
	}
	if indexResult.LibraryFacts != nil {
		fp.LibraryFacts = indexResult.LibraryFacts.Fingerprint()
	}
	fp.XMLInputs = xmlInputsFingerprint(host, withScanModuleScripts(indexResult.AndroidProject, args.Paths), fileSetPaths(parseResult.KotlinFiles), buildFileReadersOf(args.ActiveRules))
	fp.ModuleGraph = modelModuleGraphFingerprint(args)
	fp.CustomRules = customRulesFingerprint(args)
	return fp, true
}

// modelModuleGraphFingerprint hashes the --module-graph-model file, which
// sets the module graph in place of discovered build files (#1694), and the
// working directory its relative paths resolve against
// (module.LoadBazelModuleGraph); "" without one or without module-aware rules.
func modelModuleGraphFingerprint(args ProjectArgs) string {
	if args.ModuleGraphModel == "" {
		return ""
	}
	if _, _, moduleAware := ClassifyCrossFileNeeds(args.ActiveRules); !moduleAware {
		return ""
	}
	data, err := os.ReadFile(args.ModuleGraphModel)
	if err != nil {
		// No graph, which differs from the discovered one a run without the
		// flag reads.
		return hashutil.HashHex([]byte("unreadable\x00" + args.ModuleGraphModel))
	}
	base, err := filepath.Abs(".")
	if err != nil {
		base = "unresolved"
	}
	return hashutil.HashHex(append(append(data, 0), base...))
}

// crossFileStructuralFingerprint hashes sorted (path, structural-fp)
// pairs of every parsed Kotlin and Java file. The per-file structural
// fingerprint excludes body content (positions, whitespace, comments
// that aren't KDoc references) so intra-file body edits — the steady-
// state dev-loop case — keep the aggregate CrossFile fp stable. That
// stability is the gate the ConservativeDeltaPlanner needs to take
// the single-file delta path.
//
// Any change to a file's Symbols (added/removed/renamed/visibility/
// signature) or References (added/removed names) moves its structural
// fp, which moves the aggregate, which makes the planner refuse the
// delta and fall back to full dispatch. Safe-by-default.
// crossFileStructuralFingerprint hashes sorted (path, structural-fp)
// pairs of every parsed Kotlin and Java file. When the optional prior
// map is non-nil, unchanged paths (per the dirty set) take their
// fingerprint verbatim from prior instead of paying
// scanner.FileStructuralFingerprint per file — a ~3s cost across
// kotlin-corpus's 16 k+ files. CLI callers leave both prior and
// dirty nil and pay the full recompute.
func crossFileStructuralFingerprint(kotlinFiles, javaFiles []*scanner.File, prior map[string]string, dirty map[string]bool) string {
	prewarmStructuralFingerprints(prior, dirty, kotlinFiles, javaFiles)
	entries := make([]string, 0, len(kotlinFiles)+len(javaFiles))
	add := func(f *scanner.File) {
		if f == nil {
			return
		}
		fp := priorOrCompute(prior, dirty, f.Path, func() string {
			return scanner.FileStructuralFingerprint(f)
		})
		entries = append(entries, f.Path+"\x00"+fp)
	}
	for _, f := range kotlinFiles {
		add(f)
	}
	for _, f := range javaFiles {
		add(f)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

// sourceSetFingerprint hashes sorted (path, content-hash) tuples of
// every parsed Kotlin and Java file. Same prior/dirty reuse shape as
// crossFileStructuralFingerprint: unchanged paths take their hash
// verbatim from prior, only dirty paths get rehashed.
func sourceSetFingerprint(kotlinFiles, javaFiles []*scanner.File, prior map[string]string, dirty map[string]bool) string {
	entries := make([]string, 0, len(kotlinFiles)+len(javaFiles))
	add := func(f *scanner.File) {
		if f == nil {
			return
		}
		hash := priorOrCompute(prior, dirty, f.Path, func() string {
			return hashutil.Default().HashContent(f.Path, f.Content)
		})
		entries = append(entries, f.Path+"\x00"+hash)
	}
	for _, f := range kotlinFiles {
		add(f)
	}
	for _, f := range javaFiles {
		add(f)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

// prewarmStructuralFingerprints computes, in parallel, the structural
// fingerprint of every file that priorOrCompute would recompute, so the
// serial loops that consume them only read the per-File memo.
func prewarmStructuralFingerprints(prior map[string]string, dirty map[string]bool, fileSets ...[]*scanner.File) {
	var todo []*scanner.File
	for _, files := range fileSets {
		for _, f := range files {
			if f == nil {
				continue
			}
			if prior != nil && (dirty == nil || !dirty[f.Path]) {
				if _, ok := prior[f.Path]; ok {
					continue
				}
			}
			todo = append(todo, f)
		}
	}
	if len(todo) < 2 {
		return
	}
	forEachParallel(len(todo), sysres.CPUs(), func(i int) {
		scanner.FileStructuralFingerprint(todo[i])
	})
}

// priorOrCompute returns prior[path] when the path is NOT in the
// dirty set (meaning the watcher believes the file hasn't changed
// since prior was computed). When the path IS dirty, the dirty set
// is nil (no opinion), or the prior map lacks the entry, compute is
// invoked. Used by buildManifestData and the *WithPrior fingerprint
// helpers so daemon callers can skip ~3s per call of recomputing
// per-file hashes / structural fingerprints across the unchanged
// 16 k+ files of a kotlin-corpus scan.
func priorOrCompute(prior map[string]string, dirty map[string]bool, path string, compute func() string) string {
	if prior != nil {
		if dirty == nil || !dirty[path] {
			if v, ok := prior[path]; ok {
				return v
			}
		}
	}
	return compute()
}

// augmentDirtyWithStatDrift returns host.SourceSetDirty extended with
// any parsed file whose current on-disk stat differs from the manifest's
// recorded FileStats. Closes the across-session staleness gap where
// files are edited while the daemon is down: the watcher's dirty set
// is empty on the next analyze (no events observed), and
// priorOrCompute would otherwise return the stored stale content
// hashes, which makes runFP match a prior bundle key and serves stale
// findings.
//
// Returns SourceSetDirty unchanged when host.PriorFileStats is nil
// (CLI path, no prior session to compare against) or when no parsed
// file's stat has drifted (steady-state warm path).
//
// The function preserves the host's nil-vs-empty-slice contract:
//   - host.SourceSetDirty=nil + no drift → return nil (no opinion)
//   - host.SourceSetDirty=[] + no drift → return [] (clean source set)
//   - any drift → return a non-nil slice containing observed dirty +
//     drifted paths so downstream priorOrCompute calls recompute.
func augmentDirtyWithStatDrift(host ProjectHostState, parseResult ParseResult) []string {
	if host.PriorFileStats == nil {
		return host.SourceSetDirty
	}
	existing := make(map[string]bool, len(host.SourceSetDirty))
	for _, p := range host.SourceSetDirty {
		existing[p] = true
	}
	var drifted []string
	check := func(f *scanner.File) {
		if f == nil || existing[f.Path] {
			return
		}
		prior, ok := host.PriorFileStats[f.Path]
		if !ok {
			return
		}
		current, statOK := statForPath(f.Path)
		if !statOK || prior != current {
			drifted = append(drifted, f.Path)
			existing[f.Path] = true
		}
	}
	for _, f := range parseResult.KotlinFiles {
		check(f)
	}
	for _, f := range parseResult.JavaFiles {
		check(f)
	}
	if len(drifted) == 0 {
		return host.SourceSetDirty
	}
	out := make([]string, 0, len(host.SourceSetDirty)+len(drifted))
	out = append(out, host.SourceSetDirty...)
	out = append(out, drifted...)
	return out
}

// augmentDirtyWithAddedJavaDrift extends the dirty set with the Java files
// IndexPhase added to the fingerprint inputs whose stat drifted. The drift
// check on the parse could not see them, so a Java edit made while no daemon
// ran kept the prior manifest's hash and hit the bundle (#1893).
func augmentDirtyWithAddedJavaDrift(host ProjectHostState, parseResult, sourceInputs ParseResult) []string {
	if len(parseResult.JavaFiles) > 0 || len(sourceInputs.JavaFiles) == 0 {
		return host.SourceSetDirty
	}
	return augmentDirtyWithStatDrift(host, ParseResult{JavaFiles: sourceInputs.JavaFiles})
}

// dirtyPathSet materialises a host's SourceSetDirty slice into a
// set for O(1) lookup. nil slice and empty slice are both treated
// as "no dirty paths"; the caller's nil-vs-non-nil semantics on the
// slice still drive whether priorOrCompute consults the prior map.
func dirtyPathSet(dirty []string) map[string]bool {
	if len(dirty) == 0 {
		return nil
	}
	set := make(map[string]bool, len(dirty))
	for _, p := range dirty {
		set[p] = true
	}
	return set
}

// DirtyPathsAllInManifest reports whether every watcher-dirty path names a file
// the prior manifest already knows (see dirtyPathsAllInManifest). A daemon uses
// it to tell an edit of a known file from a created, renamed-to or moved-in one
// before it trusts source-path lists taken from that manifest.
func DirtyPathsAllInManifest(dirty []string, manifest map[string]string, scanRoots []string) bool {
	return dirtyPathsAllInManifest(dirty, manifest, scanRoots)
}

// warmXMLFiles loads the XML files the cross-file index fingerprints, through
// the host's resident loader when it has one, the way IndexPhase does.
func warmXMLFiles(host ProjectHostState, warm warmAnalysisCachePlan) []*scanner.XMLCacheFile {
	build := func() []*scanner.XMLCacheFile {
		return scanner.LoadXMLFilesForCache(filesForPaths(warm.kotlinPaths, scanner.LangKotlin))
	}
	if host.XMLFilesLoader != nil {
		return host.XMLFilesLoader(build)
	}
	return build()
}

// warmSourceHash returns the current content hash lookup the warm
// cross-findings reuse compares against the cross-file index meta. A per-file
// cache hit supplies the hash the cache already holds for that content, so
// nothing is re-read. A per-file miss returns "": the lexically-irrelevant-miss
// check decides those. A path outside the per-file set (Java, when no rule
// needs it before dispatch) is hashed from disk; a Java edit leaves every
// Kotlin entry valid.
func warmSourceHash(warm warmAnalysisCachePlan, paths []string) func(string) string {
	analyzed := make(map[string]bool, len(warm.filePaths))
	for _, p := range warm.filePaths {
		analyzed[p] = true
	}
	// Hash the paths outside the per-file set up front, in parallel: on a
	// Java-heavy project they are most of the sources.
	var outside []string
	for _, p := range paths {
		if warm.result != nil {
			if _, ok := warm.result.CachedHashes[p]; ok || analyzed[p] {
				continue
			}
		}
		outside = append(outside, p)
	}
	disk := hashSourceFiles(outside)
	return func(path string) string {
		if warm.result != nil {
			if hash, ok := warm.result.CachedHashes[path]; ok {
				return hash
			}
			if analyzed[path] {
				return ""
			}
		}
		if hash, ok := disk[path]; ok {
			return hash
		}
		return hashSourceFile(path)
	}
}

// coversWarmSources reports whether meta's index was built from exactly
// paths, at their current content. A changed path set rejects reuse without
// reading a file, so it is checked before warmSourceHash hashes them all.
func coversWarmSources(meta scanner.CrossFileCacheMeta, paths []string, warm warmAnalysisCachePlan) bool {
	return meta.CoversSourcePaths(paths, nil) && meta.CoversSourcePaths(paths, warmSourceHash(warm, paths))
}

// testHookHashSourceFiles, when set by a test, sees every hashSourceFiles batch.
var testHookHashSourceFiles func(paths []string)

// hashSourceFiles returns hashSourceFile for each of paths, hashed on
// GOMAXPROCS workers.
func hashSourceFiles(paths []string) map[string]string {
	if testHookHashSourceFiles != nil {
		testHookHashSourceFiles(paths)
	}
	hashes := make([]string, len(paths))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(paths) {
		workers = len(paths)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int(next.Add(1) - 1); i < len(paths); i = int(next.Add(1) - 1) {
				hashes[i] = hashSourceFile(paths[i])
			}
		}()
	}
	wg.Wait()
	out := make(map[string]string, len(paths))
	for i, p := range paths {
		out[p] = hashes[i]
	}
	return out
}

// hashSourceFile returns path's content hash, or a hash no index entry has
// when it cannot be read, so reuse is refused.
func hashSourceFile(path string) string {
	hash, err := hashutil.Default().HashFile(path, nil)
	if err != nil {
		return "unreadable-source-file"
	}
	return hash
}

// crossIndexSourcePaths returns the Kotlin and Java source paths the
// cross-file index covers. The index always includes Java, while
// warm.filePaths carries Java only when a rule needs it before dispatch.
func crossIndexSourcePaths(args ProjectArgs, warm warmAnalysisCachePlan) []string {
	if NeedsJavaBeforeDispatch(args.ActiveRules) {
		return warm.filePaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		if collected, err := scanner.CollectJavaFiles(args.Paths, nil); err == nil {
			javaPaths = collected
		}
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	paths := make([]string, 0, len(warm.filePaths)+len(javaPaths))
	paths = append(paths, warm.filePaths...)
	return append(paths, javaPaths...)
}

// gradleModelDir is the Gradle model directory the scan reads (see GradleModelDir).
func (args ProjectArgs) gradleModelDir() string {
	return GradleModelDir(args.GradleModelDir, args.NoGradleModel, firstPath(args.Paths))
}

// gradleProjects is the scan's lazy Gradle project index (see GradleProjectIndex).
func (args ProjectArgs) gradleProjects() func() *gradlemodel.ProjectIndex {
	return GradleProjectIndex(args.GradleModelDir, args.NoGradleModel, firstPath(args.Paths), nil)
}

func firstPath(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// perFileCacheMissesEntries reports whether the per-file analysis cache holds
// some, but not all, of the files this run scans. After a findings-bundle
// hit (every file unchanged since the bundle was saved) that means lost
// per-file entries, which only a dispatch writes back (#1996). An empty
// result is not repaired: it is a cache for another configuration or scan
// spelling (one cache file is shared, while each keeps its own bundle), and
// dispatching there would trade the bundle for a cache the next run in the
// other configuration discards again.
func perFileCacheMissesEntries(r *cache.Result) bool {
	return r != nil && r.TotalCached > 0 && r.TotalCached < r.TotalFiles
}

// previewBundleUnlessRepair is previewPostParseBundleHit, except that it
// declines a hit while the per-file cache lacks entries: replaying the bundle
// would never write them back (#1996), so the run dispatches the misses
// instead, with the code index the preview would have skipped.
func previewBundleUnlessRepair(args ProjectArgs, host ProjectHostState, parseResult ParseResult, perFile *cache.Result) *scanner.FindingColumns {
	bundle := previewPostParseBundleHit(args, host, parseResult)
	if bundle != nil && perFileCacheMissesEntries(perFile) {
		return nil
	}
	return bundle
}

// pinnedCustomRulesFingerprint is the run's custom-rules fingerprint, or "" when no findings bundle is wired: only the
// bundle keys on it, so an uncached scan skips its walk of the source roots (#2236).
func pinnedCustomRulesFingerprint(args ProjectArgs, host ProjectHostState) string {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return ""
	}
	return customRulesFingerprint(args)
}
