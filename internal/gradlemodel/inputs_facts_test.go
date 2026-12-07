package gradlemodel

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/testutil"
)

// Every file that can change a resolved classpath is an input: a TOML file in a gradle directory, a catalog the
// settings import from anywhere, refreshVersions' versions.properties, and the Gradle user home's gradle.properties
// and init scripts. Editing any of them changes the key.
func TestModelInputsCoverCatalogsVersionsAndTheUserHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GRADLE_USER_HOME", home)
	parent := t.TempDir()
	root := filepath.Join(parent, "build")
	for path, body := range map[string]string{
		"settings.gradle.kts": "dependencyResolutionManagement {\n    versionCatalogs {\n" +
			"        create(\"libs\") { from(files(\"gradle/deps.toml\")) }\n" +
			"        create(\"shared\") { from(files(\"../shared/catalog.toml\")) }\n" +
			"        create(\"tools\") { from(files('config/tools.toml')) }\n    }\n}\n",
		"gradle/deps.toml":    "[versions]\nfoo = \"1.0\"",
		"config/tools.toml":   "[versions]\nbar = \"1.0\"",
		"versions.properties": "version.foo=1.0",
		"notes.toml":          "not a catalog",
	} {
		write(t, filepath.Join(root, filepath.FromSlash(path)), body)
	}
	write(t, filepath.Join(parent, "shared", "catalog.toml"), "[versions]\nbaz = \"1.0\"")
	for path, body := range map[string]string{
		"gradle.properties":        "org.gradle.parallel=true",
		"init.gradle.kts":          "",
		"init.d/repos.gradle":      "",
		"caches/modules-2/x.jar":   "",
		"wrapper/dists/x/dist.zip": "",
	} {
		write(t, filepath.Join(home, filepath.FromSlash(path)), body)
	}
	got, err := ModelInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"$GRADLE_USER_HOME/gradle.properties",
		"$GRADLE_USER_HOME/init.d/repos.gradle",
		"$GRADLE_USER_HOME/init.gradle.kts",
		"../shared/catalog.toml",
		"config/tools.toml",
		"gradle/deps.toml",
		"settings.gradle.kts",
		"versions.properties",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ModelInputs =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	key, err := InputsKey(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range []string{
		filepath.Join(root, "gradle", "deps.toml"),
		filepath.Join(root, "config", "tools.toml"),
		filepath.Join(parent, "shared", "catalog.toml"),
		filepath.Join(root, "versions.properties"),
		filepath.Join(home, "gradle.properties"),
		filepath.Join(home, "init.d", "repos.gradle"),
	} {
		write(t, edit, "changed")
		next, err := InputsKey(root)
		if err != nil {
			t.Fatal(err)
		}
		if next == key {
			t.Fatalf("editing %s left the key", edit)
		}
		key = next
	}
	write(t, filepath.Join(home, "init.d", "more.gradle.kts"), "")
	if next, _ := InputsKey(root); next == key {
		t.Fatal("a new init script left the key")
	}
}

// A stamp cannot pin what re-resolves with no file change, and build logic that declares a resource directory may
// give it to any project; StampState names the first input that does either.
func TestInputsStampStateReportsUnpinnedVersionsAndSharedResources(t *testing.T) {
	for _, tc := range []struct {
		name, file, body string
		unpinned, shared bool
	}{
		{"pinned", "app/build.gradle.kts", `dependencies { implementation("com.example:kit:1.2.0") }`, false, false},
		{"dynamic", "app/build.gradle.kts", `dependencies { implementation("com.example:kit:1.+") }`, true, false},
		{"catalog import by expression", "settings.gradle.kts",
			"dependencyResolutionManagement { versionCatalogs { create(\"libs\") { from(files(catalogPath)) } } }", true, false},
		{"init script mavenLocal", "$GRADLE_USER_HOME/init.d/local.gradle", "allprojects { repositories { mavenLocal() } }", true, false},
		{"gradle.properties snapshot", "gradle.properties", "org.gradle.parallel=true\nsdkVersion=2.0-SNAPSHOT", true, false},
		{"gradle.properties dynamic", "gradle.properties", "sdkVersion = 1.+", true, false},
		{"gradle.properties latest", "gradle.properties", "sdkVersion=latest.release", true, false},
		{"gradle.properties range", "gradle.properties", "sdkVersion=[1.0,2.0)", true, false},
		{"gradle.properties pinned", "gradle.properties", "org.gradle.jvmargs=-Xmx4g -XX:+UseParallelGC\nsdkVersion=2.0", false, false},
		{"user home gradle.properties snapshot", "$GRADLE_USER_HOME/gradle.properties", "sdkVersion=2.0-SNAPSHOT", true, false},
		{"buildSrc snapshot constant", "buildSrc/src/main/kotlin/Deps.kt", `object Deps { const val SDK = "2.0-SNAPSHOT" }`, true, false},
		{"groovy ext snapshot", "app/build.gradle", "ext.sdkVersion = '2.0-SNAPSHOT'", true, false},
		{"plugins block snapshot", "build.gradle.kts", `plugins { id("com.example.conventions") version "1.0-SNAPSHOT" }`, true, false},
		{"dynamic with an @ext", "app/build.gradle", "dependencies { implementation 'com.example:sdk:1.+@aar' }", true, false},
		{"dynamic with a classifier", "app/build.gradle.kts", `dependencies { implementation("com.example:sdk:1.+:sources") }`, true, false},
		{"base64 value in the user home", "$GRADLE_USER_HOME/gradle.properties", "repoPassword=Ab3+x/Zk9Q+w==", false, false},
		{"project VERSION_NAME snapshot", "gradle.properties", "VERSION_NAME=1.0-SNAPSHOT", false, false},
		{"project version snapshot", "gradle.properties", "version=1.0-SNAPSHOT", false, false},
		{"properties dependency version dynamic", "gradle.properties", "depVersion=1.+", true, false},
		{"properties dotted version snapshot", "gradle.properties", "lib.version=2.0-SNAPSHOT", true, false},
		{"properties coordinate dynamic", "gradle.properties", "dep=com.example:kit:1.+", true, false},
		{"snapshot suffix test", "build.gradle.kts", `val snap = version.toString().endsWith("-SNAPSHOT")`, false, false},
		{"snapshot suffix test in groovy", "buildSrc/src/main/groovy/Pub.groovy", "def snap = v.endsWith('-SNAPSHOT')", false, false},
		{"snapshot by concatenation", "app/build.gradle.kts", `dependencies { implementation("com.example:kit:" + "$base" + "-SNAPSHOT") }`, true, false},
		{"snapshot by concatenation in groovy", "buildSrc/src/main/groovy/Deps.groovy", "def sdk = base + '-SNAPSHOT'", true, false},
		{"dynamic version in a multi-line dependency", "app/build.gradle.kts",
			"dependencies {\n    implementation(\n        group = \"com.example\",\n        name = \"kit\",\n        version = \"1.+\"\n    )\n}", true, false},
		{"pinned version in a multi-line dependency", "app/build.gradle.kts",
			"dependencies {\n    implementation(\n        group = \"com.example\",\n        name = \"kit\",\n        version = \"1.0\"\n    )\n}", false, false},
		{"own dynamic version", "app/build.gradle.kts", "version = \"1.+\"", true, false},
		{"own snapshot version", "app/build.gradle.kts", "group = \"com.example\"\nversion = \"1.0-SNAPSHOT\"", false, false},
		{"own groovy snapshot version", "app/build.gradle", "version '1.0-SNAPSHOT'", false, false},
		{"apply from outside the root", "app/build.gradle.kts", `apply(from = "../../shared/deps.gradle.kts")`, true, false},
		{"apply from a URL", "app/build.gradle", "apply from: 'https://example.com/deps.gradle'", true, false},
		{"apply from an expression", "app/build.gradle.kts", "apply(from = depsScript)", true, false},
		{"apply from a missing file", "app/build.gradle", "apply from: 'missing.gradle'", true, false},
		{"project res dir", "app/build.gradle.kts", `android { sourceSets { main { res.srcDirs("../shared/res") } } }`, false, false},
		{"buildSrc res dir", "buildSrc/src/main/kotlin/Res.kt", `fun f() { sourceSets["main"].res.srcDir("x") }`, false, true},
		{"aliased res dir", "buildSrc/src/main/kotlin/Res.kt", "val r = variant.sources.res\nr?.addStaticSourceDirectory(\"x\")", false, true},
		{"apply after a block comment", "app/build.gradle", "/* shared */ apply from: 'build/shared.gradle'", true, false},
		{"apply after a block comment on a build dir", "app/build.gradle", "/* a\n b */ apply from: 'missing.gradle'", true, false},
		{"res block in a script plugin", "gradle/res.gradle", "android { sourceSets { main { res { srcDirs 'x' } } } }", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("GRADLE_USER_HOME", home)
			root := t.TempDir()
			write(t, filepath.Join(root, "settings.gradle.kts"), `include(":app")`)
			if rest, ok := strings.CutPrefix(tc.file, userHomePrefix); ok {
				write(t, filepath.Join(home, filepath.FromSlash(rest)), tc.body)
			} else {
				write(t, filepath.Join(root, filepath.FromSlash(tc.file)), tc.body)
			}
			dir := filepath.Join(root, ".krit", "gradle-model")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := WriteInputsStamp(dir, root); err != nil {
				t.Fatal(err)
			}
			state := InputsStampState(dir, root)
			if !state.Current {
				t.Fatal("fresh stamp: not current")
			}
			if (state.Unpinned != "") != tc.unpinned || (state.SharedResources != "") != tc.shared {
				t.Fatalf("Unpinned %q, SharedResources %q, want unpinned %v, shared %v",
					state.Unpinned, state.SharedResources, tc.unpinned, tc.shared)
			}
		})
	}
}

// A script applied from a literal path inside the root is an input whatever its name, and so is a script it applies.
func TestModelInputsIncludeScriptsAppliedFromInsideTheRoot(t *testing.T) {
	t.Setenv("GRADLE_USER_HOME", t.TempDir())
	root := t.TempDir()
	for path, body := range map[string]string{
		"settings.gradle.kts": `include(":app", ":lib")`,
		"app/build.gradle": "apply from: \"$rootDir/config/deps.groovy\"\n" +
			"// apply from: '../../outside.gradle'\n",
		"lib/build.gradle.kts": "apply(from = file(\"../config/other.txt\"))\napply { from(rootProject.file(\"config/third.cfg\")) }\n",
		"config/deps.groovy":   "apply from: 'more.groovy'",
		"config/more.groovy":   "ext.sdk = '1.0'",
		"config/other.txt":     "",
		"config/third.cfg":     "",
	} {
		write(t, filepath.Join(root, filepath.FromSlash(path)), body)
	}
	got, err := ModelInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"app/build.gradle", "config/deps.groovy", "config/more.groovy", "config/other.txt", "config/third.cfg",
		"lib/build.gradle.kts", "settings.gradle.kts",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ModelInputs =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteInputsStamp(dir, root); err != nil {
		t.Fatal(err)
	}
	if state := InputsStampState(dir, root); !state.Current || state.Unpinned != "" {
		t.Fatalf("state %+v, want current and pinned", state)
	}
	write(t, filepath.Join(root, "config", "more.groovy"), "ext.sdk = '1.1'")
	if InputsStampCurrent(dir, root) {
		t.Fatal("editing a script applied through another kept the stamp current")
	}
}

// A per-project export leaves PartialExportFile, and while it is there no stamp is current.
func TestInputsStampIsNotCurrentAfterAPartialExport(t *testing.T) {
	root := t.TempDir()
	writeBuild(t, root)
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteInputsStamp(dir, root); err != nil {
		t.Fatal(err)
	}
	if PartialExport(dir) || !InputsStampCurrent(dir, root) {
		t.Fatal("stamped full export: not current")
	}
	write(t, filepath.Join(dir, PartialExportFile), "")
	if !PartialExport(dir) || InputsStampCurrent(dir, root) {
		t.Fatal("partial export: current")
	}
}

// The process memo serves an unchanged aged input, and re-reads one whose size or modification time changed.
func TestInputsStampStateRereadsChangedAgedInputs(t *testing.T) {
	root := t.TempDir()
	writeBuild(t, root)
	catalog := filepath.Join(root, "gradle", "libs.versions.toml")
	testutil.Age(t, catalog)
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteInputsStamp(dir, root); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if !InputsStampCurrent(dir, root) {
			t.Fatal("unchanged build: not current")
		}
	}
	write(t, catalog, "[versions]\nkotlin = \"2.3.10\"")
	testutil.Age(t, catalog)
	if InputsStampCurrent(dir, root) {
		t.Fatal("an aged catalog edit that changed the size kept the stamp current")
	}
}

// An applied path is only a literal when it is the whole argument; `'a.gradle' + suffix` names another file.
func TestAppliedScriptLiteralMustBeTheWholeArgument(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		pinned     bool
	}{
		{"plain literal", "apply from: '../config/a.gradle'", true},
		{"literal in parens with comment", "apply(from = \"../config/a.gradle\") // note", true},
		{"file call", "apply from: file('../config/a.gradle');", true},
		{"literal then more text", "apply from: '../config/a.gradle' + suffix", false},
		{"file call then more text", "apply(from = file(\"../config/a.gradle\") + suffix)", false},
		{"literal then method", "apply from: '../config/a.gradle'.toString()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GRADLE_USER_HOME", t.TempDir())
			root := t.TempDir()
			write(t, filepath.Join(root, "settings.gradle.kts"), `include(":app")`)
			write(t, filepath.Join(root, "app", "build.gradle"), tc.body)
			write(t, filepath.Join(root, "config", "a.gradle"), "")
			listed, err := modelInputs(root, false)
			if err != nil {
				t.Fatal(err)
			}
			if (listed.unpinned == "") != tc.pinned {
				t.Fatalf("unpinned %q, want pinned %v", listed.unpinned, tc.pinned)
			}
		})
	}
}

// `rootProject.file` in a script of an included build resolves against that build's root, not the outer root.
func TestRootProjectFileResolvesAgainstTheApplyingBuild(t *testing.T) {
	t.Setenv("GRADLE_USER_HOME", t.TempDir())
	root := t.TempDir()
	write(t, filepath.Join(root, "settings.gradle.kts"), `includeBuild("shared")`)
	write(t, filepath.Join(root, "config", "deps.groovy"), "")
	write(t, filepath.Join(root, "shared", "settings.gradle.kts"), `rootProject.name = "shared"`)
	write(t, filepath.Join(root, "shared", "build.gradle.kts"), `apply(from = rootProject.file("config/deps.groovy"))`)
	listed, err := modelInputs(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if listed.unpinned == "" || slices.Contains(listed.inputs, "config/deps.groovy") {
		t.Fatalf("unpinned %q, inputs %v: the outer config/deps.groovy is not what the included build applies", listed.unpinned, listed.inputs)
	}
	write(t, filepath.Join(root, "shared", "config", "deps.groovy"), "")
	listed, err = modelInputs(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if listed.unpinned != "" || !slices.Contains(listed.inputs, "shared/config/deps.groovy") {
		t.Fatalf("unpinned %q, inputs %v, want shared/config/deps.groovy tracked", listed.unpinned, listed.inputs)
	}
}

// `project.apply { from(...) }` and `rootProject.apply(from = ...)` apply a script like a bare `apply`; another
// receiver's `.apply { from(...) }` is Kotlin's scope function (a copy spec) and applies nothing.
func TestReceiverQualifiedApplyFromIsAnInput(t *testing.T) {
	for _, tc := range []struct {
		name, body, input string
		pinned            bool
	}{
		{"project apply block", `project.apply { from("../config/a.cfg") }`, "config/a.cfg", true},
		{"project apply in groovy", "project.apply from: '../config/a.cfg'", "config/a.cfg", true},
		{"rootProject apply from the root", `rootProject.apply(from = "config/b.cfg")`, "config/b.cfg", true},
		{"rootProject apply block", `rootProject.apply { from("config/b.cfg") }`, "config/b.cfg", true},
		{"project apply by expression", "project.apply(from = depsScript)", "", false},
		{"rootProject apply outside the root", `rootProject.apply(from = "../outside.cfg")`, "", false},
		{"rootProject apply of a missing file", `rootProject.apply(from = "config/missing.cfg")`, "", false},
		{"this apply", `this.apply(from = "../config/a.cfg")`, "config/a.cfg", true},
		{"settings apply", `settings.apply(from = "../config/a.cfg")`, "config/a.cfg", true},
		{"gradle apply resolves against the root", `gradle.apply(from = "config/b.cfg")`, "config/b.cfg", true},
		{"gradle apply of a script-relative path", `gradle.apply(from = "../config/a.cfg")`, "", false},
		{"project(path) apply of a root-relative path", `project(":lib").apply(from = "$rootDir/config/b.cfg")`, "config/b.cfg", true},
		{"project(path) apply block of a relative path", `project(":lib").apply { from("config/a.cfg") }`, "", false},
		{"project(path) apply in groovy", "project(':lib').apply from: 'config/a.cfg'", "", false},
		{"scope function on a copy spec", `val spec = copySpec().apply { from("../config/a.cfg") }`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GRADLE_USER_HOME", t.TempDir())
			root := t.TempDir()
			write(t, filepath.Join(root, "settings.gradle.kts"), `include(":app")`)
			write(t, filepath.Join(root, "app", "build.gradle.kts"), tc.body)
			write(t, filepath.Join(root, "config", "a.cfg"), "")
			write(t, filepath.Join(root, "config", "b.cfg"), "")
			listed, err := modelInputs(root, false)
			if err != nil {
				t.Fatal(err)
			}
			if (listed.unpinned == "") != tc.pinned {
				t.Fatalf("unpinned %q, want pinned %v", listed.unpinned, tc.pinned)
			}
			for _, applied := range []string{"config/a.cfg", "config/b.cfg"} {
				if slices.Contains(listed.inputs, applied) != (applied == tc.input) {
					t.Fatalf("inputs %v, want only %q of the applied scripts", listed.inputs, tc.input)
				}
			}
		})
	}
}
