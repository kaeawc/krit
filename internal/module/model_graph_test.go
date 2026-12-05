package module

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeModelFile(t *testing.T, root, model string) string {
	t.Helper()
	path := filepath.Join(root, "module-graph.json")
	if err := os.WriteFile(path, []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func moduleEdges(graph *Graph) map[string][]Dependency {
	edges := map[string][]Dependency{}
	for path, m := range graph.Modules {
		edges[path] = m.Dependencies
	}
	return edges
}

// Two targets in package a are two modules, each owning only its own files.
func TestLoadBazelModuleGraph_OneModulePerTarget(t *testing.T) {
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	model := `{"schema": 2, "projects": [
  {"path": "//a:base", "dir": "` + a + `", "sourceSets": [{"kind": "main", "sourceFiles": ["` + filepath.Join(a, "Base.kt") + `"], "projectDeps": []}]},
  {"path": "//a:top", "dir": "` + a + `", "sourceSets": [{"kind": "main", "sourceFiles": ["` + filepath.Join(a, "Top.kt") + `"], "projectDeps": ["//a:base", "//b:b"]}]},
  {"path": "//b:b", "dir": "` + b + `", "sourceSets": [{"kind": "main", "sourceFiles": ["` + filepath.Join(b, "B.kt") + `"], "projectDeps": ["//a:base", "@maven//:dep"]}]},
  {"path": "//c:c_test", "dir": "` + c + `", "sourceSets": [{"kind": "test", "sourceFiles": ["` + filepath.Join(c, "CTest.kt") + `"], "projectDeps": ["//b:b"]}]},
  {"path": ":gradle", "dir": "` + root + `", "sourceSets": [{"kind": "main", "projectDeps": [":a"]}]}
]}`
	graph, err := LoadBazelModuleGraph(writeModelFile(t, root, model))
	if err != nil || graph == nil {
		t.Fatalf("graph = %v, err = %v", graph, err)
	}
	if graph.BuildSystem != BuildSystemBazel {
		t.Errorf("BuildSystem = %q, want %q", graph.BuildSystem, BuildSystemBazel)
	}
	want := map[string][]Dependency{
		"//a:base":   nil,
		"//a:top":    {{ModulePath: "//a:base", Configuration: "deps"}, {ModulePath: "//b:b", Configuration: "deps"}},
		"//b:b":      {{ModulePath: "//a:base", Configuration: "deps"}},
		"//c:c_test": {{ModulePath: "//b:b", Configuration: "deps", Test: true}},
	}
	if got := moduleEdges(graph); !reflect.DeepEqual(got, want) {
		t.Errorf("edges = %v, want %v", got, want)
	}
	for file, mod := range map[string]string{
		filepath.Join(a, "Base.kt"):  "//a:base",
		filepath.Join(a, "Top.kt"):   "//a:top",
		filepath.Join(b, "B.kt"):     "//b:b",
		filepath.Join(c, "CTest.kt"): "//c:c_test",
	} {
		if got := graph.FileToModule(file); got != mod {
			t.Errorf("FileToModule(%s) = %q, want %q", file, got, mod)
		}
	}
	if got := graph.Modules["//a:top"].SourceRoots; !reflect.DeepEqual(got, []string{filepath.Join(a, "Top.kt")}) {
		t.Errorf("//a:top source roots = %v", got)
	}
	if got := graph.Consumers["//a:base"]; !reflect.DeepEqual(got, []string{"//a:top", "//b:b"}) {
		t.Errorf("consumers of //a:base = %v", got)
	}
	if cycles := graph.FindCycles(); len(cycles) != 0 {
		t.Errorf("cycles = %v, want none between targets", cycles)
	}
}

// //app depends on //api, which has no sources and exports //lib: //app
// compiles against //lib, so //lib's consumers include //app.
func TestLoadBazelModuleGraph_ExportsOnlyTargetKeepsEdges(t *testing.T) {
	root := t.TempDir()
	model := `{"schema": 2, "projects": [
  {"path": "//api:api", "dir": "api", "sourceSets": [{"kind": "main", "sourceFiles": [], "projectDeps": ["//lib:lib"], "exports": ["//lib:lib"]}]},
  {"path": "//app:app", "dir": "app", "sourceSets": [{"kind": "main", "sourceFiles": ["app/App.kt"], "projectDeps": ["//api:api"]}]},
  {"path": "//core:core", "dir": "core", "sourceSets": [{"kind": "main", "sourceFiles": ["core/Core.kt"], "projectDeps": []}]},
  {"path": "//lib:lib", "dir": "lib", "sourceSets": [{"kind": "main", "sourceFiles": ["lib/Lib.kt"], "projectDeps": ["//core:core"], "exports": ["//core:core"]}]}
]}`
	graph, err := LoadBazelModuleGraph(writeModelFile(t, root, model))
	if err != nil || graph == nil {
		t.Fatalf("graph = %v, err = %v", graph, err)
	}
	if graph.Modules["//api:api"] == nil {
		t.Fatal("the exports-only target is not a node")
	}
	// Exports chain: //app -> //api exports //lib, which exports //core.
	wantApp := []Dependency{
		{ModulePath: "//api:api", Configuration: "deps"},
		{ModulePath: "//core:core", Configuration: "deps"},
		{ModulePath: "//lib:lib", Configuration: "deps"},
	}
	if got := graph.Modules["//app:app"].Dependencies; !reflect.DeepEqual(got, wantApp) {
		t.Errorf("//app deps = %v, want %v", got, wantApp)
	}
	if got := graph.Consumers["//lib:lib"]; !reflect.DeepEqual(got, []string{"//api:api", "//app:app"}) {
		t.Errorf("consumers of //lib = %v", got)
	}
	// Relative model paths resolve against the working directory.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := graph.FileToModule(filepath.Join(wd, "lib", "Lib.kt")); got != "//lib:lib" {
		t.Errorf("FileToModule(lib/Lib.kt) = %q", got)
	}
	if got := graph.FileToModule(filepath.Join("app", "App.kt")); got != "//app:app" {
		t.Errorf("FileToModule(app/App.kt) = %q", got)
	}
}

// A model of Gradle projects names no Bazel target and gives no graph; a
// missing or malformed file is an error.
func TestLoadBazelModuleGraph_NoTargets(t *testing.T) {
	root := t.TempDir()
	path := writeModelFile(t, root, `{"schema": 2, "projects": [{"path": ":app", "dir": "app", "sourceSets": [{"kind": "main", "projectDeps": [":lib"]}]}]}`)
	if graph, err := LoadBazelModuleGraph(path); graph != nil || err != nil {
		t.Errorf("Gradle model: graph = %v, err = %v", graph, err)
	}
	if _, err := LoadBazelModuleGraph(filepath.Join(root, "absent.json")); err == nil {
		t.Error("no error for a missing model")
	}
	if _, err := LoadBazelModuleGraph(writeModelFile(t, root, "{")); err == nil {
		t.Error("no error for a malformed model")
	}
}

// Under a model graph a file no target lists belongs to no module, even in a
// package that has a target.
func TestLoadBazelModuleGraph_UnlistedFileHasNoModule(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	graph, err := LoadBazelModuleGraph(writeModelFile(t, root, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "`+a+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+filepath.Join(a, "A.kt")+`"]}]}
]}`))
	if err != nil || graph == nil {
		t.Fatalf("graph = %v, err = %v", graph, err)
	}
	if got := graph.FileToModule(filepath.Join(a, "A.kt")); got != "//a:a" {
		t.Errorf("FileToModule(a/A.kt) = %q", got)
	}
	if got := graph.FileToModule(filepath.Join(a, "Unlisted.kt")); got != "" {
		t.Errorf("FileToModule(a/Unlisted.kt) = %q, want none", got)
	}
}

// A file two targets compile is owned by one of them, and the other target
// and its consumers count as users of the owner.
func TestLoadBazelModuleGraph_SharedFileUsers(t *testing.T) {
	root := t.TempDir()
	p, app := filepath.Join(root, "p"), filepath.Join(root, "app")
	shared := filepath.Join(p, "Shared.kt")
	graph, err := LoadBazelModuleGraph(writeModelFile(t, root, `{"schema": 2, "projects": [
  {"path": "//app:app", "dir": "`+app+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+filepath.Join(app, "App.kt")+`"], "projectDeps": ["//p:lib_android"]}]},
  {"path": "//p:lib", "dir": "`+p+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared+`"]}]},
  {"path": "//p:lib_android", "dir": "`+p+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared+`"]}]}
]}`))
	if err != nil || graph == nil {
		t.Fatalf("graph = %v, err = %v", graph, err)
	}
	if got := graph.FileToModule(shared); got != "//p:lib" {
		t.Fatalf("FileToModule(Shared.kt) = %q", got)
	}
	if got, want := graph.ModuleUsers("//p:lib"), []string{"//app:app", "//p:lib_android"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ModuleUsers(//p:lib) = %v, want %v", got, want)
	}
	if got := graph.Consumers["//p:lib"]; len(got) != 0 {
		t.Errorf("Consumers(//p:lib) = %v, want the graph's edges only", got)
	}
	if got, want := graph.ModuleUsers("//p:lib_android"), []string{"//app:app"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ModuleUsers(//p:lib_android) = %v, want %v", got, want)
	}
}
