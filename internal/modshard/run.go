package modshard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/jvmaot"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/sysres"
)

// Input describes one sharded oracle run.
type Input struct {
	ScanPaths []string
	// ModelDir, when set, is the Gradle model directory to read instead of discovering one.
	ModelDir string
	// ProjectOutputs are the built outputs of Gradle project dependencies (--gradle-project-outputs,
	// gradlemodel.LoadProjectOutputs). A project listed here goes on a unit's classpath as these jars
	// instead of its conventional build paths or its sources (#1681).
	ProjectOutputs map[string][]string
	// JarPath is the krit-fir jar. JavaPath is the JVM to run it with.
	JarPath, JavaPath string
	// Workers is how many modules are compiled at a time, on threads of as few worker JVMs as
	// KRIT_WORKER_THREADS allows; 0 means half the CPUs, between 2 and 8.
	Workers int
	// CacheDir holds one facts file per unit, keyed by everything the facts depend on.
	CacheDir string
	// OutputPath is where the merged oracle JSON is written.
	OutputPath string
	// Required lists the Kotlin files the caller expects facts for. When more than MaxUncovered of
	// them have none, the run does not apply.
	Required []string
	// MaxUncovered is the tolerated fraction of Required files without facts (default 0.005).
	MaxUncovered float64
	// CheckRequest, when set, is the FIR check request (the rider's JSON) for the whole scan. Each
	// module runs the checkers over its own requested files in the same compile, and Result.Check
	// holds the merged response.
	CheckRequest []byte
	// Isolate runs only when it separates source sets of one project that the whole-repository compile
	// merges (redeclarations between them), and only when every unit has its full dependency context.
	// Otherwise the run does not apply and the caller keeps the whole-repository compile.
	Isolate bool
	// Groups compiles one unit per settings group instead of one per source set
	// (KRIT_MODULE_SHARDS=groups, #2130): each group whose compiler settings differ from
	// the merged session's (CheckRequest's) as the settings split plans it, and one unit
	// with the merged session's settings for every other scanned source set. It needs
	// CheckRequest; the run does not apply when no group differs, a source set is
	// multiplatform or lost dependency context, or the workers do not fit in memory.
	Groups bool
	// Only, when set, limits the run to the units that hold one of these files (PR mode, #1660): a
	// --diff scan reports findings in the changed files alone, which need only their own modules
	// compiled, with dependencies as built jars or source context. The run does not apply when such
	// a unit left a dependency out (its sources exceed the context limit).
	Only []string
	// Logf receives verbose progress lines; may be nil.
	Logf func(format string, args ...any)
	// Warnf, when set, receives the warnings of loading the model, such as an R stub that could not
	// be written (#2131), unless the model is in WarnedModelDirs, whose warnings a --fir scan's
	// preflight already printed.
	Warnf           func(format string, args ...any)
	WarnedModelDirs []string
}

// Result reports what a run did.
type Result struct {
	Applied            bool
	Reason             string // why it did not apply
	Units, CachedUnits int
	AnalyzedUnits      int
	FailedUnits        int
	MissingJars        int
	Covered, Uncovered int
	Workers            int
	// GroupUnits counts the settings groups a Groups run compiled with their own settings; the
	// merged-settings unit, when there is one, is the rest of Units.
	GroupUnits int
	// Check is the merged FIR check response, when Input.CheckRequest was set and the run applied.
	Check []byte
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func factsFileName(id string) string { return unsafeName.ReplaceAllString(id, "_") + ".json" }

// Run produces the oracle JSON at in.OutputPath from per-module facts, analyzing only the modules
// whose cached facts are stale. It returns Applied=false (and no error) when the repository cannot
// be analyzed this way, so the caller can use the whole-repository compile.
func Run(ctx context.Context, in Input) (Result, error) {
	logf := in.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var res Result
	if len(in.ScanPaths) == 0 || in.JarPath == "" || in.JavaPath == "" || in.CacheDir == "" || in.OutputPath == "" {
		res.Reason = "incomplete input"
		return res, nil
	}
	model, repoRoot, reason := isolationModel(in)
	if model == nil {
		res.Reason = reason
		return res, nil
	}
	stamp := time.Now()
	lap := func(what string) {
		logf("verbose: module oracle: %s took %s\n", what, time.Since(stamp).Round(time.Millisecond))
		stamp = time.Now()
	}
	units, missing := planWith(model, repoRoot, in.ScanPaths, in.ProjectOutputs, projectsHolding(model, in.Only))
	lap("planning")
	res.Units, res.MissingJars = len(units), missing
	if len(units) == 0 {
		res.Reason = "no modules under the scan paths"
		return res, nil
	}
	check := parseCheckContext(in.CheckRequest)
	planned := units
	if units, res.GroupUnits, res.Reason = runUnits(in, units, model, check, logf); res.Reason != "" {
		return res, nil
	}
	res.Units = len(units)
	if err := os.MkdirAll(in.CacheDir, 0o755); err != nil {
		return res, err
	}
	ident := newIdentities()
	keys, stale, keyOf, requested := keyUnits(in, units, ident, check)
	res.CachedUnits = len(units) - len(stale)
	lap("cache keys")
	logf("verbose: module oracle: %d modules (%d cached, %d to analyze), %d dependency projects without a built jar\n", len(units), res.CachedUnits, len(stale), missing)
	if res.Reason = groupStaleFit(in, stale, logf); res.Reason != "" {
		return res, nil
	}
	if len(stale) > 0 {
		failed, workers, _, err := analyze(ctx, in, stale, keyOf, requested)
		if err != nil {
			return res, err
		}
		res.AnalyzedUnits, res.FailedUnits, res.Workers = len(stale)-failed, failed, workers
	}
	lap("analysis")
	required := requiredFiles(in, check)
	covered, err := mergeCached(in, units, keys)
	if err != nil {
		return res, err
	}
	lap("merge")
	state := &residualState{units: units, keys: keys, requested: requested, covered: covered, templates: units}
	if in.Groups {
		// Group unit IDs name no model project, so residual roots take the per-source-set units as
		// templates, or a group unit outside every project, and the merged session's settings: the
		// default flow's merged compile covers every such file with them.
		state.templates, state.settings = planned, check
	}
	if err := state.cover(ctx, in, model, required, ident, logf, &res); err != nil {
		return res, err
	}
	units, keys, requested, covered = state.units, state.keys, state.requested, state.covered
	if declined(in, required, covered, logf, &res) {
		return res, nil
	}
	res.Applied = true
	prune(in.CacheDir, keys)
	if check != nil {
		if res.Check, err = mergeChecks(in, units, keys, requested, check); err != nil {
			return res, err
		}
	}
	return res, nil
}

// declined reports whether the run does not apply after the residual pass: the residual set did not
// fit the memory gate (res.Reason set), or too many required files have no facts. The merged output is
// then removed, so the scan takes the whole-repository compile.
func declined(in Input, required, covered map[string]bool, logf func(string, ...any), res *Result) bool {
	if res.Reason == "" {
		res.Covered = len(covered)
		remaining := uncoveredFiles(required, covered)
		res.Uncovered = len(remaining)
		reportUncovered(logf, remaining)
		if !coverageAcceptable(in, len(required), res.Uncovered) {
			res.Reason = fmt.Sprintf("%d of %d files have no module facts", res.Uncovered, len(required))
		}
	}
	if res.Reason == "" {
		return false
	}
	_ = os.Remove(in.OutputPath)
	return true
}

// runUnits narrows or regroups the planned units for the run in asks for: an Only run's units that
// hold the changed files, an Isolate run's units when it applies, or a Groups run's settings groups
// (groupUnits of them with their own settings). reason says why the run does not apply.
func runUnits(in Input, units []Unit, model *gradlemodel.Model, check *checkContext, logf func(string, ...any)) (out []Unit, groupUnits int, reason string) {
	if in.Only != nil {
		if units, reason = onlyUnits(units, in.Only); reason != "" {
			return nil, 0, reason
		}
	}
	if reason := isolationDeclined(in, units); reason != "" {
		return nil, 0, reason
	}
	if in.Groups {
		return groupShardPlan(in, units, model, check, logf)
	}
	return units, 0, ""
}

// projectsHolding returns the model projects with a source root that holds one of files: their
// built jars predate those files.
func projectsHolding(model *gradlemodel.Model, files []string) map[string]bool {
	if len(files) == 0 {
		return nil
	}
	clean := make([]string, len(files))
	for i, f := range files {
		clean[i] = filepath.Clean(oracle.AbsolutePath(f))
	}
	out := map[string]bool{}
	for _, p := range model.Projects {
		for _, set := range p.SourceSets {
			for _, root := range append(append([]string{}, set.SourceDirs...), set.GeneratedSourceDirs...) {
				root = filepath.Clean(oracle.AbsolutePath(root))
				for _, f := range clean {
					if strings.HasPrefix(f, root+string(filepath.Separator)) {
						out[p.Path] = true
					}
				}
			}
		}
	}
	return out
}

// onlyUnits returns the units an Input.Only run analyzes, or why it does not apply.
func onlyUnits(units []Unit, only []string) ([]Unit, string) {
	units = unitsHolding(units, only)
	if len(units) == 0 {
		return nil, "no module holds the changed files"
	}
	if id := incompleteContext(units); id != "" {
		return nil, "dependency sources of " + id + " exceed the context limit"
	}
	return units, ""
}

// unitsHolding returns the units that list one of files among their sources.
func unitsHolding(units []Unit, files []string) []Unit {
	want := make(map[string]bool, len(files))
	for _, f := range files {
		want[filepath.Clean(oracle.AbsolutePath(f))] = true
	}
	var out []Unit
	for _, u := range units {
		for _, f := range u.Sources {
			if want[filepath.Clean(oracle.AbsolutePath(f))] {
				out = append(out, u)
				break
			}
		}
	}
	return out
}

// isolationDeclined says why an Isolate run does not apply, or "" when it does (or is not Isolate).
func isolationDeclined(in Input, units []Unit) string {
	if !in.Isolate {
		return ""
	}
	if !NeedsIsolation(units) {
		return "no project has several scanned source sets"
	}
	if id := incompleteContext(units); id != "" {
		return "dependency sources of " + id + " exceed the context limit"
	}
	return ""
}

// residualState carries the run's units and coverage through the residual pass.
type residualState struct {
	units     []Unit
	keys      []string
	requested map[string][]string
	covered   map[string]bool
	// templates are the units ResidualUnits takes a project's module spec from.
	templates []Unit
	// settings, when set, replaces each residual unit's compiler settings with these (Groups runs).
	settings *checkContext
}

// cover analyzes residual source roots for required files no unit covered, and merges again.
func (st *residualState) cover(ctx context.Context, in Input, model *gradlemodel.Model, required map[string]bool, ident *identities, logf func(string, ...any), res *Result) error {
	missingFiles := uncoveredFiles(required, st.covered)
	if len(missingFiles) == 0 {
		return nil
	}
	units, keys, extra, extraRequested, err := addResidualUnits(ctx, in, model, st, missingFiles, ident, logf, res)
	if err != nil {
		return err
	}
	st.units, st.keys = units, keys
	for id, files := range extraRequested {
		st.requested[id] = files
	}
	if len(extra) == 0 {
		return nil
	}
	st.covered, err = mergeCached(in, st.units, st.keys)
	return err
}

// coverageAcceptable reports whether few enough required files lack facts for the run to apply.
func coverageAcceptable(in Input, required, uncovered int) bool {
	maxUncovered := in.MaxUncovered
	if maxUncovered == 0 {
		maxUncovered = 0.005
	}
	return required == 0 || float64(uncovered) <= maxUncovered*float64(required)
}

// loadModel finds and loads the Gradle model for the first scan path, and the repository root it sits
// in. The model's directories are spelled like the scan paths (alignModelPaths).
func loadModel(in Input) (model *gradlemodel.Model, repoRoot, reason string) {
	scanPaths := in.ScanPaths
	dir := gradlemodel.Discover(scanPaths[0])
	if dir == "" {
		return nil, "", "no Gradle model"
	}
	model, _, err := gradlemodel.Load(dir)
	if err != nil || model == nil {
		return nil, "", "Gradle model not loadable"
	}
	reportRStubNotes(in, dir, model.AddRStubs(dir, scanPaths))
	alignModelPaths(model, scanPaths)
	return model, filepath.Dir(filepath.Dir(dir)), "" // <repo>/.krit/gradle-model
}

// reportRStubNotes passes what synthesizing the R stubs of the model in modelDir had to say on, unless
// a FIR preflight printed it (in.WarnedModelDirs): warnings to in.Warnf, verbose notes (a project with
// no stub, and why) to in.Logf, as a --fir scan prints them (#2131).
func reportRStubNotes(in Input, modelDir string, notes gradlemodel.RStubNotes) {
	if in.Warnf == nil || slices.ContainsFunc(in.WarnedModelDirs, func(dir string) bool { return sameDir(dir, modelDir) }) {
		return
	}
	for _, warning := range notes.Warnings {
		in.Warnf("warning: gradle model: %s\n", warning)
	}
	if in.Logf != nil {
		for _, note := range notes.Verbose {
			in.Logf("verbose: gradle model: %s\n", note)
		}
	}
}

// sameDir reports whether a and b name one directory, spelled alike once absolute and clean.
func sameDir(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && filepath.Clean(absA) == filepath.Clean(absB)
}

// keyUnits computes each unit's cache key and splits off the units whose facts are not cached.
func keyUnits(in Input, units []Unit, ident *identities, check *checkContext) (keys []string, stale []Unit, keyOf map[string]string, requested map[string][]string) {
	keys = make([]string, len(units))
	keyOf = make(map[string]string, len(units))
	requested = make(map[string][]string, len(units))
	for i, u := range units {
		var own []string
		keys[i], own = unitKey(u, in.JarPath, ident, check)
		keyOf[u.Spec.ID] = keys[i]
		requested[u.Spec.ID] = own
		if !cached(in.CacheDir, keys[i], len(own) > 0 && check != nil) {
			stale = append(stale, u)
		}
	}
	return keys, stale, keyOf, requested
}

// cached reports whether the unit's facts are stored and, when it has requested files, its check
// response or the marker that krit-fir answered it with none (#2285), so such a unit is not
// re-analyzed on every run.
func cached(dir, key string, needsCheck bool) bool {
	if _, err := os.Stat(filepath.Join(dir, key+".json")); err != nil {
		return false
	}
	return !needsCheck || hasCheck(dir, key) || fileExists(filepath.Join(dir, key+noCheckSuffix))
}

// hasCheck reports whether the unit's check response is stored.
func hasCheck(dir, key string) bool { return fileExists(filepath.Join(dir, key+".check.json")) }

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// noCheckSuffix names the marker of a unit krit-fir analyzed with no check response; it holds the
// reason krit-fir gave.
const noCheckSuffix = ".nocheck.json"

// requiredFiles is the caller's file list narrowed to absolute paths under the scan paths: the list
// also holds dependency sources compiled as context, which are not this run's to cover. A Groups run
// also requires the files its check requests: the merged session it replaces compiles those as
// sources too, so a requested file outside every source directory (a license template under the
// root project) gets a residual unit instead of being reported as not checked (#2307). check is
// in.CheckRequest parsed.
func requiredFiles(in Input, check *checkContext) map[string]bool {
	roots := make([]string, 0, len(in.ScanPaths))
	for _, sp := range in.ScanPaths {
		if abs, err := filepath.Abs(sp); err == nil {
			roots = append(roots, abs)
		}
	}
	candidates := in.Required
	if in.Groups && check != nil {
		candidates = slices.Concat(candidates, slices.Sorted(maps.Keys(check.files)))
	}
	required := map[string]bool{}
	for _, f := range candidates {
		abs, err := filepath.Abs(f)
		if err != nil {
			continue
		}
		for _, root := range roots {
			if rel, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(rel, "..") {
				required[abs] = true
				break
			}
		}
	}
	return required
}

func uncoveredFiles(required, covered map[string]bool) []string {
	var out []string
	for f := range required {
		if !covered[f] {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// addResidualUnits analyzes the source roots no exported source set owns, for the uncovered files.
func addResidualUnits(ctx context.Context, in Input, model *gradlemodel.Model, st *residualState, uncovered []string, ident *identities, logf func(string, ...any), res *Result) ([]Unit, []string, []Unit, map[string][]string, error) {
	units, keys := st.units, st.keys
	var residual []Unit
	if st.settings != nil {
		if residual, res.Reason = groupResiduals(model, st.templates, st.units, uncovered, st.settings, in.Workers, logf); res.Reason != "" {
			return units, keys, nil, nil, nil
		}
	} else {
		residual = ResidualUnits(model, st.templates, uncovered)
	}
	if len(residual) == 0 {
		return units, keys, nil, nil, nil
	}
	rkeys, rstale, rkeyOf, rrequested := keyUnits(in, residual, ident, parseCheckContext(in.CheckRequest))
	logf("verbose: module oracle: %d residual source roots for %d uncovered files (%d to analyze)\n", len(residual), len(uncovered), len(rstale))
	if len(rstale) > 0 {
		failed, _, _, err := analyze(ctx, in, rstale, rkeyOf, rrequested)
		if err != nil {
			return units, keys, nil, nil, err
		}
		res.FailedUnits += failed
	}
	return append(units, residual...), append(keys, rkeys...), residual, rrequested, nil
}

// reportUncovered logs a sample of the files without facts and where they are.
func reportUncovered(logf func(string, ...any), files []string) {
	if len(files) == 0 {
		return
	}
	byDir := map[string]int{}
	for _, f := range files {
		parts := strings.Split(filepath.ToSlash(f), "/")
		byDir[strings.Join(parts[max(0, len(parts)-6):max(0, len(parts)-1)], "/")]++
	}
	logf("verbose: module oracle: %d files without facts, e.g. %s\n", len(files), strings.Join(files[:min(5, len(files))], ", "))
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool { return byDir[dirs[i]] > byDir[dirs[j]] })
	for _, d := range dirs[:min(6, len(dirs))] {
		logf("verbose: module oracle:   %4d under .../%s\n", byDir[d], d)
	}
}

// analyze runs the stale units on worker JVMs. It returns how many units failed
// and, as workerErr, the first worker JVM that exited abnormally (a unit can
// also fail inside a JVM that finishes normally, such as a compiler exception).
func analyze(ctx context.Context, in Input, stale []Unit, keyOf map[string]string, requested map[string][]string) (failed, workers int, workerErr, err error) {
	workers = in.Workers
	if workers <= 0 {
		workers = defaultWorkers()
	}
	workers = max(1, min(workers, len(stale)))
	threads := workerLayout(workers)
	tmp, err := os.MkdirTemp("", "krit-modshard-")
	if err != nil {
		return 0, 0, nil, err
	}
	defer os.RemoveAll(tmp)
	factsDir := filepath.Join(tmp, "facts")
	if err := os.MkdirAll(factsDir, 0o755); err != nil {
		return 0, 0, nil, err
	}
	checkPath := ""
	if len(in.CheckRequest) > 0 {
		checkPath = filepath.Join(tmp, "check-request.json")
		if err := os.WriteFile(checkPath, in.CheckRequest, 0o644); err != nil {
			return 0, 0, nil, err
		}
	}
	jvm := chooseWorkerJVM(in)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	noCheck := map[string]string{}
	checkFailed := map[string]string{}
	for i, group := range weightedShards(stale, threads) {
		if len(group) == 0 {
			continue
		}
		request, err := writeRequest(tmp, i, group)
		if err != nil {
			// Running workers still use tmp; wait for them before the deferred cleanup removes it.
			wg.Wait()
			return 0, 0, nil, err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reasons, failedReasons, err := runWorker(ctx, in, jvm, i, workers, threads[i], len(group), request, factsDir, checkPath)
			mu.Lock()
			defer mu.Unlock()
			maps.Copy(noCheck, reasons)
			maps.Copy(checkFailed, failedReasons)
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}()
	}
	wg.Wait()
	if firstErr != nil && ctx.Err() != nil {
		return 0, workers, nil, firstErr
	}
	if firstErr != nil && in.Logf != nil {
		in.Logf("verbose: module worker failed; its unfinished modules have no facts: %v\n", firstErr)
	}
	if in.Logf != nil {
		logNoCheck(in.Logf, stale, requested, noCheck, checkFailed)
	}
	return storeUnits(in, stale, keyOf, factsDir, checkPath != "", requested, noCheck, checkFailed), workers, firstErr, nil
}

// storeUnits moves the stale units' facts and check responses from factsDir into the cache, and
// returns how many units have no facts. A unit with requested files and no check gets the no-check
// marker with the reason krit-fir gave in noCheck, unless krit-fir listed it in checkFailed: its check
// crashed or its compile fell back, so it stays uncached and the next scan retries it.
func storeUnits(in Input, stale []Unit, keyOf map[string]string, factsDir string, withCheck bool, requested map[string][]string, noCheck, checkFailed map[string]string) (failed int) {
	for _, u := range stale {
		src := filepath.Join(factsDir, factsFileName(u.Spec.ID))
		dst := filepath.Join(in.CacheDir, keyOf[u.Spec.ID]+".json")
		if err := os.Rename(src, dst); err != nil && copyFile(src, dst) != nil {
			failed++
			continue
		}
		// A retried unit keeps its key but gets new facts, so a merge of the old ones must not be reused.
		if in.OutputPath != "" {
			_ = os.Remove(in.OutputPath + ".merged")
		}
		// The check response is written first, so a facts file implies it is complete.
		checkSrc := filepath.Join(factsDir, strings.TrimSuffix(factsFileName(u.Spec.ID), ".json")+".check.json")
		if _, err := os.Stat(checkSrc); err == nil {
			checkDst := filepath.Join(in.CacheDir, keyOf[u.Spec.ID]+".check.json")
			if err := os.Rename(checkSrc, checkDst); err != nil {
				_ = copyFile(checkSrc, checkDst)
			}
		} else if _, retry := checkFailed[u.Spec.ID]; withCheck && !retry && len(requested[u.Spec.ID]) > 0 {
			writeNoCheck(in.CacheDir, keyOf[u.Spec.ID], noCheck[u.Spec.ID])
		}
	}
	return failed
}

// writeNoCheck stores the marker of a unit whose facts krit-fir wrote with no check response: the
// same key gives the same answer, so a warm run keeps it instead of analyzing the unit again.
func writeNoCheck(dir, key, reason string) {
	if reason == "" {
		reason = "krit-fir wrote no check response"
	}
	data, _ := json.Marshal(struct {
		Reason string `json:"reason"`
	}{reason})
	_ = fsutil.WriteFileAtomicNoSync(filepath.Join(dir, key+noCheckSuffix), data, 0o644)
}

func writeRequest(dir string, shard int, group []Unit) (string, error) {
	specs := make([]firchecks.ModuleSpec, len(group))
	for j, u := range group {
		specs[j] = u.Spec
	}
	data, err := json.Marshal(firchecks.AnalyzeModulesRequest{ID: 1, Command: "analyzeModules", Modules: specs})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "request."+strconv.Itoa(shard)+".json")
	return path, os.WriteFile(path, data, 0o644)
}

// runWorker runs a krit-fir JVM over a request, compiling threads of the parallel concurrent modules. A JVM
// that exits abnormally is an error; modules it did not finish simply have no facts file. noCheck maps
// each module krit-fir analyzed without a check response, for a reason that repeats, to that reason;
// checkFailed maps each one whose check failed in a way a rerun may fix.
func runWorker(ctx context.Context, in Input, jvm workerJVM, shard, parallel, threads, modules int, request, factsDir, checkPath string) (noCheck, checkFailed map[string]string, err error) {
	args := []string{
		"-Xms256m", "-Xmx" + strconv.Itoa(workerHeapMB(parallel, threads)) + "m", "-XX:+UseG1GC", "-XX:ParallelGCThreads=2", "-XX:ConcGCThreads=1",
		"-XX:CICompilerCount=2", "-Djava.awt.headless=true",
	}
	// The recording worker (the first) also trains the AOT cache for later runs; the others use a ready cache.
	args = append(args, jvm.argsFor(shard)...)
	args = append(args, "-jar", in.JarPath, "--module-facts-file", request, "--facts-dir", factsDir)
	if threads > 1 {
		args = append(args, "--module-threads", strconv.Itoa(threads))
	}
	if checkPath != "" {
		args = append(args, "--check-request", checkPath)
	}
	cmd := exec.CommandContext(ctx, jvm.java, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	began := time.Now()
	runErr := cmd.Run()
	jvmaot.FinalizeRecording(cmd.Args, runErr == nil)
	noCheck, checkFailed = noCheckReasons(stderr.String(), "no-check"), noCheckReasons(stderr.String(), "check-failed")
	if in.Logf != nil {
		var moduleMS int
		for _, line := range strings.Split(stderr.String(), "\n") {
			if f := strings.Split(line, "\t"); len(f) == 4 && f[0] == "FACTS" && f[2] == "ok" {
				ms, _ := strconv.Atoi(f[3])
				moduleMS += ms
			}
		}
		in.Logf("verbose: module worker %d: %d modules on %d threads, wall %s, module time %dms\n", shard, modules, threads, time.Since(began).Round(time.Millisecond), moduleMS)
		_ = os.WriteFile(filepath.Join(in.CacheDir, "worker-"+strconv.Itoa(shard)+".log"), stderr.Bytes(), 0o644)
	}
	if runErr != nil {
		return noCheck, checkFailed, fmt.Errorf("module worker %d: %w: %s", shard, runErr, tail(stderr.String(), 400))
	}
	return noCheck, checkFailed, nil
}

// logNoCheck logs each stale unit with requested files that has no check response; other units have none to answer.
func logNoCheck(logf func(string, ...any), stale []Unit, requested map[string][]string, noCheck, checkFailed map[string]string) {
	for _, u := range stale {
		id := u.Spec.ID
		if len(requested[id]) == 0 {
			continue
		}
		if reason, ok := checkFailed[id]; ok {
			logf("verbose: module oracle: %s check failed, retried on the next scan: %s\n", id, reason)
		} else if reason, ok := noCheck[id]; ok {
			logf("verbose: module oracle: %s wrote no check response: %s\n", id, reason)
		}
	}
}

// noCheckReasons reads krit-fir's `FACTS <id> <kind> <reason>` lines of one kind from a worker's stderr.
func noCheckReasons(stderr, kind string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(stderr, "\n") {
		if f := strings.SplitN(line, "\t", 4); len(f) == 4 && f[0] == "FACTS" && f[2] == kind {
			out[f[1]] = f[3]
		}
	}
	return out
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// Copy to a temp name so a failed copy never leaves a truncated file under a cache key.
	out, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp.")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(out.Name())
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(out.Name())
		return err
	}
	if err := os.Rename(out.Name(), dst); err != nil {
		os.Remove(out.Name())
		return err
	}
	return nil
}

// merge writes the oracle JSON from the units' fact files, in unit order; the first unit that has a
// file wins. It returns the set of files that have facts.
func merge(in Input, units []Unit, keys []string) (map[string]bool, error) {
	tmp := in.OutputPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	covered := map[string]bool{}
	deps := map[string]json.RawMessage{}
	kotlinVersion := ""
	fmt.Fprint(w, `{"version":1,"kotlinVersion":"`)
	var body bytes.Buffer
	first := true
	spell := scanSpeller(in.ScanPaths)
	for i := range units {
		data, err := os.ReadFile(filepath.Join(in.CacheDir, keys[i]+".json"))
		if err != nil {
			continue // a failed unit: its files stay uncovered
		}
		var facts struct {
			KotlinVersion string                     `json:"kotlinVersion"`
			Files         map[string]json.RawMessage `json:"files"`
			Dependencies  map[string]json.RawMessage `json:"dependencies"`
		}
		if err := json.Unmarshal(data, &facts); err != nil {
			continue
		}
		if kotlinVersion == "" {
			kotlinVersion = facts.KotlinVersion
		}
		spelled := make(map[string]string, len(facts.Files))
		paths := make([]string, 0, len(facts.Files))
		for p := range facts.Files {
			sp := spell(p)
			if prev, dup := spelled[sp]; !dup || prefersKey(p, prev, sp) {
				spelled[sp] = p
			}
			paths = append(paths, sp)
		}
		sort.Strings(paths)
		for _, p := range paths {
			if covered[p] {
				continue
			}
			covered[p] = true
			if !first {
				_ = body.WriteByte(',')
			}
			first = false
			key, _ := json.Marshal(p)
			body.Write(key)
			_ = body.WriteByte(':')
			body.Write(facts.Files[spelled[p]])
		}
		for k, v := range facts.Dependencies {
			deps[k] = v
		}
	}
	fmt.Fprint(w, strings.ReplaceAll(kotlinVersion, `"`, ""), `","files":{`)
	_, _ = w.Write(body.Bytes())
	fmt.Fprint(w, `},"dependencies":{`)
	depKeys := make([]string, 0, len(deps))
	for k := range deps {
		depKeys = append(depKeys, k)
	}
	sort.Strings(depKeys)
	for i, k := range depKeys {
		if i > 0 {
			_ = w.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		_, _ = w.Write(key)
		_ = w.WriteByte(':')
		_, _ = w.Write(deps[k])
	}
	fmt.Fprint(w, `}}`)
	if err := w.Flush(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(in.OutputPath), 0o755); err != nil {
		return nil, err
	}
	return covered, os.Rename(tmp, in.OutputPath)
}

// identities memoizes file identities (path and content hash, through the shared hash memo) across
// many units. A key never mixes in a stat, so it is the same in every process for the same bytes.
type identities struct {
	mu   sync.Mutex
	seen map[string]string
}

func newIdentities() *identities { return &identities{seen: map[string]string{}} }

func (c *identities) of(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.seen[path]; ok {
		return v
	}
	v := path + "|missing"
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			v = dirIdentity(path)
		} else {
			v = path + "|" + contentIdentity(path)
		}
	}
	c.seen[path] = v
	return v
}

// dirIdentity fingerprints a classpath directory by the relative path and content of every file
// under it, since a directory's own mtime does not change when a nested class does.
// Results are memoized per path by identities.of, so each directory is walked once per run.
func dirIdentity(root string) string {
	h := sha256.New()
	// Unreadable entries are skipped rather than aborting the walk.
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			fmt.Fprintf(h, "%s|%s;", rel, contentIdentity(p))
		}
		return nil
	})
	return fmt.Sprintf("%s|dir|%x", root, h.Sum(nil)[:12])
}

// contentIdentity is the content hash of the file at path, or "unreadable".
func contentIdentity(path string) string {
	hx, err := hashutil.Default().HashFile(path, nil)
	if err != nil {
		return "unreadable"
	}
	return hx
}

// unitKey identifies a unit's facts: the krit-fir jar, the module's settings and plugins, its
// classpath (built dependency jars included), and the content of every source file.
func unitKey(u Unit, jarPath string, ident *identities, check *checkContext) (string, []string) {
	h := sha256.New()
	add := func(parts ...string) {
		for _, p := range parts {
			fmt.Fprintf(h, "%d:%s;", len(p), p)
		}
	}
	add("v1", ident.of(jarPath), u.Spec.ID, u.Spec.Kind, u.Spec.Platform, u.Spec.JVMTarget)
	add(u.Spec.CompilerArgs...)
	add("|plugins")
	for _, p := range u.Spec.CompilerPluginClasspath {
		add(ident.of(p))
	}
	add(u.Spec.CompilerPluginOptions...)
	// Only when there are any, so a unit without twins keeps its key.
	if len(u.Spec.CompilerPluginClasspathPlain) > 0 {
		add("|plainTwins")
		for _, p := range u.Spec.CompilerPluginClasspathPlain {
			add(ident.of(p))
		}
	}
	add("|classpath")
	for _, p := range u.Spec.Classpath {
		add(ident.of(p))
	}
	add("|friends")
	for _, p := range u.Spec.Friends {
		add(ident.of(p))
	}
	add("|sources")
	files := ownSources(u.Spec)
	hashAll := func(paths []string) {
		for _, p := range paths {
			hash, err := oracle.ContentHash(p)
			if err != nil {
				hash = "unreadable"
			}
			add(p, hash)
		}
	}
	hashAll(files)
	if len(u.Spec.ContextSourceRoots) > 0 {
		add("|context")
		hashAll(sourceFiles(u.Spec.ContextSourceRoots))
	}
	own := check.requestedAmong(files)
	if check != nil {
		add("|check", check.contextFor(own))
	}
	return hex.EncodeToString(h.Sum(nil))[:40], own
}

// pruneAge is how long an unreferenced fact file is kept: long enough that switching between a few
// branches reuses their modules' facts, short enough that the cache does not grow without bound.
const pruneAge = 7 * 24 * time.Hour

// prune removes fact and check files whose key is not in liveKeys and that are older than pruneAge.
func prune(dir string, liveKeys []string) {
	live := make(map[string]bool, len(liveKeys))
	for _, k := range liveKeys {
		live[k] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-pruneAge)
	for _, e := range entries {
		name := e.Name()
		key := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".check"), ".nocheck")
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, "worker-") || live[key] {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// defaultWorkers is half the CPUs, between 2 and 8. More JVMs than that spent more CPU warming up
// and contending than they saved in wall time.
func defaultWorkers() int { return max(2, min(sysres.CPUs()/2, 8)) }

// sourceFiles lists the Kotlin, Java and script files under roots, sorted.
func sourceFiles(roots []string) []string {
	var files []string
	for _, root := range roots {
		walkRoot := root
		if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
			// Walk does not descend into a root that is itself a symlink (one
			// alignModelPaths respelled to a symlinked scan path) unless it ends
			// in a separator; it joins file paths onto it, keeping its spelling.
			walkRoot = root + string(filepath.Separator)
		}
		_ = filepath.Walk(walkRoot, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && (strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".kts")) {
				files = append(files, p)
			}
			return nil
		})
	}
	sort.Strings(files)
	return files
}

// ownSources lists the files a module compiles as its own: its exported SourceFiles (plus the files
// of its generated roots) when it names them, as a Bazel target does for a directory it shares
// with other targets (#1775), else every file under its roots.
func ownSources(spec firchecks.ModuleSpec) []string {
	if len(spec.SourceFiles) == 0 {
		return sourceFiles(append(append([]string{}, spec.SourceRoots...), spec.GeneratedSourceRoots...))
	}
	files := sourceFiles(spec.GeneratedSourceRoots)
	for _, f := range spec.SourceFiles {
		if info, err := os.Stat(f); err == nil && !info.IsDir() &&
			(strings.HasSuffix(f, ".kt") || strings.HasSuffix(f, ".java") || strings.HasSuffix(f, ".kts")) {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return slices.Compact(files)
}

// prefersKey reports whether key p beats prev when both spell the path sp: the key already in the scan's
// spelling wins, else the lexically smallest, so the merged body does not depend on map order.
func prefersKey(p, prev, sp string) bool {
	if (p == sp) != (prev == sp) {
		return p == sp
	}
	return p < prev
}

// mergeCached is merge, skipped when the output already holds the merge of exactly these units: the
// merged oracle is hundreds of MB, and an unchanged repository would otherwise rewrite it every run.
// The marker records the output file's size and time, so an output replaced by anything else
// (for example the whole-repository compile) is never mistaken for ours.
func mergeCached(in Input, units []Unit, keys []string) (map[string]bool, error) {
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%d:%s;", len(k), k)
	}
	// The merge respells keys through the scan paths, so the same units merge differently under another spelling.
	for _, sp := range scanSpellings(in.ScanPaths) {
		fmt.Fprintf(h, "scan:%d:%s=%d:%s;", len(sp.abs), sp.abs, len(sp.resolved), sp.resolved)
	}
	id := hex.EncodeToString(h.Sum(nil))[:32]
	markerPath, coveredPath := in.OutputPath+".merged", in.OutputPath+".covered"
	if covered, ok := readMergeMarker(markerPath, coveredPath, in.OutputPath, id); ok {
		return covered, nil
	}
	covered, err := merge(in, units, keys)
	if err != nil {
		return nil, err
	}
	writeMergeMarker(markerPath, coveredPath, in.OutputPath, id, covered)
	return covered, nil
}

type mergeMarker struct {
	ID    string `json:"id"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	// CoveredSum is the SHA-256 of the covered list, so a torn or stale list is a miss.
	CoveredSum string `json:"coveredSum"`
}

func readMergeMarker(markerPath, coveredPath, output, id string) (map[string]bool, bool) {
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return nil, false
	}
	var m mergeMarker
	info, statErr := os.Stat(output)
	if json.Unmarshal(data, &m) != nil || statErr != nil || m.ID != id || m.Size != info.Size() || m.MTime != info.ModTime().UnixNano() {
		return nil, false
	}
	list, err := os.ReadFile(coveredPath)
	if err != nil || m.CoveredSum != coveredChecksum(list) {
		return nil, false
	}
	covered := map[string]bool{}
	for _, line := range strings.Split(string(list), "\n") {
		if line != "" {
			covered[line] = true
		}
	}
	return covered, true
}

func writeMergeMarker(markerPath, coveredPath, output, id string, covered map[string]bool) {
	info, err := os.Stat(output)
	if err != nil {
		return
	}
	paths := make([]string, 0, len(covered))
	for p := range covered {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	list := []byte(strings.Join(paths, "\n"))
	// Drop the marker first so a crash between the two writes leaves a miss, not a mismatched pair.
	_ = os.Remove(markerPath)
	if fsutil.WriteFileAtomicNoSync(coveredPath, list, 0o644) != nil {
		return
	}
	data, _ := json.Marshal(mergeMarker{ID: id, Size: info.Size(), MTime: info.ModTime().UnixNano(), CoveredSum: coveredChecksum(list)})
	_ = fsutil.WriteFileAtomicNoSync(markerPath, data, 0o644)
}

func coveredChecksum(list []byte) string {
	sum := sha256.Sum256(list)
	return hex.EncodeToString(sum[:])
}
