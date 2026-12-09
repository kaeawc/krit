package android

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type fakeProjectFileIndex struct {
	files []string
	ok    bool
	calls int
}

func (f *fakeProjectFileIndex) Files(root string) ([]string, bool) {
	f.calls++
	return append([]string(nil), f.files...), f.ok
}

func TestIsEmpty(t *testing.T) {
	p := &Project{}
	if !p.IsEmpty() {
		t.Fatal("empty project should return true")
	}

	p.ManifestPaths = []string{"/some/path"}
	if p.IsEmpty() {
		t.Fatal("project with ManifestPaths should not be empty")
	}

	p2 := &Project{ResDirs: []string{"/res"}}
	if p2.IsEmpty() {
		t.Fatal("project with ResDirs should not be empty")
	}

	p3 := &Project{GradlePaths: []string{"/build.gradle"}}
	if p3.IsEmpty() {
		t.Fatal("project with GradlePaths should not be empty")
	}
}

func TestDetectProject_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	proj := DetectProject([]string{dir})
	if !proj.IsEmpty() {
		t.Fatal("expected empty project for empty directory")
	}
}

func TestDetectProject_ManifestFile(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "AndroidManifest.xml")
	if err := os.WriteFile(manifestPath, []byte(`<manifest/>`), 0644); err != nil {
		t.Fatal(err)
	}

	proj := DetectProject([]string{dir})
	if len(proj.ManifestPaths) != 1 {
		t.Fatalf("expected 1 manifest, got %d", len(proj.ManifestPaths))
	}
}

func TestDetectProject_GradleFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(""), 0644); err != nil {
			t.Fatal(err)
		}
	}

	proj := DetectProject([]string{dir})
	if len(proj.GradlePaths) != 2 {
		t.Fatalf("expected 2 gradle paths, got %d", len(proj.GradlePaths))
	}
}

func TestDetectProject_ResDir(t *testing.T) {
	dir := t.TempDir()
	resDir := filepath.Join(dir, "app", "src", "main", "res")
	if err := os.MkdirAll(resDir, 0755); err != nil {
		t.Fatal(err)
	}

	proj := DetectProject([]string{dir})
	if len(proj.ResDirs) != 1 {
		t.Fatalf("expected 1 res dir, got %d", len(proj.ResDirs))
	}
}

func TestDetectProject_SkipsHiddenDirs(t *testing.T) {
	dir := t.TempDir()
	hiddenDir := filepath.Join(dir, ".hidden")
	if err := os.MkdirAll(hiddenDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hiddenDir, "AndroidManifest.xml"), []byte(`<manifest/>`), 0644); err != nil {
		t.Fatal(err)
	}

	proj := DetectProject([]string{dir})
	if len(proj.ManifestPaths) != 0 {
		t.Fatalf("expected 0 manifests (hidden dir), got %d", len(proj.ManifestPaths))
	}
}

func TestDetectProject_SingleFile(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "AndroidManifest.xml")
	if err := os.WriteFile(manifestPath, []byte(`<manifest/>`), 0644); err != nil {
		t.Fatal(err)
	}

	proj := DetectProject([]string{manifestPath})
	if len(proj.ManifestPaths) != 1 {
		t.Fatalf("expected 1 manifest from single file, got %d", len(proj.ManifestPaths))
	}
	if proj.ManifestPaths[0] != manifestPath {
		t.Fatalf("expected path %s, got %s", manifestPath, proj.ManifestPaths[0])
	}
}

func TestDetectProject_NonExistentPath(t *testing.T) {
	proj := DetectProject([]string{"/nonexistent/path/that/does/not/exist"})
	if !proj.IsEmpty() {
		t.Fatal("expected empty project for non-existent path")
	}
}

// TestDetectProject_RelativeDotRoot_FindsGradle pins the fix for the
// daemon-vs-in-process divergence flagged by the strict-verify
// harness: with scanPaths=["."], detectWalkDir used to SkipDir on
// the root entry itself because d.Name() is "." (matches the
// hidden-dir prefix guard intended for .git/.gradle/etc.). The CLI
// hits this path when run from the project's CWD with no explicit
// argument; the daemon doesn't because cmd/krit-daemon always
// resolves --repo to an absolute path before passing it through.
//
// Repro shape: a directory with a build.gradle.kts and a
// settings.gradle.kts (no .git, no manifest) must yield both scripts in
// GradlePaths when probed with ".". Settings scripts are included because
// modern projects declare their repositories there.
func TestDetectProject_RelativeDotRoot_FindsGradle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte("dependencies {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.gradle.kts"), []byte("rootProject.name = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Switch CWD into the tempdir so scanPaths=["."] resolves there.
	// Restore on cleanup; t.TempDir cleanup expects an existing CWD.
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })

	proj := DetectProject([]string{"."})
	if len(proj.GradlePaths) != 2 {
		t.Fatalf("expected build and settings GradlePaths with root=\".\", got %d (project=%+v)", len(proj.GradlePaths), proj)
	}
}

func TestDetectProjectWithIndex_UsesTrackedFileListing(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app", "src", "main", "res", "layout"), 0o755); err != nil {
		t.Fatal(err)
	}
	index := &fakeProjectFileIndex{
		ok: true,
		files: []string{
			"app/src/main/AndroidManifest.xml",
			"app/build.gradle.kts",
			"app/src/main/res/layout/main.xml",
			"app/src/main/java/NotAndroid.kt",
		},
	}

	proj := DetectProjectWithIndex([]string{root}, index)
	if index.calls != 1 {
		t.Fatalf("Files calls = %d, want 1", index.calls)
	}
	wantManifest := []string{filepath.Join(root, "app", "src", "main", "AndroidManifest.xml")}
	if !reflect.DeepEqual(proj.ManifestPaths, wantManifest) {
		t.Fatalf("ManifestPaths = %v, want %v", proj.ManifestPaths, wantManifest)
	}
	wantGradle := []string{filepath.Join(root, "app", "build.gradle.kts")}
	if !reflect.DeepEqual(proj.GradlePaths, wantGradle) {
		t.Fatalf("GradlePaths = %v, want %v", proj.GradlePaths, wantGradle)
	}
	wantRes := []string{filepath.Join(root, "app", "src", "main", "res")}
	if !reflect.DeepEqual(proj.ResDirs, wantRes) {
		t.Fatalf("ResDirs = %v, want %v", proj.ResDirs, wantRes)
	}
}

func TestDetectProjectWithIndex_FallsBackWhenListingUnavailable(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(root, "AndroidManifest.xml")
	if err := os.WriteFile(manifest, []byte(`<manifest/>`), 0o644); err != nil {
		t.Fatal(err)
	}
	index := &fakeProjectFileIndex{ok: false}

	proj := DetectProjectWithIndex([]string{root}, index)
	if index.calls != 1 {
		t.Fatalf("Files calls = %d, want 1", index.calls)
	}
	if len(proj.ManifestPaths) != 1 || proj.ManifestPaths[0] != manifest {
		t.Fatalf("ManifestPaths = %v, want [%s]", proj.ManifestPaths, manifest)
	}
}

func TestDetectProject_IncludesSettingsAndInitScripts(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"settings.gradle.kts", "init.gradle", "notes.gradle.kts"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj := DetectProject([]string{dir})
	got := map[string]bool{}
	for _, p := range proj.GradlePaths {
		got[filepath.Base(p)] = true
	}
	if !got["settings.gradle.kts"] || !got["init.gradle"] || got["notes.gradle.kts"] {
		t.Fatalf("unexpected GradlePaths %v", proj.GradlePaths)
	}
}

func TestModuleBuildScript(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) string {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A build with a settings file at its root, a module, a nested module and a directory of no module.
	rootScript := write("proj/build.gradle.kts")
	write("proj/settings.gradle.kts")
	appScript := write("proj/app/build.gradle.kts")
	write("proj/app/src/main/java/A.kt")
	nestedScript := write("proj/app/feature/build.gradle")
	write("proj/app/feature/src/B.kt")
	write("proj/tools/C.kt")
	// A build script above the project, with no settings file between: read when nothing nearer exists.
	write("build.gradle.kts")

	for name, tc := range map[string]struct{ path, want string }{
		"below a module":                  {"proj/app/src/main/java", appScript},
		"a file below a module":           {"proj/app/src/main/java/A.kt", appScript},
		"the module itself":               {"proj/app", appScript},
		"a nested module wins":            {"proj/app/feature/src", nestedScript},
		"a directory of no module":        {"proj/tools", rootScript},
		"the project root has its script": {"proj", rootScript},
	} {
		if got := ModuleBuildScript(filepath.Join(root, filepath.FromSlash(tc.path))); got != tc.want {
			t.Errorf("%s: ModuleBuildScript = %q, want %q", name, got, tc.want)
		}
	}

	// The search ends at a settings file: a build's tree never reads the script of an unrelated build above it.
	write("loose/settings.gradle.kts")
	write("loose/src/D.kt")
	if got := ModuleBuildScript(filepath.Join(root, "loose", "src")); got != "" {
		t.Errorf("a build without a root script reads %q from above its settings file", got)
	}
	if got, want := ModuleBuildScript(filepath.Join(root, "other", "src")), filepath.Join(root, "build.gradle.kts"); got != want {
		t.Errorf("a path with no settings file before the script above it: got %q, want %q", got, want)
	}

	proj := &Project{GradlePaths: []string{appScript}}
	addScanModuleScripts(proj, []string{
		filepath.Join(root, "proj", "app", "src"), // already held through GradlePaths
		filepath.Join(root, "proj", "app", "feature", "src"),
		filepath.Join(root, "proj", "app", "feature"), // the same script again
	})
	if len(proj.ModuleScripts) != 1 || proj.ModuleScripts[0] != nestedScript {
		t.Errorf("ModuleScripts = %v, want only %s", proj.ModuleScripts, nestedScript)
	}
}

// A module whose resources live only in a variant source set (src/debug/res, no src/main/res) is found: its
// first non-test source set's res stands for the module, and the per-module grouping adds the others (#2251).
func TestDetectProject_ModuleWithoutMainRes(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{
		filepath.Join(dir, "debugonly", "build.gradle.kts"),
		filepath.Join(dir, "debugonly", "src", "debug", "res", "values", "strings.xml"),
		filepath.Join(dir, "debugonly", "src", "test", "res", "values", "strings.xml"),
		filepath.Join(dir, "app", "build.gradle.kts"),
		filepath.Join(dir, "app", "src", "main", "res", "values", "strings.xml"),
		filepath.Join(dir, "app", "src", "debug", "res", "values", "strings.xml"),
		filepath.Join(dir, "plain", "build.gradle.kts"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<resources/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj := DetectProject([]string{dir})
	want := map[string]bool{
		filepath.Join(dir, "app", "src", "main", "res"):        true,
		filepath.Join(dir, "debugonly", "src", "debug", "res"): true,
	}
	got := map[string]bool{}
	for _, res := range proj.ResDirs {
		abs, _ := filepath.Abs(res)
		got[abs] = true
	}
	if len(got) != len(want) {
		t.Fatalf("res dirs = %v, want %v", proj.ResDirs, want)
	}
	for res := range want {
		if !got[res] {
			t.Fatalf("res dirs = %v, missing %s", proj.ResDirs, res)
		}
	}
}

// In a daemon or the LSP, the first res file of a module without src/main/res changes detection, as its
// directory then stands for the module; another source set's file in a module that lists res does not (#2251).
func TestShapeChangedByVariantOnlyRes(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	proj := &Project{ResDirs: []string{filepath.Join(app, "src", "main", "res")}}
	appDebug := filepath.Join(app, "src", "debug", "res", "values", "strings.xml")
	lib := filepath.Join(root, "lib", "src", "debug", "res", "values", "strings.xml")
	libTest := filepath.Join(root, "lib", "src", "test", "res", "values", "strings.xml")
	if !AffectsDetection(lib) || AffectsDetection(libTest) {
		t.Fatalf("AffectsDetection: lib debug %v, lib test %v", AffectsDetection(lib), AffectsDetection(libTest))
	}
	if !proj.ShapeChangedBy(lib, true) {
		t.Error("the first res file of a module without res must change detection")
	}
	if proj.ShapeChangedBy(appDebug, true) {
		t.Error("a sibling source set's file of a module with res must not change detection")
	}
	if proj.ShapeChangedBy(lib, false) {
		t.Error("a removed file changes nothing here; HasPathsUnder handles a removed directory")
	}
}

// A nested module's res lies under its parent's directory but is its own: a parent with only src/debug/res still
// gets its stand-in, in a fresh detection and in a daemon's (#2251).
func TestDetectProject_VariantOnlyParentOfANestedModule(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{
		filepath.Join(dir, "parent", "build.gradle.kts"),
		filepath.Join(dir, "parent", "src", "debug", "res", "values", "strings.xml"),
		filepath.Join(dir, "parent", "child", "build.gradle.kts"),
		filepath.Join(dir, "parent", "child", "src", "main", "res", "values", "strings.xml"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<resources/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj := DetectProject([]string{dir})
	parentDebug := filepath.Join(dir, "parent", "src", "debug", "res")
	found := false
	for _, res := range proj.ResDirs {
		if abs, _ := filepath.Abs(res); abs == parentDebug {
			found = true
		}
	}
	if !found {
		t.Fatalf("res dirs = %v, want the parent's %s", proj.ResDirs, parentDebug)
	}
	childOnly := &Project{ResDirs: []string{filepath.Join(dir, "parent", "child", "src", "main", "res")}}
	if !childOnly.ShapeChangedBy(filepath.Join(parentDebug, "values", "strings.xml"), true) {
		t.Error("the parent's first debug res file must change a detection that lists only the child's res")
	}
}
