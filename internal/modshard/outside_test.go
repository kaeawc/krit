package modshard

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// includedBuildModel is a model whose :app depends on :widgets:kit, a project of an included build the
// model does not export, whose sources sit under /r/parts. :shell reaches it through :app's main source
// set, :app's test source set through its own project, and :plain does not depend on it.
func includedBuildModel() *gradlemodel.Model {
	set := func(name, kind string, deps ...string) gradlemodel.SourceSet {
		return gradlemodel.SourceSet{Name: name, Kind: kind, ProjectDeps: deps}
	}
	return &gradlemodel.Model{Projects: []gradlemodel.Project{
		{Path: ":app", Dir: "/r/app", SourceSets: []gradlemodel.SourceSet{set("main", "main", ":widgets:kit"), set("test", "test")}},
		{Path: ":shell", Dir: "/r/shell", SourceSets: []gradlemodel.SourceSet{set("main", "main", ":app")}},
		{Path: ":plain", Dir: "/r/plain", SourceSets: []gradlemodel.SourceSet{set("main", "main"), set("test", "test", ":plain")}},
	}}
}

// A unit that depends on a project the model does not export gets the sources outside every model
// project as context, as the merged session compiles them with its files; the other units keep their
// specs, so their cache keys do not change (#2288).
func TestOutsideContextReachesTheDependentsOfAnUnexportedProject(t *testing.T) {
	model := includedBuildModel()
	units := []Unit{
		settingsUnit(":app:main", "main", nil, nil, "/r/app/src/main/kotlin/A.kt"),
		settingsUnit(":app:test", "test", nil, nil, "/r/app/src/test/kotlin/AT.kt"),
		settingsUnit(":shell:main", "main", nil, nil, "/r/shell/src/main/kotlin/S.kt"),
		settingsUnit(":plain:main", "main", nil, nil, "/r/plain/src/main/kotlin/P.kt"),
		settingsUnit(":plain:test", "test", nil, nil, "/r/plain/src/test/kotlin/PT.kt"),
	}
	before := slices.Clone(units)
	files := []string{
		"/r/app/src/main/kotlin/A.kt",
		"/r/parts/widgets/kit/src/main/kotlin/kit/Kit.kt",
		"/r/parts/widgets/kit/src/test/kotlin/kit/KitTest.kt",
		"/r/parts/widgets/kit/build.gradle.kts",
		"/r/Root.kt", // its root, /r, holds every project
	}
	addOutsideContext(units, model, files, nil)
	want := []string{"/r/parts/widgets/kit/src/main/kotlin", "/r/parts/widgets/kit/src/test/kotlin"}
	for i, u := range units {
		switch u.Spec.ID {
		case ":app:main", ":app:test", ":shell:main":
			if got := u.Spec.ContextSourceRoots; !slices.Equal(got, append(slices.Clone(before[i].Spec.ContextSourceRoots), want...)) {
				t.Errorf("%s context = %v; want its own plus %v", u.Spec.ID, got, want)
			}
		default:
			if !reflect.DeepEqual(u, before[i]) {
				t.Errorf("%s = %+v; want it unchanged", u.Spec.ID, u)
			}
		}
	}
}

// A model whose project dependencies are all exported leaves every unit as it was.
func TestOutsideContextLeavesAnExportedGraphAlone(t *testing.T) {
	model := includedBuildModel()
	model.Projects[0].SourceSets[0].ProjectDeps = []string{":plain"}
	units := []Unit{settingsUnit(":app:main", "main", nil, nil, "/r/app/src/main/kotlin/A.kt")}
	before := slices.Clone(units)
	addOutsideContext(units, model, []string{"/r/tools/src/main/kotlin/T.kt"}, nil)
	if !reflect.DeepEqual(units, before) {
		t.Fatalf("units = %+v; want them unchanged", units)
	}
}

// Outside roots count their files for the memory gate, and a nested root is compiled once, through the
// root that holds it.
func TestOutsideRootsCountFilesAndDropNestedRoots(t *testing.T) {
	dir := t.TempDir()
	kit := filepath.Join(dir, "parts", "kit", "src", "main", "kotlin")
	for _, name := range []string{"a/A.kt", "b/B.kt"} {
		path := filepath.Join(kit, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	samples := filepath.Join(dir, "samples")
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":app", Dir: filepath.Join(dir, "app"),
		SourceSets: []gradlemodel.SourceSet{{Name: "main", Kind: "main", ProjectDeps: []string{":kit"}}}}}}
	files := []string{filepath.Join(kit, "a", "A.kt"), filepath.Join(kit, "b", "B.kt"),
		filepath.Join(samples, "One.kt"), filepath.Join(samples, "sub", "Two.kt")}
	if got, want := outsideRoots(model, files), []string{kit, samples}; !slices.Equal(got, want) {
		t.Fatalf("outsideRoots = %v; want %v", got, want)
	}
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: ":app:main", Kind: "main"}, Files: 1}}
	addOutsideContext(units, model, files, nil)
	if units[0].ContextFiles != 2 || !slices.Equal(units[0].Spec.ContextSourceRoots, []string{kit, samples}) {
		t.Fatalf("unit = %+v; want both roots as context and their 2 files counted", units[0])
	}
}

// A residual unit outside every project sees the other such roots as context too, as the merged
// compile does: an app outside the model that uses a library of the same included build (#2288).
func TestGroupResidualsOutsideSeeEachOther(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: "/r/core"}}}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{"/r/core/src/main/kotlin"}}}
	lib, app := "/r/parts/lib/src/main/kotlin/L.kt", "/r/parts/app/src/main/kotlin/A.kt"
	got, _ := groupResiduals(model, nil, []Unit{merged}, []string{lib, app}, mergedCheck(), 0, nil)
	if len(got) != 2 {
		t.Fatalf("residuals = %+v; want one per outside root", got)
	}
	for _, u := range got {
		other := "/r/parts/lib/src/main/kotlin"
		if u.Spec.SourceRoots[0] == other {
			other = "/r/parts/app/src/main/kotlin"
		}
		if !slices.Contains(u.Spec.ContextSourceRoots, other) || slices.Contains(u.Spec.ContextSourceRoots, u.Spec.SourceRoots[0]) {
			t.Fatalf("%s context = %v; want the other outside root and not its own", u.Spec.ID, u.Spec.ContextSourceRoots)
		}
	}
}

// writeSources creates each named file under dir and returns their paths.
func writeSources(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	var paths []string
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

// A group unit counts its members' context files, once each and without its own files, so the memory
// gate and shard balancing see the outside sources a member compiles as context (#2288).
func TestGroupShardUnitsCountTheirMembersContext(t *testing.T) {
	t.Setenv(SplitJVMTargetEnv, "")
	dir := t.TempDir()
	kit := filepath.Join(dir, "parts", "kit", "src", "main", "kotlin")
	writeSources(t, kit, "K1.kt", "K2.kt", "K3.kt")
	appRoot := filepath.Join(dir, "app", "src", "main", "kotlin")
	appFiles := writeSources(t, appRoot, "A.kt")
	app := settingsUnit(":app:main", "main", []string{"-Xown"}, nil, appFiles...)
	app.Spec.SourceRoots = []string{appRoot}
	app.Spec.ContextSourceRoots = []string{kit}
	app.ContextFiles = 3
	shell := settingsUnit(":shell:main", "main", []string{"-Xown"}, nil, "/r/shell/S.kt")
	// shell compiles app's root as context, which the group compiles as its own.
	shell.Spec.ContextSourceRoots = []string{kit, appRoot}
	shell.ContextFiles = 4
	merged := settingsUnit(":m:main", "main", []string{"-opt-in=x.Y"}, nil, "/r/m/M.kt")
	merged.Spec.ContextSourceRoots = []string{kit}
	merged.ContextFiles = 3
	units, _, reason := groupShardUnits([]Unit{app, shell, merged}, &gradlemodel.Model{}, mergedCheck(), nil)
	if reason != "" {
		t.Fatalf("reason = %q", reason)
	}
	got := map[string]int{}
	for _, u := range units {
		got[u.Spec.ID] = u.ContextFiles
	}
	if want := map[string]int{":krit-settings-1:group": 3, mergedUnitID: 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("context files = %v; want %v", got, want)
	}
}

// A unit whose context already holds files counts them toward the limit on the outside sources, as a
// dependency's sources do: over it, the unit keeps its context and is marked as having dropped some.
func TestOutsideContextCountsTheContextAUnitHas(t *testing.T) {
	dir := t.TempDir()
	kit := filepath.Join(dir, "parts", "kit", "src", "main", "kotlin")
	files := writeSources(t, kit, "K1.kt", "K2.kt")
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":app", Dir: filepath.Join(dir, "app"),
		SourceSets: []gradlemodel.SourceSet{{Name: "main", Kind: "main", ProjectDeps: []string{":kit"}}}},
		{Path: ":shell", Dir: filepath.Join(dir, "shell"),
			SourceSets: []gradlemodel.SourceSet{{Name: "main", Kind: "main", ProjectDeps: []string{":kit"}}}}}}
	full := Unit{Spec: firchecks.ModuleSpec{ID: ":app:main", Kind: "main"}, Files: 1, ContextFiles: maxContextFiles - 1}
	room := Unit{Spec: firchecks.ModuleSpec{ID: ":shell:main", Kind: "main"}, Files: 1, ContextFiles: maxContextFiles - 2}
	units := []Unit{full, room}
	addOutsideContext(units, model, files, nil)
	dropped := full
	dropped.ContextDropped = true
	if !reflect.DeepEqual(units[0], dropped) {
		t.Errorf("full unit = %+v; want its context unchanged and marked dropped", units[0])
	}
	if units[1].ContextFiles != maxContextFiles || !slices.Equal(units[1].Spec.ContextSourceRoots, []string{kit}) {
		t.Errorf("unit with room = %+v; want the outside root and %d context files", units[1], maxContextFiles)
	}
}

// A directory that holds loose sources and a build directory is not an outside root: it would compile
// the generated sources under build/ too. The source roots under it stay roots of their own.
func TestOutsideRootsLeaveOutALooseDirectoryWithBuildOutput(t *testing.T) {
	dir := t.TempDir()
	kitDir := filepath.Join(dir, "parts", "kit")
	files := writeSources(t, kitDir, "Loose.kt", "src/main/kotlin/K.kt", "build/generated/source/kapt/main/K.java")
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":app", Dir: filepath.Join(dir, "app")}}}
	if got, want := outsideRoots(model, files[:2]), []string{filepath.Join(kitDir, "src", "main", "kotlin")}; !slices.Equal(got, want) {
		t.Fatalf("outsideRoots = %v; want %v", got, want)
	}
}

// Residual units outside every project get the outside roots only within the context limit: over it
// they keep the context the fallback template gives them.
func TestGroupResidualsBoundTheOutsideContext(t *testing.T) {
	// Enough memory for both residuals' heaps whatever the host has: this test is about the context limit.
	withMemoryMB(t, 64<<10)
	dir := t.TempDir()
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: filepath.Join(dir, "core")}}}
	// The merged unit compiles maxContextFiles - 1 files, which each residual takes as context.
	var names []string
	for i := range maxContextFiles - 1 {
		names = append(names, fmt.Sprintf("C%d.kt", i))
	}
	coreRoot := filepath.Join(dir, "core", "src", "main", "kotlin")
	writeSources(t, coreRoot, names...)
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{coreRoot}}}
	lib := writeSources(t, filepath.Join(dir, "parts", "lib", "src", "main", "kotlin"), "L.kt", "L2.kt")
	app := writeSources(t, filepath.Join(dir, "parts", "app", "src", "main", "kotlin"), "A.kt", "A2.kt")
	got, _ := groupResiduals(model, nil, []Unit{merged}, slices.Concat(lib, app), mergedCheck(), 0, nil)
	if len(got) != 2 {
		t.Fatalf("residuals = %+v; want one per outside root", got)
	}
	for _, u := range got {
		if !slices.Equal(u.Spec.ContextSourceRoots, []string{coreRoot}) || u.ContextFiles != maxContextFiles-1 {
			t.Fatalf("%s = %d context files in %v; want only the merged unit's over the context limit", u.Spec.ID, u.ContextFiles, u.Spec.ContextSourceRoots)
		}
	}
}

// Residual units outside every project go through the memory gate with the outside roots: when they
// do not fit, they keep the context the fallback template gives them.
func TestGroupResidualsGateTheOutsideContext(t *testing.T) {
	dir := t.TempDir()
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: filepath.Join(dir, "core")}}}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main"}}
	var names []string
	for i := range 1600 {
		names = append(names, fmt.Sprintf("F%d.kt", i))
	}
	lib := writeSources(t, filepath.Join(dir, "parts", "lib", "src", "main", "kotlin"), names...)
	app := writeSources(t, filepath.Join(dir, "parts", "app", "src", "main", "kotlin"), names...)
	stray := slices.Concat(lib[:1], app[:1])
	withMemoryMB(t, 1<<30)
	if got, _ := groupResiduals(model, nil, []Unit{merged}, stray, mergedCheck(), 2, nil); len(got[0].Spec.ContextSourceRoots) != 1 {
		t.Fatalf("with memory to spare: context = %v; want the other outside root", got[0].Spec.ContextSourceRoots)
	}
	withMemoryMB(t, 4<<10)
	var logged strings.Builder
	logf := func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) }
	got, _ := groupResiduals(model, nil, []Unit{merged}, stray, mergedCheck(), 2, logf)
	for _, u := range got {
		if len(u.Spec.ContextSourceRoots) != 0 || u.ContextFiles != 0 {
			t.Fatalf("%s = %+v; want no outside context when it does not fit", u.Spec.ID, u)
		}
	}
	if !strings.Contains(logged.String(), "memory gate") {
		t.Fatalf("log = %q; want the memory gate's reason", logged.String())
	}
}

// A unit that needs the outside sources but cannot take them within the context limit has lost
// dependency context, so the Groups plan refuses and the scan takes the whole-repository compile.
func TestGroupShardPlanRefusesAUnitWithoutItsOutsideContext(t *testing.T) {
	dir := t.TempDir()
	kit := writeSources(t, filepath.Join(dir, "parts", "kit", "src", "main", "kotlin"), "K1.kt", "K2.kt")
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":app", Dir: filepath.Join(dir, "app"),
		SourceSets: []gradlemodel.SourceSet{{Name: "main", Kind: "main", ProjectDeps: []string{":kit"}}}}}}
	full := settingsUnit(":app:main", "main", []string{"-Xown"}, nil, filepath.Join(dir, "app", "src", "main", "kotlin", "A.kt"))
	full.ContextFiles = maxContextFiles - 1
	var logged strings.Builder
	logf := func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) }
	in := Input{ScanPaths: []string{dir}, Required: kit, Groups: true}
	_, _, reason := groupShardPlan(in, []Unit{full}, model, mergedCheck(), logf)
	if reason != "dependency sources of :app:main exceed the context limit" {
		t.Fatalf("reason = %q; want the plan refused for the unit that lost its outside context", reason)
	}
	if !strings.Contains(logged.String(), ":app:main") {
		t.Fatalf("log = %q; want the unit named", logged.String())
	}
}

// The residual set goes through the memory gate even when no outside root is added to it: its units
// inherit the fallback's context, which alone can exceed a worker's heap. Then groups does not apply.
func TestGroupResidualsGateTheInheritedContext(t *testing.T) {
	dir := t.TempDir()
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: filepath.Join(dir, "core")}}}
	var names []string
	for i := range 1700 {
		names = append(names, fmt.Sprintf("C%d.kt", i))
	}
	coreRoot := filepath.Join(dir, "core", "src", "main", "kotlin")
	writeSources(t, coreRoot, names...)
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main", SourceRoots: []string{coreRoot}}}
	stray := writeSources(t, filepath.Join(dir, "parts", "lib", "src", "main", "kotlin"), "L.kt")
	withMemoryMB(t, 1<<30)
	if got, reason := groupResiduals(model, nil, []Unit{merged}, stray, mergedCheck(), 2, nil); reason != "" || len(got) != 1 {
		t.Fatalf("with memory to spare: residuals = %+v, reason = %q", got, reason)
	}
	withMemoryMB(t, 4<<10)
	got, reason := groupResiduals(model, nil, []Unit{merged}, stray, mergedCheck(), 2, nil)
	if got != nil || !strings.Contains(reason, "memory gate") {
		t.Fatalf("residuals = %+v, reason = %q; want groups refused by the memory gate", got, reason)
	}
}

// A residual whose own root lies under an outside root counts only the files of that root that are
// not its own: FIR leaves its own files out of its context.
func TestGroupResidualsCountAnAncestorRootWithoutTheirOwnFiles(t *testing.T) {
	dir := t.TempDir()
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: ":core", Dir: filepath.Join(dir, "core")}}}
	merged := Unit{Spec: firchecks.ModuleSpec{ID: mergedUnitID, Kind: "main"}}
	samples := filepath.Join(dir, "samples", "kotlin")
	files := writeSources(t, samples, "A.kt", "sub/B1.kt", "sub/B2.kt", "sub/B3.kt")
	got, reason := groupResiduals(model, nil, []Unit{merged}, files, mergedCheck(), 0, nil)
	if reason != "" {
		t.Fatalf("reason = %q", reason)
	}
	counts := map[string]int{}
	for _, u := range got {
		counts[u.Spec.ID] = u.ContextFiles
	}
	sub := outsideResidualPrefix + filepath.ToSlash(filepath.Join(samples, "sub"))
	if want := map[string]int{outsideResidualPrefix + filepath.ToSlash(samples): 0, sub: 1}; !reflect.DeepEqual(counts, want) {
		t.Fatalf("context files = %v; want %v", counts, want)
	}
}
