package modshard

// groups.go — settings-group shards (KRIT_MODULE_SHARDS=groups, #2130): the type
// oracle and the FIR check come from one compile per settings group, so no merged
// whole-repository compile runs and the settings split does not recheck the groups.

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
)

// GroupsSetting is the KRIT_MODULE_SHARDS value that selects settings-group shards.
const GroupsSetting = "groups"

// mergedUnitID names the unit of the source sets the merged session compiles with its own settings.
const mergedUnitID = ":krit-settings-0:group"

// groupShardUnits turns a run's per-source-set units into the units of a Groups run. Each settings
// group the split would compile on its own (planSettingsSessions) is one unit, numbered the same way so
// the two share cached facts and verdicts. Every other scanned source set goes into one unit compiled
// with the merged session's settings: groups whose settings the merged session applies, groups that
// differ from it only in JVM target, and groups that share a source file with another group. So every
// source file is in exactly one unit, compiled with the settings whose verdict the default flow keeps.
// own counts the groups compiled with their own settings; reason says why the run does not apply.
func groupShardUnits(units []Unit, model *gradlemodel.Model, check *checkContext, logf func(string, ...any)) (out []Unit, own int, reason string) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if check == nil {
		return nil, 0, "no FIR check request to take the merged settings from (groups needs --fir)"
	}
	if id := incompleteContext(units); id != "" {
		return nil, 0, "dependency sources of " + id + " exceed the context limit"
	}
	for _, u := range units {
		if len(u.Spec.Fragments) > 0 {
			return nil, 0, "multiplatform source set " + u.Spec.ID + " has no settings group"
		}
	}
	addUserClasspath(units, model, check.classpath)
	groups, _ := groupBySettings(units)
	ownGroups, mergedGroups, _ := classifyGroups(groups, check, logf)
	if len(ownGroups) == 0 {
		return nil, 0, fmt.Sprintf("no settings group differs from the merged session (%d groups)", len(groups))
	}
	for i, g := range ownGroups {
		out = append(out, groupUnit(i+1, g))
	}
	if len(mergedGroups) > 0 {
		var members []Unit
		for _, g := range mergedGroups {
			members = append(members, g.units...)
		}
		merged := groupUnit(0, &settingsGroup{units: members, args: check.kotlinArgs, plugins: check.pluginClasspath,
			options: check.pluginOptions, twins: check.pluginTwins, jvmTarget: check.jvmTarget, platform: members[0].Spec.Platform})
		merged.Spec.ID = mergedUnitID
		out = append(out, merged)
	}
	// A group unit compiles its members' context, its own files left out: the memory gate and the
	// shard balancing count it (#2288).
	for i := range out {
		out[i].ContextFiles = contextFileCount(out[i])
	}
	logf("verbose: module oracle: settings groups: %d units, %d with their own settings and %d with the merged session's (%d source sets)\n",
		len(out), len(ownGroups), len(out)-len(ownGroups), len(units))
	return out, len(ownGroups), ""
}

// groupShardPlan is groupShardUnits followed by the memory gate. The outside context counts the files
// the check requests outside every model project too: the merged session compiles them as sources, so
// they resolve for the units that depend on a project the model does not export (#2307).
func groupShardPlan(in Input, units []Unit, model *gradlemodel.Model, check *checkContext, logf func(string, ...any)) ([]Unit, int, string) {
	addOutsideContext(units, model, slices.Sorted(maps.Keys(requiredFiles(in, check))), logf)
	out, own, reason := groupShardUnits(units, model, check, logf)
	if reason != "" {
		return nil, 0, reason
	}
	if fits, why := groupShardsFit(in.Workers, out, logf); !fits {
		return nil, 0, why
	}
	return out, own, ""
}

// groupStaleFit is the memory gate for the units a Groups run analyzes, or "" when they fit or the run
// is not a Groups run. A warm rerun compiles only its stale units, on a worker layout analyze sizes from
// them, so a large stale unit can get a smaller heap than the full plan gave it.
func groupStaleFit(in Input, stale []Unit, logf func(string, ...any)) string {
	if !in.Groups || len(stale) == 0 {
		return ""
	}
	if fits, why := groupShardsFit(in.Workers, stale, logf); !fits {
		return fmt.Sprintf("%d stale units: %s", len(stale), why)
	}
	return ""
}

// unitMBPerFile estimates the heap one source file takes in a compile: the whole-repository compile
// of a project of about 28,000 files peaked at about 26 GB.
const unitMBPerFile = 1

// groupShardsFit reports whether a Groups run's worker JVMs fit in three quarters of the available
// memory, and why not. No merged compile runs beside them, so their heaps are all that count. A worker
// compiles as many units at a time as it has threads, all in its one heap, so the largest units that
// many together must fit in that heap: the worst case of the units landing on one worker. With the
// memory unknown they run, as the settings split's sessions do.
func groupShardsFit(workers int, units []Unit, logf func(string, ...any)) (bool, string) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	total := totalMemoryMB()
	if total == 0 {
		return true, ""
	}
	if workers <= 0 {
		workers = defaultWorkers()
	}
	parallel := max(1, min(workers, len(units)))
	layout := workerLayout(parallel)
	need := 0
	for _, threads := range layout {
		need += workerHeapMB(parallel, threads)
	}
	if budget := total * 3 / 4; need > budget {
		return false, fmt.Sprintf("memory gate: %d workers need %d MB, more than %d MB, three quarters of %d MB", parallel, need, budget, total)
	}
	sized := slices.Clone(units)
	slices.SortStableFunc(sized, func(a, b Unit) int { return (b.Files + b.ContextFiles) - (a.Files + a.ContextFiles) })
	if len(sized) > 0 {
		largest := sized[0]
		logf("verbose: module oracle: settings groups: largest unit %s compiles %d files, about %d MB\n",
			largest.Spec.ID, largest.Files+largest.ContextFiles, (largest.Files+largest.ContextFiles)*unitMBPerFile)
	}
	for _, threads := range layout {
		heap := workerHeapMB(parallel, threads)
		files := 0
		for _, u := range sized[:min(threads, len(sized))] {
			files += u.Files + u.ContextFiles
		}
		if files*unitMBPerFile > heap {
			return false, fmt.Sprintf("memory gate: the %d largest units compile %d files at once on one worker, about %d MB, more than its %d MB heap (largest: %s)",
				min(threads, len(sized)), files, files*unitMBPerFile, heap, sized[0].Spec.ID)
		}
	}
	return true, ""
}

// groupResiduals is a Groups run's residual units for the uncovered files: those no planned source set
// owns, analyzed with the merged session's settings (check), which the default flow compiles them with.
// The residual set passes the memory gate, sized by workers and its own unit count, with the context its
// units inherit from the fallback template; reason says why groups does not apply when it does not fit.
// A planned source set's file without facts is its group unit's failure, which the uncovered gate counts.
func groupResiduals(model *gradlemodel.Model, planned, units []Unit, uncovered []string, check *checkContext, workers int, logf func(string, ...any)) (out []Unit, reason string) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var stray []string
	for _, f := range uncovered {
		if !ownedBy(planned, f) {
			stray = append(stray, f)
		}
	}
	residual := residualUnits(model, planned, stray, residualFallback(units))
	withSettings(residual, check)
	for i := range residual {
		residual[i].ContextFiles = contextFileCount(residual[i])
	}
	plain := slices.Clone(residual)
	// The merged compile also gives a file outside every project the other such files (#2288), within
	// the context limit and the memory gate; else the residual units keep the template's context.
	if withOutside(residual, outsideRoots(model, stray), logf) {
		fits, why := groupShardsFit(workers, residual, logf)
		if fits {
			return residual, ""
		}
		logf("verbose: module oracle: residual units outside every model project compile without each other: %s\n", why)
	}
	if len(plain) == 0 {
		return plain, ""
	}
	if fits, why := groupShardsFit(workers, plain, logf); !fits {
		logf("verbose: module oracle: %d residual units do not fit, so groups does not apply: %s\n", len(plain), why)
		return nil, fmt.Sprintf("%d residual units: %s", len(plain), why)
	}
	return plain, ""
}

// withOutside adds the outside roots to the context of the residual units outside every project, each
// within the context limit, and reports whether it added any.
func withOutside(residual []Unit, roots []string, logf func(string, ...any)) bool {
	if len(roots) == 0 {
		return false
	}
	count := rootCounter()
	added := false
	for i := range residual {
		if !strings.HasPrefix(residual[i].Spec.ID, outsideResidualPrefix) {
			continue
		}
		before := len(residual[i].Spec.ContextSourceRoots)
		if !addContextRootsWithin(&residual[i], roots, count) {
			logf("verbose: module oracle: the other sources outside every model project would take residual %s over the context limit\n", residual[i].Spec.ID)
		} else if len(residual[i].Spec.ContextSourceRoots) > before {
			added = true
		}
	}
	return added
}

// ownedBy reports whether one of units compiles file as its own source.
func ownedBy(units []Unit, file string) bool {
	for _, u := range units {
		if len(u.Spec.SourceFiles) > 0 {
			if slices.Contains(u.Spec.SourceFiles, file) {
				return true
			}
			continue
		}
		for _, root := range slices.Concat(u.Spec.SourceRoots, u.Spec.GeneratedSourceRoots) {
			if root = filepath.Clean(root); file == root || strings.HasPrefix(file, root+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

// withSettings sets units' compiler settings and classpath to the merged session's in check. The
// classpath is the request's, as the merged compile resolves these files against, followed by the
// template's entries it lacks, such as other modules' built outputs.
func withSettings(units []Unit, check *checkContext) {
	for i := range units {
		spec := &units[i].Spec
		spec.Classpath = requestClasspath(check.classpath, spec.Classpath)
		spec.CompilerArgs = append([]string{}, check.kotlinArgs...)
		spec.CompilerPluginClasspath = slices.Clone(check.pluginClasspath)
		spec.CompilerPluginOptions = slices.Clone(check.pluginOptions)
		spec.CompilerPluginClasspathPlain = slices.Clone(check.pluginTwins)
		spec.JVMTarget = check.jvmTarget
	}
}

// requestClasspath is request followed by the entries of own that request does not hold.
func requestClasspath(request, own []string) []string {
	out := slices.Clone(request)
	have := map[string]bool{}
	for _, entry := range request {
		have[oracle.AbsolutePath(entry)] = true
	}
	for _, entry := range own {
		if abs := oracle.AbsolutePath(entry); !have[abs] {
			have[abs] = true
			out = append(out, entry)
		}
	}
	return out
}

// residualFallback is the unit a Groups run analyzes residual files outside every project like: the
// merged-settings unit, else the first group unit.
func residualFallback(units []Unit) *Unit {
	for i := range units {
		if units[i].Spec.ID == mergedUnitID {
			return &units[i]
		}
	}
	if len(units) == 0 {
		return nil
	}
	return &units[0]
}
