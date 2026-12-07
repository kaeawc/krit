package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/rules/api"
)

// writeLibraryScopeModel writes a Gradle model with one project per entry of classpaths, each with a main source set
// on src/main/java and that classpath, and returns the model directory.
func writeLibraryScopeModel(t *testing.T, root string, classpaths map[string][]string) string {
	t.Helper()
	var projects []map[string]any
	for name, classpath := range classpaths {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(dir, "src", "main", "java"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		set := map[string]any{"name": "main", "kind": "main", "platform": "jvm", "variant": "",
			"sourceDirs": []string{filepath.Join(dir, "src", "main", "java")}, "classpath": classpath}
		// A classpath entry ":dep" names a project dependency instead.
		var jars, deps []string
		for _, entry := range classpath {
			if strings.HasPrefix(entry, ":") {
				deps = append(deps, entry)
			} else {
				jars = append(jars, entry)
			}
		}
		set["classpath"], set["projectDeps"] = jars, deps
		projects = append(projects, map[string]any{"path": ":" + name, "dir": dir, "sourceSets": []map[string]any{set}})
	}
	data, err := json.Marshal(map[string]any{"schema": 1, "projects": projects})
	if err != nil {
		t.Fatal(err)
	}
	return writeLibraryScopeModelJSON(t, root, data)
}

// writeLibraryScopeModelJSON writes data as the Gradle model of the build at root, with a settings script that
// includes no other build, stamps it with the build's current inputs, and returns the model directory.
func writeLibraryScopeModelJSON(t *testing.T, root string, data []byte) string {
	t.Helper()
	modelDir := writeUnstampedLibraryScopeModelJSON(t, root, data)
	if _, err := gradlemodel.WriteInputsStamp(modelDir, root); err != nil {
		t.Fatal(err)
	}
	return modelDir
}

// writeUnstampedLibraryScopeModelJSON is writeLibraryScopeModelJSON without the stamp.
func writeUnstampedLibraryScopeModelJSON(t *testing.T, root string, data []byte) string {
	t.Helper()
	_, kts := os.Stat(filepath.Join(root, "settings.gradle.kts"))
	if _, groovy := os.Stat(filepath.Join(root, "settings.gradle")); os.IsNotExist(kts) && os.IsNotExist(groovy) {
		if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("include(\":a\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return modelDir
}

// The gated rules decide from the resolved classpath of the file's source set. A jar whose path does not prove its
// coordinates but may be the library leaves the answer unknown, and so does a file the model does not cover: both
// read the project-wide declared dependencies instead.
func TestLibraryScopeReadsTheSourceSetsClasspath(t *testing.T) {
	root := t.TempDir()
	cache := "/g/caches/modules-2/files-2.1/"
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{
		"with":     {cache + "androidx.core/core-ktx/1.13.1/aa/core-ktx-1.13.1.jar"},
		"without":  {cache + "androidx.core/core/1.13.1/bb/core-1.13.1.jar"},
		"extract":  {"/g/caches/8.10/transforms/cc/transformed/core-ktx-1.13.1/jars/classes.jar"},
		"localjar": {filepath.Join(root, "localjar", "libs", "core-ktx.jar")},
		"other":    {"/g/caches/8.10/transforms/dd/transformed/vendor-kit-2.0/jars/classes.jar"},
	})
	resolve, fp := buildLibraryScope(modelDir)
	if resolve == nil || fp == "" {
		t.Fatalf("buildLibraryScope = nil, %q", fp)
	}
	coreKtx := librarymodel.Coordinate{Group: "androidx.core", Name: "core-ktx"}
	// Every build script declares core-ktx, so the project-wide view says present.
	facts := librarymodel.DefaultFacts()
	facts.Profile.Dependencies = []librarymodel.Dependency{{Group: "androidx.core", Name: "core-ktx"}}
	ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
	for _, tc := range []struct {
		module            string
		present, fromPath bool
	}{
		{"with", true, true},
		{"without", false, true},
		{"extract", true, false},
		{"localjar", true, false},
		{"other", false, true},
	} {
		file := filepath.Join(root, tc.module, "src", "main", "java", "A.kt")
		present, fromClasspath := ctx.LibraryAt(file, coreKtx)
		if present != tc.present || fromClasspath != tc.fromPath {
			t.Errorf("%s: LibraryAt = %v, %v, want %v, %v", tc.module, present, fromClasspath, tc.present, tc.fromPath)
		}
	}
	if present, fromClasspath := ctx.LibraryAt(filepath.Join(root, "unlisted", "A.kt"), coreKtx); !present || fromClasspath {
		t.Errorf("file outside the model: LibraryAt = %v, %v, want the project-wide true, false", present, fromClasspath)
	}
}

// Without a model, and for a Bazel model, the scope is off and the cache keys get nothing.
func TestLibraryScopeIsOffWithoutAGradleModel(t *testing.T) {
	if resolve, fp := buildLibraryScope(filepath.Join(t.TempDir(), ".krit", "gradle-model")); resolve != nil || fp != "" {
		t.Fatalf("missing model: resolver %v, fingerprint %q", resolve != nil, fp)
	}
	root := t.TempDir()
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{"a": nil})
	bazel := filepath.Join(filepath.Dir(modelDir), "bazel-model")
	if err := os.Rename(modelDir, bazel); err != nil {
		t.Fatal(err)
	}
	if resolve, fp := buildLibraryScope(bazel); resolve != nil || fp != "" {
		t.Fatalf("bazel model: resolver %v, fingerprint %q", resolve != nil, fp)
	}
	if got := withLibraryScopeKey("rules", ""); got != "rules" {
		t.Fatalf("withLibraryScopeKey without a model = %q", got)
	}
}

// The classpath answers "absent" only when that is certain (#2108). A platform artifact of a Kotlin Multiplatform
// library counts as the library. A project dependency the model has no project for, even through another project,
// may bring the library, and so may an artifact whose name extends the library's. A build script of the file's own
// module that declares the library means the model may be older than the script. Each of those reads the declared
// dependencies instead.
func TestLibraryScopeAnswersAbsentOnlyWhenCertain(t *testing.T) {
	root := t.TempDir()
	cache := "/g/caches/modules-2/files-2.1/"
	transformed := "/g/caches/8.14/transforms/ee/transformed/"
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{
		"kmp":       {cache + "androidx.navigation/navigation-runtime-android/2.9.0/aa/navigation-runtime-android-2.9.0.jar"},
		"kmpaar":    {transformed + "navigation-runtime-android-2.9.0/jars/classes.jar"},
		"included":  {cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar", ":forks"},
		"viaother":  {":plain"},
		"plain":     {cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"},
		"stale":     {cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"},
		"extension": {transformed + "navigation-runtime-release/jars/classes.jar"},
		"rootdep":   {":"},
	})
	resolve, _ := buildLibraryScope(modelDir)
	if resolve == nil {
		t.Fatal("buildLibraryScope = nil")
	}
	runtime := librarymodel.Coordinate{Group: "androidx.navigation", Name: "navigation-runtime"}
	facts := librarymodel.DefaultFacts()
	facts.Profile.Dependencies = []librarymodel.Dependency{
		{Group: "androidx.navigation", Name: "navigation-runtime", Source: filepath.Join(root, "stale", "build.gradle.kts")},
	}
	ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
	for _, tc := range []struct {
		module            string
		present, fromPath bool
	}{
		{"kmp", true, true},
		{"kmpaar", true, false},
		{"included", true, false},
		{"viaother", false, true},
		{"plain", false, true},
		{"stale", true, false},
		{"extension", true, false},
		{"rootdep", true, false},
	} {
		file := filepath.Join(root, tc.module, "src", "main", "java", "A.kt")
		present, fromClasspath := ctx.LibraryAt(file, runtime)
		if present != tc.present || fromClasspath != tc.fromPath {
			t.Errorf("%s: LibraryAt = %v, %v, want %v, %v", tc.module, present, fromClasspath, tc.present, tc.fromPath)
		}
	}
}

// A model older than the build scripts may lack a library that a project dependency's script, or the root script,
// now declares (#2108). :lib depends on :core in the model, and :core's script declares activity that neither
// exported classpath shows, so :lib's answer is the declared dependencies'. A library only an unrelated module's
// script declares stays absent.
func TestLibraryScopeReadsTheScriptsOfProjectDependencies(t *testing.T) {
	root := t.TempDir()
	cache := "/g/caches/modules-2/files-2.1/"
	annotation := cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{
		"lib":    {annotation, ":core"},
		"core":   {annotation, ":base"},
		"base":   {annotation},
		"other":  {annotation},
		"rooted": {annotation},
		"lonely": {annotation},
	})
	resolve, _ := buildLibraryScope(modelDir)
	if resolve == nil {
		t.Fatal("buildLibraryScope = nil")
	}
	activity := librarymodel.Coordinate{Group: "androidx.activity", Name: "activity"}
	webkit := librarymodel.Coordinate{Group: "androidx.webkit", Name: "webkit"}
	window := librarymodel.Coordinate{Group: "androidx.window", Name: "window"}
	facts := librarymodel.DefaultFacts()
	facts.Profile.Dependencies = []librarymodel.Dependency{
		{Group: "androidx.activity", Name: "activity", Source: filepath.Join(root, "core", "build.gradle.kts")},
		{Group: "androidx.webkit", Name: "webkit", Source: filepath.Join(root, "other", "build.gradle.kts")},
		{Group: "androidx.window", Name: "window", Source: filepath.Join(root, "build.gradle.kts")},
	}
	ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
	for _, tc := range []struct {
		module            string
		coord             librarymodel.Coordinate
		present, fromPath bool
	}{
		{"lib", activity, true, false},
		{"core", activity, true, false},
		{"base", activity, false, true},
		{"lib", webkit, false, true},
		{"lonely", window, true, false},
	} {
		file := filepath.Join(root, tc.module, "src", "main", "java", "A.kt")
		present, fromClasspath := ctx.LibraryAt(file, tc.coord)
		if present != tc.present || fromClasspath != tc.fromPath {
			t.Errorf("%s %s: LibraryAt = %v, %v, want %v, %v", tc.module, tc.coord.Name, present, fromClasspath, tc.present, tc.fromPath)
		}
	}
}

// A source directory that two projects compile is judged by both classpaths, so the scope does not answer for it:
// :a has webkit and :b does not, and a file under their shared directory reads the declared dependencies.
func TestLibraryScopeLeavesSharedSourceDirsProjectWide(t *testing.T) {
	root := t.TempDir()
	cache := "/g/caches/modules-2/files-2.1/"
	shared := filepath.Join(root, "shared", "java")
	for _, dir := range []string{filepath.Join(root, "a", "src", "main", "java"), filepath.Join(root, "b", "src", "main", "java"), filepath.Join(shared, "nested")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	set := func(name string, dirs []string, jars ...string) map[string]any {
		return map[string]any{"name": "main", "kind": "main", "platform": "jvm", "sourceDirs": dirs, "classpath": jars}
	}
	data, err := json.Marshal(map[string]any{"schema": 1, "projects": []any{
		map[string]any{"path": ":a", "dir": filepath.Join(root, "a"), "sourceSets": []any{
			set("main", []string{filepath.Join(root, "a", "src", "main", "java"), shared},
				cache+"androidx.webkit/webkit/1.18.0/aa/webkit-1.18.0.jar")}},
		map[string]any{"path": ":b", "dir": filepath.Join(root, "b"), "sourceSets": []any{
			set("main", []string{filepath.Join(root, "b", "src", "main", "java"), filepath.Join(shared, "nested")})}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	resolve, _ := buildLibraryScope(writeLibraryScopeModelJSON(t, root, data))
	if resolve == nil {
		t.Fatal("buildLibraryScope = nil")
	}
	webkit := librarymodel.Coordinate{Group: "androidx.webkit", Name: "webkit"}
	facts := librarymodel.DefaultFacts()
	facts.Profile.Dependencies = []librarymodel.Dependency{{Group: "androidx.webkit", Name: "webkit"}}
	ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
	for _, tc := range []struct {
		file              string
		present, fromPath bool
	}{
		{filepath.Join(shared, "nested", "A.kt"), true, false},
		{filepath.Join(shared, "A.kt"), true, true},
		{filepath.Join(root, "b", "src", "main", "java", "A.kt"), false, true},
	} {
		if present, fromClasspath := ctx.LibraryAt(tc.file, webkit); present != tc.present || fromClasspath != tc.fromPath {
			t.Errorf("%s: LibraryAt = %v, %v, want %v, %v", tc.file, present, fromClasspath, tc.present, tc.fromPath)
		}
	}
}

// A settings script that includes another build may substitute a library with that build's project, whose jars the
// export leaves out, so no classpath can prove a library absent. An includeBuild inside pluginManagement brings
// only plugins and keeps the scope while the stamp covers that build: buildSrc or build-logic at the root, or a
// directory under the root with its own settings script, named by a plain string. A plugin build outside the root, or
// one named by an expression, may change without the stamp, so it makes the scope partial too.
func TestLibraryScopeTreatsIncludedBuildsAsPartial(t *testing.T) {
	cache := "/g/caches/modules-2/files-2.1/"
	for _, tc := range []struct {
		name, settings string
		fromPath       bool
		extra          map[string]string
	}{
		{"no included build", "include(\":a\")\n", true, nil},
		{"plugin build only", "pluginManagement {\n    includeBuild(\"build-logic\")\n    repositories { gradlePluginPortal() }\n}\ninclude(\":a\")\n", true, nil},
		{"included build", "include(\":a\")\nincludeBuild(\"shared\")\n", false, nil},
		{"groovy included build", "include ':a'\nincludeBuild '../shared'\n", false, nil},
		{"both", "pluginManagement { includeBuild(\"build-logic\") }\nincludeBuild(\"shared\") {\n    dependencySubstitution { }\n}\n", false, nil},
		{"unbalanced", "pluginManagement {\n    includeBuild(\"build-logic\")\n", false, nil},
		{"plugin build outside the root", "pluginManagement { includeBuild(\"../build-logic\") }\ninclude(\":a\")\n", false, nil},
		{"plugin build by expression", "pluginManagement { includeBuild(file(\"build-logic\").path) }\ninclude(\":a\")\n", false, nil},
		{"plugin build without settings", "pluginManagement { includeBuild(\"gradle/plugins\") }\ninclude(\":a\")\n", false, nil},
		{"plugin build with settings", "pluginManagement { includeBuild(\"gradle/plugins\") }\ninclude(\":a\")\n", true,
			map[string]string{"gradle/plugins/settings.gradle.kts": ""}},
		{"groovy plugin build", "pluginManagement {\n    includeBuild 'build-logic'\n}\ninclude ':a'\n", true, nil},
		{"commented plugin build outside the root", "pluginManagement {\n    // includeBuild(\"../x\")\n    includeBuild(\"build-logic\")\n}\n", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			name := "settings.gradle.kts"
			if strings.Contains(tc.settings, "include '") {
				name = "settings.gradle"
			}
			if err := os.WriteFile(filepath.Join(root, name), []byte(tc.settings), 0o644); err != nil {
				t.Fatal(err)
			}
			writeLibraryScopeFiles(t, root, tc.extra)
			modelDir := writeLibraryScopeModel(t, root, map[string][]string{
				"a": {cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"}})
			resolve, _ := buildLibraryScope(modelDir)
			if resolve == nil {
				t.Fatal("buildLibraryScope = nil")
			}
			facts := librarymodel.DefaultFacts()
			facts.Profile.Dependencies = []librarymodel.Dependency{{Group: "androidx.webkit", Name: "webkit"}}
			ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
			webkit := librarymodel.Coordinate{Group: "androidx.webkit", Name: "webkit"}
			present, fromClasspath := ctx.LibraryAt(filepath.Join(root, "a", "src", "main", "java", "A.kt"), webkit)
			if fromClasspath != tc.fromPath || present == tc.fromPath {
				t.Errorf("LibraryAt = %v, %v, want %v, %v", present, fromClasspath, !tc.fromPath, tc.fromPath)
			}
		})
	}
}

// A model that does not load is logged once per run, not once per file.
func TestProjectIndexLogsALoadErrorOnce(t *testing.T) {
	root := t.TempDir()
	// A file where the model directory should be cannot be read as one.
	modelDir := filepath.Join(root, "gradle-model")
	if err := os.WriteFile(modelDir, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	memo := &libraryScopeMemo{}
	index := memo.projectIndex(modelDir, false, root, logf)
	for range 3 {
		_ = index()
	}
	_ = memo.projectIndex(modelDir, false, root, logf)()
	if len(logs) != 1 {
		t.Fatalf("load error logged %d times, want once: %q", len(logs), logs)
	}
}

// Only a model whose stamp matches the build's current inputs answers (#2108). Without a stamp the scope is off and
// the cache keys are those of a scan without one. An edit to a build-logic source, or a new one, makes the stamp
// stale without touching any build script, and the scope is off again until the model is stamped again.
func TestLibraryScopeNeedsACurrentStamp(t *testing.T) {
	root := t.TempDir()
	cache := "/g/caches/modules-2/files-2.1/"
	plugin := filepath.Join(root, "build-logic", "src", "main", "kotlin", "Convention.kt")
	if err := os.MkdirAll(filepath.Dir(plugin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plugin, []byte("class Convention\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{
		"a": {cache + "androidx.core/core/1.13.1/bb/core-1.13.1.jar"}})
	file := filepath.Join(root, "a", "src", "main", "java", "A.kt")
	resolve, stampedFP := buildLibraryScope(modelDir)
	if resolve == nil || !strings.Contains(stampedFP, "|stamp=") {
		t.Fatalf("stamped model: resolver %v, fingerprint %q", resolve != nil, stampedFP)
	}
	if _, ok := resolve(file); !ok {
		t.Fatal("stamped model: no answer")
	}
	for _, tc := range []struct {
		name string
		edit func() error
	}{
		{"edited build-logic source", func() error { return os.WriteFile(plugin, []byte("class Convention { val x = 1 }\n"), 0o644) }},
		{"new build-logic source", func() error {
			return os.WriteFile(filepath.Join(filepath.Dir(plugin), "Other.kt"), []byte("class Other\n"), 0o644)
		}},
		{"no stamp", func() error { return os.Remove(filepath.Join(modelDir, gradlemodel.InputsKeyFile)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := gradlemodel.WriteInputsStamp(modelDir, root); err != nil {
				t.Fatal(err)
			}
			if resolve, _ := buildLibraryScope(modelDir); resolve == nil {
				t.Fatal("restamped model: no resolver")
			}
			if err := tc.edit(); err != nil {
				t.Fatal(err)
			}
			if resolve, fp := buildLibraryScope(modelDir); resolve != nil || fp != "" {
				t.Fatalf("resolver %v, fingerprint %q, want nil and \"\"", resolve != nil, fp)
			}
		})
	}
}

// A resource directory that another project's build script declares is merged by both projects, so a library on
// either classpath is on it (#2108). :a lacks appcompat and :b, which declares a's res directory, has it. A project
// whose declaration names no literal directory may share any, so its presence leaves resources project-wide. So does a
// Variant API declaration, and any resource directory declaration in build logic, which may apply to any project.
func TestLibraryScopeJoinsProjectsThatShareAResDir(t *testing.T) {
	cache := "/g/caches/modules-2/files-2.1/"
	appcompat := librarymodel.Coordinate{Group: "androidx.appcompat", Name: "appcompat"}
	for _, tc := range []struct {
		name, bScript     string
		present, fromPath bool
		extra             map[string]string
	}{
		{"not shared", "", false, true, nil},
		{"shared", "android { sourceSets { main { res.srcDirs(\"../a/src/main/res\") } } }\n", true, true, nil},
		{"unresolved", "android { sourceSets { main { res.srcDirs(sharedRes) } } }\n", true, false, nil},
		{"variant API", "androidComponents { onVariants { it.sources.res?.addStaticSourceDirectory(\"../a/src/main/res\") } }\n",
			true, false, nil},
		{"buildSrc convention plugin", "", true, false, map[string]string{
			"buildSrc/src/main/kotlin/ResConvention.kt": "fun apply() { sourceSets[\"main\"].res.srcDir(rootProject.file(\"a/src/main/res\")) }\n"}},
		{"build-logic variant API", "", true, false, map[string]string{
			"build-logic/convention/src/main/kotlin/Res.kt": "fun wire() { variant.sources.res?.addGeneratedSourceDirectory(task, Out::dir) }\n"}},
		{"script plugin", "", true, false, map[string]string{
			"gradle/android-res.gradle": "android { sourceSets { main { res.srcDirs += ['../a/src/main/res'] } } }\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			res := filepath.Join(root, "a", "src", "main", "res", "menu")
			if err := os.MkdirAll(res, 0o755); err != nil {
				t.Fatal(err)
			}
			menu := filepath.Join(res, "m.xml")
			if err := os.WriteFile(menu, []byte("<menu/>\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"a", "b"} {
				if err := os.MkdirAll(filepath.Join(root, name, "src", "main", "java"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "b", "build.gradle.kts"), []byte(tc.bScript), 0o644); err != nil {
				t.Fatal(err)
			}
			writeLibraryScopeFiles(t, root, tc.extra)
			set := func(dir string, jars ...string) map[string]any {
				return map[string]any{"name": "main", "kind": "main", "platform": "android", "variant": "debug",
					"sourceDirs": []string{filepath.Join(dir, "src", "main", "java")}, "classpath": jars}
			}
			data, err := json.Marshal(map[string]any{"schema": 1, "projects": []any{
				map[string]any{"path": ":a", "dir": filepath.Join(root, "a"), "sourceSets": []any{set(filepath.Join(root, "a"))}},
				map[string]any{"path": ":b", "dir": filepath.Join(root, "b"), "sourceSets": []any{
					set(filepath.Join(root, "b"), cache+"androidx.appcompat/appcompat/1.7.0/aa/appcompat-1.7.0.jar")}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			resolve, _ := buildLibraryScope(writeLibraryScopeModelJSON(t, root, data))
			if resolve == nil {
				t.Fatal("buildLibraryScope = nil")
			}
			facts := librarymodel.DefaultFacts()
			facts.Profile.Dependencies = []librarymodel.Dependency{{Group: "androidx.appcompat", Name: "appcompat"}}
			ctx := &api.Context{LibraryFacts: facts, LibraryScopeFor: resolve}
			if present, fromClasspath := ctx.LibraryAt(menu, appcompat); present != tc.present || fromClasspath != tc.fromPath {
				t.Errorf("LibraryAt = %v, %v, want %v, %v", present, fromClasspath, tc.present, tc.fromPath)
			}
		})
	}
}

// writeLibraryScopeFiles writes files, by root-relative slash path, under root.
func writeLibraryScopeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A dynamic, range, latest or SNAPSHOT version, or mavenLocal(), re-resolves with no input change, so a stamp cannot
// pin the classpaths and the scope is off. A script's own SNAPSHOT version and a commented-out mavenLocal() do not
// count.
func TestLibraryScopeIsOffForUnpinnedVersions(t *testing.T) {
	cache := "/g/caches/modules-2/files-2.1/"
	for _, tc := range []struct {
		name, file, body string
		scoped           bool
	}{
		{"pinned", "build.gradle.kts", "dependencies { implementation(\"com.example:kit:1.2.0\") }\n", true},
		{"own snapshot version", "build.gradle.kts", "version = \"1.0-SNAPSHOT\"\n", true},
		{"commented mavenLocal", "build.gradle.kts", "repositories {\n    // mavenLocal()\n}\n", true},
		{"dynamic version", "build.gradle.kts", "dependencies { implementation(\"com.example:kit:1.+\") }\n", false},
		{"latest version", "build.gradle", "dependencies { implementation 'com.example:kit:latest.release' }\n", false},
		{"version range", "build.gradle.kts", "dependencies { implementation(\"com.example:kit:[1.0,2.0)\") }\n", false},
		{"snapshot dependency", "build.gradle.kts", "dependencies { implementation(\"com.example:kit:1.0-SNAPSHOT\") }\n", false},
		{"snapshot in a catalog", "gradle/libs.versions.toml", "[versions]\nkit = \"1.0-SNAPSHOT\"\n", false},
		{"dynamic in a catalog", "gradle/libs.versions.toml", "[versions]\nkit = \"1.+\"\n", false},
		{"mavenLocal", "build.gradle.kts", "repositories { mavenLocal() }\n", false},
		{"convention plugin", "buildSrc/src/main/kotlin/Deps.kt", "val kit = \"com.example:kit:2.+\"\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeLibraryScopeFiles(t, root, map[string]string{tc.file: tc.body})
			modelDir := writeLibraryScopeModel(t, root, map[string][]string{
				"a": {cache + "androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"}})
			if resolve, fp := buildLibraryScope(modelDir); (resolve != nil) != tc.scoped || (fp != "") != tc.scoped {
				t.Fatalf("resolver %v, fingerprint %q, want a scope %v", resolve != nil, fp, tc.scoped)
			}
		})
	}
}

// When an unpinned input keeps scans project-wide, the verbose log names that input, relative to the root, once.
func TestLibraryScopeLogsTheInputThatKeepsScansProjectWide(t *testing.T) {
	root := t.TempDir()
	writeLibraryScopeFiles(t, root, map[string]string{
		"app/build.gradle.kts": "dependencies { implementation(\"com.example:kit:1.+\") }\n"})
	modelDir := writeLibraryScopeModel(t, root, map[string][]string{
		"a": {"/g/caches/modules-2/files-2.1/androidx.annotation/annotation/1.9.1/bb/annotation-1.9.1.jar"}})
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	memo := &libraryScopeMemo{}
	for range 3 {
		memo.logProjectWide(modelDir, logf)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "app/build.gradle.kts") || strings.Contains(logs[0], root) {
		t.Fatalf("logs = %q, want one line naming app/build.gradle.kts relative to the root", logs)
	}
}
