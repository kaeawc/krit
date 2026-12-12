package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
	"github.com/kaeawc/krit/internal/sysres"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// IndexPhase builds the non-per-file analysis state downstream phases
// need: a type resolver (with its parallel index), a module graph, and
// the Android project descriptor. Oracle, CodeIndex, and incremental
// cache are populated by callers that pre-build them (LSP caches them
// across edits, the CLI wires them through the IndexInput hooks). This
// phase's job is the cheap, deterministic pieces that always need to run.
type IndexPhase struct {
	// Workers overrides the type-index worker count. Zero = sysres.CPUs().
	Workers int
	// ScanRoot, if non-empty, is passed to module.DiscoverModules.
	// Empty means "use the first element of ParseResult.Paths, or '.'".
	ScanRoot string
	// SkipModules, when true, leaves Graph nil. Used by the LSP
	// server where a single open file is analysed without a Gradle
	// project around it.
	SkipModules bool
	// SkipAndroid, when true, leaves AndroidProject nil.
	SkipAndroid bool
	// SkipResolverIndex, when true, prevents IndexPhase from calling
	// IndexFilesParallel on the resolver even when NeedsResolver is set
	// and no PrebuiltResolver was supplied. CLI callers that drive the
	// parallel type-index themselves (so the existing typeIndex perf
	// label stays at the CLI tracker scope) pass SkipResolverIndex=true.
	SkipResolverIndex bool
}

// IndexInput carries ParseResult plus optional pre-built resolver and
// oracle from callers that already have them (LSP, MCP, --input-types).
// When these are nil, IndexPhase builds fresh state.
type IndexInput struct {
	ParseResult
	// libraryScopes is the run's library scope memo (ProjectHostState.libraryScopes).
	libraryScopes *libraryScopeMemo
	// Preparse, when set, may already hold this input's code index, built in the background.
	Preparse *PreparseFuture
	// PrebuiltResolver, when non-nil, is used as-is; no IndexFilesParallel
	// call is made. When nil, IndexPhase builds one if any active rule
	// declares NeedsResolver.
	PrebuiltResolver typeinfer.TypeResolver
	// PrebuiltLibraryFacts, when non-nil, is passed through to downstream
	// rule contexts instead of being rebuilt from detected Gradle files.
	// Highest precedence — wins over LibraryFactsCache.
	PrebuiltLibraryFacts *librarymodel.Facts
	// PrebuiltAndroidProject, when non-nil, is used as the detected Android
	// project layout. CLI callers already discover this during projectModel,
	// so reusing it avoids a second repository file listing.
	PrebuiltAndroidProject *android.Project
	// LibraryFactsCache, when non-nil and PrebuiltLibraryFacts is nil,
	// memoizes the constructed Facts across calls. The fingerprint key
	// is derived from the discovered Gradle paths; the host's watcher
	// drops the slot when Gradle / version-catalog files change.
	LibraryFactsCache LibraryFactsCache
	// CodeIndexCache, when non-nil, memoizes *scanner.CodeIndex across
	// calls. Forwarded to IndexResult so CrossFilePhase consults it
	// before calling scanner.BuildIndex.
	CodeIndexCache CodeIndexCache
	// CodeIndexSnapshotLoader returns the daemon-resident prior
	// CodeIndex (and its meta) when one exists. runCodeIndexBuild
	// passes it to scanner.BuildIndexCachedWithPrior so the overlay
	// rebuild path can skip its ~2.6 s gob decode of the on-disk
	// prior payload. nil disables the fast path and the legacy
	// disk-decode branch runs.
	CodeIndexSnapshotLoader func() (*scanner.CodeIndex, scanner.CrossFileCacheMeta, bool)
	// CodeIndexSnapshotSaver records the just-built CodeIndex and
	// meta as the new daemon-resident snapshot. Called by
	// runCodeIndexBuild after every successful build. nil is
	// allowed (no snapshot is retained — disables the fast path
	// for future calls).
	CodeIndexSnapshotSaver func(*scanner.CodeIndex, scanner.CrossFileCacheMeta)
	// XMLFilesLoader, when non-nil, short-circuits the
	// scanner-internal disk walk that loads layout/manifest/
	// navigation XMLs on every BuildIndexCachedWithLoaders call.
	// The callback returns either the daemon's resident slice or
	// the result of build. nil falls back to the unconditional
	// walk — non-daemon callers keep their existing behavior.
	XMLFilesLoader scanner.XMLFilesLoader
	// JavaSourceIndexCache wires the daemon's resident
	// *javafacts.SourceIndex cache through to CrossFilePhase. See
	// IndexResult.JavaSourceIndexCache for semantics.
	JavaSourceIndexCache func(build func() *javafacts.SourceIndex) *javafacts.SourceIndex
	// ResolverCache, when non-nil and PrebuiltResolver is nil,
	// memoizes the constructed TypeResolver across calls. Buys an
	// entire perFileExtraction + merge + resolveSupertypes skip on
	// warm-no-change runs.
	ResolverCache ResolverCache
	// ResolverFingerprintCache, when non-nil, short-circuits the
	// resolverFingerprint compute (which hashes every Kotlin file's
	// content — significant on a large repo) when no source-path
	// watcher event has fired since the last successful compute. The
	// callback returns either the cached fingerprint or the result
	// of build. nil disables the optimization and the fingerprint is
	// computed on every call.
	ResolverFingerprintCache func(build func() string) string
	// AndroidProjectCache, when non-nil and PrebuiltAndroidProject is
	// nil, memoizes the detected *android.Project across calls so
	// detectAndroidProject skips its ~1s tree walk on warm reruns.
	AndroidProjectCache AndroidProjectCache
	// TypeIndexCacheDir, when non-empty, enables the per-file
	// FileTypeInfo cache (typeinfer.IndexFilesParallelCachedWithTracker).
	// Unchanged files are read from disk instead of re-extracted, which
	// is the dominant cost (measured in the planning-doc
	// measurement) on warm + 1-edit runs. Empty disables the cache.
	TypeIndexCacheDir string
	// ResidentFileTypeInfo is the daemon's in-memory FileTypeInfo
	// cache, consulted before the disk-backed TypeIndexCacheDir.
	// nil disables resident caching and falls back to the disk-only
	// path.
	ResidentFileTypeInfo typeinfer.ResidentFileTypeInfoCache
	// Reporter routes verbose progress and warning lines from IndexPhase.
	// Nil means silent.
	Reporter *diag.Reporter
	// Tracker, when non-nil, wraps expensive sub-phases with
	// Tracker.Serial(name). Nil means no tracking.
	Tracker perf.Tracker

	// --- Oracle construction knobs. These mirror the CLI flags that used
	// to drive the oracle block in cmd/krit/main.go. When OracleEnabled
	// is false, IndexPhase leaves Oracle/Resolver untouched by the oracle
	// pipeline and only wires PrebuiltResolver / NeedsResolver handling.

	// OracleEnabled, when true, runs the oracle construction pipeline
	// (auto-detect, --input-types, --daemon) inside IndexPhase. When
	// false, the oracle block is skipped entirely (matches --no-type-oracle
	// or absence of a base resolver in the CLI).
	OracleEnabled bool
	// CustomRuleJars reports whether custom rule jars run; they read the
	// module graph.
	CustomRuleJars bool
	// BaseResolver is the source-level typeinfer resolver the CLI pre-built
	// before wrapping in oracle.CompositeResolver. When nil, no oracle wiring
	// happens (there is nothing to wrap).
	BaseResolver typeinfer.TypeResolver
	// OracleScanPaths are the raw CLI scan paths (flag.Args) used by the
	// oracle helpers (FindJar, FindSourceDirs, CachePath, FindRepoDir).
	// When nil, IndexInput.Paths is used.
	OracleScanPaths []string
	// KotlinFilePaths is the collected list of Kotlin file paths used by
	// the oracle filter's byte-only pre-scan. Kept separate from
	// ParseResult.KotlinFiles because the filter runs before the parse
	// and so fully-parsed *scanner.File values are not available.
	KotlinFilePaths []string
	// PRFiles, when non-nil, is PR mode (#1660): the changed Kotlin files of
	// a --diff scan. The oracle and the FIR check then compile only the
	// modules that hold them (runPRModules), or the whole repository as
	// before when that does not apply. Empty analyzes nothing.
	PRFiles []string
	// InputTypesPath mirrors --input-types: explicit oracle JSON path
	// that short-circuits auto-detect.
	InputTypesPath string
	// NoCacheOracle mirrors --no-cache-oracle: disables the on-disk
	// incremental oracle cache.
	NoCacheOracle bool
	// NoOracleFilter mirrors --no-oracle-filter: disables the
	// rule-classification oracle filter pre-scan.
	NoOracleFilter bool
	// Thorough mirrors ProjectArgs.TargetedResolution and tells the
	// oracle-filter bridge to project per-rule ThoroughIdentifiers /
	// ThoroughAllFiles into the active filter spec. At fast/balanced the
	// thorough-only fields are dropped so JVM cost stays unchanged.
	Thorough bool
	// UseDaemon mirrors --daemon: use the long-lived krit-fir daemon
	// instead of one-shot invocation.
	UseDaemon bool
	// NoPersistentOracleDaemon mirrors --no-fir-daemon: cache-miss analysis
	// runs one-shot, so no krit-fir daemon outlives the scan.
	NoPersistentOracleDaemon bool
	// OracleBackend selects which JVM daemon to spawn for the type
	// oracle role. Empty means defer to oracle.DefaultBackend
	// (krit-fir, the only backend). The value is the resolved
	// `--oracle-backend` flag, or `oracle.backend` from krit.yml
	// when the flag isn't set. Parsing happens in the caller; the
	// pipeline just routes on the value.
	OracleBackend oracle.Backend
	// OracleClasspath is the resolved user-override classpath the FIR
	// daemon receives on `analyze` requests. Built from
	// `oracle.classpath` in krit.yml and the `CLASSPATH` env var. The
	// daemon falls back to source-tree dependency discovery when this
	// is empty.
	OracleClasspath  []string
	OracleSourceDirs []string
	OracleJvmTarget  string
	// OracleKotlin is the project's effective Kotlin compiler settings from the
	// Gradle model. The zero value means the model had none and the embedded
	// compiler's defaults apply.
	OracleKotlin gradlemodel.KotlinSettings
	// FIRCheckRider, when set, returns the FIR check request to run on the
	// krit-fir oracle's one-shot compilation of jarPath over sourceDirs and
	// classpath for target, or nil (#739).
	FIRCheckRider func(jarPath string, sourceDirs, classpath []string, target firchecks.CompileTarget) *oracle.CheckRider
	// SettingsGroups is what KRIT_MODULE_SHARDS=groups plans its units from (#2130).
	SettingsGroups SettingsGroupsInput
	// WarnedModelDirs are the Gradle model directories whose warnings the scan's FIR preflight already
	// printed (scan.PreflightFIR), so a module-shard run loading one of them does not repeat them; a
	// model the preflight did not read (--no-gradle-model, another --gradle-model) still warns.
	WarnedModelDirs []string
	// FIRCheckBroker, when non-nil, lets the resident oracle daemon answer the
	// --fir pass's check from its own compilation (#810). IndexPhase resolves
	// it on every path: when the oracle will not run, when it has run, and
	// when it declines to carry the check.
	FIRCheckBroker *firchecks.Broker
	// FIRIncrementalDir: see ProjectHostState.FIRIncrementalDir.
	FIRIncrementalDir string
	// PrebuiltOracleDaemon, when non-nil, is reused by runDaemonOracle
	// instead of calling oracle.InvokeDaemon. The serve daemon's
	// ensureOracleDaemon supplies a *oracle.Daemon kept alive across
	// analyze-project verb calls; the JVM warmup cost (~seconds) is
	// then paid once per krit-serve lifetime instead of per call.
	PrebuiltOracleDaemon *oracle.Daemon
	// Store is the optional unified store for oracle cache entries.
	Store *store.FileStore
	// AnalysisCacheStore, when non-nil, is the per-file analysis cache
	// backend runCacheLoad attaches (KRIT_STORE_CACHE=1, #2243). Nil falls
	// back to Store, attached as before the switch.
	AnalysisCacheStore *store.FileStore
	// OracleCacheWriter, when non-nil, defers cold oracle cache-entry
	// persistence until the caller flushes it later in the run.
	OracleCacheWriter *oracle.CacheWriter
	// StaleOraclePaths lists .kt paths that the freshness gate should
	// treat as oracle-stale even when a cached types.json exists. Empty
	// keeps the lazy-load fast path; non-empty routes through a partial
	// reanalyze. Absolute paths; entries outside the scan set are
	// ignored.
	StaleOraclePaths []string
	// Verbose gates oracle stderr diagnostics. Matches --verbose.
	Verbose bool

	// --- Incremental cache knobs. These mirror the CLI flags that used to
	// drive the cache load/lookup block in cmd/krit/main.go. When
	// CacheEnabled is false, IndexPhase skips cache load/lookup entirely.
	// Cache write-back (post-dispatch merge) stays in the caller for now.

	// CacheEnabled, when true, runs cache.Load + CheckFiles inside
	// IndexPhase. When false, no cache work happens (matches --no-cache).
	CacheEnabled bool
	// CacheFilePath is the resolved cache file location (from
	// cache.ResolveCacheDir). Required when CacheEnabled is true.
	CacheFilePath string
	// CacheDirExplicit, when true, matches "--cache-dir was set
	// explicitly". Controls the "verbose: Cache file: ..." log line.
	CacheDirExplicit bool
	// CacheScanPaths are the raw CLI scan paths passed to
	// analysisCache.CheckFiles (base path calculation). When nil,
	// IndexInput.Paths is used.
	CacheScanPaths []string
	// CacheFilePaths is the collected list of Kotlin file paths used for
	// the per-file cache lookup. When nil, IndexInput.KotlinFilePaths is
	// used.
	CacheFilePaths []string
	// CacheConfig is the *config.Config used to compute the rule hash.
	CacheConfig *config.Config
	// CacheRuleNames are the active rule names used to compute the rule hash.
	// When nil, derived from ActiveRules.
	CacheRuleNames []string
	// CacheEditorConfigEnabled is the --editorconfig flag value used by
	// ComputeCacheKeyHash.
	CacheEditorConfigEnabled bool

	// PreloadedAnalysisCache, when non-nil, is used in place of cache.Load
	// during the cacheLoad phase. The CLI runner kicks off the load in a
	// background goroutine while collectFiles / projectModel / filterRules
	// run, then passes the result here so cacheLoad becomes a near-zero
	// receive instead of a serialized disk read.
	PreloadedAnalysisCache *cache.Cache

	// CacheDirty opts cacheCheck into CheckFilesIncremental: nil keeps
	// the full CheckFiles pass, non-nil (possibly empty) means the
	// caller has a continuously-running watcher and the listed paths
	// are the only ones that need re-stat. See issue #206.
	CacheDirty []string

	// --- Oracle/cache bypass knobs. The CLI runs IndexPhase twice: once
	// before ParsePhase for oracle + cache (pre-parse block) and once
	// after ParsePhase for CodeIndex / module graph / Android. The second
	// call sets these to true so oracle/cache work doesn't re-run.

	// SkipOracle, when true, bypasses the oracle construction block
	// regardless of OracleEnabled. Used by the post-parse IndexPhase call.
	SkipOracle bool
	// SkipCache, when true, bypasses the cache load block regardless of
	// CacheEnabled. Used by the post-parse IndexPhase call.
	SkipCache bool
	// SkipBaseResolver, when true, bypasses the buildBaseResolver call
	// that feeds runOracle / buildTypeResolver. Set by
	// runProjectIndexPhase when the early bundle preview has already
	// populated warmPlan.cross — DispatchPhase, CrossFilePhase,
	// AndroidPhase, and KotlinPluginRules all short-circuit on bundle
	// hit, so result.Resolver is never read. Skipping the ~128 ms
	// buildBaseResolver on kotlin-corpus warm+ABI is the lever; the
	// resolver still gets built on the cacheMissFullDispatch path
	// because warmPlan.cross stays nil there.
	SkipBaseResolver bool

	// --- CodeIndex construction knobs. These mirror the pre-refactor
	// cross-file block in cmd/krit/main.go. IndexPhase builds the
	// scanner.CodeIndex (optionally with Java files parsed in parallel)
	// under a caller-supplied parent tracker so the "crossFileAnalysis"
	// perf label stays at the CLI tracker scope.

	// BuildCodeIndex, when true, runs Java collection + parse and
	// scanner.BuildIndex. Matches the pre-refactor
	// hasIndexBackedCrossFileRule branch.
	BuildCodeIndex bool
	// CrossFileParentTracker is the caller-created parent tracker
	// (tracker.Serial("crossFileAnalysis")) under which IndexPhase nests
	// the "javaIndexing", "codeIndexBuild", and inner "indexBuild"
	// children. The caller is responsible for End()-ing it so rule
	// execution siblings can nest under the same parent.
	CrossFileParentTracker perf.Tracker
	// CrossFileJobsFlag is the -jobs flag value used by
	// phaseWorkerCount("crossFileAnalysis", ...).
	CrossFileJobsFlag int
	// CrossFileCacheDir enables the on-disk cross-file index cache when
	// non-empty; empty forces a full rebuild every run.
	CrossFileCacheDir string
	// CrossFindingsCacheDir enables the on-disk cross-rule findings cache
	// when non-empty; empty forces a full re-run of cross-file rules every
	// invocation. Independent of CrossFileCacheDir so the index cache and
	// findings cache can be cleared separately.
	CrossFindingsCacheDir string
	// CrossFindingsRootKey is the marked root's cacheRootKey relative to the
	// repo holding CrossFindingsCacheDir; "" when the cache follows the root.
	CrossFindingsRootKey string
	// CrossFileWorkers is the pre-computed initial worker count for the
	// Kotlin-only case (before Java file paths are known). IndexPhase
	// recomputes when Java files land. When zero, IndexPhase derives it
	// from CrossFileJobsFlag + len(KotlinFiles).
	CrossFileWorkers int
	// CrossFileJavaPaths, when non-nil, is the already-collected Java path
	// list for cross-file indexing. Supplying it avoids a second tree walk
	// after the CLI has already collected Kotlin and Java files together.
	CrossFileJavaPaths []string
	// Model-declared generated roots use the same exclusion as ParsePhase.
	GeneratedSourceDirs []string
	IncludeGenerated    bool
	// ParseCache, when non-nil, is consulted during the Java parse step
	// inside the javaIndexing tracker. Cache hits skip tree-sitter
	// entirely; misses parse and populate the cache. Shared with the
	// Kotlin parse loop in ParsePhase — Java entries live in a sibling
	// subdir keyed on the Java grammar version, so a tree-sitter-java
	// upgrade evicts Java entries without touching cached Kotlin trees.
	ParseCache *scanner.ParseCache

	// --- Module graph + PerModuleIndex knobs. Mirrors the pre-refactor
	// moduleAwareAnalysis block in cmd/krit/main.go.

	// BuildModuleIndex, when true, runs module.DiscoverModules and, when
	// any active rule declares module-awareness, builds the
	// PerModuleIndex. Matches the pre-refactor moduleAwareAnalysis block.
	BuildModuleIndex bool
	// ModuleParentTracker is the caller-created parent tracker
	// (tracker.Serial("moduleAwareAnalysis")) under which IndexPhase
	// nests moduleDiscovery / moduleDependencies / moduleIndexBuild
	// children. The caller End()-s it so moduleRuleExecution can nest
	// under the same parent.
	ModuleParentTracker perf.Tracker
	// ModuleScanRoot is the root path passed to module.DiscoverModules.
	// Empty means "use Paths[0] or '.'".
	ModuleScanRoot string
	// ModuleJobsFlag is the -jobs flag value used by
	// phaseWorkerCount("moduleAwareAnalysis", ...).
	ModuleJobsFlag int
	// ModuleHasAwareRule is the pre-computed boolean indicating whether
	// any active rule declares module-awareness. When false, IndexPhase
	// only runs moduleDiscovery (matches pre-refactor behaviour).
	ModuleHasAwareRule bool
	// GradleModelDir, when non-empty, is the exported Gradle model the oracle
	// maps files to projects with; empty discovers .krit/gradle-model above
	// the scan root unless NoGradleModel is set.
	GradleModelDir string
	NoGradleModel  bool
	// ModuleGraphModel, when non-empty, is the --module-graph-model file:
	// module-aware rules read the Bazel target graph from it instead of
	// discovering modules from build files (#1694).
	ModuleGraphModel string
}

// logf forwards verbose progress lines to Reporter when set.
// kotlinSettingsAttrs makes the Kotlin compiler settings of an oracle run
// visible in --perf output: which settings reached the compiler (or that the
// embedded defaults did), the identity hash folded into cache keys, and why
// anything was defaulted or left out.
func kotlinSettingsAttrs(s gradlemodel.KotlinSettings) map[string]string {
	attrs := map[string]string{"applied": s.Describe(), "source": "gradle-model"}
	if s.IsZero() {
		attrs["source"] = "embedded-default"
	} else {
		attrs["identity"] = s.IdentityHash()
	}
	if len(s.Notes) > 0 {
		attrs["notes"] = strings.Join(s.Notes, "; ")
	}
	if len(s.Rejected) > 0 {
		attrs["notApplied"] = strings.Join(s.Rejected, "; ")
	}
	return attrs
}

// compileTarget is the JVM target and Kotlin settings every krit-fir compile
// in this run must agree on.
func (in IndexInput) compileTarget() firchecks.CompileTarget {
	return firchecks.CompileTarget{JvmTarget: in.OracleJvmTarget, Kotlin: in.OracleKotlin, GeneratedSourceDirs: in.GeneratedSourceDirs}
}

func (in IndexInput) logf(format string, args ...any) {
	in.Reporter.Verbosef(format, args...)
}

// warnf forwards warning lines to Reporter when set.
func (in IndexInput) warnf(format string, args ...any) {
	in.Reporter.Warnf(format, args...)
}

// reportMissingOracleJar explains why the JVM oracle is off. A failed
// download is a warning; a download that was never attempted (dev build,
// opt-out, no java) stays verbose-only, as a missing jar always was.
func (in IndexInput) reportMissingOracleJar(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, oracle.ErrJarDownloadSkipped) {
		if in.Verbose {
			in.logf("verbose: type oracle disabled: %v\n", err)
		}
		return
	}
	in.warnf("warning: type oracle disabled: %v\n", err)
}

// trackSerial runs fn under a child Tracker named name when Tracker is
// non-nil; otherwise it just runs fn.
func (in IndexInput) trackSerial(name string, fn func() error) error {
	if in.Tracker == nil {
		return fn()
	}
	child := in.Tracker.Serial(name)
	err := fn()
	child.End()
	return err
}

// Name implements Phase.
func (IndexPhase) Name() string { return "index" }

// buildTypeResolver picks the final dispatcher resolver. PrebuiltResolver
// (LSP-supplied) wins; otherwise the resolverForOracle (which is either a
// caller-provided BaseResolver, or one produced by buildBaseResolver below
// and possibly wrapped by runOracle) flows through. Returns nil when the
// active rule set declares no NeedsResolver capability and no caller
// supplied a resolver.
func (p IndexPhase) buildTypeResolver(in IndexInput, resolverForOracle typeinfer.TypeResolver, caps api.Capabilities) typeinfer.TypeResolver {
	if in.PrebuiltResolver != nil {
		return in.PrebuiltResolver
	}
	if resolverForOracle != nil {
		return resolverForOracle
	}
	if p.SkipResolverIndex || !caps.Has(api.NeedsResolver) {
		return nil
	}
	return nil
}

func (p IndexPhase) indexPrebuiltResolver(in IndexInput, caps api.Capabilities) {
	if in.PrebuiltResolver == nil || p.SkipResolverIndex || !caps.Has(api.NeedsResolver) || len(in.KotlinFiles) == 0 {
		return
	}
	files := resolverSourceFiles(in)
	workers := p.Workers
	if workers <= 0 {
		workers = sysres.CPUs()
	}
	if in.TypeIndexCacheDir != "" {
		if cached, ok := in.PrebuiltResolver.(interface {
			IndexFilesParallelCachedWithTracker([]*scanner.File, int, string, perf.Tracker) (int, int)
		}); ok {
			var hits, misses int
			if in.Tracker != nil {
				child := in.Tracker.Serial("typeIndex")
				hits, misses = cached.IndexFilesParallelCachedWithTracker(files, workers, in.TypeIndexCacheDir, child)
				perf.AddEntryDetails(child, "cacheSummary", 0, map[string]int64{
					"hits":   int64(hits),
					"misses": int64(misses),
				}, nil)
				child.End()
			} else {
				hits, misses = cached.IndexFilesParallelCachedWithTracker(files, workers, in.TypeIndexCacheDir, nil)
			}
			in.logf("verbose: Indexed %d Kotlin and Java files for type resolution (typeIndex cache: %d hits, %d misses)", len(files), hits, misses)
			return
		}
	}
	if indexer, ok := in.PrebuiltResolver.(interface {
		IndexFilesParallelWithTracker([]*scanner.File, int, perf.Tracker)
	}); ok {
		var child perf.Tracker
		if in.Tracker != nil {
			child = in.Tracker.Serial("typeIndex")
		}
		indexer.IndexFilesParallelWithTracker(files, workers, child)
		if child != nil {
			child.End()
		}
		in.logf("verbose: Indexed %d Kotlin and Java files for type resolution\n", len(files))
		return
	}
	if indexer, ok := in.PrebuiltResolver.(interface {
		IndexFilesParallel([]*scanner.File, int)
	}); ok {
		_ = in.trackSerial("typeIndex", func() error {
			indexer.IndexFilesParallel(files, workers)
			return nil
		})
		in.logf("verbose: Indexed %d Kotlin and Java files for type resolution\n", len(files))
	}
}

// buildBaseResolver constructs (or fetches from the cache) the source-level
// resolver that runOracle wraps. Pulled out of buildTypeResolver so the
// resolver-building work happens before the oracle gate — IndexPhase.Run
// passes the result in as resolverForOracle, which lets runDaemonOracle
// see a non-nil base and actually wrap it.
//
// Returns nil when the active rule set declares no NeedsResolver capability
// or the phase is configured to skip resolver indexing.
func (p IndexPhase) buildBaseResolver(ctx context.Context, in IndexInput, caps api.Capabilities) (typeinfer.TypeResolver, error) {
	if p.SkipResolverIndex || !caps.Has(api.NeedsResolver) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	workers := p.Workers
	if workers <= 0 {
		workers = sysres.CPUs()
	}
	files := resolverSourceFiles(in)
	build := func() typeinfer.TypeResolver {
		r := typeinfer.NewResolver()
		// Wire the daemon's path-keyed FileTypeInfo cache when the host
		// provides one — the resolver consults it before falling
		// through to the on-disk per-file gob cache, turning warm
		// re-indexes into map lookups instead of disk reads.
		if resident := residentTypeInfoFor(in); resident != nil {
			if setter, ok := interface{}(r).(interface {
				SetResidentCache(typeinfer.ResidentFileTypeInfoCache)
			}); ok {
				setter.SetResidentCache(resident)
			}
		}
		if in.TypeIndexCacheDir != "" {
			if cached, ok := interface{}(r).(interface {
				IndexFilesParallelCachedWithTracker([]*scanner.File, int, string, perf.Tracker) (int, int)
			}); ok {
				var hits, misses int
				if in.Tracker != nil {
					child := in.Tracker.Serial("typeIndex")
					hits, misses = cached.IndexFilesParallelCachedWithTracker(files, workers, in.TypeIndexCacheDir, child)
					perf.AddEntryDetails(child, "cacheSummary", 0, map[string]int64{
						"hits":   int64(hits),
						"misses": int64(misses),
					}, nil)
					child.End()
				} else {
					hits, misses = cached.IndexFilesParallelCachedWithTracker(files, workers, in.TypeIndexCacheDir, nil)
				}
				in.logf("verbose: Indexed %d Kotlin and Java files for type resolution (typeIndex cache: %d hits, %d misses)", len(files), hits, misses)
				return r
			}
		}
		if indexer, ok := interface{}(r).(interface {
			IndexFilesParallel([]*scanner.File, int)
		}); ok {
			_ = in.trackSerial("typeIndex", func() error {
				indexer.IndexFilesParallel(files, workers)
				return nil
			})
			in.logf("verbose: Indexed %d Kotlin and Java files for type resolution\n", len(files))
		}
		return r
	}
	if in.ResolverCache != nil {
		var fp string
		if in.ResolverFingerprintCache != nil {
			fp = in.ResolverFingerprintCache(func() string {
				return resolverFingerprint(files)
			})
		} else {
			fp = resolverFingerprint(files)
		}
		return in.ResolverCache(fp, build), nil
	}
	return build(), nil
}

// resolverSourceFiles is the run's Kotlin files followed by its parsed Java
// files and its resolver-only files (#1803), which are indexed from the
// type-index cache. Java files contribute class facts only (name, FQN,
// supertypes), so a Kotlin rule's ClassHierarchy lookup sees a Java source
// supertype (#1885).
func resolverSourceFiles(in IndexInput) []*scanner.File {
	if len(in.JavaFiles) == 0 && len(in.ResolverOnlyFiles) == 0 {
		return in.KotlinFiles
	}
	files := make([]*scanner.File, 0, len(in.KotlinFiles)+len(in.JavaFiles)+len(in.ResolverOnlyFiles))
	return append(append(append(files, in.KotlinFiles...), in.JavaFiles...), in.ResolverOnlyFiles...)
}

// resolverFingerprint hashes the sorted (path, content-hash) pairs of
// every Kotlin and Java file contributing to typeinfer.TypeResolver state.
// Mismatch forces a complete rebuild via ResolverCache.Resolver — no
// stale entries from removed/renamed files survive across calls.
func resolverFingerprint(files []*scanner.File) string {
	entries := make([]string, 0, len(files))
	for _, f := range files {
		if f == nil {
			continue
		}
		entries = append(entries, f.Path+"\x00"+hashutil.Default().HashContent(f.Path, f.Content))
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

// discoverModuleGraph performs a best-effort module discovery when
// SkipModules is false and BuildModuleIndex is not set.
func (p IndexPhase) discoverModuleGraph(ctx context.Context, in IndexInput, resolver typeinfer.TypeResolver) *module.Graph {
	if p.SkipModules || in.BuildModuleIndex {
		return nil
	}
	if in.ModuleGraphModel != "" {
		// A warm cross-findings hit skips runModuleIndexBuild, and
		// module-aware rules then run over this graph: it must be the
		// model's, not one discovered from build files.
		graph, err := module.LoadBazelModuleGraph(in.ModuleGraphModel)
		if err != nil {
			// Without module-aware rules nothing is skipped (#2217).
			if in.ModuleHasAwareRule {
				in.warnf("warning: module discovery failed, module-aware rules are skipped: %v\n", err)
			}
			return nil
		}
		return graph
	}
	scanRoot := p.ScanRoot
	if scanRoot == "" {
		scanRoot = "."
		if len(in.Paths) > 0 {
			scanRoot = in.Paths[0]
		}
	}
	// For a file scan path (krit_aspect, a file-scope pre-commit run) the
	// whole build above it would be discovered; skip that unless something
	// reads the graph: the oracle's cross-module smart-cast filter
	// (attachOracleModules) or custom rule jars. Module-aware rules
	// discover their own graph in runModuleIndexBuild. A per-file rule that
	// reads the graph (readsPerFileModuleGraph) needs it too.
	_, oracleResolver := resolver.(*oracle.CompositeResolver)
	if info, err := os.Stat(scanRoot); err == nil && !info.IsDir() && !oracleResolver && !in.CustomRuleJars && !readsPerFileModuleGraph(in.ActiveRules) {
		return nil
	}
	graph, err := module.DiscoverModules(ctx, scanRoot)
	if err != nil {
		return nil
	}
	return graph
}

// libraryFactsFingerprint is a stable cache key for a Gradle path set.
// Watcher-driven InvalidateLibraryFacts is the source of truth for
// staleness; this just needs to differ between distinct path sets so
// concurrent projects don't collide on the same daemon's cache slot.
func libraryFactsFingerprint(gradlePaths []string) string {
	sorted := append([]string(nil), gradlePaths...)
	sort.Strings(sorted)
	return strings.Join(sorted, "\x00")
}

// detectAndroidProject detects the Android project and populates
// LibraryFacts from its Gradle paths when not already set.
func (p IndexPhase) detectAndroidProject(in IndexInput, result *IndexResult) {
	if p.SkipAndroid {
		return
	}
	build := func() *android.Project { return android.DetectProject(in.Paths) }
	switch {
	case in.PrebuiltAndroidProject != nil:
		result.AndroidProject = in.PrebuiltAndroidProject
	case in.AndroidProjectCache != nil:
		result.AndroidProject = in.AndroidProjectCache(androidProjectFingerprint(in.Paths), build)
	default:
		result.AndroidProject = build()
	}
	if result.LibraryFacts == nil && result.AndroidProject != nil {
		gradle := result.AndroidProject.LibraryInputPaths()
		build := func() *librarymodel.Facts {
			return librarymodel.FactsForProfile(librarymodel.ProfileFromPaths(gradle))
		}
		if in.LibraryFactsCache != nil && len(gradle) > 0 {
			result.LibraryFacts = in.LibraryFactsCache(libraryFactsFingerprint(gradle), build)
		} else {
			result.LibraryFacts = build()
		}
	}
}

// androidProjectFingerprint hashes the sorted absolute scan-path set
// used as the cache key for AndroidProjectCache. The watcher's
// InvalidateLibraryFacts hook drops the slot on build.gradle /
// version-catalog edits, so a stable fingerprint for the same paths
// is enough to detect "different project root" mismatches without
// reflecting per-Gradle-file content (that's the library-facts slot's
// job).
func androidProjectFingerprint(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	abs := make([]string, 0, len(paths))
	for _, p := range paths {
		if a, err := filepath.Abs(p); err == nil {
			abs = append(abs, a)
		} else {
			abs = append(abs, p)
		}
	}
	sort.Strings(abs)
	return hashutil.HashHex([]byte(strings.Join(abs, "\x00")))
}

// cacheIdentityPaths are the scan paths used to locate the krit-fir jar for
// cache keys; they match the daemon's args.Paths.
func (in IndexInput) cacheIdentityPaths() []string {
	if in.CacheScanPaths != nil {
		return in.CacheScanPaths
	}
	return in.Paths
}

// indexAnalysisRuleHash adds the project-level facts the index run resolved to a rule hash.
func indexAnalysisRuleHash(ruleHash string, in IndexInput, result *IndexResult) string {
	project, facts := result.AndroidProject, result.LibraryFacts
	if project == nil {
		project = in.PrebuiltAndroidProject
	}
	if facts == nil {
		facts = in.PrebuiltLibraryFacts
	}
	if project == nil {
		return withLibraryScopeKey(ruleHash, result.LibraryScopeFP)
	}
	return withProjectFacts(ruleHash, project, facts.Fingerprint(), result.LibraryScopeFP, in.cacheIdentityPaths())
}

// computeRuleHash ensures result.RuleHash is set, deriving it from the
// active rule IDs and config when the cache load did not already populate it.
func (IndexPhase) computeRuleHash(in IndexInput, result *IndexResult) {
	if result.RuleHash != "" {
		return
	}
	ruleNames := in.CacheRuleNames
	if ruleNames == nil {
		ruleNames = make([]string, 0, len(in.ActiveRules))
		for _, r := range in.ActiveRules {
			if r != nil {
				ruleNames = append(ruleNames, r.ID)
			}
		}
	}
	result.RuleHash = indexAnalysisRuleHash(withPerFileModuleGraph(withProjectRootIdentity(withOracleIdentity(cache.ComputeCacheKeyHash(ruleNames, in.CacheConfig, in.CacheEditorConfigEnabled), in.cacheIdentityPaths()), in.cacheIdentityPaths()), in.ActiveRules, in.cacheIdentityPaths(), in.ModuleGraphModel), in, result)
}

// beginIndexPhaseSpan buckets every IndexPhase-internal perf span under
// a single "indexPhaseRun" parent and returns the (possibly re-parented)
// input plus an end func the caller defers.
//
// Before this, spans like buildBaseResolver, typeIndex, typeOracle,
// buildTypeResolver, and cacheCheck were recorded directly on
// host.Tracker as siblings of the "crossFileAnalysis" scope, whose wall
// clock already wraps IndexPhase. That made the two double-count and
// left IndexPhase's untracked setup time (resolver indexing / oracle /
// wiring) invisible — on a kotlin-corpus warm+ABI run ~300-400 ms of the
// post-parse wall clock had no leaf to attribute it to. Reassigning the
// value-copy's Tracker re-parents all downstream spans without touching
// each call site; the gap between indexPhaseRun and the sum of its
// children is now the (named) IndexPhase self time.
func (IndexPhase) beginIndexPhaseSpan(in IndexInput) (IndexInput, func()) {
	if in.Tracker == nil || !in.Tracker.IsEnabled() {
		return in, func() {}
	}
	idx := in.Tracker.Serial("indexPhaseRun")
	in.Tracker = idx
	return in, func() { idx.End() }
}

// Run implements Phase.
func (p IndexPhase) Run(ctx context.Context, in IndexInput) (IndexResult, error) {
	if err := ctx.Err(); err != nil {
		return IndexResult{}, err
	}

	in, endIndexPhaseSpan := p.beginIndexPhaseSpan(in)
	defer endIndexPhaseSpan()

	result := IndexResult{
		ParseResult:           in.ParseResult,
		LibraryFacts:          in.PrebuiltLibraryFacts,
		CrossFindingsCacheDir: in.CrossFindingsCacheDir,
		CrossFindingsRootKey:  in.CrossFindingsRootKey,
		CrossFileCacheDir:     in.CrossFileCacheDir,
		CodeIndexCache:        in.CodeIndexCache,
		JavaSourceIndexCache:  in.JavaSourceIndexCache,
		Thorough:              in.Thorough,
	}

	caps := unionNeeds(in.ActiveRules)
	track := func(name string, fn func()) {
		if in.Tracker == nil || !in.Tracker.IsEnabled() {
			fn()
			return
		}
		in.Tracker.TrackVoid(name, fn)
	}
	trackErr := func(name string, fn func() error) error {
		if in.Tracker == nil || !in.Tracker.IsEnabled() {
			return fn()
		}
		return in.Tracker.Track(name, fn)
	}

	resolverForOracle := in.BaseResolver
	if resolverForOracle == nil && in.PrebuiltResolver == nil && !in.SkipBaseResolver {
		// Build the base resolver up-front so runOracle has something
		// to wrap. Returns nil when no rule needs a resolver — that's
		// the early-out the oracle gate below also enforces.
		var built typeinfer.TypeResolver
		err := trackErr("buildBaseResolver", func() error {
			var berr error
			built, berr = p.buildBaseResolver(ctx, in, caps)
			return berr
		})
		if err != nil {
			return IndexResult{}, err
		}
		resolverForOracle = built
	}
	track("indexPrebuiltResolver", func() {
		p.indexPrebuiltResolver(in, caps)
	})
	if !in.SkipOracle && in.OracleEnabled && resolverForOracle != nil && len(rules.KotlinOracleRulesV2(in.ActiveRules)) > 0 {
		resolverForOracle = p.runOracle(in, resolverForOracle, &result)
	} else {
		p.runPRModulesForFIR(in)
		in.FIRCheckBroker.Done("oracle skipped")
	}
	// Whatever the oracle did, it is not going to carry the check any more.
	in.FIRCheckBroker.Done("oracle finished")

	track("buildTypeResolver", func() {
		result.Resolver = p.buildTypeResolver(in, resolverForOracle, caps)
	})

	track("discoverModuleGraph", func() {
		if graph := p.discoverModuleGraph(ctx, in, result.Resolver); graph != nil {
			result.Graph = graph
		}
	})

	track("detectAndroidProject", func() {
		p.detectAndroidProject(in, &result)
	})
	track("libraryScope", func() { setLibraryScope(in, &result) })

	if in.BuildCodeIndex && !in.Preparse.takeCodeIndex(in, &result) {
		p.runCodeIndexBuild(ctx, in, &result)
	}

	if in.BuildModuleIndex {
		p.runModuleIndexBuild(ctx, in, &result)
	}
	parsePerFileModuleGraph(in, result.Graph)

	if !in.SkipCache && in.CacheEnabled {
		p.runCacheLoad(in, &result)
	}

	track("computeRuleHash", func() {
		p.computeRuleHash(in, &result)
	})

	attachOracleModules(result.Resolver, result.Graph, p.gradleProjectIndex(in), in)

	return result, nil
}

// gradleProjectIndex returns a lazy loader for the exported Gradle model's
// file-to-project index, or nil when no model is configured or discovered.
func (p IndexPhase) gradleProjectIndex(in IndexInput) func() *gradlemodel.ProjectIndex {
	scanRoot := p.ScanRoot
	if scanRoot == "" {
		scanRoot = in.ModuleScanRoot
	}
	if scanRoot == "" && len(in.Paths) > 0 {
		scanRoot = in.Paths[0]
	}
	return in.libraryScopes.projectIndex(in.GradleModelDir, in.NoGradleModel, scanRoot, in.logf)
}

// GradleModelDir returns the Gradle model directory a scan reads: dir when set,
// else the one discovered from scanRoot ("." when empty) unless noModel, else "".
func GradleModelDir(dir string, noModel bool, scanRoot string) string {
	if dir != "" {
		return dir
	}
	if noModel {
		return ""
	}
	if scanRoot == "" {
		scanRoot = "."
	}
	return gradlemodel.Discover(scanRoot)
}

// GradleProjectIndex returns a lazy loader for the file-to-project index of the
// model GradleModelDir picks, or nil when there is none. The index phase (oracle
// modules), the in-process report and the daemon's report all use it, so a scan
// is attributed the same way on every route. logf, when set, gets load errors.
func GradleProjectIndex(dir string, noModel bool, scanRoot string, logf func(string, ...any)) func() *gradlemodel.ProjectIndex {
	modelDir := GradleModelDir(dir, noModel, scanRoot)
	if modelDir == "" {
		return nil
	}
	return sync.OnceValue(func() *gradlemodel.ProjectIndex {
		model, _, err := gradlemodel.Load(modelDir)
		if err != nil {
			if logf != nil {
				logf("verbose: gradle model %s: %v\n", modelDir, err)
			}
			return nil
		}
		return model.ProjectIndex()
	})
}

// gradleModelIdentity is gradlemodel.Identity of modelDir; "" without one.
func gradleModelIdentity(modelDir string) string {
	if modelDir == "" {
		return ""
	}
	return gradlemodel.Identity(modelDir)
}

// runCacheLoad is a verbatim port of the pre-refactor cache load/lookup
// block in cmd/krit/main.go. It computes the rule hash, loads the cache
// JSON, optionally attaches the unified store, runs CheckFiles for
// per-path hit/miss classification, and populates IndexResult.Cache,
// CacheResult, RuleHash, CacheFilePath, and CacheStats for downstream
// consumers. The cache write-back (UpdateEntryColumns + Save) is NOT
// done here — it lives with dispatch in main.go and moves to Fixup in a
// later slice.
func (p IndexPhase) runCacheLoad(in IndexInput, result *IndexResult) {
	ruleNames := in.CacheRuleNames
	if ruleNames == nil {
		ruleNames = make([]string, 0, len(in.ActiveRules))
		for _, r := range in.ActiveRules {
			if r != nil {
				ruleNames = append(ruleNames, r.ID)
			}
		}
	}
	ruleHash := indexAnalysisRuleHash(withPerFileModuleGraph(withProjectRootIdentity(withOracleIdentity(cache.ComputeCacheKeyHash(ruleNames, in.CacheConfig, in.CacheEditorConfigEnabled), in.cacheIdentityPaths()), in.cacheIdentityPaths()), in.ActiveRules, in.cacheIdentityPaths(), in.ModuleGraphModel), in, result)

	var loadStart time.Time
	var analysisCache *cache.Cache
	if in.PreloadedAnalysisCache != nil {
		// The async preload happens in newRunner before the pipeline
		// starts; wrapping the assignment in trackSerial would record
		// a misleading ~0 ms cacheLoad entry. The goroutine's wall
		// time is owned by the runner.
		loadStart = time.Now()
		analysisCache = in.PreloadedAnalysisCache
	} else {
		_ = in.trackSerial("cacheLoad", func() error {
			loadStart = time.Now()
			analysisCache = cache.Load(in.CacheFilePath)
			return nil
		})
	}

	// Attach the unified store when available so incremental cache
	// entries are persisted per-file in the store instead of the JSON file.
	if in.AnalysisCacheStore != nil {
		attachAnalysisStore(analysisCache, in.AnalysisCacheStore, ruleHash, in.cacheIdentityPaths(), in.ActiveRules)
	} else if in.Store != nil {
		analysisCache.AttachStore(in.Store, cache.ParseRuleSetHash(ruleHash))
		analysisCache.SetStoreRoot(markedRoot(in.cacheIdentityPaths()))
	}
	loadDur := time.Since(loadStart).Milliseconds()

	scanPaths := in.CacheScanPaths
	if scanPaths == nil {
		scanPaths = in.Paths
	}
	filePaths := in.CacheFilePaths
	if filePaths == nil {
		filePaths = in.SourceFilePaths()
		if len(filePaths) == 0 {
			filePaths = in.KotlinFilePaths
		}
	}
	var cacheResult *cache.Result
	_ = in.trackSerial("cacheCheck", func() error {
		if in.CacheDirty != nil {
			cacheResult = analysisCache.CheckFilesIncrementalWithOracle(filePaths, in.CacheDirty, ruleHash, result.OracleBlobHash, scanPaths...)
		} else {
			cacheResult = analysisCache.CheckFilesWithOracle(filePaths, ruleHash, result.OracleBlobHash, scanPaths...)
		}
		return nil
	})

	cacheStats := &cache.Stats{
		Cached:    cacheResult.TotalCached,
		Total:     cacheResult.TotalFiles,
		LoadDurMs: loadDur,
	}
	if cacheResult.TotalFiles > 0 {
		cacheStats.HitRate = float64(cacheResult.TotalCached) / float64(cacheResult.TotalFiles)
	}

	if in.Verbose && cacheResult.TotalCached > 0 {
		pct := 100 * cacheResult.TotalCached / cacheResult.TotalFiles
		in.logf("verbose: Cache: %d/%d files cached (%d%% hit rate)\n",
			cacheResult.TotalCached, cacheResult.TotalFiles, pct)
		if in.CacheDirExplicit {
			in.logf("verbose: Cache file: %s\n", in.CacheFilePath)
		}
	}

	result.Cache = analysisCache
	result.CacheResult = cacheResult
	result.RuleHash = ruleHash
	result.CacheFilePath = in.CacheFilePath
	result.CacheStats = cacheStats
}

// Compile-time check.
var _ Phase[IndexInput, IndexResult] = IndexPhase{}

// phaseWorkerCount is a pipeline-local copy of the CLI's worker-count
// helper. Kept in sync with cmd/krit/main.go phaseWorkerCount so tracker
// labels using the same phase name get the same worker count.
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

// boolMetric maps a bool to the 0/1 int64 metric form perf.AddEntryDetails
// expects. Used by the oracleFactUnion telemetry to record which fact
// categories the active rule set requested.
func boolMetric(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
