package module

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStandardProjectDeps(t *testing.T) {
	content := `
dependencies {
  implementation(project(":core-util"))
  api(project(":lib"))
  testImplementation(project(":test-utils"))
  compileOnly(project(":annotations"))
}
`
	graph := NewModuleGraph("/tmp")
	deps := parseDeps(content, graph, "")
	if len(deps) != 4 {
		t.Fatalf("expected 4 deps, got %d: %v", len(deps), deps)
	}

	expected := map[string]string{
		":core-util":   "implementation",
		":lib":         "api",
		":test-utils":  "testImplementation",
		":annotations": "compileOnly",
	}
	for _, d := range deps {
		if want, ok := expected[d.ModulePath]; ok {
			if d.Configuration != want {
				t.Errorf("dep %s: config = %q, want %q", d.ModulePath, d.Configuration, want)
			}
		} else {
			t.Errorf("unexpected dep: %s (%s)", d.ModulePath, d.Configuration)
		}
	}
}

func TestParseFlavorQualifiedDeps(t *testing.T) {
	content := `
dependencies {
  "playImplementation"(project(":billing"))
  "nightlyImplementation"(project(":billing"))
  "spinnerImplementation"(project(":spinner"))
}
`
	graph := NewModuleGraph("/tmp")
	deps := parseDeps(content, graph, "")
	if len(deps) != 3 {
		t.Fatalf("expected 3 deps, got %d: %v", len(deps), deps)
	}

	foundPlay := false
	foundNightly := false
	for _, d := range deps {
		if d.Configuration == "playImplementation" && d.ModulePath == ":billing" {
			foundPlay = true
		}
		if d.Configuration == "nightlyImplementation" && d.ModulePath == ":billing" {
			foundNightly = true
		}
	}
	if !foundPlay {
		t.Error("missing playImplementation(:billing)")
	}
	if !foundNightly {
		t.Error("missing nightlyImplementation(:billing)")
	}
}

func TestParseTypesafeAccessorDeps(t *testing.T) {
	content := `
dependencies {
  api(projects.circuitRuntime)
  api(projects.backstack)
  implementation(projects.internalTestUtils)
}
`
	graph := NewModuleGraph("/tmp")
	// Register known modules so lookup works.
	graph.Modules[":circuit-runtime"] = &Module{Path: ":circuit-runtime"}
	graph.Modules[":backstack"] = &Module{Path: ":backstack"}
	graph.Modules[":internal-test-utils"] = &Module{Path: ":internal-test-utils"}

	deps := parseDeps(content, graph, "")
	if len(deps) != 3 {
		t.Fatalf("expected 3 deps, got %d: %v", len(deps), deps)
	}

	found := make(map[string]bool)
	for _, d := range deps {
		found[d.ModulePath] = true
	}
	for _, want := range []string{":circuit-runtime", ":backstack", ":internal-test-utils"} {
		if !found[want] {
			t.Errorf("missing dep %s", want)
		}
	}
}

func TestParseTypesafeNestedAccessorDeps(t *testing.T) {
	content := `
dependencies {
  implementation(projects.samples.star.benchmark)
}
`
	graph := NewModuleGraph("/tmp")
	graph.Modules[":samples:star:benchmark"] = &Module{Path: ":samples:star:benchmark"}

	deps := parseDeps(content, graph, "")
	if len(deps) != 1 {
		t.Fatalf("expected 1 dep, got %d: %v", len(deps), deps)
	}
	if deps[0].ModulePath != ":samples:star:benchmark" {
		t.Errorf("expected :samples:star:benchmark, got %q", deps[0].ModulePath)
	}
}

func TestParseTestFixturesDep(t *testing.T) {
	content := `
dependencies {
  testImplementation(testFixtures(project(":messaging-service")))
}
`
	graph := NewModuleGraph("/tmp")
	deps := parseDeps(content, graph, "")
	if len(deps) != 1 {
		t.Fatalf("expected 1 dep, got %d: %v", len(deps), deps)
	}
	if deps[0].ModulePath != ":messaging-service" {
		t.Errorf("expected :messaging-service, got %q", deps[0].ModulePath)
	}
	if deps[0].Configuration != "testImplementation" {
		t.Errorf("expected testImplementation, got %q", deps[0].Configuration)
	}
}

func TestDetectMavenPublish(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{"kts id", `id("maven-publish")`, true},
		{"alias", `alias(libs.plugins.mavenPublish)`, true},
		{"groovy apply", `apply plugin: "maven-publish"`, true},
		{"no publish", `id("kotlin-android")`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := detectMavenPublish(tt.content)
			if got != tt.want {
				t.Errorf("detectMavenPublish = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestConsumersReverseIndex(t *testing.T) {
	graph := NewModuleGraph("/tmp")
	graph.Modules[":app"] = &Module{Path: ":app", Dir: "/tmp/app"}
	graph.Modules[":lib"] = &Module{Path: ":lib", Dir: "/tmp/lib"}
	graph.Modules[":core"] = &Module{Path: ":core", Dir: "/tmp/core"}

	// Create build files.
	appDir := filepath.Join(t.TempDir(), "app")
	libDir := filepath.Join(t.TempDir(), "lib")
	os.MkdirAll(appDir, 0755)
	os.MkdirAll(libDir, 0755)

	graph.Modules[":app"].Dir = appDir
	graph.Modules[":lib"].Dir = libDir
	graph.Modules[":core"].Dir = t.TempDir() // no build file

	os.WriteFile(filepath.Join(appDir, "build.gradle.kts"), []byte(`
dependencies {
  implementation(project(":lib"))
  implementation(project(":core"))
}
`), 0644)

	os.WriteFile(filepath.Join(libDir, "build.gradle.kts"), []byte(`
dependencies {
  api(project(":core"))
}
`), 0644)

	err := ParseAllDependencies(graph)
	if err != nil {
		t.Fatalf("ParseAllDependencies: %v", err)
	}

	// :core is consumed by :app and :lib.
	consumers := graph.Consumers[":core"]
	if len(consumers) != 2 {
		t.Fatalf("expected 2 consumers of :core, got %d: %v", len(consumers), consumers)
	}

	// :lib is consumed by :app.
	consumers = graph.Consumers[":lib"]
	if len(consumers) != 1 {
		t.Fatalf("expected 1 consumer of :lib, got %d", len(consumers))
	}
	if consumers[0] != ":app" {
		t.Errorf("expected :app as consumer of :lib, got %q", consumers[0])
	}

	// A second phase reading the same graph parses nothing again (#2229).
	if err := ParseAllDependencies(graph); err != nil {
		t.Fatalf("second ParseAllDependencies: %v", err)
	}
	if got := graph.Consumers[":core"]; len(got) != 2 {
		t.Fatalf("second parse changed the consumers of :core to %v", got)
	}
	if got := graph.Modules[":app"].Dependencies; len(got) != 2 {
		t.Fatalf("second parse changed the dependencies of :app to %v", got)
	}
}

func TestParseAllDependencies_UnreadableBuildFileDoesNotStopOthers(t *testing.T) {
	root := t.TempDir()
	graph := NewModuleGraph(root)
	for _, name := range []string{"a", "b", "c"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		graph.Modules[":"+name] = &Module{Path: ":" + name, Dir: dir}
	}
	// A directory named like the build file makes ReadFile fail with a non-NotExist error.
	if err := os.Mkdir(filepath.Join(root, "b", "build.gradle.kts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "c"} {
		body := "dependencies {\n  implementation(project(\":b\"))\n}\n"
		if err := os.WriteFile(filepath.Join(root, name, "build.gradle.kts"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	err := ParseAllDependencies(graph)
	if err == nil || !strings.Contains(err.Error(), "module :b") {
		t.Fatalf("expected error naming :b, got %v", err)
	}
	if got := graph.Consumers[":b"]; len(got) != 2 || got[0] != ":a" || got[1] != ":c" {
		t.Fatalf("consumers of :b = %v, want [:a :c]", got)
	}
}

// Dependencies of test configurations and of test source-set blocks are
// marked Test, so a module that tests against a consumer of itself is not
// reported as a cycle (ktor's engines and their shared client tests,
// element-x's :test fixture modules).
func TestParseDepsMarksTestScope(t *testing.T) {
	content := `
kotlin {
    sourceSets {
        commonMain.dependencies {
            api(projects.ktorClientCore)
        }
        commonTest.dependencies {
            implementation(projects.ktorClientTests)
        }
        val jvmTest by getting {
            dependencies {
                implementation(project(":ktor-test-base"))
            }
        }
    }
}
dependencies {
    implementation(project(":lib"))
    testImplementation(project(":fixtures"))
    androidTestImplementation(project(":android-fixtures"))
    if (latest) {
        implementation(project(":latest-only"))
    }
}
tasks.withType<Test> {
}
`
	got := map[string]bool{}
	for _, d := range parseDeps(content, NewModuleGraph("/r"), "") {
		got[d.ModulePath] = d.Test
	}
	want := map[string]bool{
		":ktor-client-core":  false,
		":ktor-client-tests": true,
		":ktor-test-base":    true,
		":lib":               false,
		":fixtures":          true,
		":android-fixtures":  true,
		":latest-only":       false,
	}
	for path, test := range want {
		if g, ok := got[path]; !ok || g != test {
			t.Errorf("%s: Test = %v (found %v), want %v", path, g, ok, test)
		}
	}
}

func TestFindCyclesIgnoresTestDependencies(t *testing.T) {
	g := NewModuleGraph("/r")
	g.Modules[":a"] = &Module{Path: ":a", Dependencies: []Dependency{{ModulePath: ":b", Configuration: "testImplementation", Test: true}}}
	g.Modules[":b"] = &Module{Path: ":b", Dependencies: []Dependency{{ModulePath: ":a", Configuration: "implementation"}}}
	if cycles := g.FindCycles(); len(cycles) != 0 {
		t.Errorf("cycles = %v, want none through a test dependency", cycles)
	}
	g.Modules[":a"].Dependencies[0].Test = false
	if cycles := g.FindCycles(); len(cycles) != 1 {
		t.Errorf("cycles = %v, want the :a/:b cycle", cycles)
	}
}

// Groovy calls without parentheses, named path arguments and platform()
// wrappers are project dependencies; commented-out declarations are not.
func TestParseDepsGroovyNamedAndCommented(t *testing.T) {
	content := `
dependencies {
    implementation project(':groovy-bare')
    implementation project(path: ':groovy-path', configuration: 'default')
    implementation(project(path = ":kts-path"))
    api platform(project(':bom'))
    implementation projects.groovyAccessor
    "freeImplementation" project(':flavor')
    // implementation(project(":line-comment"))
    /* implementation project(':block-comment') */
    implementation(project(":kept")) // trailing comment with project(":trailing")
}
tasks.named("check") { dependsOn(project(":task-owner").tasks.named("test")) }
`
	got := map[string]string{}
	for _, d := range parseDeps(content, NewModuleGraph("/tmp"), "") {
		got[d.ModulePath] = d.Configuration
	}
	want := map[string]string{
		":groovy-bare":     "implementation",
		":groovy-path":     "implementation",
		":kts-path":        "implementation",
		":bom":             "api",
		":groovy-accessor": "implementation",
		":flavor":          "freeImplementation",
		":kept":            "implementation",
	}
	if len(got) != len(want) {
		t.Fatalf("deps = %v, want %v", got, want)
	}
	for path, config := range want {
		if got[path] != config {
			t.Errorf("%s: configuration = %q, want %q (deps %v)", path, got[path], config, got)
		}
	}
}

// A type-safe accessor names a module whose directory uses underscores or
// camel case as well as one that uses dashes.
func TestParseDepsAccessorResolvesSpelling(t *testing.T) {
	graph := NewModuleGraph("/tmp")
	graph.Modules[":feature_notes"] = &Module{Path: ":feature_notes"}
	graph.Modules[":core:dataStore"] = &Module{Path: ":core:dataStore"}
	graph.Modules[":ui-kit"] = &Module{Path: ":ui-kit"}
	content := "dependencies {\n    implementation(projects.featureNotes)\n    api(projects.core.dataStore)\n    api(projects.uiKit)\n    api(projects.missingModule)\n}\n"
	var got []string
	for _, d := range parseDeps(content, graph, "") {
		got = append(got, d.ModulePath)
	}
	if want := ":feature_notes,:core:dataStore,:ui-kit,:missing-module"; strings.Join(got, ",") != want {
		t.Fatalf("deps = %v, want %s", got, want)
	}
}

// A flavor whose name merely contains "test" is not a test configuration, and add() declares a dependency whose
// configuration is a string argument (#1827).
func TestParseDepsTestWordsAndAdd(t *testing.T) {
	content := `
dependencies {
    "latestImplementation"(project(":latest-flavor"))
    "contestApi"(project(":contest"))
    "releaseTestImplementation"(project(":release-test"))
    "testFixturesApi"(project(":fixtures"))
    add("implementation", project(":core:ui"))
    add('debugApi', project(path = ':debug-lib'))
    add("testImplementation", project(":added-test"))
}
`
	got := map[string]Dependency{}
	for _, d := range parseDeps(content, NewModuleGraph("/r"), "") {
		got[d.ModulePath] = d
	}
	want := map[string]struct {
		config string
		test   bool
	}{
		":latest-flavor": {"latestImplementation", false},
		":contest":       {"contestApi", false},
		":release-test":  {"releaseTestImplementation", true},
		":fixtures":      {"testFixturesApi", true},
		":core:ui":       {"implementation", false},
		":debug-lib":     {"debugApi", false},
		":added-test":    {"testImplementation", true},
	}
	for path, w := range want {
		d, ok := got[path]
		if !ok || d.Configuration != w.config || d.Test != w.test {
			t.Errorf("%s: got %+v (found %v), want configuration %s test %v", path, d, ok, w.config, w.test)
		}
	}
}
