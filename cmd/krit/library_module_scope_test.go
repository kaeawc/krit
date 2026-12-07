package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// libraryScopeFamily is one family of rules that Lint runs only when a library is on the module's classpath.
type libraryScopeFamily struct {
	name  string
	rules string
	// libs are the coordinates that bring the library.
	libs []string
	// files are written into :lib and hold what the rules report.
	files map[string]string
	// want is how many findings :lib gets when the library is on its classpath.
	want int
}

const libraryScopeManifest = "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n"

func libraryScopeFamilies() []libraryScopeFamily {
	return []libraryScopeFamily{
		{
			name: "UseKtx", rules: "UseKtx", libs: []string{"androidx.core:core-ktx:1.16.0"}, want: 1,
			files: map[string]string{"src/main/java/com/example/lib/Links.kt": "package com.example.lib\n\n" +
				"import android.net.Uri\n\nclass Links {\n    fun home() = Uri.parse(\"https://example.com\")\n}\n"},
		},
		{
			name: "annotated APIs", rules: "RequiresFeature,RequiresWindowSdk",
			libs: []string{"androidx.webkit:webkit:1.18.0", "androidx.window:window:1.5.1"}, want: 2,
			files: map[string]string{"src/main/java/com/example/lib/Use.kt": "package com.example.lib\n\n" +
				"import android.content.Context\nimport androidx.webkit.WebViewCompat\n" +
				"import androidx.window.layout.WindowInfoTracker\n\nclass Use(private val tracker: WindowInfoTracker) {\n" +
				"    fun f(context: Context) {\n        WebViewCompat.startSafeBrowsing(context, null)\n" +
				"        tracker.supportedPostures\n    }\n}\n"},
		},
		{
			name: "activity", rules: "InvalidUseOfOnBackPressed", libs: []string{"androidx.activity:activity-ktx:1.13.0"}, want: 1,
			files: map[string]string{"src/main/java/com/example/lib/Back.kt": "package com.example.lib\n\n" +
				"import androidx.activity.ComponentActivity\n\nclass Back(private val activity: ComponentActivity) {\n" +
				"    fun handledOnBackPressed() {\n        activity.onBackPressed()\n    }\n}\n"},
		},
		{
			name: "wear", rules: "WatchFaceForAndroidX", libs: []string{"androidx.wear.watchface:watchface:1.2.1"}, want: 1,
			files: map[string]string{"src/main/AndroidManifest.xml": "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\">\n" +
				"    <application>\n        <service android:name=\".Face\" android:exported=\"true\">\n" +
				"            <meta-data android:name=\"com.google.android.wearable.watchface.wearableConfigurationAction\"\n" +
				"                android:value=\"com.example.CONFIG\" />\n        </service>\n    </application>\n</manifest>\n"},
		},
		{
			name: "appcompat", rules: "AppCompatResource", libs: []string{"androidx.appcompat:appcompat:1.7.0"}, want: 1,
			files: map[string]string{"src/main/res/menu/main.xml": "<menu xmlns:android=\"http://schemas.android.com/apk/res/android\">\n" +
				"    <item android:id=\"@+id/a\" android:title=\"A\" android:showAsAction=\"ifRoom\" />\n</menu>\n"},
		},
	}
}

// libraryScopeBuild is an Android library build script with the given dependency lines.
func libraryScopeBuild(namespace string, deps ...string) string {
	s := "plugins {\n    id(\"com.android.library\")\n}\n\nandroid {\n    namespace = \"" + namespace +
		"\"\n    compileSdk = 36\n}\n\ndependencies {\n"
	for _, d := range deps {
		s += "    " + d + "\n"
	}
	return s + "}\n"
}

// libraryScopeDeclared is an implementation line per coordinate.
func libraryScopeDeclared(coords ...string) []string {
	var deps []string
	for _, c := range coords {
		deps = append(deps, "implementation(\""+c+"\")")
	}
	return deps
}

// libraryScopeCacheJar is where Gradle's module cache under home keeps the jar of a group:name:version coordinate.
func libraryScopeCacheJar(home, coord string) string {
	parts := strings.Split(coord, ":")
	return filepath.Join(home, "caches", "modules-2", "files-2.1", parts[0], parts[1], parts[2], "0123abcd", parts[1]+"-"+parts[2]+".jar")
}

// libraryScopeExtractedJar is where Gradle's transform cache under home keeps the classes jar of an AAR it extracted,
// a path that names the artifact but not its group.
func libraryScopeExtractedJar(home, coord string) string {
	parts := strings.Split(coord, ":")
	return filepath.Join(home, "caches", "8.14", "transforms", "4567cdef", "transformed", parts[1]+"-"+parts[2], "jars", "classes.jar")
}

// libraryScopeApiJar is where Gradle's transform cache under home keeps the compile jar of an AAR it extracted without
// its resources: transformed/<name>-<version>-api.jar.
func libraryScopeApiJar(home, coord string) string {
	parts := strings.Split(coord, ":")
	return filepath.Join(home, "caches", "8.14", "transforms", "89abef01", "transformed", parts[1]+"-"+parts[2]+"-api.jar")
}

// libraryScopeAarJars is the classpath entry Gradle's Android export lists for each AAR coordinate: the extracted
// classes jar, or the -api jar for every other one.
func libraryScopeAarJars(home string, coords ...string) []string {
	var jars []string
	for i, coord := range coords {
		if i%2 == 0 {
			jars = append(jars, libraryScopeExtractedJar(home, coord))
		} else {
			jars = append(jars, libraryScopeApiJar(home, coord))
		}
	}
	return jars
}

// libraryScopeProject is a two-module Android build: :feature and :lib, with their build scripts, the family's files
// in :lib, and, unless classpaths is nil, a Gradle model giving each module's debug variant that resolved classpath.
type libraryScopeProject struct {
	featureBuild, libBuild string
	classpaths             map[string][]string
	// projectDeps are the project dependencies the model lists for a module's debug variant.
	projectDeps map[string][]string
	// libFiles, when set, replace the family's files in :lib.
	libFiles map[string]string
	// settings, when set, replaces the settings script.
	settings string
	// extra are more files to write, by path relative to the project.
	extra map[string]string
	// unstamped leaves the model without the stamp `krit gradle-model key --write` writes.
	unstamped bool
}

// write writes the project under root; the model is rewritten every time.
func (p libraryScopeProject) write(t *testing.T, root string, family libraryScopeFamily) {
	t.Helper()
	settings := p.settings
	if settings == "" {
		settings = "include(\":feature\", \":lib\")\n"
	}
	files := map[string]string{
		"settings.gradle.kts":                  settings,
		"feature/src/main/AndroidManifest.xml": libraryScopeManifest,
		"feature/build.gradle.kts":             p.featureBuild,
		"lib/src/main/AndroidManifest.xml":     libraryScopeManifest,
		"lib/build.gradle.kts":                 p.libBuild,
	}
	libFiles := family.files
	if p.libFiles != nil {
		libFiles = p.libFiles
	}
	for rel, body := range libFiles {
		files["lib/"+rel] = body
	}
	for rel, body := range p.extra {
		files[rel] = body
	}
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.RemoveAll(modelDir); err != nil {
		t.Fatal(err)
	}
	for name, classpath := range p.classpaths {
		dir := filepath.Join(root, name)
		model, err := json.Marshal(map[string]any{"schema": 2, "projects": []any{map[string]any{
			"path": ":" + name, "dir": dir,
			"sourceSets": []any{map[string]any{"name": "debug", "kind": "main", "platform": "android", "variant": "debug",
				"sourceDirs":  []string{filepath.Join(dir, "src", "main", "java"), filepath.Join(dir, "src", "debug", "java")},
				"classpath":   classpath,
				"projectDeps": p.projectDeps[name]}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		files[".krit/gradle-model/"+name+".json"] = string(model)
	}
	writeLibraryScopeFiles(t, root, files)
	// The model is stamped with the inputs of the build it describes, so it is current.
	if len(p.classpaths) > 0 && !p.unstamped {
		if _, err := gradlemodel.WriteInputsStamp(modelDir, root); err != nil {
			t.Fatal(err)
		}
	}
}

// libraryScopeFindings counts the family's findings in :lib and fails on any in :feature.
func libraryScopeFindings(t *testing.T, project string, family libraryScopeFamily, extra ...string) int {
	t.Helper()
	args := append([]string{"--no-daemon", "--enable-rules", family.rules, "-f", "json", "-q"}, extra...)
	stdout, stderr, code := runKrit(t, append(args, project)...)
	if code > 1 {
		t.Fatalf("krit exited %d: %s", code, stderr)
	}
	var report struct {
		Findings []struct {
			Rule string `json:"rule"`
			File string `json:"file"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
	}
	lib := 0
	for _, f := range report.Findings {
		if !strings.Contains(","+family.rules+",", ","+f.Rule+",") {
			continue
		}
		rel, err := filepath.Rel(project, f.File)
		if err != nil {
			rel = f.File
		}
		if strings.Split(filepath.ToSlash(rel), "/")[0] != "lib" {
			t.Fatalf("%s reported in %s, want only :lib", f.Rule, rel)
		}
		lib++
	}
	return lib
}

// writeLibraryScopeFiles writes body at each path relative to project.
func writeLibraryScopeFiles(t *testing.T, project string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(project, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// With a Gradle model, rules gated on a library decide by the resolved classpath of the file's source set (#2108).
// :feature declares the library and has it on its classpath; :lib's classpath lacks it, so :lib is not reported,
// though the project-wide declared dependencies, which every scan without a model reads, hold the library. A warm run
// agrees. Then only :lib's model classpath gains the library, as the Android export lists an AAR: an extracted jar
// that names the library without its group. That may be the library, so the rules read the declared dependencies
// again and report :lib. No build script or source changes, so only the model in the cache keys tells the warm run.
// The unrelated androidx.annotation jar is a plain jar, which the export lists from Gradle's module cache.
func TestLibraryGatedRulesReadTheResolvedClasspath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	for _, family := range libraryScopeFamilies() {
		t.Run(family.name, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "project")
			libJars := libraryScopeAarJars(home, family.libs...)
			unrelated := libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")
			p := libraryScopeProject{
				featureBuild: libraryScopeBuild("com.example.feature", libraryScopeDeclared(family.libs...)...),
				libBuild:     libraryScopeBuild("com.example.lib"),
				classpaths:   map[string][]string{"feature": append([]string{unrelated}, libJars...), "lib": {unrelated}},
			}
			p.write(t, project, family)
			if got := libraryScopeFindings(t, project, family); got != 0 {
				t.Fatalf("cold run without the library on :lib's classpath = %d findings, want 0", got)
			}
			if got := libraryScopeFindings(t, project, family); got != 0 {
				t.Fatalf("warm run without the library on :lib's classpath = %d findings, want 0", got)
			}
			p.classpaths["lib"] = append([]string{unrelated}, libJars...)
			p.write(t, project, family)
			warm := libraryScopeFindings(t, project, family)
			uncached := libraryScopeFindings(t, project, family, "--no-cache", "--no-cross-file-cache")
			if warm != family.want || uncached != family.want {
				t.Fatalf("library on :lib's classpath: warm run %d, cache-free %d, want %d", warm, uncached, family.want)
			}
		})
	}
}

// A library that reaches :lib only through another artifact, as androidx.preference:preference-ktx brings
// androidx.core:core-ktx for UseKtx, is reported only when the classpath path proves its coordinate (Gradle's module
// cache layout). The Android export lists these AARs as extracted jars, which name no group, so :lib then gets the
// declared dependencies' answer, which lacks the library, as without a model. AppCompatResource is the exception: its
// `app:` advice is a finding the declared dependencies would not give, and the classpath never adds one.
func TestLibraryGatedRulesSeeTransitiveLibraries(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	for _, family := range libraryScopeFamilies() {
		t.Run(family.name, func(t *testing.T) {
			// preference-ktx brings core-ktx, and the activity family already counts preference as a provider.
			wrapper := "com.example.kit:ui-kit:1.0"
			if family.name == "UseKtx" {
				wrapper = "androidx.preference:preference-ktx:1.2.1"
			}
			var cached []string
			for _, lib := range family.libs {
				cached = append(cached, libraryScopeCacheJar(home, lib))
			}
			proven := family.want
			if family.name == "appcompat" {
				proven = 0
			}
			for _, tc := range []struct {
				name string
				jars []string
				want int
			}{
				{"module cache", cached, proven},
				{"extracted", libraryScopeAarJars(home, family.libs...), 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					project := filepath.Join(t.TempDir(), "project")
					p := libraryScopeProject{
						featureBuild: libraryScopeBuild("com.example.feature"),
						libBuild:     libraryScopeBuild("com.example.lib", libraryScopeDeclared(wrapper)...),
						classpaths: map[string][]string{"feature": nil,
							"lib": append(libraryScopeAarJars(home, wrapper), tc.jars...)},
					}
					p.write(t, project, family)
					if got := libraryScopeFindings(t, project, family, "--no-cache"); got != tc.want {
						t.Fatalf("library only on :lib's resolved classpath = %d findings, want %d", got, tc.want)
					}
					if got := libraryScopeFindings(t, project, family, "--no-cache", "--no-gradle-model"); got != 0 {
						t.Fatalf("--no-gradle-model = %d findings, want 0 (no build script declares the library)", got)
					}
				})
			}
		})
	}
}

// Without a Gradle model the rules read every build script's declared dependencies, as before #2108: :lib is
// reported because a build script declares the library. So is every file the classpath cannot answer for:
//   - a model without a stamp, whose classpath would otherwise prove the library absent;
//   - a file the model does not cover;
//   - a classpath jar whose path names the library without its group (an extracted AAR), which may be the library;
//   - a classpath that lists a project dependency the model has no project for, such as an included build that
//     substitutes the library, whose jars the export leaves out;
//   - :lib's own build script declaring the library while its exported classpath lacks it: the model is older than
//     the script;
//   - the script of :feature, which :lib depends on, declaring the library while no exported classpath shows it;
//   - a settings script that includes another build, which may substitute the library, or a plugin build outside the
//     root, whose convention plugins the stamp does not cover;
//   - a dynamic version, which re-resolves with no input change.
func TestLibraryGatedRulesKeepTheProjectWideView(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	unrelated := libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")
	for _, family := range libraryScopeFamilies() {
		t.Run(family.name, func(t *testing.T) {
			declared := libraryScopeBuild("com.example.feature", libraryScopeDeclared(family.libs...)...)
			for _, tc := range []struct {
				name                   string
				featureBuild, libBuild string
				classpaths             map[string][]string
				projectDeps            map[string][]string
				settings               string
				unstamped              bool
			}{
				{name: "no model", featureBuild: declared},
				{name: "no stamp", featureBuild: declared,
					classpaths: map[string][]string{"feature": nil, "lib": {unrelated}}, unstamped: true},
				{name: "model without :lib", featureBuild: declared, classpaths: map[string][]string{"feature": nil}},
				{name: "group not in the path", featureBuild: declared,
					classpaths: map[string][]string{"feature": nil, "lib": libraryScopeAarJars(home, family.libs...)}},
				{name: "included build", featureBuild: declared,
					classpaths:  map[string][]string{"feature": nil, "lib": {unrelated}},
					projectDeps: map[string][]string{"lib": {":feature", ":forks"}}},
				{name: "stale model", featureBuild: libraryScopeBuild("com.example.feature"),
					libBuild:   libraryScopeBuild("com.example.lib", libraryScopeDeclared(family.libs...)...),
					classpaths: map[string][]string{"feature": nil, "lib": {unrelated}}},
				{name: "stale model through a project dependency", featureBuild: declared,
					classpaths:  map[string][]string{"feature": {unrelated}, "lib": {unrelated}},
					projectDeps: map[string][]string{"lib": {":feature"}}},
				{name: "included build in settings", featureBuild: declared,
					classpaths: map[string][]string{"feature": nil, "lib": {unrelated}},
					settings:   "include(\":feature\", \":lib\")\nincludeBuild(\"shared\")\n"},
				{name: "plugin build outside the root", featureBuild: declared,
					classpaths: map[string][]string{"feature": nil, "lib": {unrelated}},
					settings:   "pluginManagement {\n    includeBuild(\"../build-logic\")\n}\ninclude(\":feature\", \":lib\")\n"},
				{name: "dynamic version", featureBuild: declared,
					libBuild:   libraryScopeBuild("com.example.lib", "implementation(\"com.example:kit:1.+\")"),
					classpaths: map[string][]string{"feature": nil, "lib": {unrelated}}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					project := filepath.Join(t.TempDir(), "project")
					libBuild := tc.libBuild
					if libBuild == "" {
						libBuild = libraryScopeBuild("com.example.lib")
					}
					libraryScopeProject{
						featureBuild: tc.featureBuild, libBuild: libBuild,
						classpaths: tc.classpaths, projectDeps: tc.projectDeps, settings: tc.settings,
						unstamped: tc.unstamped,
					}.write(t, project, family)
					if got := libraryScopeFindings(t, project, family, "--no-cache"); got != family.want {
						t.Fatalf(":lib = %d findings, want %d (project-wide)", got, family.want)
					}
				})
			}
		})
	}
}

// Kotlin Multiplatform libraries resolve to a platform artifact: a declared androidx.navigation:navigation-runtime
// puts navigation-runtime-android on an Android classpath. That counts as navigation-runtime, so findNavController is
// still reported: from the module cache path, which proves it, and from the extracted AAR, which falls back to the
// declared dependencies.
func TestLibraryGatedRulesMatchPlatformArtifacts(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	family := libraryScopeFamily{name: "UseKtx", rules: "UseKtx", want: 1, files: map[string]string{
		"src/main/java/com/example/lib/Nav.kt": "package com.example.lib\n\nimport android.app.Activity\n" +
			"import androidx.navigation.Navigation\n\nclass Nav {\n" +
			"    fun nav(activity: Activity) = Navigation.findNavController(activity, 1)\n}\n"}}
	const runtime = "androidx.navigation:navigation-runtime-android:2.9.0"
	for name, jar := range map[string]string{
		"module cache": libraryScopeCacheJar(home, runtime),
		"extracted":    libraryScopeExtractedJar(home, runtime),
	} {
		t.Run(name, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "project")
			libraryScopeProject{
				featureBuild: libraryScopeBuild("com.example.feature",
					libraryScopeDeclared("androidx.navigation:navigation-compose:2.9.0")...),
				libBuild:   libraryScopeBuild("com.example.lib"),
				classpaths: map[string][]string{"feature": nil, "lib": {jar}},
			}.write(t, project, family)
			if got := libraryScopeFindings(t, project, family, "--no-cache"); got != family.want {
				t.Fatalf(":lib with %s = %d findings, want %d", jar, got, family.want)
			}
		})
	}
}

// The model holds one Android variant (debug here). A file under another variant's source directory, such as
// src/paid/, is compiled by a classpath the model does not hold, so it gets the declared dependencies' answer: webkit,
// which :lib declares only for paid, is reported there.
func TestLibraryGatedRulesLeaveOtherVariantsProjectWide(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	family := libraryScopeFamily{name: "webkit", rules: "RequiresFeature", want: 1, files: map[string]string{
		"src/paid/java/com/example/lib/Use.kt": "package com.example.lib\n\nimport android.content.Context\n" +
			"import androidx.webkit.WebViewCompat\n\nclass Use {\n" +
			"    fun f(context: Context) {\n        WebViewCompat.startSafeBrowsing(context, null)\n    }\n}\n"}}
	project := filepath.Join(t.TempDir(), "project")
	libraryScopeProject{
		featureBuild: libraryScopeBuild("com.example.feature"),
		libBuild:     libraryScopeBuild("com.example.lib", "paidImplementation(\"androidx.webkit:webkit:1.18.0\")"),
		classpaths: map[string][]string{"feature": nil,
			"lib": {libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")}},
	}.write(t, project, family)
	if got := libraryScopeFindings(t, project, family, "--no-cache"); got != family.want {
		t.Fatalf("src/paid/ file = %d findings, want %d (project-wide)", got, family.want)
	}
}

// A resource directory that another module's build script also declares is merged by both modules, so a library on
// either classpath counts for it (#2108). :feature has appcompat and declares :lib's res directory, so :lib's menu is
// reported as the project-wide view reports it, though :lib's own classpath lacks appcompat.
func TestLibraryGatedRulesJoinModulesThatShareAResDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	var family libraryScopeFamily
	for _, f := range libraryScopeFamilies() {
		if f.name == "appcompat" {
			family = f
		}
	}
	unrelated := libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")
	project := filepath.Join(t.TempDir(), "project")
	libraryScopeProject{
		featureBuild: libraryScopeBuild("com.example.feature", libraryScopeDeclared(family.libs...)...) +
			"\nandroid {\n    sourceSets {\n        getByName(\"main\") {\n            res.srcDirs(\"../lib/src/main/res\")\n        }\n    }\n}\n",
		libBuild: libraryScopeBuild("com.example.lib"),
		classpaths: map[string][]string{
			"feature": append([]string{unrelated}, libraryScopeCacheJar(home, family.libs[0])),
			"lib":     {unrelated},
		},
	}.write(t, project, family)
	if got := libraryScopeFindings(t, project, family, "--no-cache"); got != family.want {
		t.Fatalf("shared res dir: :lib = %d findings, want %d", got, family.want)
	}
}

// A stamped model whose build inputs changed since the stamp may miss a library a module now gets, so every file
// reads the declared dependencies again, as without a model. :lib's classpath lacks the library and :feature declares
// it, so a stamped model leaves :lib unreported; each edit after the stamp brings :lib's finding back, though every
// edited file keeps a modification time older than the model's:
//   - :lib's script gains a project dependency on :core, which declares the library, and the model is not re-exported;
//   - a buildSrc convention plugin is edited;
//   - a convention plugin in a pluginManagement build-logic build is edited, or a new one is added.
func TestLibraryGatedRulesIgnoreAStaleModel(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	unrelated := libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")
	const logicSettings = "pluginManagement {\n    includeBuild(\"build-logic\")\n}\ninclude(\":feature\", \":lib\")\n"
	const plugin = "build-logic/convention/src/main/kotlin/LibraryConventionPlugin.kt"
	pluginBody := "class LibraryConventionPlugin\n"
	for _, family := range libraryScopeFamilies() {
		t.Run(family.name, func(t *testing.T) {
			declared := libraryScopeBuild("com.example.feature", libraryScopeDeclared(family.libs...)...)
			logic := map[string]string{
				"build-logic/settings.gradle.kts":         "include(\":convention\")\n",
				"build-logic/convention/build.gradle.kts": "plugins {\n    `kotlin-dsl`\n}\n",
				plugin: pluginBody,
			}
			for _, tc := range []struct {
				name     string
				settings string
				extra    map[string]string
				edit     map[string]string
			}{
				{
					name:     "new project dependency",
					settings: "include(\":feature\", \":lib\", \":core\")\n",
					extra: map[string]string{
						"core/src/main/AndroidManifest.xml": libraryScopeManifest,
						"core/build.gradle.kts":             libraryScopeBuild("com.example.core", libraryScopeDeclared(family.libs...)...),
					},
					edit: map[string]string{"lib/build.gradle.kts": libraryScopeBuild("com.example.lib", "implementation(project(\":core\"))")},
				},
				{
					name:  "buildSrc convention plugin",
					extra: map[string]string{"buildSrc/src/main/kotlin/conventions.gradle.kts": "plugins {\n    id(\"com.android.library\")\n}\n"},
					edit: map[string]string{"buildSrc/src/main/kotlin/conventions.gradle.kts": "plugins {\n    id(\"com.android.library\")\n}\n\n" +
						"dependencies {\n    \"implementation\"(\"" + family.libs[0] + "\")\n}\n"},
				},
				{
					name: "build-logic convention plugin", settings: logicSettings, extra: logic,
					edit: map[string]string{plugin: pluginBody + "// adds implementation(\"" + family.libs[0] + "\")\n"},
				},
				{
					name: "new build-logic source", settings: logicSettings, extra: logic,
					edit: map[string]string{"build-logic/convention/src/main/kotlin/Extra.kt": "class Extra\n"},
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					project := filepath.Join(t.TempDir(), "project")
					classpaths := map[string][]string{"feature": nil, "lib": {unrelated}}
					if tc.extra["core/build.gradle.kts"] != "" {
						classpaths["core"] = libraryScopeAarJars(home, family.libs...)
					}
					libraryScopeProject{
						featureBuild: declared, libBuild: libraryScopeBuild("com.example.lib"),
						classpaths: classpaths, settings: tc.settings, extra: tc.extra,
					}.write(t, project, family)
					if got := libraryScopeFindings(t, project, family); got != 0 {
						t.Fatalf("stamped model: :lib = %d findings, want 0", got)
					}
					writeLibraryScopeFiles(t, project, tc.edit)
					// The modification times say fresh: only the stamp's content check sees the edit.
					old := time.Now().Add(-time.Hour)
					for rel := range tc.edit {
						if err := os.Chtimes(filepath.Join(project, filepath.FromSlash(rel)), old, old); err != nil {
							t.Fatal(err)
						}
					}
					warm := libraryScopeFindings(t, project, family)
					uncached := libraryScopeFindings(t, project, family, "--no-cache", "--no-cross-file-cache")
					if warm != family.want || uncached != family.want {
						t.Fatalf("stale stamp: :lib warm run %d, cache-free %d, want %d (project-wide)", warm, uncached, family.want)
					}
				})
			}
		})
	}
}
