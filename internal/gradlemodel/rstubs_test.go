package gradlemodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/fsutil"
)

// writeAndroidProject writes an Android module with a namespace, one string
// resource, and a model entry whose main source set lists rJar.
func writeAndroidProject(t *testing.T, root, name, namespace, str, rJar string, deps ...string) map[string]any {
	t.Helper()
	dir := filepath.Join(root, name)
	write(t, filepath.Join(dir, "build.gradle.kts"), "android {\n    namespace = \""+namespace+"\"\n}\n")
	write(t, filepath.Join(dir, "src", "main", "res", "values", "strings.xml"), `<resources><string name="`+str+`">x</string></resources>`)
	write(t, filepath.Join(dir, "src", "main", "kotlin", "Main.kt"), "package "+namespace+"\n")
	projectDeps := []string{}
	for _, dep := range deps {
		projectDeps = append(projectDeps, ":"+dep)
	}
	return map[string]any{
		"path": ":" + name,
		"dir":  dir,
		"sourceSets": []any{
			map[string]any{
				"name": "debug", "kind": "main", "variant": "debug",
				"sourceDirs":         []string{filepath.Join(dir, "src", "main", "kotlin")},
				"generatedClasspath": []string{rJar},
				"projectDeps":        projectDeps,
			},
			map[string]any{
				"name": "debugUnitTest", "kind": "test", "variant": "debug",
				"generatedClasspath": []string{rJar},
				"projectDeps":        projectDeps,
			},
			// Built: its test R jar is on disk, so it gets no test stub (see the androidTest tests).
			map[string]any{
				"name": "debugAndroidTest", "kind": "androidTest", "variant": "debug",
			},
		},
	}
}

func writeModel(t *testing.T, root string, projects ...map[string]any) string {
	t.Helper()
	dir := filepath.Join(root, ".krit", "gradle-model")
	body, err := json.Marshal(map[string]any{"schema": 2, "projects": projects})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "model.json"), string(body))
	return dir
}

func missingRJar(root, name string) string {
	return filepath.ToSlash(filepath.Join(root, name, "build", "intermediates", "compile_r_class_jar", "debug", "generateDebugRFile", "R.jar"))
}

func stubSource(t *testing.T, stub RStub) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stub.Dir, filepath.FromSlash(strings.ReplaceAll(stub.Namespace, ".", "/")), "R.java"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// loadStubbed is Load followed by AddRStubs, as FIR request paths load a model.
func loadStubbed(t *testing.T, dir string) (*Model, RStubNotes) {
	t.Helper()
	model, warnings, err := Load(dir)
	if err != nil || len(warnings) > 0 {
		t.Fatalf("Load: %v %v", err, warnings)
	}
	return model, model.AddRStubs(dir, nil)
}

// stubsByProject maps each project to its module stub; androidTest stubs are left out.
func stubsByProject(model *Model) map[string]RStub {
	out := map[string]RStub{}
	for _, stub := range model.RStubs {
		if stub.SourceSet == "" {
			out[stub.Project] = stub
		}
	}
	return out
}

// threeModules writes :app -> :feature -> :core, where only :core has its R jar on disk.
func threeModules(t *testing.T, root string) string {
	t.Helper()
	coreJar := missingRJar(root, "core")
	write(t, coreJar, "")
	return writeModel(t, root,
		writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "feature"),
		writeAndroidProject(t, root, "feature", "com.example.feature", "feature_title", missingRJar(root, "feature"), "core"),
		writeAndroidProject(t, root, "core", "com.example.core", "core_title", coreJar),
	)
}

func setOf(t *testing.T, model *Model, project, kind string) SourceSet {
	t.Helper()
	for _, p := range model.Projects {
		for _, set := range p.SourceSets {
			if p.Path == project && set.Kind == kind {
				return set
			}
		}
	}
	t.Fatalf("no %s source set in %s", kind, project)
	return SourceSet{}
}

// stubDirs lists the stub roots on disk for a module: one per module once a write pass ends.
func stubDirs(t *testing.T, stub RStub) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(stub.Dir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

func TestLoadSynthesizesNoRStub(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fsutil.HomeEnv, home)
	model, _, err := Load(threeModules(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if len(model.RStubs) != 0 {
		t.Fatalf("Load must not synthesize R stubs: %+v", model.RStubs)
	}
	if _, err := os.Stat(filepath.Join(home, "rstubs")); !os.IsNotExist(err) {
		t.Fatalf("Load wrote R stubs: %v", err)
	}
}

// With non-transitive R classes, AGP's default, a stub holds its own module's
// resources only; a dependency's resolve through the dependency's own stub,
// which every dependent source set sees among its generated roots.
func TestAddRStubsIsNonTransitiveByDefault(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	dir := threeModules(t, root)
	model, notes := loadStubbed(t, dir)
	if len(notes.Warnings) > 0 || len(notes.Verbose) > 0 {
		t.Fatalf("notes = %+v", notes)
	}
	stubs := stubsByProject(model)
	if len(stubs) != 2 || stubs[":app"].Namespace != "com.example.app" || stubs[":feature"].Namespace != "com.example.feature" {
		t.Fatalf("RStubs = %+v, want :app and :feature", model.RStubs)
	}
	if app := stubSource(t, stubs[":app"]); !strings.Contains(app, "int app_title;") || strings.Contains(app, "feature_title") || strings.Contains(app, "core_title") {
		t.Errorf(":app stub must hold its own resources only:\n%s", app)
	}
	if want := []string{missingRJar(root, "app")}; !slices.Equal(stubs[":app"].RJars, want) {
		t.Errorf(":app stub RJars = %v, want %v (androidTest is not covered)", stubs[":app"].RJars, want)
	}
	home, _ := fsutil.UserStateDir()
	for _, stub := range stubs {
		if !strings.HasPrefix(stub.Dir, filepath.Join(home, "rstubs")) {
			t.Errorf("stub %s is not under krit's home", stub.Dir)
		}
	}
	for _, kind := range []string{"main", "test"} {
		app := setOf(t, model, ":app", kind)
		if !slices.Contains(app.GeneratedSourceDirs, stubs[":app"].Dir) || !slices.Contains(app.GeneratedSourceDirs, stubs[":feature"].Dir) {
			t.Errorf(":app %s generated roots %v lack its own or :feature's stub", kind, app.GeneratedSourceDirs)
		}
		if feature := setOf(t, model, ":feature", kind); !slices.Equal(feature.GeneratedSourceDirs, []string{stubs[":feature"].Dir}) {
			t.Errorf(":feature %s generated roots = %v, want its own stub only", kind, feature.GeneratedSourceDirs)
		}
		if core := setOf(t, model, ":core", kind); len(core.GeneratedSourceDirs) != 0 {
			t.Errorf(":core has its R jar, so %s needs no stub: %v", kind, core.GeneratedSourceDirs)
		}
	}
	if androidTest := setOf(t, model, ":app", "androidTest"); len(androidTest.GeneratedSourceDirs) != 0 {
		t.Errorf("androidTest gets no stub: %v", androidTest.GeneratedSourceDirs)
	}

	// A resource edit refreshes the edited module's stub only. The superseded root
	// stays while it is younger than ten minutes, then leaves one root per module.
	for _, name := range []string{"feature_renamed", "feature_again"} {
		old := time.Now().Add(-61 * time.Minute)
		if err := os.Chtimes(stubs[":feature"].Dir, old, old); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(root, "feature", "src", "main", "res", "values", "strings.xml"), `<resources><string name="`+name+`">x</string></resources>`)
		edited, _ := loadStubbed(t, dir)
		after := stubsByProject(edited)
		if after[":app"].Dir != stubs[":app"].Dir {
			t.Errorf(":app stub changed after an edit in :feature: %s -> %s", stubs[":app"].Dir, after[":app"].Dir)
		}
		if after[":feature"].Dir == stubs[":feature"].Dir || !strings.Contains(stubSource(t, after[":feature"]), "int "+name+";") {
			t.Errorf(":feature stub was not refreshed by the edit")
		}
		if dirs := stubDirs(t, after[":feature"]); len(dirs) != 1 {
			t.Errorf(":feature keeps %d stub roots after an edit, want 1: %v", len(dirs), dirs)
		}
		stubs = after
	}
}

// android.nonTransitiveRClass=false in the root gradle.properties merges the
// project dependencies' resources into each stub, transitively.
func TestAddRStubsMergesDependenciesWhenTransitive(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	write(t, filepath.Join(root, "gradle.properties"), "org.gradle.jvmargs=-Xmx2g\nandroid.nonTransitiveRClass = false\n")
	dir := threeModules(t, root)
	model, _ := loadStubbed(t, dir)
	stubs := stubsByProject(model)
	app := stubSource(t, stubs[":app"])
	for _, field := range []string{"int app_title;", "int feature_title;", "int core_title;"} {
		if !strings.Contains(app, field) {
			t.Errorf(":app stub lacks %q:\n%s", field, app)
		}
	}
	if feature := stubSource(t, stubs[":feature"]); strings.Contains(feature, "app_title") || !strings.Contains(feature, "int core_title;") {
		t.Errorf(":feature stub must hold its own and :core's resources only:\n%s", feature)
	}
	// A resource edit in a dependency refreshes every stub that includes it.
	write(t, filepath.Join(root, "core", "src", "main", "res", "values", "strings.xml"), `<resources><string name="core_renamed">x</string></resources>`)
	edited, _ := loadStubbed(t, dir)
	for _, stub := range edited.RStubs {
		if stub.Dir == stubs[stub.Project].Dir {
			t.Errorf("%s stub root %s did not change after a dependency's resources changed", stub.Project, stub.Dir)
		}
		if src := stubSource(t, stub); !strings.Contains(src, "int core_renamed;") {
			t.Errorf("%s stub lacks the edited resource:\n%s", stub.Project, src)
		}
	}
}

// Without the property in the root gradle.properties, a module's own
// gradle.properties decides; the root's wins when both set it.
func TestAddRStubsReadsTheModulePropertyAsFallback(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	dir := threeModules(t, root)
	write(t, filepath.Join(root, "app", "gradle.properties"), "android.nonTransitiveRClass=false\n")
	model, _ := loadStubbed(t, dir)
	if app := stubSource(t, stubsByProject(model)[":app"]); !strings.Contains(app, "int feature_title;") {
		t.Errorf("the module's nonTransitiveRClass=false must merge dependencies:\n%s", app)
	}
	write(t, filepath.Join(root, "gradle.properties"), "android.nonTransitiveRClass=true\n")
	model, _ = loadStubbed(t, dir)
	if app := stubSource(t, stubsByProject(model)[":app"]); strings.Contains(app, "feature_title") {
		t.Errorf("the root's nonTransitiveRClass=true must win over the module's:\n%s", app)
	}
}

func TestAddRStubsAddsNoStubWhenEveryRJarExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fsutil.HomeEnv, home)
	root := t.TempDir()
	appJar, libJar := missingRJar(root, "app"), missingRJar(root, "lib")
	write(t, appJar, "")
	write(t, libJar, "")
	dir := writeModel(t, root,
		writeAndroidProject(t, root, "app", "com.example.app", "app_title", appJar, "lib"),
		writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", libJar),
	)
	model, _ := loadStubbed(t, dir)
	if len(model.RStubs) != 0 {
		t.Fatalf("RStubs = %+v, want none", model.RStubs)
	}
	for _, project := range model.Projects {
		for _, set := range project.SourceSets {
			if set.GeneratedSourceDirs != nil {
				t.Errorf("%s %s generated roots = %v, want the model's (none)", project.Path, set.Name, set.GeneratedSourceDirs)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(home, "rstubs")); !os.IsNotExist(err) {
		t.Errorf("no stub may be written when every R jar exists: %v", err)
	}
}

func TestAddRStubsSkipsAModuleWithoutAUsableNamespace(t *testing.T) {
	for name, c := range map[string]struct{ script, note string }{
		"none":    {"plugins { id(\"com.android.library\") }\n", "no literal android.namespace"},
		"invalid": {"android {\n    namespace = \"com.example..1bad\"\n}\n", "is not a Java package name"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv(fsutil.HomeEnv, home)
			root := t.TempDir()
			project := writeAndroidProject(t, root, "lib", "com.example.lib", "s", missingRJar(root, "lib"))
			write(t, filepath.Join(root, "lib", "build.gradle.kts"), c.script)
			model, notes := loadStubbed(t, writeModel(t, root, project))
			if len(model.RStubs) != 0 {
				t.Fatalf("RStubs = %+v, want none", model.RStubs)
			}
			if len(notes.Verbose) != 1 || !strings.Contains(notes.Verbose[0], "project :lib: no R stub") || !strings.Contains(notes.Verbose[0], c.note) {
				t.Fatalf("want one verbose line for :lib, got %+v", notes)
			}
			if _, err := os.Stat(filepath.Join(home, "rstubs")); !os.IsNotExist(err) {
				t.Errorf("nothing may be written for :lib: %v", err)
			}
		})
	}
}

// testRJar is where AGP writes a module's unit-test R jar, which only a unit-test compile builds.
func testRJar(root, name string) string {
	return filepath.ToSlash(filepath.Join(root, name, "build", "intermediates", "compile_and_runtime_r_class_jar", "debugUnitTest", "generateDebugUnitTestStubRFile", "R.jar"))
}

// withTestRJar makes the project's unit-test source set list jar instead of its main R jar.
func withTestRJar(project map[string]any, jar string) map[string]any {
	project["sourceSets"].([]any)[1].(map[string]any)["generatedClasspath"] = []string{jar}
	return project
}

func projectsJSON(t *testing.T, model *Model) string {
	t.Helper()
	body, err := json.Marshal(model.Projects)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// After `assembleDebug` a module's main R jar exists and its unit-test R jar
// does not. A stub would shadow the real R, so no module gets one and the
// model is the one Load returned.
func TestAddRStubsLeavesABuiltMainRJarAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fsutil.HomeEnv, home)
	root := t.TempDir()
	appJar, libJar := missingRJar(root, "app"), missingRJar(root, "lib")
	write(t, appJar, "")
	write(t, libJar, "")
	dir := writeModel(t, root,
		withTestRJar(writeAndroidProject(t, root, "app", "com.example.app", "app_title", appJar, "lib"), testRJar(root, "app")),
		withTestRJar(writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", libJar), testRJar(root, "lib")),
	)
	plain, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	model, notes := loadStubbed(t, dir)
	if len(model.RStubs) != 0 || len(notes.Warnings) != 0 {
		t.Fatalf("RStubs = %+v, notes = %+v, want none", model.RStubs, notes)
	}
	if got, want := projectsJSON(t, model), projectsJSON(t, plain); got != want {
		t.Fatalf("AddRStubs changed the model:\n got %s\nwant %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(home, "rstubs")); !os.IsNotExist(err) {
		t.Errorf("no stub may be written when the main R jars exist: %v", err)
	}
}

// In a partly built checkout, :lib built and :app not, :app gets its own stub
// and :lib none: :app resolves :lib's R from :lib's real R jar.
func TestAddRStubsStubsOnlyTheUnbuiltModule(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	libJar := missingRJar(root, "lib")
	write(t, libJar, "")
	dir := writeModel(t, root,
		withTestRJar(writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "lib"), testRJar(root, "app")),
		withTestRJar(writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", libJar), testRJar(root, "lib")),
	)
	model, _ := loadStubbed(t, dir)
	stubs := stubsByProject(model)
	if len(stubs) != 1 || stubs[":app"].Dir == "" {
		t.Fatalf("RStubs = %+v, want :app's only", model.RStubs)
	}
	for _, kind := range []string{"main", "test"} {
		if app := setOf(t, model, ":app", kind); !slices.Equal(app.GeneratedSourceDirs, []string{stubs[":app"].Dir}) {
			t.Errorf(":app %s generated roots = %v, want its own stub only", kind, app.GeneratedSourceDirs)
		}
		if lib := setOf(t, model, ":lib", kind); len(lib.GeneratedSourceDirs) != 0 {
			t.Errorf(":lib's main R jar exists, so %s gets no stub root: %v", kind, lib.GeneratedSourceDirs)
		}
	}
	appMain := filepath.Join(root, "app", "src", "main", "kotlin", "Main.kt")
	present, _ := model.CompileContext([]string{appMain}).ClasspathWithMissing()
	if !slices.Contains(present, libJar) {
		t.Errorf(":app's classpath %v lacks :lib's real R jar", present)
	}
}

// A scan of one module stubs that module and its project dependencies only,
// and attaches nothing to the modules it does not compile.
func TestAddRStubsStubsOnlyTheScannedModules(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fsutil.HomeEnv, home)
	root := t.TempDir()
	dir := writeModel(t, root,
		writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "feature"),
		writeAndroidProject(t, root, "feature", "com.example.feature", "feature_title", missingRJar(root, "feature"), "core"),
		writeAndroidProject(t, root, "core", "com.example.core", "core_title", missingRJar(root, "core")),
		writeAndroidProject(t, root, "other", "com.example.other", "other_title", missingRJar(root, "other")),
	)
	model, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	model.AddRStubs(dir, []string{filepath.Join(root, "feature", "src", "main", "kotlin", "Main.kt")})
	stubs := stubsByProject(model)
	if len(stubs) != 2 || stubs[":feature"].Dir == "" || stubs[":core"].Dir == "" {
		t.Fatalf("RStubs = %+v, want :feature and :core", model.RStubs)
	}
	for _, project := range []string{":app", ":other"} {
		if set := setOf(t, model, project, "main"); len(set.GeneratedSourceDirs) != 0 {
			t.Errorf("%s is not scanned, so it gets no stub root: %v", project, set.GeneratedSourceDirs)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(home, "rstubs")); err != nil || len(entries) != 2 {
		t.Errorf("rstubs holds %v (%v), want the two scanned modules' directories", entries, err)
	}
}

// A build-script edit that keeps its size and modification time still changes the stub's
// namespace: the module memo is keyed on the build script's contents.
func TestAddRStubsRereadsANamespaceEditWithPreservedMtime(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	dir := writeModel(t, root, writeAndroidProject(t, root, "lib", "com.example.one", "lib_title", missingRJar(root, "lib")))
	script := filepath.Join(root, "lib", "build.gradle.kts")
	stamp := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(script, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if model, _ := loadStubbed(t, dir); stubsByProject(model)[":lib"].Namespace != "com.example.one" {
		t.Fatalf("RStubs = %+v, want com.example.one", model.RStubs)
	}
	write(t, script, "android {\n    namespace = \"com.example.two\"\n}\n")
	if err := os.Chtimes(script, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	model, _ := loadStubbed(t, dir)
	stub := stubsByProject(model)[":lib"]
	if stub.Namespace != "com.example.two" || !strings.Contains(stubSource(t, stub), "package com.example.two;") {
		t.Fatalf("a namespace edit with a preserved mtime must refresh the stub: %+v", model.RStubs)
	}
}

// The stub of a flavored variant holds the res of every source set the variant compiles: its
// build type, its flavors and their combination. Another flavor's res stays out, and a field
// declared twice is one field.
func TestAddRStubsIncludesTheVariantsResDirs(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	lib := writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib"))
	sets := lib["sourceSets"].([]any)
	main := sets[0].(map[string]any)
	main["name"], main["variant"] = "freeStagingDebug", "freeStagingDebug"
	src := filepath.Join(root, "lib", "src")
	for set, name := range map[string]string{
		"free": "free_only", "staging": "staging_only", "freeStaging": "free_staging_only",
		"debug": "debug_only", "freeStagingDebug": "variant_only", "paid": "paid_only",
	} {
		write(t, filepath.Join(src, set, "res", "values", "strings.xml"), `<resources><string name="`+name+`">x</string><string name="lib_title">y</string></resources>`)
	}
	model, _ := loadStubbed(t, writeModel(t, root, lib))
	got := stubSource(t, stubsByProject(model)[":lib"])
	for _, field := range []string{"lib_title", "free_only", "staging_only", "free_staging_only", "debug_only", "variant_only"} {
		if !strings.Contains(got, "int "+field+";") {
			t.Errorf("stub lacks %s:\n%s", field, got)
		}
	}
	if strings.Contains(got, "paid_only") {
		t.Errorf("another flavor's res must stay out:\n%s", got)
	}
	if n := strings.Count(got, "int lib_title;"); n != 1 {
		t.Errorf("lib_title declared %d times, want 1:\n%s", n, got)
	}
}

// A warm load after only the variant changed reads the new variant's res dirs: its stub matches a
// cold load of the same model in a fresh build root.
func TestAddRStubsFollowsAVariantChangeWarm(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	project := func(root, variant string) map[string]any {
		lib := writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib"))
		lib["sourceSets"].([]any)[0].(map[string]any)["variant"] = variant
		for set, name := range map[string]string{"free": "free_only", "paid": "paid_only"} {
			write(t, filepath.Join(root, "lib", "src", set, "res", "values", "strings.xml"), `<resources><string name="`+name+`">x</string></resources>`)
		}
		return lib
	}
	warmRoot := t.TempDir()
	model, _ := loadStubbed(t, writeModel(t, warmRoot, project(warmRoot, "freeDebug")))
	if got := stubSource(t, stubsByProject(model)[":lib"]); !strings.Contains(got, "int free_only;") {
		t.Fatalf("first variant's stub:\n%s", got)
	}
	model, _ = loadStubbed(t, writeModel(t, warmRoot, project(warmRoot, "paidDebug")))
	warm := stubSource(t, stubsByProject(model)[":lib"])
	coldRoot := t.TempDir()
	model, _ = loadStubbed(t, writeModel(t, coldRoot, project(coldRoot, "paidDebug")))
	cold := stubSource(t, stubsByProject(model)[":lib"])
	if warm != cold || !strings.Contains(warm, "int paid_only;") || strings.Contains(warm, "free_only") {
		t.Fatalf("warm stub after a variant change:\n%s\nwant the cold stub:\n%s", warm, cold)
	}
}

// A module with only src/main/res keeps exactly the stub it had.
func TestAddRStubsMainOnlyStubIsUnchanged(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	model, _ := loadStubbed(t, writeModel(t, root, writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib"))))
	want := "// Synthesized by krit from res/ because the module's R jar is missing (#2131). Not AGP output.\n" +
		"package com.example.lib;\n\npublic final class R {\n    private R() {}\n\n" +
		"    public static final class string {\n        private string() {}\n        public static int lib_title;\n    }\n}\n"
	if got := stubSource(t, stubsByProject(model)[":lib"]); got != want {
		t.Fatalf("main-only stub changed:\n%s\nwant:\n%s", got, want)
	}
}

// A res directory created after the first load is picked up by the next one, though the build
// script and the model did not change.
func TestAddRStubsFindsAResDirectoryCreatedLater(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	dir := writeModel(t, root, writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib")))
	res := filepath.Join(root, "lib", "src", "main", "res")
	if err := os.RemoveAll(res); err != nil {
		t.Fatal(err)
	}
	model, _ := loadStubbed(t, dir)
	if src := stubSource(t, stubsByProject(model)[":lib"]); strings.Contains(src, "lib_title") {
		t.Fatalf("no res yet, so no lib_title:\n%s", src)
	}
	write(t, filepath.Join(res, "values", "strings.xml"), `<resources><string name="late_title">x</string></resources>`)
	model, _ = loadStubbed(t, dir)
	if src := stubSource(t, stubsByProject(model)[":lib"]); !strings.Contains(src, "int late_title;") {
		t.Fatalf("a res directory created later must be picked up:\n%s", src)
	}
}

// An explicit model directory outside .krit/gradle-model reads the scanned build's
// gradle.properties, found from the scan paths, not the model directory's grandparent.
func TestAddRStubsFindsTheBuildRootOfAnExplicitModelDir(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	write(t, filepath.Join(root, "settings.gradle.kts"), "include(\":app\", \":feature\")\n")
	write(t, filepath.Join(root, "gradle.properties"), "android.nonTransitiveRClass=false\n")
	body, err := json.Marshal(map[string]any{"schema": 2, "projects": []any{
		writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "feature"),
		writeAndroidProject(t, root, "feature", "com.example.feature", "feature_title", missingRJar(root, "feature")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "ci", "cache", "model")
	write(t, filepath.Join(dir, "model.json"), string(body))
	model, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	model.AddRStubs(dir, []string{filepath.Join(root, "app", "src", "main", "kotlin", "Main.kt")})
	if app := stubSource(t, stubsByProject(model)[":app"]); !strings.Contains(app, "int feature_title;") {
		t.Fatalf("the scanned build's nonTransitiveRClass=false must merge :feature's resources:\n%s", app)
	}
}

// gradle.properties is in Java properties format: whitespace also separates a key from its value.
func TestNonTransitivePropertyAcceptsEverySeparator(t *testing.T) {
	for line, want := range map[string]bool{
		"android.nonTransitiveRClass=false":      false,
		"android.nonTransitiveRClass = false":    false,
		"android.nonTransitiveRClass:false":      false,
		"android.nonTransitiveRClass false":      false,
		"android.nonTransitiveRClass\tfalse":     false,
		"android.nonTransitiveRClass   :  false": false,
		"android.nonTransitiveRClass true":       true,
	} {
		path := filepath.Join(t.TempDir(), "gradle.properties")
		write(t, path, "org.gradle.jvmargs=-Xmx2g\n"+line+"\n")
		if value, ok := nonTransitiveProperty(path); !ok || value != want {
			t.Errorf("%q: got (%t, %t), want (%t, true)", line, value, ok, want)
		}
	}
	path := filepath.Join(t.TempDir(), "gradle.properties")
	write(t, path, "android.nonTransitiveRClassX false\n")
	if _, ok := nonTransitiveProperty(path); ok {
		t.Error("a longer key is another property")
	}
}

// A model the plugin exported from AGP's Variant API names the namespace a convention plugin set and
// the variant's res directories, so a module with no literal namespace gets a stub, built from exactly
// those directories (#2131).
func TestAddRStubsUsesTheExportedNamespaceAndResDirs(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	project := writeAndroidProject(t, root, "lib", "com.example.unused", "main_title", missingRJar(root, "lib"))
	write(t, filepath.Join(root, "lib", "build.gradle.kts"), "plugins { id(\"convention.android.library\") }\n")
	custom := filepath.Join(root, "lib", "res-custom")
	write(t, filepath.Join(custom, "values", "strings.xml"), `<resources><string name="custom_title">x</string></resources>`)
	main := project["sourceSets"].([]any)[0].(map[string]any)
	main["namespace"] = "com.example.convention"
	main["resDirs"] = []string{custom, filepath.Join(root, "lib", "build", "generated", "res", "resValues", "debug")}

	model, notes := loadStubbed(t, writeModel(t, root, project))
	stub, ok := stubsByProject(model)[":lib"]
	if !ok {
		t.Fatalf("no stub for :lib: %+v", notes)
	}
	if stub.Namespace != "com.example.convention" {
		t.Fatalf("namespace = %q, want the exported one", stub.Namespace)
	}
	source := stubSource(t, stub)
	if !strings.Contains(source, "custom_title") || strings.Contains(source, "main_title") {
		t.Fatalf("stub must hold exactly the exported res dirs' resources:\n%s", source)
	}
}

// An exported namespace edit gives a new stub, though no file changed.
func TestAddRStubsFollowsAnExportedNamespaceChange(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	project := writeAndroidProject(t, root, "lib", "com.example.lib", "s", missingRJar(root, "lib"))
	main := project["sourceSets"].([]any)[0].(map[string]any)
	main["namespace"] = "com.example.first"
	model, _ := loadStubbed(t, writeModel(t, root, project))
	if got := stubsByProject(model)[":lib"].Namespace; got != "com.example.first" {
		t.Fatalf("namespace = %q", got)
	}
	main["namespace"] = "com.example.second"
	model, _ = loadStubbed(t, writeModel(t, root, project))
	if got := stubsByProject(model)[":lib"].Namespace; got != "com.example.second" {
		t.Fatalf("namespace after the export changed = %q", got)
	}
}

// Changing only the exported res directories, with every res file and build script unchanged, gives the stub of
// the new directories on a warm load, the same stub a cold process (an empty memo) writes (#2131).
func TestAddRStubsFollowsAnExportedResDirsChangeWarm(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	project := writeAndroidProject(t, root, "lib", "com.example.lib", "main_title", missingRJar(root, "lib"))
	first, second := filepath.Join(root, "lib", "res-first"), filepath.Join(root, "lib", "res-second")
	write(t, filepath.Join(first, "values", "strings.xml"), `<resources><string name="first_title">x</string></resources>`)
	write(t, filepath.Join(second, "values", "strings.xml"), `<resources><string name="second_title">x</string></resources>`)
	main := project["sourceSets"].([]any)[0].(map[string]any)
	main["resDirs"] = []string{first}
	warm, _ := loadStubbed(t, writeModel(t, root, project))
	if source := stubSource(t, stubsByProject(warm)[":lib"]); !strings.Contains(source, "first_title") {
		t.Fatalf("first stub:\n%s", source)
	}

	main["resDirs"] = []string{second}
	dir := writeModel(t, root, project)
	warm, _ = loadStubbed(t, dir)
	stubMu.Lock()
	saved := stubMemo
	stubMemo = map[string]stubEntry{}
	stubMu.Unlock()
	cold, _ := loadStubbed(t, dir)
	stubMu.Lock()
	stubMemo = saved
	stubMu.Unlock()
	warmSource, coldSource := stubSource(t, stubsByProject(warm)[":lib"]), stubSource(t, stubsByProject(cold)[":lib"])
	if warmSource != coldSource || !strings.Contains(warmSource, "second_title") || strings.Contains(warmSource, "first_title") {
		t.Fatalf("warm stub after the resDirs change differs from a cold one or holds the old dirs:\nwarm:\n%s\ncold:\n%s", warmSource, coldSource)
	}
}

// androidTestRJar is where AGP writes a module's androidTest R jar.
func androidTestRJar(root, name string) string {
	return filepath.ToSlash(filepath.Join(root, name, "build", "intermediates", "compile_and_runtime_not_namespaced_r_class_jar", "debugAndroidTest", "processDebugAndroidTestResources", "R.jar"))
}

// withAndroidTestRJar makes the project's androidTest source set list jar, and gives it a resource of its own.
func withAndroidTestRJar(t *testing.T, root string, project map[string]any, jar, str string) map[string]any {
	t.Helper()
	write(t, filepath.Join(project["dir"].(string), "src", "androidTest", "res", "values", "strings.xml"), `<resources><string name="`+str+`">x</string></resources>`)
	project["sourceSets"].([]any)[2].(map[string]any)["generatedClasspath"] = []string{jar}
	return project
}

func testStub(t *testing.T, model *Model, project string) RStub {
	t.Helper()
	for _, stub := range model.RStubs {
		if stub.Project == project && stub.SourceSet != "" {
			return stub
		}
	}
	t.Fatalf("no androidTest stub for %s in %+v", project, model.RStubs)
	return RStub{}
}

// An unbuilt module's androidTest set compiles against the module's stub and a test R in the test namespace,
// AGP's default <namespace>.test, holding its own res and the module's (#2131).
func TestAddRStubsGivesAnAndroidTestSetItsTestR(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	project := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib")),
		androidTestRJar(root, "lib"), "test_title")
	model, notes := loadStubbed(t, writeModel(t, root, project))
	main := stubsByProject(model)[":lib"]
	test := testStub(t, model, ":lib")
	if test.Namespace != "com.example.lib.test" || test.SourceSet != "debugAndroidTest" {
		t.Fatalf("test stub = %+v, %+v", test, notes)
	}
	if source := stubSource(t, test); !strings.Contains(source, "test_title") || !strings.Contains(source, "lib_title") {
		t.Fatalf("test R must hold the set's and the module's resources:\n%s", source)
	}
	set := setOf(t, model, ":lib", "androidTest")
	if !slices.Contains(set.GeneratedSourceDirs, main.Dir) || !slices.Contains(set.GeneratedSourceDirs, test.Dir) {
		t.Fatalf("androidTest roots = %v, want the module's stub %s and the test stub %s", set.GeneratedSourceDirs, main.Dir, test.Dir)
	}
	if slices.Contains(setOf(t, model, ":lib", "main").GeneratedSourceDirs, test.Dir) {
		t.Fatal("the test stub must stay on the androidTest set")
	}
}

// The model's test namespace (a testNamespace, or one a convention plugin sets) names the test R; a built
// main R jar leaves the module without a stub while its androidTest set still gets its test R.
func TestAddRStubsUsesTheExportedTestNamespaceBesideABuiltMain(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	mainJar := missingRJar(root, "app")
	write(t, mainJar, "")
	project := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "app", "com.example.app", "app_title", mainJar),
		androidTestRJar(root, "app"), "test_title")
	project["sourceSets"].([]any)[2].(map[string]any)["namespace"] = "com.example.app.uitest"
	model, _ := loadStubbed(t, writeModel(t, root, project))
	if _, ok := stubsByProject(model)[":app"]; ok {
		t.Fatal("a built main R jar must not get a stub")
	}
	if test := testStub(t, model, ":app"); test.Namespace != "com.example.app.uitest" {
		t.Fatalf("test stub namespace = %q, want the exported one", test.Namespace)
	}
}

// Only the androidTest sets a scan compiles get a test stub: a dependency's androidTest set is never compiled.
func TestAddRStubsWritesTestStubsOnlyForCompiledAndroidTestSets(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	app := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "core"),
		androidTestRJar(root, "app"), "app_test")
	core := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "core", "com.example.core", "core_title", missingRJar(root, "core")),
		androidTestRJar(root, "core"), "core_test")
	appTest := filepath.Join(root, "app", "src", "androidTest", "kotlin")
	app["sourceSets"].([]any)[2].(map[string]any)["sourceDirs"] = []string{appTest}
	write(t, filepath.Join(appTest, "AppTest.kt"), "package com.example.app\n")
	dir := writeModel(t, root, app, core)
	model, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	model.AddRStubs(dir, []string{appTest})
	for _, stub := range model.RStubs {
		if stub.SourceSet != "" && stub.Project != ":app" {
			t.Fatalf("test stub for %s %s, which the scan does not compile", stub.Project, stub.SourceSet)
		}
	}
	testStub(t, model, ":app")
}

// Changing only an androidTest res file gives a new test stub on a warm load, the one a cold process writes.
func TestAddRStubsFollowsAnAndroidTestResChangeWarm(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	project := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "lib", "com.example.lib", "lib_title", missingRJar(root, "lib")),
		androidTestRJar(root, "lib"), "first_test")
	dir := writeModel(t, root, project)
	first, _ := loadStubbed(t, dir)
	if !strings.Contains(stubSource(t, testStub(t, first, ":lib")), "first_test") {
		t.Fatal("first test stub lacks its resource")
	}
	values := filepath.Join(root, "lib", "src", "androidTest", "res", "values", "strings.xml")
	write(t, values, `<resources><string name="second_test">x</string></resources>`)
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(values, future, future); err != nil {
		t.Fatal(err)
	}
	warm, _ := loadStubbed(t, dir)
	stubMu.Lock()
	saved := stubMemo
	stubMemo = map[string]stubEntry{}
	stubMu.Unlock()
	cold, _ := loadStubbed(t, dir)
	stubMu.Lock()
	stubMemo = saved
	stubMu.Unlock()
	warmSource, coldSource := stubSource(t, testStub(t, warm, ":lib")), stubSource(t, testStub(t, cold, ":lib"))
	if warmSource != coldSource || !strings.Contains(warmSource, "second_test") || strings.Contains(warmSource, "first_test") {
		t.Fatalf("warm test stub after the res change:\n%s\ncold:\n%s", warmSource, coldSource)
	}
}

// A built test R jar holds its dependencies' R classes: the androidTest set gets no dependency stub to shadow them.
func TestAddRStubsLeavesABuiltAndroidTestRJarAlone(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	testJar := androidTestRJar(root, "app")
	write(t, testJar, "")
	app := withAndroidTestRJar(t, root, writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app"), "core"),
		testJar, "app_test")
	app["sourceSets"].([]any)[2].(map[string]any)["projectDeps"] = []string{":core"}
	core := writeAndroidProject(t, root, "core", "com.example.core", "core_title", missingRJar(root, "core"))
	model, _ := loadStubbed(t, writeModel(t, root, app, core))
	set := setOf(t, model, ":app", "androidTest")
	for _, stub := range model.RStubs {
		if slices.Contains(set.GeneratedSourceDirs, stub.Dir) {
			t.Fatalf("androidTest set with a built R jar got %s's stub %s", stub.Project, stub.Dir)
		}
	}
}
