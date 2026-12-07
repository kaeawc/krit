package modshard

// settings.go — split the FIR check into one session per group of source sets
// that share their Kotlin compiler settings (#1577).
//
// The whole-repository check compiles every source set in one session with
// merged settings: opt-ins are unioned, flags intersected, and a plugin option
// or a language level that differs between source sets is dropped. Each group
// of source sets with identical settings whose settings differ from the merged
// ones is compiled again as one module, with its own settings and its
// dependencies as built jars or context sources, and its verdicts replace the
// merged ones.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
)

// SettingsGroupingKey names what a settings group shares, for the verbose log.
const SettingsGroupingKey = "compiler arguments (language/API version, opt-ins, progressive, flags), compiler plugin jars and options, JVM target"

// settingsGroup is the scanned source sets that share one compile configuration.
type settingsGroup struct {
	units []Unit
	// args, plugins and options are the group's compiler arguments and
	// compiler plugins, the same for every unit.
	args, plugins, options []string
	// twins are the plain twins of the group's embeddable plugin jars.
	twins               []string
	jvmTarget, platform string
}

func (g *settingsGroup) label() string {
	ids := make([]string, len(g.units))
	for i, u := range g.units {
		ids[i] = u.Spec.ID
	}
	settings := strings.Join(g.args, " ")
	if len(g.plugins) > 0 {
		names := make([]string, len(g.plugins))
		for i, p := range g.plugins {
			names[i] = filepath.Base(p)
		}
		settings += " plugins=" + strings.Join(names, ",")
	}
	if len(g.options) > 0 {
		settings += " " + strings.Join(g.options, " ")
	}
	if settings = strings.TrimSpace(settings); settings == "" {
		settings = "(compiler defaults)"
	}
	if g.jvmTarget != "" {
		settings += " jvm=" + g.jvmTarget
	}
	return fmt.Sprintf("%s [%s]", summarizeIDs(ids), settings)
}

func summarizeIDs(ids []string) string {
	if len(ids) <= 4 {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ids[:4], ", "), len(ids)-4)
}

// settingsKey is the grouping key of a unit: everything that makes two source
// sets compile differently besides their sources and classpath.
func settingsKey(spec firchecks.ModuleSpec) string {
	parts := []string{spec.Platform, spec.JVMTarget, "|args"}
	parts = append(parts, spec.CompilerArgs...)
	parts = append(parts, "|plugins")
	parts = append(parts, sortedCopy(spec.CompilerPluginClasspath)...)
	parts = append(parts, "|options")
	parts = append(parts, spec.CompilerPluginOptions...)
	// Only when there are any, so a unit without twins keeps its key.
	if len(spec.CompilerPluginClasspathPlain) > 0 {
		parts = append(parts, "|plainTwins")
		parts = append(parts, sortedCopy(spec.CompilerPluginClasspathPlain)...)
	}
	return strings.Join(parts, "\x00")
}

// appliedKey is the part of the settings the merged session applies, so a
// group whose key equals the merged session's needs no session of its own.
// The embeddable compiler jar ModuleSpecsFromModel adds for embeddable
// plugins is not a setting of its own and is ignored.
func appliedKey(args, plugins, options []string) string {
	var jars []string
	for _, jar := range plugins {
		if !strings.HasPrefix(filepath.Base(jar), "kotlin-compiler-embeddable-") {
			jars = append(jars, jar)
		}
	}
	return strings.Join(sortedCopy(args), "\x00") + "\x01" + strings.Join(sortedCopy(jars), "\x00") + "\x01" + strings.Join(sortedCopy(options), "\x00")
}

// SplitJVMTargetEnv, set to 1, gives a settings group that differs from the
// merged session only in JVM target a session of its own (#1648). It is off
// by default: the merged session compiles at the highest target, few FIR
// diagnostics depend on it, and mixed targets are common, so each such group
// would compile its sources again for little change. -v reports those groups
// either way, so the cost can be measured on a real build.
const SplitJVMTargetEnv = "KRIT_FIR_SPLIT_JVM_TARGET"

func splitJVMTargets() bool { return os.Getenv(SplitJVMTargetEnv) == "1" }

// jvmTargetDiffers reports whether a group that declares JVM target group
// compiles at another target than the merged session's (merged, "" for
// krit-fir's default). A group without a declared target compiles at the
// session's, so it never differs. "1.8" and "8" are the same target.
func jvmTargetDiffers(group, merged string) bool {
	if group == "" {
		return false
	}
	return strings.TrimPrefix(group, "1.") != strings.TrimPrefix(merged, "1.")
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	return out
}

// groupBySettings groups units with identical settings, in order of first
// appearance. Multiplatform units (HMPP fragments) and units whose dependency
// context was dropped are left out: they keep the merged verdicts.
func groupBySettings(units []Unit) (groups []*settingsGroup, left []string) {
	byKey := map[string]*settingsGroup{}
	for _, u := range units {
		if len(u.Spec.Fragments) > 0 || u.ContextDropped {
			left = append(left, u.Spec.ID)
			continue
		}
		key := settingsKey(u.Spec)
		g := byKey[key]
		if g == nil {
			g = &settingsGroup{args: u.Spec.CompilerArgs, plugins: u.Spec.CompilerPluginClasspath,
				options: u.Spec.CompilerPluginOptions, twins: u.Spec.CompilerPluginClasspathPlain,
				jvmTarget: u.Spec.JVMTarget, platform: u.Spec.Platform}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.units = append(g.units, u)
	}
	return groups, left
}

// groupUnit merges a group's units into one module compiled with their shared
// settings: their source roots together, the union of their classpaths and
// friends, and, as context, the sources of dependencies outside the group
// that have no built jar.
func groupUnit(index int, g *settingsGroup) Unit {
	first := g.units[0].Spec
	spec := firchecks.ModuleSpec{
		ID:                           fmt.Sprintf(":krit-settings-%d:group", index),
		Platform:                     first.Platform,
		Kind:                         "main",
		JVMTarget:                    g.jvmTarget,
		CompilerArgs:                 slices.Clone(g.args),
		CompilerPluginClasspath:      slices.Clone(g.plugins),
		CompilerPluginOptions:        slices.Clone(g.options),
		CompilerPluginClasspathPlain: slices.Clone(g.twins),
		DependsOn:                    []string{},
	}
	if spec.CompilerArgs == nil {
		spec.CompilerArgs = []string{}
	}
	allMain := true
	exact := false // some unit names its own source files
	own := map[string]bool{}
	for _, u := range g.units {
		if u.Spec.Kind != "main" {
			allMain = false
		}
		if len(u.Spec.SourceFiles) > 0 {
			exact = true
		}
		for _, root := range append(append([]string{}, u.Spec.SourceRoots...), u.Spec.GeneratedSourceRoots...) {
			own[filepath.Clean(root)] = true
		}
	}
	if !allMain && len(g.units) == 1 {
		spec.Kind = first.Kind
	}
	appendNew := func(dst []string, src []string, skip map[string]bool) []string {
		have := map[string]bool{}
		for _, e := range dst {
			have[e] = true
		}
		for _, e := range src {
			if e != "" && !have[e] && !skip[filepath.Clean(e)] {
				have[e] = true
				dst = append(dst, e)
			}
		}
		return dst
	}
	// A context root a group's own root shares is skipped: the group compiles it already. With
	// exact source files it holds other targets' files too, which krit-fir compiles as context
	// and leaves out the group's own. A group mixing units with and without source files lists
	// the latter's files under their roots, so it compiles exactly the files of its units.
	skipOwn := own
	if exact {
		skipOwn = nil
	}
	var files int
	var sources []string
	for _, u := range g.units {
		spec.SourceRoots = appendNew(spec.SourceRoots, u.Spec.SourceRoots, nil)
		if exact {
			ownFiles := u.Spec.SourceFiles
			if len(ownFiles) == 0 {
				ownFiles = sourceFiles(u.Spec.SourceRoots)
			}
			spec.SourceFiles = appendNew(spec.SourceFiles, ownFiles, nil)
		}
		spec.GeneratedSourceRoots = appendNew(spec.GeneratedSourceRoots, u.Spec.GeneratedSourceRoots, nil)
		spec.Classpath = appendNew(spec.Classpath, u.Spec.Classpath, nil)
		spec.Friends = appendNew(spec.Friends, u.Spec.Friends, nil)
		spec.ContextSourceRoots = appendNew(spec.ContextSourceRoots, u.Spec.ContextSourceRoots, skipOwn)
		files += u.Files
		sources = append(sources, u.Sources...)
	}
	for _, list := range []*[]string{&spec.SourceRoots, &spec.GeneratedSourceRoots, &spec.Classpath, &spec.Friends} {
		if *list == nil {
			*list = []string{}
		}
	}
	sort.Strings(sources)
	return Unit{Spec: spec, Files: files, Sources: slices.Compact(sources)}
}

// uniformSettings reports whether every source set of the model has the same
// settings key, so no scanned subset can need a session of its own.
func uniformSettings(model *gradlemodel.Model) bool {
	first := ""
	for i, spec := range firchecks.ModuleSpecsFromModel(model) {
		key := settingsKey(spec)
		if i == 0 {
			first = key
		} else if key != first {
			return false
		}
	}
	return true
}

// SplitResult describes a settings split for the verbose log and perf entry.
type SplitResult struct {
	// Sessions is the number of FIR sessions the check used: the merged
	// whole-repository session plus one per group compiled on its own.
	Sessions int
	// Groups is the number of distinct settings groups among the scanned source sets.
	Groups int
	// Labels describes each group compiled on its own.
	Labels []string
}

// SettingsSplitter returns the FIR pass's per-settings-group recheck for a scan
// of scanPaths, or nil when KRIT_MODULE_SHARDS=merged turns it off or the scan
// reads no Gradle model. Arguments are those of Isolator.
func SettingsSplitter(scanPaths []string, modelDir string, modelDisabled, noCache bool, outputs map[string][]string, logf func(string, ...any)) firchecks.SettingsSplitter {
	if MergedOnly() || len(scanPaths) == 0 || (modelDir == "" && modelDisabled) {
		return nil
	}
	scanPaths = append([]string(nil), scanPaths...)
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return func(ctx context.Context, jarPath string, _ []string, request []byte) ([]byte, []string, error) {
		if jarPath == "" {
			return nil, nil, nil
		}
		javaPath, err := oracle.JavaPath()
		if err != nil {
			logf("verbose: FIR settings: not split: %v\n", err)
			return nil, nil, nil
		}
		var cacheDir string
		if noCache {
			if cacheDir, err = os.MkdirTemp("", "krit-settings-groups-"); err != nil {
				return nil, nil, err
			}
			defer os.RemoveAll(cacheDir)
		} else {
			repoDir := oracle.FindRepoDir(scanPaths)
			if repoDir == "" {
				logf("verbose: FIR settings: not split: no project root above the scan paths for the cache\n")
				return nil, nil, nil
			}
			cacheDir = filepath.Join(fsutil.ProjectStateDir(repoDir), "module-facts", "settings-groups")
		}
		resp, rechecked, _, err := CheckSettingsGroups(ctx, Input{
			ScanPaths:      scanPaths,
			ModelDir:       modelDir,
			ProjectOutputs: outputs,
			JarPath:        jarPath,
			JavaPath:       javaPath,
			CacheDir:       cacheDir,
			CheckRequest:   request,
			Logf:           logf,
		})
		return resp, rechecked, err
	}
}

// CheckSettingsGroups runs the FIR check of in.CheckRequest once per group of
// scanned source sets whose settings differ from the merged session's (the
// request's kotlinArgs and compiler plugins), each group compiled as one
// module with its own settings. It returns the merged check response for the
// files those sessions checked and those files; both are empty when every
// scanned source set compiles like the merged session. When a worker left a
// session without facts, the error wraps firchecks.ErrIncompleteSplit and the
// response answers the sessions that finished.
func CheckSettingsGroups(ctx context.Context, in Input) ([]byte, []string, SplitResult, error) {
	logf := in.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var split SplitResult
	if len(in.ScanPaths) == 0 || in.JarPath == "" || in.JavaPath == "" || in.CacheDir == "" {
		return nil, nil, split, nil
	}
	check := parseCheckContext(in.CheckRequest)
	if check == nil {
		return nil, nil, split, nil
	}
	model, repoRoot, reason := isolationModel(in)
	if model == nil {
		logf("verbose: FIR settings: not split: %s\n", reason)
		return nil, nil, split, nil
	}
	units, split := planSettingsSessions(in, model, repoRoot, check, logf)
	if len(units) == 0 {
		return nil, nil, split, nil
	}
	if err := os.MkdirAll(in.CacheDir, 0o755); err != nil {
		return nil, nil, split, err
	}
	keys, stale, keyOf, requested := keyUnits(in, units, newIdentities(), check)
	// incomplete reports sessions left without facts because a worker JVM exited
	// abnormally (killed short of memory, say); the finished ones still answer,
	// and a rerun compiles only the rest (cached by content). A session that
	// failed inside a JVM that finished normally fails the same way on a rerun,
	// so it does not make the run incomplete.
	var incomplete error
	if len(stale) > 0 {
		failed, _, workerErr, err := analyze(ctx, in, stale, keyOf, requested)
		if err != nil {
			return nil, nil, split, err
		}
		if failed > 0 && workerErr != nil {
			incomplete = fmt.Errorf("%w: %d of %d group sessions have no facts: %w", firchecks.ErrIncompleteSplit, failed, len(stale), workerErr)
		}
	}
	done, doneKeys, rechecked := finishedUnits(in.CacheDir, units, keys, requested)
	if len(rechecked) == 0 {
		return nil, nil, split, incomplete
	}
	sort.Strings(rechecked)
	check.files = make(map[string]bool, len(rechecked))
	for _, f := range rechecked {
		check.files[f] = true
	}
	resp, err := mergeChecks(in, done, doneKeys, requested, check)
	if err != nil {
		return nil, nil, split, err
	}
	prune(in.CacheDir, keys)
	return resp, rechecked, split, incomplete
}

// planSettingsSessions returns the group units that need a session of their
// own, one per settings group that differs from the merged session, and logs
// the plan.
func planSettingsSessions(in Input, model *gradlemodel.Model, repoRoot string, check *checkContext, logf func(string, ...any)) ([]Unit, SplitResult) {
	split := SplitResult{Groups: 1, Sessions: 1}
	if uniformSettings(model) {
		// Plan walks every source root; most models need no split at all.
		logf("verbose: FIR settings: 1 session (every source set shares its compiler settings)\n")
		return nil, split
	}
	all, _ := Plan(model, repoRoot, in.ScanPaths, in.ProjectOutputs)
	addUserClasspath(all, model, check.classpath)
	if len(all) == 0 {
		logf("verbose: FIR settings: not split: no Gradle source set under the scan paths %s\n", strings.Join(in.ScanPaths, ", "))
		return nil, split
	}
	groups, left := groupBySettings(all)
	split.Groups = len(groups)
	if len(groups) == 0 {
		logf("verbose: FIR settings: 1 session (every scanned source set is multiplatform or context-limited)\n")
		return nil, split
	}
	// Even one scanned group can differ from the merged session, whose
	// settings merge every source set of the model. Shared sources are found
	// across every group, including those the merged session already compiles
	// exactly, so a file one of those also owns keeps its merged verdict.
	own, _, targetOnly := classifyGroups(groups, check, logf)
	if len(targetOnly) > 0 {
		mergedTarget := check.jvmTarget
		if mergedTarget == "" {
			mergedTarget = "krit-fir default"
		}
		logf("verbose: FIR settings: %d settings groups differ from the merged session only in JVM target (merged: %s) and keep its verdicts; %s=1 compiles each on its own: %s\n",
			len(targetOnly), mergedTarget, SplitJVMTargetEnv, strings.Join(targetOnly, "; "))
	}
	if len(left) > 0 {
		logf("verbose: FIR settings: %d multiplatform or context-limited source sets keep the merged session: %s\n", len(left), summarizeIDs(left))
	}
	if len(own) == 0 {
		logf("verbose: FIR settings: 1 session (%d settings groups, but the merged session applies every group's compiler arguments and plugins)\n", len(groups))
		return nil, split
	}
	units := make([]Unit, len(own))
	for i, g := range own {
		units[i] = groupUnit(i+1, g)
		split.Labels = append(split.Labels, g.label())
	}
	split.Sessions = 1 + len(units)
	logf("verbose: FIR settings: %d sessions for %d settings groups (grouping key: %s); merged session plus %d compiled on their own:\n", split.Sessions, len(groups), SettingsGroupingKey, len(units))
	for i, label := range split.Labels {
		logf("verbose: FIR settings: session %d: %s\n", i+2, label)
	}
	return units, split
}

// classifyGroups splits groups into those that need a session of their own
// and those the merged session compiles as it is: groups whose settings it
// applies, groups that differ from it only in JVM target (also listed by
// label in targetOnly, unless KRIT_FIR_SPLIT_JVM_TARGET=1 gives them their
// own), and groups that share a source file with another group.
func classifyGroups(groups []*settingsGroup, check *checkContext, logf func(string, ...any)) (own, merged []*settingsGroup, targetOnly []string) {
	mergedKey := appliedKey(check.kotlinArgs, check.pluginClasspath, check.pluginOptions)
	ownSet := map[*settingsGroup]bool{}
	for _, g := range withoutSharedSources(groups, logf) {
		switch {
		case appliedKey(g.args, g.plugins, g.options) != mergedKey:
			ownSet[g] = true
		case !jvmTargetDiffers(g.jvmTarget, check.jvmTarget):
		case splitJVMTargets():
			ownSet[g] = true
		default:
			targetOnly = append(targetOnly, g.label())
		}
	}
	for _, g := range groups {
		if ownSet[g] {
			own = append(own, g)
		} else {
			merged = append(merged, g)
		}
	}
	return own, merged, targetOnly
}

// withoutSharedSources drops the groups that share a source file with another
// group: that file would get two verdicts. Their files keep the merged ones.
func withoutSharedSources(groups []*settingsGroup, logf func(string, ...any)) []*settingsGroup {
	owner := map[string]int{}
	shared := map[int]bool{}
	for i, g := range groups {
		for _, u := range g.units {
			for _, f := range u.Sources {
				path := filepath.Clean(f)
				if prev, ok := owner[path]; ok && prev != i {
					shared[prev], shared[i] = true, true
				}
				owner[path] = i
			}
		}
	}
	if len(shared) == 0 {
		return groups
	}
	var out []*settingsGroup
	for i, g := range groups {
		if shared[i] {
			logf("verbose: FIR settings: %s keeps the merged session (a source file belongs to another settings group too)\n", g.label())
			continue
		}
		out = append(out, g)
	}
	return out
}
