package modshard

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// mergedCheck is a check request context whose merged session opts in to x.Y at JVM target 17.
func mergedCheck() *checkContext {
	return &checkContext{kotlinArgs: []string{"-opt-in=x.Y"}, jvmTarget: "17", files: map[string]bool{}}
}

// A groups run compiles each settings group the split compiles on its own as one unit, numbered as the
// split numbers it, and every other source set in one unit with the merged session's settings: groups
// whose settings it applies, groups that differ from it only in JVM target, and groups that share a
// file. Every source file is in exactly one unit (#2130).
func TestGroupShardUnitsAddTheMergedSettingsUnit(t *testing.T) {
	t.Setenv(SplitJVMTargetEnv, "")
	same := settingsUnit(":same:main", "main", []string{"-opt-in=x.Y"}, nil, "/r/same/Same.kt")
	target := settingsUnit(":target:main", "main", []string{"-opt-in=x.Y"}, nil, "/r/target/Target.kt")
	target.Spec.JVMTarget = "11"
	defaults := settingsUnit(":defaults:main", "main", nil, nil, "/r/defaults/D.kt")
	flag := settingsUnit(":flag:main", "main", []string{"-opt-in=x.Y", "-Xflag"}, nil, "/r/flag/F.kt", "/r/flag/G.kt")
	sharedA := settingsUnit(":sharedA:main", "main", []string{"-Xa"}, nil, "/r/shared/S.kt")
	sharedB := settingsUnit(":sharedB:main", "main", []string{"-Xb"}, nil, "/r/shared/S.kt", "/r/sharedB/B.kt")
	in := []Unit{same, defaults, target, flag, sharedA, sharedB}

	units, own, reason := groupShardUnits(slices.Clone(in), &gradlemodel.Model{}, mergedCheck(), nil)
	if reason != "" {
		t.Fatalf("reason = %q", reason)
	}
	if own != 2 || len(units) != 3 {
		t.Fatalf("own = %d, units = %d; want 2 own groups and the merged-settings unit", own, len(units))
	}
	var ids []string
	for _, u := range units {
		ids = append(ids, u.Spec.ID)
	}
	if want := []string{":krit-settings-1:group", ":krit-settings-2:group", mergedUnitID}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("unit IDs = %v, want %v", ids, want)
	}
	// The split's sessions: the same groups in the same order, so both share cached units.
	groups, _ := groupBySettings(in)
	splitOwn, _, _ := classifyGroups(groups, mergedCheck(), func(string, ...any) {})
	for i, g := range splitOwn {
		if want := groupUnit(i+1, g); !reflect.DeepEqual(units[i].Spec, want.Spec) {
			t.Fatalf("unit %d = %+v, want the split's session %+v", i, units[i].Spec, want.Spec)
		}
	}
	merged := units[2].Spec
	if !reflect.DeepEqual(merged.CompilerArgs, []string{"-opt-in=x.Y"}) || merged.JVMTarget != "17" {
		t.Fatalf("merged unit compiles with %v at %q; want the merged session's settings", merged.CompilerArgs, merged.JVMTarget)
	}
	owner := map[string]string{}
	for _, u := range units {
		for _, f := range u.Sources {
			if prev, ok := owner[f]; ok {
				t.Fatalf("%s is in %s and %s", f, prev, u.Spec.ID)
			}
			owner[f] = u.Spec.ID
		}
	}
	for _, u := range in {
		for _, f := range u.Sources {
			if owner[f] == "" {
				t.Fatalf("%s of %s is in no unit", f, u.Spec.ID)
			}
		}
	}
	if owner["/r/defaults/D.kt"] != ":krit-settings-1:group" || owner["/r/flag/G.kt"] != ":krit-settings-2:group" ||
		owner["/r/target/Target.kt"] != mergedUnitID || owner["/r/shared/S.kt"] != mergedUnitID || owner["/r/same/Same.kt"] != mergedUnitID {
		t.Fatalf("owners = %v", owner)
	}
}

// With KRIT_FIR_SPLIT_JVM_TARGET=1 a group that differs only in JVM target compiles at its own target,
// in the split and in a groups run alike.
func TestGroupShardUnitsFollowTheJVMTargetSplit(t *testing.T) {
	t.Setenv(SplitJVMTargetEnv, "1")
	target := settingsUnit(":target:main", "main", []string{"-opt-in=x.Y"}, nil, "/r/target/Target.kt")
	target.Spec.JVMTarget = "11"
	units, own, reason := groupShardUnits([]Unit{target}, &gradlemodel.Model{}, mergedCheck(), nil)
	if reason != "" || own != 1 || len(units) != 1 || units[0].Spec.JVMTarget != "11" {
		t.Fatalf("units = %+v, own = %d, reason = %q; want one unit at JVM target 11", units, own, reason)
	}
}

// A groups run that cannot apply says why, so the scan falls back to the whole-repository compile.
func TestGroupShardUnitsFallBackReasons(t *testing.T) {
	t.Setenv(SplitJVMTargetEnv, "")
	own := settingsUnit(":own:main", "main", nil, nil, "/r/own/O.kt")
	dropped := settingsUnit(":dropped:main", "main", nil, nil, "/r/dropped/D.kt")
	dropped.ContextDropped = true
	kmp := settingsUnit(":kmp:main", "main", nil, nil, "/r/kmp/K.kt")
	kmp.Spec.Fragments = []firchecks.ModuleFragment{{Name: "common"}}
	same := settingsUnit(":same:main", "main", []string{"-opt-in=x.Y"}, nil, "/r/same/S.kt")
	for _, tc := range []struct {
		name   string
		units  []Unit
		check  *checkContext
		reason string
	}{
		{"no FIR check", []Unit{own}, nil, "no FIR check request"},
		{"context dropped", []Unit{own, dropped}, mergedCheck(), "dependency sources of :dropped:main exceed the context limit"},
		{"multiplatform", []Unit{own, kmp}, mergedCheck(), "multiplatform source set :kmp:main"},
		{"no group differs", []Unit{same}, mergedCheck(), "no settings group differs from the merged session (1 groups)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			units, _, reason := groupShardUnits(tc.units, &gradlemodel.Model{}, tc.check, nil)
			if units != nil || !strings.Contains(reason, tc.reason) {
				t.Fatalf("units = %v, reason = %q; want none and %q", units, reason, tc.reason)
			}
		})
	}
}

// The user's classpath entries the merged compile has reach every groups unit, as they reach the split's.
func TestGroupShardUnitsKeepTheUserClasspath(t *testing.T) {
	check := mergedCheck()
	check.classpath = []string{"/user/extra.jar"}
	units, _, reason := groupShardUnits([]Unit{settingsUnit(":own:main", "main", nil, nil, "/r/own/O.kt")}, &gradlemodel.Model{}, check, nil)
	if reason != "" || !slices.Contains(units[0].Spec.Classpath, "/user/extra.jar") {
		t.Fatalf("units = %+v, reason = %q; want the user classpath on the unit", units, reason)
	}
}

// The workers of a groups run must fit in three quarters of the memory, and
// the largest unit in the heap of one worker; with the memory unknown they run.
func TestGroupShardsFit(t *testing.T) {
	small := make([]Unit, 67)
	for i := range small {
		small[i] = Unit{Spec: firchecks.ModuleSpec{ID: fmt.Sprintf(":g%d:group", i)}, Files: 100}
	}
	withMemoryMB(t, 96<<10)
	if fits, why := groupShardsFit(0, small, nil); !fits {
		t.Fatalf("a 96 GB machine: %s", why)
	}
	// A merged-settings unit holding nearly the whole repository does not fit
	// the heap of the worker JVM it compiles on.
	huge := append(slices.Clone(small), Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID}, Files: 27000, ContextFiles: 500})
	var logged strings.Builder
	logf := func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) }
	if fits, why := groupShardsFit(8, huge, logf); fits || !strings.Contains(why, "(largest: "+mergedUnitID+")") {
		t.Fatalf("a 27,500-file unit fits = %v (%s); want the memory gate to refuse", fits, why)
	}
	if want := "largest unit " + mergedUnitID + " compiles 27500 files, about 27500 MB"; !strings.Contains(logged.String(), want) {
		t.Fatalf("log = %q; want %q", logged.String(), want)
	}
	// A worker compiles a unit per thread in one heap: on 64 GB, 8 workers are two JVMs of four
	// threads and 13107 MB each, so four units of 6000 to 3000 files, 18000 MB together, do not fit,
	// though each alone does.
	withMemoryMB(t, 64<<10)
	var concurrent []Unit
	for i, files := range []int{6000, 5000, 4000, 3000, 100, 100, 100, 100} {
		concurrent = append(concurrent, Unit{Spec: firchecks.ModuleSpec{ID: fmt.Sprintf(":c%d:group", i)}, Files: files})
	}
	if fits, why := groupShardsFit(8, concurrent, nil); fits || !strings.Contains(why, "the 4 largest units compile 18000 files at once on one worker") {
		t.Fatalf("four concurrent units fits = %v (%s); want the memory gate to refuse", fits, why)
	}
	if fits, why := groupShardsFit(8, concurrent[2:], nil); !fits {
		t.Fatalf("units of 4000 files and less: %s", why)
	}
	withMemoryMB(t, 2048)
	if fits, why := groupShardsFit(4, small, nil); fits || !strings.Contains(why, "three quarters of 2048 MB") {
		t.Fatalf("a 2 GB machine fits = %v (%s); want the memory gate to refuse", fits, why)
	}
	withMemoryMB(t, 0)
	if fits, _ := groupShardsFit(4, huge, nil); !fits {
		t.Fatal("memory unknown: want the run to go ahead")
	}
}

// A warm rerun analyzes only its stale units, on a layout sized from them: with four threads per JVM
// on 64 GB, the full plan of one 6000-file unit and seven 100-file units fits two JVMs of 13107 MB, but
// the 6000-file unit stale alone runs on one JVM of 5120 MB, so the run must take the default flow.
func TestGroupStaleUnitsFit(t *testing.T) {
	t.Setenv("KRIT_WORKER_THREADS", "4")
	withMemoryMB(t, 64<<10)
	plan := []Unit{{Spec: firchecks.ModuleSpec{ID: ":c0:group"}, Files: 6000}}
	for i := 1; i < 8; i++ {
		plan = append(plan, Unit{Spec: firchecks.ModuleSpec{ID: fmt.Sprintf(":c%d:group", i)}, Files: 100})
	}
	in := Input{Workers: 8, Groups: true}
	if fits, why := groupShardsFit(in.Workers, plan, nil); !fits {
		t.Fatalf("full plan: %s", why)
	}
	if why := groupStaleFit(in, plan[:1], nil); !strings.Contains(why, "more than its 5120 MB heap (largest: :c0:group)") {
		t.Fatalf("large unit stale alone: reason = %q; want the memory gate to refuse", why)
	}
	if why := groupStaleFit(in, plan[1:], nil); why != "" {
		t.Fatalf("small units stale: %s", why)
	}
	if why := groupStaleFit(Input{Workers: 8}, plan[:1], nil); why != "" {
		t.Fatalf("default flow: %s; want no stale gate", why)
	}
}

// A groups run covers the files no planned source set owns with residual units
// compiled with the merged session's settings, as the merged compile covers
// them: a root the model does not export takes its project's module as the
// template and that module's sources as context, and a file outside every
// project takes the merged-settings unit. A planned source set's own file is
// its group unit's failure, which the uncovered gate counts, so it gets none.
func TestGroupResidualsUseTheMergedSettings(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: "/r/core"}}}
	core := settingsUnit(":core:main", "main", []string{"-opt-in=a.B"}, nil, "/r/core/src/main/kotlin/A.kt")
	core.Spec.SourceRoots = []string{"/r/core/src/main/kotlin"}
	planned := []Unit{core}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{"/r/core/src/main/kotlin"}, Classpath: []string{"/lib/x.jar"}}}
	check := mergedCheck()
	extra := "/r/core/src/integrationTest/kotlin/E.kt"
	stray := "/r/tools/src/main/kotlin/T.kt"
	got, _ := groupResiduals(model, planned, []Unit{merged}, []string{extra, stray, "/r/core/src/main/kotlin/A.kt"}, check, 0, nil)
	if len(got) != 2 {
		t.Fatalf("residuals = %+v; want one for the unexported root and one outside every project", got)
	}
	byID := map[string]Unit{}
	for _, u := range got {
		byID[u.Spec.ID] = u
		if !slices.Equal(u.Spec.CompilerArgs, check.kotlinArgs) || u.Spec.JVMTarget != check.jvmTarget {
			t.Fatalf("%s settings = %v jvm=%q; want the merged session's %v jvm=%q", u.Spec.ID, u.Spec.CompilerArgs, u.Spec.JVMTarget, check.kotlinArgs, check.jvmTarget)
		}
	}
	inProject := byID[":core:residual:/r/core/src/integrationTest/kotlin"]
	if !slices.Contains(inProject.Spec.ContextSourceRoots, "/r/core/src/main/kotlin") {
		t.Fatalf("in-project residual = %+v; want its module's sources as context", inProject.Spec)
	}
	outside := byID[":krit-residual:/r/tools/src/main/kotlin"]
	if !slices.Equal(outside.Spec.Classpath, merged.Spec.Classpath) {
		t.Fatalf("outside residual = %+v; want the merged-settings unit as its template", outside.Spec)
	}
	// The default modes keep leaving a file outside every project uncovered.
	if n := ResidualUnits(model, planned, []string{stray}); len(n) != 0 {
		t.Fatalf("ResidualUnits = %+v; want none outside every project", n)
	}
}

// A file outside every project takes the merged-settings unit as its template and keeps that unit's
// own sources as context, so it still sees a class that has no built output (#2130).
func TestGroupResidualsKeepTheFallbackSources(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: "/r/core"}}}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{"/r/core/src/main/kotlin"},
		GeneratedSourceRoots: []string{"/r/core/build/gen"}, ContextSourceRoots: []string{"/r/lib/src/main/kotlin"}}}
	got, _ := groupResiduals(model, nil, []Unit{merged}, []string{"/r/tools/src/main/kotlin/T.kt"}, mergedCheck(), 0, nil)
	if len(got) != 1 {
		t.Fatalf("residuals = %+v; want one outside every project", got)
	}
	want := []string{"/r/lib/src/main/kotlin", "/r/core/src/main/kotlin", "/r/core/build/gen"}
	if !slices.Equal(got[0].Spec.ContextSourceRoots, want) {
		t.Fatalf("context = %v; want %v", got[0].Spec.ContextSourceRoots, want)
	}
	if !slices.Equal(merged.Spec.ContextSourceRoots, []string{"/r/lib/src/main/kotlin"}) {
		t.Fatalf("template context changed to %v", merged.Spec.ContextSourceRoots)
	}
}

// A residual unit resolves against the request's classpath, as the merged compile does, and keeps
// the entries only its template has, such as built module outputs (#2130).
func TestGroupResidualsUseTheRequestClasspath(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: "/r/core"}}}
	core := settingsUnit(":core:main", "main", nil, nil, "/r/core/src/main/kotlin/A.kt")
	core.Spec.SourceRoots = []string{"/r/core/src/main/kotlin"}
	core.Spec.Classpath = []string{"/lib/shared.jar", "/out/dep-module"}
	check := mergedCheck()
	check.classpath = []string{"/lib/shared.jar", "/lib/only-elsewhere.jar"}
	got, _ := groupResiduals(model, []Unit{core}, []Unit{core}, []string{"/r/core/src/extra/kotlin/E.kt"}, check, 0, nil)
	if len(got) != 1 {
		t.Fatalf("residuals = %+v; want one", got)
	}
	want := []string{"/lib/shared.jar", "/lib/only-elsewhere.jar", "/out/dep-module"}
	if !slices.Equal(got[0].Spec.Classpath, want) {
		t.Fatalf("classpath = %v; want %v", got[0].Spec.Classpath, want)
	}
	if !slices.Equal(core.Spec.Classpath, []string{"/lib/shared.jar", "/out/dep-module"}) {
		t.Fatalf("template classpath changed to %v", core.Spec.Classpath)
	}
}

// Nested residual roots outside every project, x/kotlin and x/kotlin/sub, each compile only the
// files whose deepest root they are, so no file is checked, or reported, twice (#2130).
func TestGroupResidualsAssignAFileToItsDeepestRoot(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: "/r/core"}}}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{"/r/core/src/main/kotlin"}}}
	outer, inner := "/r/samples/kotlin/A.kt", "/r/samples/kotlin/sub/B.kt"
	got, _ := groupResiduals(model, nil, []Unit{merged}, []string{outer, inner}, mergedCheck(), 0, nil)
	owners := map[string][]string{}
	for _, u := range got {
		for _, f := range u.Spec.SourceFiles {
			owners[f] = append(owners[f], u.Spec.ID)
		}
	}
	if len(got) != 2 || len(owners[outer]) != 1 || len(owners[inner]) != 1 || owners[inner][0] != ":krit-residual:/r/samples/kotlin/sub" {
		t.Fatalf("residuals = %+v; want each file in the unit of its deepest root only", got)
	}
	// The default modes compile a residual root's whole directory, as before.
	planned := settingsUnit(":core:main", "main", nil, nil, "/r/core/src/main/kotlin/C.kt")
	planned.Spec.SourceRoots = []string{"/r/core/src/main/kotlin"}
	for _, u := range ResidualUnits(model, []Unit{planned}, []string{"/r/core/x/kotlin/D.kt"}) {
		if len(u.Spec.SourceFiles) != 0 {
			t.Fatalf("ResidualUnits = %+v; want no exact files", u)
		}
	}
}
