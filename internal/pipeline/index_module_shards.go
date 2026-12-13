package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/modshard"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
)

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
