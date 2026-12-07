package modshard

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
	got := groupResiduals(model, nil, []Unit{merged}, []string{lib, app}, mergedCheck())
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
