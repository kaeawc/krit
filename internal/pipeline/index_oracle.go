package pipeline

import (
	"context"
	"os"
	"path/filepath"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/modshard"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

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
