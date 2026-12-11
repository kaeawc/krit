package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/modshard"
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

// attachOracleModules gives the oracle resolver the Gradle module of each file, so a compiler verdict that rests
// on a smart cast of another module's property can be dropped. A project's source sets share its module path,
// which matches the compiler: a test source set sees its main source set as a friend. The exported Gradle model
// knows every project even when settings include them through plugins, so it is asked first; settings discovery
// covers files the model does not.
func attachOracleModules(resolver typeinfer.TypeResolver, graph *module.Graph, model func() *gradlemodel.ProjectIndex, in IndexInput) {
	cr, ok := resolver.(*oracle.CompositeResolver)
	if !ok {
		return
	}
	hasGraph := graph != nil && len(graph.Modules) > 0
	// A reused resolver must not keep an earlier run's modules.
	if !hasGraph && model == nil {
		cr.SetModuleOf(nil)
		cr.SetModuleLog(nil)
		in.logf("verbose: oracle modules: no Gradle model or settings modules; cross-module smart casts are not filtered\n")
		return
	}
	moduleOf := func(path string) (string, string) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		if model != nil {
			if m := model().ProjectOf(path); m != "" {
				return m, "gradle model"
			}
		}
		if hasGraph {
			if m := graph.FileToModule(path); m != "" {
				return m, "settings"
			}
		}
		return "", ""
	}
	cr.SetModuleOf(func(path string) string {
		m, _ := moduleOf(path)
		return m
	})
	if in.Reporter == nil || in.Reporter.Verbose == nil {
		cr.SetModuleLog(nil)
		return
	}
	cr.SetModuleLog(func(format string, args ...any) { in.logf(format, args...) })
	if len(in.KotlinFiles) == 0 {
		return
	}
	counts := map[string]int{}
	var unmapped []string
	for _, f := range in.KotlinFiles {
		_, source := moduleOf(f.Path)
		counts[source]++
		if source == "" {
			unmapped = append(unmapped, f.Path)
		}
	}
	in.logf("verbose: oracle modules: %d Kotlin files mapped by the gradle model, %d by settings, %d unmapped\n",
		counts["gradle model"], counts["settings"], counts[""])
	logUnmappedOracleModules(unmapped, in.logf)
}

// maxLoggedUnmappedFiles bounds the unmapped-file listing so a large repository keeps the log readable.
const maxLoggedUnmappedFiles = 20

// logUnmappedOracleModules lists files no module owns, so a smart-cast verdict that is not filtered for them
// can be traced to its cause.
func logUnmappedOracleModules(unmapped []string, logf func(format string, args ...any)) {
	if len(unmapped) == 0 {
		return
	}
	logf("verbose: oracle modules: unmapped files lie outside every Gradle project directory and source root; " +
		"common causes are a directory missing from settings, an included build or buildSrc the model did not export, " +
		"and sample or generated code beside the project\n")
	for i, path := range unmapped {
		if i == maxLoggedUnmappedFiles {
			logf("verbose: oracle modules: unmapped: ... and %d more\n", len(unmapped)-maxLoggedUnmappedFiles)
			return
		}
		logf("verbose: oracle modules: unmapped: %s\n", path)
	}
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

// recordResidentOracleBackend records the oracleBackend perf entry for facts
// served by a resident daemon, which skips runJvmAnalyze. It records nothing
// when the analysis produced no data (a failed analysis must not read as the
// oracle having run) or when the daemon's backend is unknown.
func recordResidentOracleBackend(tracker perf.Tracker, backend oracle.Backend, data *oracle.Data) {
	if data == nil || backend == "" {
		return
	}
	perf.AddEntryDetails(tracker, "oracleBackend", 0, nil, map[string]string{
		"backend": backend.String(),
		"source":  "resident-daemon",
	})
}

// invokeOracleDaemon starts the krit-fir daemon; a seam so tests can observe
// the classpath the --daemon path starts it with.
var invokeOracleDaemon = oracle.InvokeDaemonWithClasspath

// runDaemonOracle starts a daemon, analyzes all files, and wraps base in
// a CompositeResolver. Returns the updated resolver.
func (p IndexPhase) runDaemonOracle(in IndexInput, oracleRules []*api.Rule, scanPaths []string, oracleTracker perf.Tracker, base typeinfer.TypeResolver, result *IndexResult) typeinfer.TypeResolver {
	recordOracleRuleNeedProfile(oracleRules, oracleTracker)

	// Whichever way this returns, the pass must not keep waiting for a check
	// this function never sent.
	defer in.FIRCheckBroker.Done("oracle daemon path returned")

	var d *oracle.Daemon
	if in.PrebuiltOracleDaemon != nil {
		d = in.PrebuiltOracleDaemon
	} else {
		var daemonErr error
		oracleTracker.TrackVoid("jvmStart", func() {
			d, daemonErr = invokeOracleDaemon(scanPaths, in.OracleClasspath, in.Verbose, oracle.WithKotlinSettings(in.OracleKotlin), oracle.WithExtraSourceDirs(in.OracleSourceDirs))
		})
		if daemonErr != nil {
			in.warnf("warning: daemon: %v\n", daemonErr)
			return base
		}
	}
	result.Daemon = d
	var oracleData *oracle.Data
	oracleTracker.TrackVoid("jvmAnalyze", func() {
		oracleData = daemonAnalyze(in, d, scanPaths, oracleTracker)
	})
	// The compile is over, shared or not: the pass may use the check it
	// carried or run its own.
	in.FIRCheckBroker.Done("oracle daemon analysis finished")
	if oracleData == nil {
		return base
	}
	var oracleLoaded *oracle.Oracle
	oracleTracker.TrackVoid("indexBuild", func() {
		ol, err := oracle.LoadFromData(oracleData)
		if err != nil {
			in.warnf("warning: daemon oracle: %v\n", err)
			return
		}
		oracleLoaded = ol
	})
	if oracleLoaded == nil {
		return base
	}
	result.Oracle = oracleLoaded
	// Only now has the resident daemon actually served the oracle.
	recordResidentOracleBackend(oracleTracker, d.Backend(), oracleData)
	result.OracleBlobHash = oracleLoaded.BlobHash
	if in.Verbose {
		in.logf("verbose: Type oracle loaded from daemon (%d dependency types)\n", len(oracleLoaded.Dependencies()))
	}
	return oracle.NewCompositeResolver(oracleLoaded, base)
}

// daemonAnalyzer is the slice of *oracle.Daemon that daemonAnalyze drives; it
// lets tests substitute a stub for the resident JVM.
type daemonAnalyzer interface {
	AnalyzeAll() (*oracle.Data, error)
	AnalyzeFiles(files []string) (*oracle.Data, error)
}

// incrementalDirAnalyzer is a daemon whose full analysis can name krit-fir's
// persisted incremental bundle (#957).
type incrementalDirAnalyzer interface {
	AnalyzeAllIn(incrementalDir string) (*oracle.Data, error)
}

// analyzeAllPlain is the daemon's full analysis without a check, naming the
// incremental bundle directory when the request has one and the daemon can.
func analyzeAllPlain(in IndexInput, d daemonAnalyzer) (*oracle.Data, error) {
	if dir := in.FIRIncrementalDir; dir != "" {
		if withDir, ok := d.(incrementalDirAnalyzer); ok {
			return withDir.AnalyzeAllIn(dir)
		}
	}
	return d.AnalyzeAll()
}

// daemonCheckAnalyzer is what a daemon needs to answer the --fir pass's check
// from its compilation (#810): the combined request, and the registry facts
// that say the daemon compiles in the pass's context.
type daemonCheckAnalyzer interface {
	AnalyzeAllWithCheck(rider *oracle.CheckRider) (*oracle.Data, error)
	MatchesRepoSettings(jarPath string, sourceDirs []string, kt gradlemodel.KotlinSettings, classpath ...string) bool
}

// analyzeAllCarryingCheck is a full daemon analysis that also answers the
// --fir pass's check when the broker lets it: the daemon compiles in the
// pass's context and krit-fir knows the combined request. Otherwise it is
// exactly analyzeAllPlain, and the broker is resolved by the caller.
func analyzeAllCarryingCheck(in IndexInput, d daemonAnalyzer) (*oracle.Data, error) {
	carrier, ok := d.(daemonCheckAnalyzer)
	if !ok {
		in.FIRCheckBroker.Done("oracle daemon cannot carry a check")
		return analyzeAllPlain(in, d)
	}
	rider := in.FIRCheckBroker.Claim(func(jarPath string, sourceDirs []string, kt gradlemodel.KotlinSettings, classpath []string) bool {
		return carrier.MatchesRepoSettings(jarPath, sourceDirs, kt, classpath...)
	})
	if rider == nil {
		return analyzeAllPlain(in, d)
	}
	data, err := carrier.AnalyzeAllWithCheck(rider)
	if err != nil {
		in.FIRCheckBroker.Done("oracle request failed")
	}
	return data, err
}

// daemonAnalyze obtains the oracle facts from the resident daemon: a partial
// reanalyze merged into the cached types.json when that is sound, else a full
// analysis. It returns nil when the daemon produced nothing usable.
func daemonAnalyze(in IndexInput, d daemonAnalyzer, scanPaths []string, oracleTracker perf.Tracker) *oracle.Data {
	// Partial reanalyze path: when the caller has prior-manifest
	// evidence of exactly which .kt files changed (StaleOraclePaths
	// populated by the daemon's bundle-manifest comparator), ask
	// the resident JVM session to re-analyze only that subset and
	// merge the fresh facts into the cached types.json on disk.
	// This avoids the full-module reanalyze cost (5+ seconds on
	// kotlin-corpus scale) on warm runs that touch one or two
	// files. Falls back to analyzeAll when:
	//   - StaleOraclePaths is empty (cold run, no prior manifest)
	//   - The on-disk types.json doesn't exist (nothing to merge
	//     into; partial would return a per-file slice the dispatcher
	//     can't use)
	//   - The partial call itself errors (defensive)
	cachedTypesPath := oracle.CachePath(scanPaths)
	canPartial := len(in.StaleOraclePaths) > 0 && cachedTypesPath != ""
	if canPartial {
		if _, err := os.Stat(cachedTypesPath); err != nil {
			canPartial = false
		}
	}
	// Merging fresh facts for the stale paths into types.json keeps every
	// other file's facts. That is only sound when types.json was produced
	// under this run's scope (backend, jar, classpath, JVM target and Kotlin
	// settings): after a settings-only change plus one edit the untouched
	// files would otherwise keep facts computed under the old settings.
	typesScope, haveScope := oracleTypesScope(in, scanPaths)
	scopeDeclined := false
	if canPartial && !partialMergeAllowed(cachedTypesPath, typesScope, haveScope, scanPaths) {
		in.logf("verbose: daemon partial reanalyze skipped: cached types.json was not produced under this run's compile scope\n")
		canPartial = false
		scopeDeclined = true
	}
	if canPartial {
		// A partial reanalyze compiles for a few files; the pass checks the
		// whole module on its own.
		in.FIRCheckBroker.Done("partial oracle reanalyze")
		perf.AddEntryDetails(oracleTracker, "daemonPartialReanalyze", 0, map[string]int64{
			"stalePaths": int64(len(in.StaleOraclePaths)),
		}, nil)
		analyzeAll := func() (*oracle.Data, error) { return analyzeAllPlain(in, d) }
		fresh, err := d.AnalyzeFiles(in.StaleOraclePaths)
		if err != nil {
			in.warnf("warning: daemon analyzeFiles (fallback to analyzeAll): %v\n", err)
			od, allErr := analyzeAllAndPersist(analyzeAll, cachedTypesPath, in.warnf, typesScope, haveScope, scanPaths)
			if allErr != nil {
				in.warnf("warning: daemon analyzeAll: %v\n", allErr)
				return nil
			}
			return od
		}
		// Merge fresh facts into the on-disk types.json. The
		// cached JSON holds the full project's per-file entries
		// from the prior cold/warm run; the fresh slice only
		// covers the stale paths. mergeFreshIntoCachedTypes
		// rewrites types.json with the union (fresh wins on
		// overlap), then loads the merged result.
		merged, pruned, mergeErr := oracle.MergeFreshIntoCachedTypes(cachedTypesPath, fresh)
		if mergeErr != nil {
			in.warnf("warning: oracle partial merge (fallback to analyzeAll): %v\n", mergeErr)
		}
		if pruned {
			// Dependencies has no per-file provenance in types.json. A
			// pruned file may have contributed an FQN that survives the
			// union, so only a full daemon result is safe to load.
			in.warnf("warning: daemon partial merge pruned removed Kotlin files; falling back to analyzeAll\n")
		}
		if shouldFallbackToAnalyzeAll(mergeErr, pruned) {
			od, allErr := analyzeAllAndPersist(analyzeAll, cachedTypesPath, in.warnf, typesScope, haveScope, scanPaths)
			if allErr != nil {
				in.warnf("warning: daemon analyzeAll: %v\n", allErr)
				return nil
			}
			return od
		}
		recordTypesScope(cachedTypesPath, typesScope, haveScope, scanPaths, in.warnf)
		return merged
	}
	od, err := analyzeAllCarryingCheck(in, d)
	if err != nil {
		in.warnf("warning: daemon analyzeAll: %v\n", err)
		return nil
	}
	if scopeDeclined && od != nil {
		// Replace the out-of-scope types.json with this full result and stamp it,
		// so the next run can reanalyze partially again.
		if werr := oracle.WriteTypesJSON(cachedTypesPath, od); werr != nil {
			in.warnf("warning: persist daemon analyzeAll types.json: %v\n", werr)
		} else {
			recordTypesScope(cachedTypesPath, typesScope, haveScope, scanPaths, in.warnf)
		}
	}
	return od
}

// shouldFallbackToAnalyzeAll keeps partial-merge recovery decisions testable
// without constructing the concrete RPC-backed oracle.Daemon in pipeline tests.
func shouldFallbackToAnalyzeAll(mergeErr error, pruned bool) bool {
	return mergeErr != nil || pruned
}

// analyzeAllAndPersist runs a full daemon analysis and writes it to the
// cached types.json. The partial path only ever writes types.json through
// the merge, so without this the pruned merge (which can still carry a
// deleted file's Dependencies entries) would stay on disk and the next
// partial run would union those stale entries back in.
func analyzeAllAndPersist(analyzeAll func() (*oracle.Data, error), typesPath string, warnf func(string, ...any), scope oracle.StoreScope, haveScope bool, scanPaths []string) (*oracle.Data, error) {
	od, err := analyzeAll()
	if err != nil {
		return nil, err
	}
	if typesPath != "" && od != nil {
		if err := oracle.WriteTypesJSON(typesPath, od); err != nil {
			warnf("warning: persist daemon analyzeAll types.json: %v\n", err)
		} else {
			recordTypesScope(typesPath, scope, haveScope, scanPaths, warnf)
		}
	}
	return od, nil
}

// oracleTypesScope is the compile scope the oracle's cached facts are keyed on
// for this run, or false when no oracle jar resolves.
func oracleTypesScope(in IndexInput, scanPaths []string) (oracle.StoreScope, bool) {
	backend := in.OracleBackend
	if backend == "" {
		backend = oracle.DefaultBackend
	}
	jarPath, used, _, err := oracle.ResolveOracleJar(context.Background(), backend, scanPaths, false)
	if err != nil || jarPath == "" {
		return oracle.StoreScope{}, false
	}
	return oracle.NewStoreScopeWithSettingsAt(oracle.FindRepoDir(scanPaths), used, jarPath, in.OracleClasspath, in.OracleJvmTarget, in.OracleKotlin), true
}

// partialMergeAllowed reports whether fresh facts may be merged into the cached
// types.json: it must have been produced under exactly this scope.
func partialMergeAllowed(typesPath string, scope oracle.StoreScope, haveScope bool, scanPaths []string) bool {
	return haveScope && oracle.TypesJSONSatisfiesForPaths(typesPath, scope, buildid.Token(), scanPaths)
}

// recordTypesScope stamps types.json with the scope its facts now belong to, so
// the next partial reanalyze can verify it.
func recordTypesScope(typesPath string, scope oracle.StoreScope, haveScope bool, scanPaths []string, warnf func(string, ...any)) {
	if !haveScope {
		return
	}
	if err := oracle.RecordTypesFactsForPaths(typesPath, scanPaths, scope); err != nil {
		warnf("warning: types.json facts record not written: %v\n", err)
	}
}

// buildOracleFilterListPath computes and writes the oracle filter list file
// when the filter reduces the file set. Returns the temp file path (empty
// when no filter file is written) and a cleanup function.
func (p IndexPhase) buildOracleFilterListPath(in IndexInput, oracleRules []*api.Rule, loadOracleFilterFiles func() []*scanner.File, jvmTracker perf.Tracker) (string, func()) {
	if in.NoOracleFilter {
		return "", func() {}
	}
	var filterRules []oracle.FilterRule
	jvmTracker.TrackVoid("oracleFilterBuildRules", func() {
		filterRules = rules.BuildOracleFilterRulesV2(oracleRules, in.Thorough)
	})
	var lightFiles []*scanner.File
	jvmTracker.TrackVoid("oracleFilterLoadFiles", func() {
		lightFiles = loadOracleFilterFiles()
	})
	var summary oracle.FilterSummary
	jvmTracker.TrackVoid("oracleFilterCollect", func() {
		summary = oracle.CollectOracleFiles(filterRules, lightFiles)
	})
	perf.AddEntryDetails(jvmTracker, "oracleFilterSummary", 0, map[string]int64{
		"totalFiles":  int64(summary.TotalFiles),
		"markedFiles": int64(summary.MarkedFiles),
	}, map[string]string{"fingerprint": summary.Fingerprint})
	if in.Verbose {
		switch {
		case summary.AllFiles:
			in.logf("verbose: Oracle filter: %d/%d files (AllFiles short-circuit — no reduction)\n",
				summary.MarkedFiles, summary.TotalFiles)
		case summary.MarkedFiles == summary.TotalFiles:
			in.logf("verbose: Oracle filter: %d/%d files (no reduction)\n",
				summary.MarkedFiles, summary.TotalFiles)
		default:
			in.logf("verbose: Oracle filter: %d/%d files (%.1f%% of corpus) fingerprint=%s\n",
				summary.MarkedFiles, summary.TotalFiles,
				100*float64(summary.MarkedFiles)/float64(max(summary.TotalFiles, 1)),
				summary.Fingerprint)
		}
	}
	if summary.Fingerprint != "" {
		perf.AddEntry(jvmTracker, "filterFingerprint/"+summary.Fingerprint, 0)
	}
	if summary.AllFiles || summary.MarkedFiles >= summary.TotalFiles {
		return "", func() {}
	}
	var fp string
	werr := jvmTracker.Track("oracleFilterWriteList", func() error {
		var err error
		fp, err = oracle.WriteFilterListFile(summary, "")
		return err
	})
	if werr != nil {
		in.warnf("warning: oracle filter list: %v\n", werr)
		return "", func() {}
	}
	return fp, func() { os.Remove(fp) }
}

// invokeCachedOracle runs the cached oracle invocation; a seam so tests can
// observe the options without a JVM.
var invokeCachedOracle = oracle.InvokeCachedWithOptions

// runJvmAnalyze attempts to invoke krit-fir to produce an oracle JSON path.
// Returns the path to the produced oracle JSON (empty on failure).
func (p IndexPhase) runJvmAnalyze(in IndexInput, oracleRules []*api.Rule, scanPaths []string, loadOracleFilterFiles func() []*scanner.File, jvmTracker perf.Tracker) string {
	backend := in.OracleBackend
	if backend == "" {
		backend = oracle.DefaultBackend
	}
	var sourceDirs []string
	jvmTracker.TrackVoid("findSourceDirs", func() {
		sourceDirs = oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(oracle.FindSourceDirs(scanPaths), in.OracleSourceDirs))
	})
	if !oracle.CompilesKotlinRoots(sourceDirs) {
		return ""
	}
	// Tagged releases download a missing krit-fir jar. Resolved after the
	// source dirs so a project with nothing to analyze never triggers a
	// download.
	var jarPath, jarWarning string
	var jarErr error
	jvmTracker.TrackVoid("findJar", func() {
		jarPath, backend, jarWarning, jarErr = oracle.ResolveOracleJar(context.Background(), backend, scanPaths, in.Verbose)
	})
	if jarWarning != "" {
		in.warnf("warning: %s\n", jarWarning)
	}
	if jarPath == "" {
		in.reportMissingOracleJar(jarErr)
		return ""
	}
	// Keyed on the same repository root InvokeCachedWithOptions spells its
	// entries under, and oracleTypesScope checks types.json against.
	storeScope := oracle.NewStoreScopeWithSettingsAt(oracle.FindRepoDir(scanPaths), backend, jarPath, in.OracleClasspath, in.OracleJvmTarget, in.OracleKotlin)
	// Record what actually serves the oracle, so benchmarks and --perf readers can verify the backend they asked for.
	perf.AddEntryDetails(jvmTracker, "oracleBackend", 0, nil, map[string]string{
		"backend": backend.String(),
		"jar":     filepath.Base(jarPath),
	})
	perf.AddEntryDetails(jvmTracker, "oracleKotlinSettings", 0, nil, kotlinSettingsAttrs(in.OracleKotlin))
	perf.AddEntryDetails(jvmTracker, "sourceDirsFound", 0, map[string]int64{"sourceDirs": int64(len(sourceDirs))}, nil)
	var cacheDest string
	jvmTracker.TrackVoid("resolveOracleCachePath", func() {
		cacheDest = oracle.CachePath(scanPaths)
	})
	if cacheDest == "" {
		if dir, err := fsutil.UserKritDir(); err == nil {
			cacheDest = filepath.Join(dir, "krit-oracle.json")
		} else {
			cacheDest = filepath.Join(os.TempDir(), "krit-oracle.json")
		}
	}
	if path := p.runModuleShards(in, scanPaths, sourceDirs, jarPath, cacheDest, jvmTracker); path != "" {
		return path
	}
	if in.Verbose {
		in.logf("verbose: Running krit-fir (%d source dirs)...\n", len(sourceDirs))
	}

	filterListPath, cleanup := p.buildOracleFilterListPath(in, oracleRules, loadOracleFilterFiles, jvmTracker)
	if filterListPath != "" {
		defer cleanup()
	}

	recordOracleRuleNeedProfile(oracleRules, jvmTracker)
	factUnion := rules.OracleFactUnion(oracleRules)
	perf.AddEntryDetails(jvmTracker, "oracleFactUnion", 0, map[string]int64{
		"callTargets":       boolMetric(factUnion.HasAny(api.NeedsOracleCallTargets)),
		"suspendMarkers":    boolMetric(factUnion.HasAny(api.NeedsOracleSuspendMarkers)),
		"exprType":          boolMetric(factUnion.HasAny(api.NeedsOracleExprType)),
		"exprAnnotations":   boolMetric(factUnion.HasAny(api.NeedsOracleExprAnnotations)),
		"supertypes":        boolMetric(factUnion.HasAny(api.NeedsOracleSupertypes)),
		"members":           boolMetric(factUnion.HasAny(api.NeedsOracleMembers)),
		"memberSignatures":  boolMetric(factUnion.HasAny(api.NeedsOracleMemberSignatures)),
		"classAnnotations":  boolMetric(factUnion.HasAny(api.NeedsOracleClassAnnotations)),
		"memberAnnotations": boolMetric(factUnion.HasAny(api.NeedsOracleMemberAnnotations)),
		"diagnostics":       boolMetric(factUnion.HasAny(api.NeedsOracleDiagnostics)),
		"libraryClasses":    boolMetric(factUnion.HasAny(api.NeedsOracleLibraryClasses)),
		"oracleRulesCount":  int64(len(oracleRules)),
	}, nil)
	invokeOpts := oracle.InvocationOptions{
		Tracker:      jvmTracker,
		CacheWriter:  in.OracleCacheWriter,
		ForcedMisses: in.StaleOraclePaths,
		// Forwards the model, config, and environment classpath to the spawned
		// krit-fir JVM, which parses `--classpath` on its one-shot CLI.
		// Empty preserves source-tree discovery.
		Classpath: in.OracleClasspath,
		JvmTarget: in.OracleJvmTarget,
		Kotlin:    in.OracleKotlin,
		Backend:   backend,

		NoPersistentDaemon: in.NoPersistentOracleDaemon,
	}
	if in.FIRCheckRider != nil {
		invokeOpts.CheckRider = in.FIRCheckRider(jarPath, sourceDirs, in.OracleClasspath, in.compileTarget())
	}
	invocationStore := in.Store
	if invocationStore != nil {
		invocationStore = invocationStore.Clone()
	}
	releaseStoreScope := oracle.BindStoreScope(invocationStore, storeScope)
	defer releaseStoreScope()
	var res string
	var err error
	if in.NoCacheOracle {
		res, err = oracle.InvokeWithFilesWithOptions(jarPath, sourceDirs, cacheDest, filterListPath, in.Verbose, invokeOpts)
	} else {
		var repoDir string
		jvmTracker.TrackVoid("findRepoDir", func() {
			repoDir = oracle.FindRepoDir(scanPaths)
		})
		res, err = invokeCachedOracle(jarPath, sourceDirs, repoDir, cacheDest, filterListPath, in.Verbose, invocationStore, invokeOpts)
	}
	if err != nil {
		in.warnf("warning: krit-fir: %v\n", err)
		return ""
	}
	if err := oracle.RecordTypesFactsForPaths(res, scanPaths, storeScope); err != nil && in.Verbose {
		in.logf("verbose: oracle facts record not written: %v\n", err)
	}
	return res
}

// cachedTypesJSONSatisfies reports whether the cached types.json at path
// holds the facts this run needs, so the freshness gate may reuse it.
func cachedTypesJSONSatisfies(in IndexInput, path string, scanPaths []string) bool {
	if in.NoCacheOracle {
		return false
	}
	scope, ok := oracleTypesScope(in, scanPaths)
	if !ok {
		return false
	}
	return oracle.TypesJSONSatisfiesForPaths(path, scope, buildid.Token(), scanPaths)
}

// loadOracleFromPath configures a lazy oracle JSON lookup and wraps base in a
// CompositeResolver on success.
func (p IndexPhase) loadOracleFromPath(in IndexInput, oraclePath string, oracleTracker perf.Tracker, base typeinfer.TypeResolver, result *IndexResult) typeinfer.TypeResolver {
	if oraclePath == "" {
		return base
	}
	perf.AddEntry(oracleTracker, "jsonLoadDeferred", 0)
	if in.Verbose {
		in.logf("verbose: Type oracle configured lazily from %s\n", oraclePath)
	}
	lazy := oracle.NewLazyLookup(oraclePath, func(err error) {
		in.warnf("warning: type oracle: %v\n", err)
	})
	result.OracleBlobHash = lazy.BlobHash
	// Move the JSON deserialization off the rule path; on large
	// projects this is ~500 ms otherwise charged to whichever rule
	// fires first. See #57.
	lazy.Preload()
	return oracle.NewCompositeResolver(lazy, base)
}

// runAutoDetectOracle resolves the oracle JSON path via explicit
// --input-types, a cached types.json, or by invoking krit-fir, then
// configures a lazy lookup and wraps base.
func (p IndexPhase) runAutoDetectOracle(in IndexInput, oracleRules []*api.Rule, scanPaths []string, loadOracleFilterFiles func() []*scanner.File, oracleTracker perf.Tracker, base typeinfer.TypeResolver, result *IndexResult) typeinfer.TypeResolver {
	var oraclePath string
	var cachedTypesJSONExists bool
	oracleTracker.TrackVoid("findSources", func() {
		if in.InputTypesPath != "" {
			oraclePath = in.InputTypesPath
			return
		}
		cached := oracle.CachePath(scanPaths)
		if cached != "" {
			if _, err := os.Stat(cached); err == nil {
				oraclePath = cached
				cachedTypesJSONExists = true
			}
		}
	})

	// Freshness gate: reuse the resolved oracle path (cached types.json
	// OR --input-types) unless the caller flagged stale paths. With
	// stale-path evidence we re-run the JVM oracle so
	// InvokeCachedWithOptions can do a partial reanalyze of just the
	// stale subset; an absent path likewise triggers a cold JVM run.
	staleHit := cachedTypesJSONExists && len(in.StaleOraclePaths) > 0
	// The cached types.json is only reusable when it holds the facts this
	// run needs. Source freshness alone does not say that: a run with every
	// diagnostic-consuming rule disabled writes types.json without compiler
	// diagnostics, and reusing it would silently drop every projected
	// finding. --no-cache-oracle promises a full JVM run, so it never reuses.
	factScopeStale := cachedTypesJSONExists && !cachedTypesJSONSatisfies(in, oraclePath, scanPaths)
	if factScopeStale {
		perf.AddEntryDetails(oracleTracker, "freshnessGateFactScope", 0, map[string]int64{
			"noCacheOracle": boolMetric(in.NoCacheOracle),
		}, nil)
	}
	if staleHit || factScopeStale || oraclePath == "" {
		if staleHit && in.Verbose {
			in.logf("verbose: oracle freshness gate: %d stale path(s) — routing through partial reanalyze\n", len(in.StaleOraclePaths))
		}
		if staleHit {
			perf.AddEntryDetails(oracleTracker, "freshnessGateStale", 0, map[string]int64{
				"stalePaths": int64(len(in.StaleOraclePaths)),
			}, nil)
		}
		jvmTracker := oracleTracker.Serial("jvmAnalyze")
		oraclePath = p.runJvmAnalyze(in, oracleRules, scanPaths, loadOracleFilterFiles, jvmTracker)
		jvmTracker.End()
	} else if cachedTypesJSONExists {
		perf.AddEntryDetails(oracleTracker, "freshnessGateFresh", 0, map[string]int64{
			"path": 1,
		}, nil)
		if in.InputTypesPath == "" && os.Getenv(modshard.ShardsEnv) == modshard.GroupsSetting {
			jvmTracker := oracleTracker.Serial("jvmAnalyze")
			p.refreshGroupShards(in, scanPaths, oraclePath, jvmTracker)
			jvmTracker.End()
		}
	}

	if oraclePath == "" {
		return base
	}
	return p.loadOracleFromPath(in, oraclePath, oracleTracker, base, result)
}

// useResidentOracleDaemon reports whether the oracle runs on the resident
// daemon. The daemon is launched and keyed without a JVM target, so a run with
// an explicit target uses the target-scoped one-shot compile instead, as the
// cached miss path does (oneShotMissAnalysisReason).
func useResidentOracleDaemon(in IndexInput) bool {
	return in.UseDaemon && in.OracleJvmTarget == ""
}

// runOracle is a verbatim port of the pre-refactor oracle block in
// cmd/krit/main.go (previously lines 716-886). It auto-detects a
// krit-fir oracle JSON, honours --input-types, --daemon,
// --no-cache-oracle, and --no-oracle-filter, starts the JVM daemon
// where requested, and wraps base in an oracle.CompositeResolver on
// success. Verbose stderr lines and perf tracker labels match the
// pre-refactor output exactly.
func (p IndexPhase) runOracle(in IndexInput, base typeinfer.TypeResolver, result *IndexResult) typeinfer.TypeResolver {
	oracleRules := rules.KotlinOracleRulesV2(in.ActiveRules)
	if len(oracleRules) == 0 {
		return base
	}
	scanPaths := in.OracleScanPaths
	if scanPaths == nil {
		scanPaths = in.Paths
	}

	oracleTracker := p.oracleTracker(in)
	var oracleFilterFiles []*scanner.File
	loadOracleFilterFiles := func() []*scanner.File {
		if oracleFilterFiles == nil {
			oracleFilterFiles = loadFilesForOracleFilter(in.KotlinFilePaths)
		}
		return oracleFilterFiles
	}

	if path, handled := p.runPRModules(in, scanPaths, oracleTracker, prModeAnalyzers(in)); handled {
		in.FIRCheckBroker.Done("pr mode")
		resolver := p.loadOracleFromPath(in, path, oracleTracker, base, result)
		oracleTracker.End()
		return resolver
	}
	var resolver typeinfer.TypeResolver
	switch {
	case useResidentOracleDaemon(in):
		resolver = p.runDaemonOracle(in, oracleRules, scanPaths, oracleTracker, base, result)
	default:
		in.FIRCheckBroker.Done("one-shot oracle")
		resolver = p.runAutoDetectOracle(in, oracleRules, scanPaths, loadOracleFilterFiles, oracleTracker, base, result)
	}

	oracleTracker.End()
	return resolver
}

// oracleTracker returns a child tracker scoped to "typeOracle" when
// in.Tracker is non-nil, otherwise a noop tracker. The separate helper
// keeps the nil-check off the critical path of runOracle.
func (IndexPhase) oracleTracker(in IndexInput) perf.Tracker {
	if in.Tracker == nil {
		return perf.New(false)
	}
	return in.Tracker.Serial("typeOracle")
}

// loadFilesForOracleFilter reads the raw bytes of each .kt path into a
// lightweight *scanner.File so oracle.CollectOracleFiles can run its
// substring-based filter before krit-fir is invoked. The returned
// files are NOT fully parsed (no FlatTree) — the filter is byte-only.
// Files that fail to read are dropped silently; they will surface later
// as parse errors in the real parse loop. Ported verbatim from
// cmd/krit/main.go.
func loadFilesForOracleFilter(paths []string) []*scanner.File {
	out := make([]*scanner.File, 0, len(paths))
	for _, p := range paths {
		content, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		out = append(out, &scanner.File{Path: p, Content: content})
	}
	return out
}

// runCodeIndexBuild collects Java files, parses them in parallel, and
// invokes scanner.BuildIndexWithTracker to produce the cross-file code
// index. Tracker labels ("javaIndexing", "codeIndexBuild", inner
// "indexBuild") stay under the caller-supplied "crossFileAnalysis"
// parent so rule execution siblings can continue to nest under it.
func (p IndexPhase) runCodeIndexBuild(ctx context.Context, in IndexInput, result *IndexResult) {
	// Treat a nil tracker as "no perf telemetry" rather than "skip
	// this phase entirely" — callers that don't enable --perf still
	// need a populated CodeIndex so NeedsCrossFile rules see the
	// project's symbol/reference graph.
	crossTracker := in.CrossFileParentTracker
	if crossTracker == nil {
		crossTracker = perf.New(false)
	}
	parsedFiles := in.KotlinFiles
	paths := in.Paths

	crossWorkers := in.CrossFileWorkers
	if crossWorkers <= 0 {
		crossWorkers = phaseWorkerCount("crossFileAnalysis", in.CrossFileJobsFlag, len(parsedFiles))
	}

	var javaFilePaths []string
	parsedJavaFiles := in.JavaFiles

	javaTracker := crossTracker.Serial("javaIndexing")
	javaPerf := &scanner.JavaIndexPerf{}
	if len(parsedJavaFiles) == 0 {
		collectStart := time.Now()
		var err error
		if in.CrossFileJavaPaths != nil {
			javaFilePaths = append([]string(nil), in.CrossFileJavaPaths...)
		} else {
			javaFilePaths, err = scanner.CollectJavaFiles(paths, nil) // err non-fatal: Java indexing is best-effort
		}
		javaFilePaths = filterGeneratedSourcePaths(javaFilePaths, in.IncludeGenerated, GeneratedPathRoots(in.Paths), in.GeneratedSourceDirs...)
		perf.AddEntry(javaTracker, "collectJavaFiles", time.Since(collectStart))
		if err != nil && in.Verbose {
			in.logf("verbose: Java file collection: %v\n", err)
		}
		if len(javaFilePaths) > 0 {
			crossWorkers = phaseWorkerCount("crossFileAnalysis", in.CrossFileJobsFlag, len(parsedFiles)+len(javaFilePaths))
			var javaErrs []error
			parsedJavaFiles, javaErrs = scanner.ScanJavaFilesCachedForIndex(ctx, javaFilePaths, crossWorkers, in.ParseCache, javaPerf)
			if len(javaErrs) > 0 && in.Verbose {
				in.logf("verbose: Java file parsing: %d errors\n", len(javaErrs))
			}
			if in.Verbose {
				in.logf("verbose: Parsed %d Java files for cross-reference indexing\n", len(parsedJavaFiles))
			}
		}
	} else if in.Verbose {
		in.logf("verbose: Reusing %d parsed Java files for cross-reference indexing\n", len(parsedJavaFiles))
	}
	addJavaIndexPerfEntries(javaTracker, javaPerf.Snapshot())
	javaTracker.End()

	var codeIndex *scanner.CodeIndex
	crossTracker.TrackVoid("codeIndexBuild", func() {
		indexTracker := crossTracker.Serial("indexBuild")
		if in.CrossFileCacheDir != "" {
			var hit bool
			codeIndex, hit = scanner.BuildIndexCachedWithLoaders(in.CrossFileCacheDir, parsedFiles, crossWorkers, in.CodeIndexSnapshotLoader, in.CodeIndexSnapshotSaver, in.XMLFilesLoader, indexTracker, parsedJavaFiles...)
			if in.Verbose {
				if hit {
					in.logf("verbose: Cross-file index cache: HIT\n")
				} else {
					in.logf("verbose: Cross-file index cache: MISS (rebuilt + persisted)\n")
				}
			}
		} else {
			codeIndex = scanner.BuildIndexWithTracker(parsedFiles, crossWorkers, indexTracker, parsedJavaFiles...)
		}
		indexTracker.End()
	})

	result.CodeIndex = codeIndex
	result.JavaFiles = parsedJavaFiles
}

func addJavaIndexPerfEntries(tracker perf.Tracker, s scanner.JavaIndexPerfSnapshot) {
	perf.AddEntryDetails(tracker, "fileRead", time.Duration(s.FileReadNs), map[string]int64{
		"files": s.Files,
		"bytes": s.Bytes,
	}, nil)
	perf.AddEntry(tracker, "parseCacheLoad", time.Duration(s.ParseCacheLoadNs))
	perf.AddEntryDetails(tracker, "parseCacheHitSummary", 0, map[string]int64{
		"hits":   s.CacheHits,
		"misses": s.CacheMisses,
	}, nil)
	perf.AddEntry(tracker, "treeSitterParse", time.Duration(s.TreeSitterParseNs))
	perf.AddEntry(tracker, "flattenTree", time.Duration(s.FlattenTreeNs))
	perf.AddEntry(tracker, "queueParseCacheSave", time.Duration(s.QueueParseCacheSaveNs))
	perf.AddEntry(tracker, "referenceExtraction", time.Duration(s.ReferenceExtractionNs))
	perf.AddEntryDetails(tracker, "filesSummary", 0, map[string]int64{
		"files": s.Files,
		"bytes": s.Bytes,
	}, nil)
}

// runModuleIndexBuild is a verbatim port of the pre-refactor
// moduleAwareAnalysis block's indexing phase in cmd/krit/main.go. It
// discovers Gradle modules, optionally parses their dependencies, and
// builds the PerModuleIndex. The caller supplies the
// "moduleAwareAnalysis" parent tracker and End()-s it after rule
// execution siblings have run. Rule execution itself stays in main.go.
func (p IndexPhase) runModuleIndexBuild(ctx context.Context, in IndexInput, result *IndexResult) {
	// Treat a nil tracker as "no perf telemetry" rather than "skip
	// this phase entirely" — callers that don't enable --perf still
	// need result.Graph + result.ModuleIndex populated so
	// NeedsModuleIndex rules (ModuleDeadCode, PackageDependencyCycle,
	// VersionCatalogUnused, ...) actually execute. The daemon hit
	// this bug: without --perf it returned ~31k fewer findings than
	// the in-process baseline on Signal-Android because every
	// module-aware rule saw a nil Graph.
	moduleTracker := in.ModuleParentTracker
	if moduleTracker == nil {
		moduleTracker = perf.New(false)
	}

	scanRoot := in.ModuleScanRoot
	if scanRoot == "" {
		scanRoot = "."
		if len(in.Paths) > 0 {
			scanRoot = in.Paths[0]
		}
	}

	var (
		graph  *module.Graph
		modErr error
	)
	moduleTracker.TrackVoid("moduleDiscovery", func() {
		if in.ModuleGraphModel != "" {
			// A Bazel action has no BUILD files to discover; the model
			// names the targets and their deps instead (#1694).
			graph, modErr = module.LoadBazelModuleGraph(in.ModuleGraphModel)
			return
		}
		graph, modErr = module.DiscoverModules(ctx, scanRoot)
	})
	if modErr != nil {
		in.warnf("warning: module discovery failed, module-aware rules are skipped: %v\n", modErr)
	}
	result.Graph = graph

	if graph != nil && len(graph.Modules) > 0 && in.ModuleHasAwareRule {
		moduleNeeds := rules.CollectModuleAwareNeeds(in.ActiveRules)
		moduleWorkers := phaseWorkerCount("moduleAwareAnalysis", in.ModuleJobsFlag, len(graph.Modules))

		var pmi *module.PerModuleIndex
		if moduleNeeds.NeedsDependencies {
			moduleTracker.TrackVoid("moduleDependencies", func() {
				if err := module.ParseAllDependencies(graph); err != nil {
					in.warnf("warning: some module dependencies could not be read: %v\n", err)
				}
			})
		}
		if in.Verbose {
			in.logf("verbose: Detected %d Gradle modules\n", len(graph.Modules))
		}

		moduleTracker.TrackVoid("moduleIndexBuild", func() {
			pmi = &module.PerModuleIndex{Graph: graph}
			switch {
			case moduleNeeds.NeedsIndex:
				pmi = module.BuildPerModuleIndexWithGlobal(graph, in.SourceFiles(), moduleWorkers, result.CodeIndex)
			case moduleNeeds.NeedsFiles:
				pmi.ModuleFiles = module.GroupFilesByModule(graph, in.SourceFiles())
			}
		})

		result.ModuleIndex = pmi
	}
}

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

func recordOracleRuleNeedProfile(activeRules []*api.Rule, tracker perf.Tracker) {
	var active, needsOracle, needsTypeInfo, needsResolver, oracleConsumers int64
	var oracleAllFiles, oracleFiltered int64
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		active++
		if r.Needs.Has(api.NeedsResolver) {
			needsResolver++
		}
		if r.Needs.Has(api.NeedsOracle) {
			needsOracle++
		}
		if rules.RuleNeedsKotlinOracle(r) {
			oracleConsumers++
			if r.Oracle == nil || r.Oracle.AllFiles {
				oracleAllFiles++
			} else if len(r.Oracle.Identifiers) > 0 {
				oracleFiltered++
			}
		}
		if r.Needs.Has(api.NeedsTypeInfo) {
			needsTypeInfo++
		}
	}
	perf.AddEntryDetails(tracker, "oracleRuleNeedProfile", 0, map[string]int64{
		"activeRules":         active,
		"needsResolver":       needsResolver,
		"needsOracle":         needsOracle,
		"oracleConsumers":     oracleConsumers,
		"needsTypeInfo":       needsTypeInfo,
		"oracleAllFilesRules": oracleAllFiles,
		"oracleFilteredRules": oracleFiltered,
	}, nil)
}

// SettingsGroupsInput is the scan's Gradle model context for KRIT_MODULE_SHARDS=groups: the model and
// built outputs the FIR pass's settings split reads (--gradle-model, --no-gradle-model,
// --gradle-project-outputs), so both plan the same settings groups, and --no-cache.
type SettingsGroupsInput struct {
	ModelDir       string
	NoModel        bool
	ProjectOutputs map[string][]string
	NoCache        bool
}

// runModuleShards produces the oracle by analyzing modules independently on worker JVMs, when the
// KRIT_MODULE_SHARDS environment variable asks for it (its value is the worker count, "auto",
// "isolate", which also needs several scanned source sets in one project and complete context, or
// "groups", one compile per settings group that also answers the FIR check) and the repository has
// the Gradle build outputs that needs. It returns the oracle path, or "" to let the caller run the
// whole-repository compile, as unset, "0" and "merged" always do.
func (p IndexPhase) runModuleShards(in IndexInput, scanPaths, sourceDirs []string, jarPath, outputPath string, tracker perf.Tracker) string {
	setting := os.Getenv(modshard.ShardsEnv)
	if setting == "" || setting == "0" || setting == "merged" {
		return ""
	}
	workers, _ := strconv.Atoi(setting)
	groups := setting == modshard.GroupsSetting
	notGroups := func(reason string) string {
		groupShardsDeclined(in, tracker, groups, reason)
		return ""
	}
	if groups && in.SettingsGroups.NoModel && in.SettingsGroups.ModelDir == "" {
		return notGroups("--no-gradle-model")
	}
	javaPath, err := oracle.JavaPath()
	if err != nil {
		return notGroups(err.Error())
	}
	repoDir := oracle.FindRepoDir(scanPaths)
	if repoDir == "" {
		return notGroups("no project root above the scan paths")
	}
	cacheDir, cleanup, err := moduleFactsDir(in, repoDir, groups)
	if err != nil {
		return notGroups(err.Error())
	}
	defer cleanup()
	checkRequest, deliverCheck := p.moduleShardsCheck(in, jarPath, sourceDirs, groups)
	if groups && checkRequest == nil {
		return notGroups("no FIR check rides on the oracle (groups needs --fir)")
	}
	var result modshard.Result
	var runErr error
	tracker.TrackVoid("moduleShards", func() {
		shard := modshard.Input{
			ScanPaths:    scanPaths,
			JarPath:      jarPath,
			JavaPath:     javaPath,
			Workers:      workers,
			Isolate:      setting == "isolate",
			Groups:       groups,
			CacheDir:     cacheDir,
			OutputPath:   outputPath,
			Required:     moduleShardsRequired(in, sourceDirs),
			CheckRequest: checkRequest,
			Logf:         in.logf,
		}
		shard.Warnf, shard.WarnedModelDirs = in.warnf, in.WarnedModelDirs
		if groups {
			shard.ModelDir, shard.ProjectOutputs = in.SettingsGroups.ModelDir, in.SettingsGroups.ProjectOutputs
		}
		result, runErr = modshard.Run(context.Background(), shard)
	})
	if !moduleShardsApplied(in, tracker, groups, result, runErr) {
		return ""
	}
	if deliverCheck != nil && len(result.Check) > 0 {
		deliverCheck(result.Check)
	}
	in.logf("verbose: module oracle: %d modules, %d analyzed on %d workers, %d cached, %d failed, %d files covered (%d without facts)\n",
		result.Units, result.AnalyzedUnits, result.Workers, result.CachedUnits, result.FailedUnits, result.Covered, result.Uncovered)
	if groups {
		recordGroupShards(tracker, result)
	}
	return outputPath
}

// moduleShardsApplied reports whether a module-sharding run serves the oracle, and logs why not. A
// groups run that does not apply, a worker or cache error included, also records it for --perf.
func moduleShardsApplied(in IndexInput, tracker perf.Tracker, groups bool, result modshard.Result, runErr error) bool {
	switch {
	case runErr != nil && groups:
		groupShardsDeclined(in, tracker, true, runErr.Error())
	case runErr != nil:
		in.logf("verbose: module oracle failed (%v); using the whole-repository compile\n", runErr)
	case !result.Applied && groups:
		groupShardsDeclined(in, tracker, true, result.Reason)
	case !result.Applied:
		in.logf("verbose: module oracle not used (%s); using the whole-repository compile\n", result.Reason)
	default:
		return true
	}
	return false
}

// refreshGroupShards runs KRIT_MODULE_SHARDS=groups over a fresh cached types.json when the FIR cache
// misses, so the check rides on the group units again: their cached facts and verdicts answer it,
// where the pass would otherwise run the merged FIR compile. The rebuilt oracle replaces cached only
// when the run applies; otherwise cached stays as it is.
func (p IndexPhase) refreshGroupShards(in IndexInput, scanPaths []string, cached string, tracker perf.Tracker) {
	if in.FIRCheckRider == nil {
		return
	}
	sourceDirs := oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(oracle.FindSourceDirs(scanPaths), in.OracleSourceDirs))
	if !oracle.CompilesKotlinRoots(sourceDirs) {
		return
	}
	backend := in.OracleBackend
	if backend == "" {
		backend = oracle.DefaultBackend
	}
	jarPath, _, _, _ := oracle.ResolveOracleJar(context.Background(), backend, scanPaths, false)
	if jarPath == "" {
		return
	}
	rider := in.FIRCheckRider(jarPath, sourceDirs, in.OracleClasspath, in.compileTarget())
	if rider == nil || (rider.Uncached != nil && !rider.Uncached()) {
		return // the FIR cache answers the check
	}
	tmp := cached + ".groups.tmp"
	seedGroupShardsOutput(cached, tmp)
	defer removeGroupShardsOutput(tmp)
	if p.runModuleShards(in, scanPaths, sourceDirs, jarPath, tmp, tracker) == "" {
		return
	}
	if err := adoptGroupShardsOutput(tmp, cached); err != nil {
		in.logf("verbose: module oracle: keeping the cached oracle (%v)\n", err)
	}
}

// mergeMarkerSuffixes name the files beside a module-sharding output that let an unchanged run skip
// the merge (modshard's mergeCached).
var mergeMarkerSuffixes = []string{".covered", ".merged"}

// seedGroupShardsOutput links cached and its merge marker to tmp, so a refresh over unchanged units
// finds its merge already done instead of rewriting the oracle. The merge replaces tmp by rename, so
// it never writes through the link into cached. Any failure leaves tmp absent: a merge then runs.
func seedGroupShardsOutput(cached, tmp string) {
	removeGroupShardsOutput(tmp)
	for _, name := range append([]string{""}, mergeMarkerSuffixes...) {
		if os.Link(cached+name, tmp+name) != nil {
			removeGroupShardsOutput(tmp)
			return
		}
	}
}

// adoptGroupShardsOutput replaces cached with tmp, moving the merge marker along so the next run's
// merge into cached is skipped too. A marker that does not move is removed, since it describes
// another output.
func adoptGroupShardsOutput(tmp, cached string) error {
	if err := os.Rename(tmp, cached); err != nil {
		return err
	}
	for _, suffix := range mergeMarkerSuffixes {
		if os.Rename(tmp+suffix, cached+suffix) != nil {
			_ = os.Remove(cached + ".merged")
		}
	}
	return nil
}

// removeGroupShardsOutput removes a refresh's output, its merge marker and the merge's own temp file.
func removeGroupShardsOutput(tmp string) {
	for _, name := range append([]string{"", ".tmp"}, mergeMarkerSuffixes...) {
		_ = os.Remove(tmp + name)
	}
}

// moduleShardsRequired lists the Kotlin files module sharding must cover. The scan already collected
// them; walking the tree again only repeats that.
func moduleShardsRequired(in IndexInput, sourceDirs []string) []string {
	if required := underSourceDirs(in.KotlinFilePaths, sourceDirs); len(required) > 0 {
		return required
	}
	required, _ := oracle.CollectKtFiles(sourceDirs)
	return required
}

// moduleFactsDir is where module sharding caches each unit's facts: under the project state, keyed by
// everything they depend on. Settings-group units share the settings split's cache, since a group's
// key is the same in both. --no-cache-oracle (and, for groups, --no-cache) analyze every unit afresh in
// a directory of their own, which cleanup removes.
func moduleFactsDir(in IndexInput, repoDir string, groups bool) (dir string, cleanup func(), err error) {
	dir = filepath.Join(fsutil.ProjectStateDir(repoDir), "module-facts")
	if groups {
		dir = filepath.Join(dir, "settings-groups")
	}
	if !in.NoCacheOracle && (!groups || !in.SettingsGroups.NoCache) {
		return dir, func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "krit-module-facts-")
	if err != nil {
		return "", nil, err
	}
	return tmp, func() { os.RemoveAll(tmp) }, nil
}

// moduleShardsCheck prepares the FIR check that rides on the module analyses the way it rides on the
// whole-repository compile. Settings-group units check each file with its own group's settings, so
// with groups the pass then needs no settings-group recheck (oracle.CheckRider.PrepareGroups).
func (p IndexPhase) moduleShardsCheck(in IndexInput, jarPath string, sourceDirs []string, groups bool) ([]byte, func([]byte)) {
	if in.FIRCheckRider == nil {
		return nil, nil
	}
	rider := in.FIRCheckRider(jarPath, sourceDirs, in.OracleClasspath, in.compileTarget())
	if rider == nil {
		return nil, nil
	}
	prepare := rider.Prepare
	if groups {
		prepare = rider.PrepareGroups
	}
	if prepare == nil {
		return nil, nil
	}
	return prepare()
}

// groupShardsDeclined logs why KRIT_MODULE_SHARDS=groups did not apply and records it for --perf;
// a no-op for the other module-sharding modes.
func groupShardsDeclined(in IndexInput, tracker perf.Tracker, groups bool, reason string) {
	if !groups {
		return
	}
	in.logf("verbose: module oracle: settings-group shards not used (%s); using the whole-repository compile\n", reason)
	perf.AddEntryDetails(tracker, "moduleShardsGroups", 0, nil, map[string]string{"applied": "false", "reason": reason})
}

// recordGroupShards records an applied settings-group run for --perf: no whole-repository oracle JVM
// runs in this mode, so the entry shows the units instead.
func recordGroupShards(tracker perf.Tracker, result modshard.Result) {
	perf.AddEntryDetails(tracker, "moduleShardsGroups", 0, map[string]int64{
		"units":             int64(result.Units),
		"groupUnits":        int64(result.GroupUnits),
		"analyzedUnits":     int64(result.AnalyzedUnits),
		"cachedUnits":       int64(result.CachedUnits),
		"failedUnits":       int64(result.FailedUnits),
		"workers":           int64(result.Workers),
		"covered":           int64(result.Covered),
		"uncovered":         int64(result.Uncovered),
		"oracleJvmLaunched": 0,
	}, map[string]string{"applied": "true"})
}

// runPRModules is PR mode's oracle (#1660): with in.PRFiles set, it compiles only the modules that
// hold the changed files, each with its dependencies as built jars or source context, and the FIR
// check rides on those compiles for the changed files. handled is false when PR mode is off or does
// not apply (no Gradle model, KRIT_MODULE_SHARDS=merged, a module that lost dependency context,
// files without facts), and the caller compiles the whole repository as before. A handled run with
// no changed file in a source set returns no oracle. The oracle is written under the project state
// directory next to, never over, the whole-repository types.json.
func (p IndexPhase) runPRModules(in IndexInput, scanPaths []string, tracker perf.Tracker, what string) (path string, handled bool) {
	if in.PRFiles == nil || in.InputTypesPath != "" || modshard.MergedOnly() {
		return "", false
	}
	sourceDirs := oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(oracle.FindSourceDirs(scanPaths), in.OracleSourceDirs))
	changed := underSourceDirs(in.PRFiles, sourceDirs)
	if len(changed) == 0 {
		in.logf("verbose: PR mode: no changed Kotlin file in a source set; %s analyze nothing\n", what)
		return "", true
	}
	backend := in.OracleBackend
	if backend == "" {
		backend = oracle.DefaultBackend
	}
	jarPath, _, _, _ := oracle.ResolveOracleJar(context.Background(), backend, scanPaths, false)
	javaPath, javaErr := oracle.JavaPath()
	repoDir := oracle.FindRepoDir(scanPaths)
	if jarPath == "" || javaErr != nil || repoDir == "" {
		return "", false
	}
	var checkRequest []byte
	var deliverCheck func([]byte)
	if in.FIRCheckRider != nil {
		if rider := in.FIRCheckRider(jarPath, sourceDirs, in.OracleClasspath, in.compileTarget()); rider != nil && rider.Prepare != nil {
			checkRequest, deliverCheck = rider.Prepare()
		}
	}
	state := fsutil.ProjectStateDir(repoDir)
	outputPath := filepath.Join(state, "pr-mode", "types.json")
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return "", false
	}
	var result modshard.Result
	var runErr error
	tracker.TrackVoid("prModeModules", func() {
		shard := modshard.Input{
			ScanPaths:    scanPaths,
			JarPath:      jarPath,
			JavaPath:     javaPath,
			CacheDir:     filepath.Join(state, "module-facts"),
			OutputPath:   outputPath,
			Required:     changed,
			Only:         changed,
			CheckRequest: checkRequest,
			Logf:         in.logf,
		}
		shard.Warnf, shard.WarnedModelDirs = in.warnf, in.WarnedModelDirs
		result, runErr = modshard.Run(context.Background(), shard)
	})
	switch {
	case runErr != nil:
		in.logf("verbose: PR mode failed (%v); compiling the whole repository\n", runErr)
		return "", false
	case !result.Applied:
		in.logf("verbose: PR mode does not apply (%s); compiling the whole repository\n", result.Reason)
		return "", false
	}
	if deliverCheck != nil && len(result.Check) > 0 {
		deliverCheck(result.Check)
	}
	in.logf("verbose: PR mode: %s analyzed %s in %s (%d compiled on %d workers, %d cached); every other file keeps Go's verdict (--no-pr-mode compiles the whole repository)\n",
		what, countOf(len(changed), "changed file"), countOf(result.Units, "module"), result.AnalyzedUnits, result.Workers, result.CachedUnits)
	return outputPath, true
}

// runPRModulesForFIR is PR mode without the type oracle: it still compiles only the changed files'
// modules, for the FIR check that rides on them, and the facts go unused.
func (p IndexPhase) runPRModulesForFIR(in IndexInput) {
	if in.SkipOracle || in.PRFiles == nil || in.FIRCheckRider == nil {
		return
	}
	scanPaths := in.OracleScanPaths
	if scanPaths == nil {
		scanPaths = in.Paths
	}
	tracker := p.oracleTracker(in)
	p.runPRModules(in, scanPaths, tracker, "FIR")
	tracker.End()
}

// prModeAnalyzers names what a PR-mode run analyzes for the verbose log.
func prModeAnalyzers(in IndexInput) string {
	if in.FIRCheckRider != nil {
		return "the type oracle and FIR"
	}
	return "the type oracle"
}

// countOf is "1 module", "3 modules".
func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// underSourceDirs keeps the files that lie under one of dirs and are not in a directory below it that the oracle
// never compiles (test data). Build scripts and other Kotlin outside the source sets are dropped:
// the oracle has no module for them.
func underSourceDirs(files, dirs []string) []string {
	roots := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		roots[filepath.Clean(oracle.AbsolutePath(d))] = true
	}
	var out []string
	for _, f := range files {
		abs := filepath.Clean(oracle.AbsolutePath(f))
		for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
			if roots[dir] {
				// Only the part below the source directory counts: a checkout under testData/ is analysed.
				if !oracle.ExcludedByDefaultUnder(dir, abs) {
					out = append(out, f)
				}
				break
			}
			if parent := filepath.Dir(dir); parent == dir {
				break
			}
		}
	}
	return out
}
