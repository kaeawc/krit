package firchecks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
)

func writeRStubFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rStubFixture writes a two-module Android checkout that was never built: :app
// depends on :lib, and the model lists R jars that do not exist. It returns the
// model directory and the app's Titles.kt, which uses its own R and :lib's;
// Merged.kt beside it reads :lib's resource through the app's R.
func rStubFixture(t *testing.T, root string) (string, string) {
	t.Helper()
	var projects []any
	for _, m := range []struct{ name, namespace, str, dep string }{
		{"app", "com.example.app", "app_title", ":lib"},
		{"lib", "com.example.lib", "lib_title", ""},
	} {
		dir := filepath.Join(root, m.name)
		writeRStubFixture(t, filepath.Join(dir, "build.gradle.kts"), "android {\n    namespace = \""+m.namespace+"\"\n}\n")
		writeRStubFixture(t, filepath.Join(dir, "src", "main", "res", "values", "strings.xml"),
			`<resources><string name="`+m.str+`">x</string></resources>`)
		deps := []string{}
		if m.dep != "" {
			deps = append(deps, m.dep)
		}
		projects = append(projects, map[string]any{
			"path": ":" + m.name, "dir": dir,
			"sourceSets": []any{map[string]any{
				"name": "debug", "kind": "main", "variant": "debug",
				"sourceDirs":         []string{filepath.Join(dir, "src", "main", "kotlin")},
				"generatedClasspath": []string{filepath.Join(dir, "build", "intermediates", "compile_r_class_jar", "debug", "generateDebugRFile", "R.jar")},
				"projectDeps":        deps,
			}},
		})
	}
	writeRStubFixture(t, filepath.Join(root, "lib", "src", "main", "kotlin", "com", "example", "lib", "Lib.kt"),
		"package com.example.lib\n\nfun libTitle(): Int = R.string.lib_title\n")
	probe := filepath.Join(root, "app", "src", "main", "kotlin", "com", "example", "app", "Titles.kt")
	writeRStubFixture(t, probe, "package com.example.app\n\n"+
		"fun ownTitle(): Int = R.string.app_title\n"+
		"fun depTitle(): Int = com.example.lib.R.string.lib_title\n")
	// Resolves only when R classes are transitive (android.nonTransitiveRClass=false).
	writeRStubFixture(t, filepath.Join(root, "app", "src", "main", "kotlin", "com", "example", "app", "Merged.kt"),
		"package com.example.app\n\nfun mergedDepTitle(): Int = R.string.lib_title\n")
	body, err := json.Marshal(map[string]any{"schema": 2, "projects": projects})
	if err != nil {
		t.Fatal(err)
	}
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	writeRStubFixture(t, filepath.Join(modelDir, "model.json"), string(body))
	return modelDir, probe
}

// probeVerdicts runs one real krit-fir check of files over sourceDirs and
// returns the reason krit-fir gated each file, by base name; a FIR-checked
// file is absent.
func probeVerdicts(t *testing.T, firJar string, sourceDirs []string, files ...string) map[string]string {
	t.Helper()
	resp, err := InvokeOneShot(firJar, files, sourceDirs, nil, nil, nil, FileFacts{}, false)
	if err != nil {
		t.Fatalf("fir check: %v", err)
	}
	out := map[string]string{}
	for path, reason := range resp.ErrorFiles {
		out[filepath.Base(path)] = reason
	}
	return out
}

func rStubFIRJar(t *testing.T) string {
	t.Helper()
	firJar := os.Getenv("KRIT_FIR_JAR")
	if _, err := os.Stat(firJar); firJar == "" || err != nil {
		firJar, _ = filepath.Abs("../../tools/krit-fir/build/libs/krit-fir.jar")
		if _, err := os.Stat(firJar); err != nil {
			t.Skip("krit-fir.jar not found (set KRIT_FIR_JAR or build tools/krit-fir :shadowJar)")
		}
	}
	if _, err := oracle.JavaPath(); err != nil {
		t.Skipf("java not found: %v", err)
	}
	return firJar
}

// On an unbuilt checkout the model's R jars are missing. Without the stubs
// AddRStubs synthesizes (#2131), every R reference is unresolved, which gates
// the file; with them it compiles cleanly against its own R and :lib's R. The
// source roots are the ones the FIR scan sends (CompileSourceDirs, which holds
// the generated roots). R classes are non-transitive by default, as in AGP 8,
// so :lib's resource stays unresolved through the app's R.
func TestIntegration_RStubsResolveRWithoutRJars(t *testing.T) {
	firJar := rStubFIRJar(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	modelDir, probe := rStubFixture(t, root)
	merged := filepath.Join(filepath.Dir(probe), "Merged.kt")
	model, warnings, err := gradlemodel.Load(modelDir)
	if err != nil || len(warnings) > 0 {
		t.Fatalf("Load: %v %v", err, warnings)
	}
	appSources := filepath.Join(root, "app", "src", "main", "kotlin")
	withoutStubs := model.CompileSourceDirs([]string{appSources})
	if notes := model.AddRStubs(modelDir, []string{appSources}); len(notes.Warnings) > 0 {
		t.Fatalf("AddRStubs: %+v", notes)
	}
	if len(model.RStubs) != 2 {
		t.Fatalf("RStubs = %+v, want :app and :lib", model.RStubs)
	}
	withStubs := model.CompileSourceDirs([]string{appSources})
	for _, stub := range model.RStubs {
		if !slices.Contains(withStubs, stub.Dir) {
			t.Fatalf("compile source dirs %v lack %s's stub", withStubs, stub.Project)
		}
	}

	before := probeVerdicts(t, firJar, withoutStubs, probe)
	if !strings.Contains(before["Titles.kt"], "Unresolved reference") {
		t.Fatalf("without stubs the probe must be gated on R, got %q", before["Titles.kt"])
	}
	t.Logf("without stubs: gated: %s", before["Titles.kt"])
	after := probeVerdicts(t, firJar, withStubs, probe, merged)
	if reason, gated := after["Titles.kt"]; gated {
		t.Fatalf("with stubs the probe must be FIR-checked, got gated: %s", reason)
	}
	if !strings.Contains(after["Merged.kt"], "Unresolved reference") {
		t.Fatalf("non-transitive R: app.R.string.lib_title must stay unresolved, got %q", after["Merged.kt"])
	}
	t.Logf("with stubs: Titles.kt FIR-checked; Merged.kt gated: %s", after["Merged.kt"])
}

// With android.nonTransitiveRClass=false the app's stub carries :lib's
// resources, so app.R.string.lib_title resolves too.
func TestIntegration_RStubsMergeTransitiveR(t *testing.T) {
	firJar := rStubFIRJar(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	writeRStubFixture(t, filepath.Join(root, "gradle.properties"), "android.nonTransitiveRClass=false\n")
	modelDir, probe := rStubFixture(t, root)
	merged := filepath.Join(filepath.Dir(probe), "Merged.kt")
	model, _, err := gradlemodel.Load(modelDir)
	if err != nil {
		t.Fatal(err)
	}
	model.AddRStubs(modelDir, nil)
	dirs := model.CompileSourceDirs([]string{filepath.Join(root, "app", "src", "main", "kotlin")})
	if got := probeVerdicts(t, firJar, dirs, probe, merged); len(got) != 0 {
		t.Fatalf("transitive R: every file must be FIR-checked, got gated: %v", got)
	}
}
