package lsp

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/firchecks"
)

// writeTwoModuleModel writes a model of the test server's app module and an
// "other" module, each with its own jar, in the Gradle or Bazel shape.
// extraAppClasspath adds entries to the app source set's classpath.
func writeTwoModuleModel(t *testing.T, root, appFile, modelName string, extraAppClasspath ...string) (otherFile, appJar, otherJar string) {
	t.Helper()
	otherFile = filepath.Join(root, "other", "src", "main", "kotlin", "Other.kt")
	appJar = filepath.Join(root, "jars", "app-only.jar")
	otherJar = filepath.Join(root, "jars", "other-only.jar")
	marker, appPath, otherPath := "settings.gradle.kts", ":app", ":other"
	if modelName == "bazel-model" {
		marker, appPath, otherPath = "MODULE.bazel", "//app:app", "//other:other"
	}
	set := func(file string, classpath ...string) map[string]any {
		s := map[string]any{
			"name": "main", "kind": "main", "platform": "jvm",
			"sourceDirs": []string{filepath.Dir(file)}, "classpath": classpath,
		}
		if modelName == "bazel-model" {
			s["sourceFiles"] = []string{file}
		}
		return s
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{
		{"path": appPath, "dir": filepath.Join(root, "app"), "sourceSets": []map[string]any{set(appFile, append([]string{appJar}, extraAppClasspath...)...)}},
		{"path": otherPath, "dir": filepath.Join(root, "other"), "sourceSets": []map[string]any{set(otherFile, otherJar)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The server test's open file already exists; keep its text.
	if _, err := os.Stat(appFile); err != nil {
		if err := os.MkdirAll(filepath.Dir(appFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(appFile, []byte("package app\nclass App\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		otherFile:                   "package other\nclass Other\n",
		appJar:                      "",
		otherJar:                    "",
		filepath.Join(root, marker): "",
		filepath.Join(root, ".krit", modelName, "model.json"): string(model),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return otherFile, appJar, otherJar
}

// The FIR check of an open file compiles against its own source set's
// classpath, not the other module's (#2313).
func TestFIRPassUsesTheDocumentSourceSetClasspath(t *testing.T) {
	for _, modelName := range []string{"gradle-model", "bazel-model"} {
		t.Run(modelName, func(t *testing.T) {
			ts := newFIRTestServer(t, firModeOn, firchecks.NewFakeFirChecker())
			_, appJar, otherJar := writeTwoModuleModel(t, ts.root, ts.path, modelName)
			var mu sync.Mutex
			var classpaths [][]string
			ts.s.fir.testPassHook = func(opts *firchecks.PassOptions) {
				mu.Lock()
				defer mu.Unlock()
				classpaths = append(classpaths, slices.Clone(opts.Classpath))
			}
			ts.open(t)
			ts.waitPublishes(t, 2)
			mu.Lock()
			defer mu.Unlock()
			if len(classpaths) == 0 {
				t.Fatal("no FIR pass started")
			}
			if cp := classpaths[0]; !slices.Contains(cp, appJar) || slices.Contains(cp, otherJar) {
				t.Fatalf("pass classpath = %v, want %s and not %s", cp, appJar, otherJar)
			}
		})
	}
}

func TestFIRModelCacheLoadsEachSourceSetOnceUntilTheModelChanges(t *testing.T) {
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	appTwo := filepath.Join(filepath.Dir(appFile), "AppTwo.kt")
	loose := filepath.Join(root, "scripts", "Loose.kt")
	otherFile, appJar, otherJar := writeTwoModuleModel(t, root, appFile, "gradle-model")
	// Open documents exist on disk; the source-set match resolves their symlinks.
	for _, path := range []string{appTwo, loose} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fun f() = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cache := newFIRModelCache()
	loads := 0
	cache.testLoads = func() { loads++ }
	cfg := config.NewConfig()
	load := func(path string) []string {
		t.Helper()
		m, err := cache.load(path, cfg, false, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return m.Classpath
	}
	expect := func(step string, want int) {
		t.Helper()
		if loads != want {
			t.Fatalf("%s: %d context loads, want %d", step, loads, want)
		}
	}

	if cp := load(appFile); !slices.Contains(cp, appJar) || slices.Contains(cp, otherJar) {
		t.Fatalf("app classpath = %v", cp)
	}
	load(appTwo)
	expect("a second file of the same source set", 1)
	if cp := load(otherFile); !slices.Contains(cp, otherJar) || slices.Contains(cp, appJar) {
		t.Fatalf("other classpath = %v", cp)
	}
	expect("another source set", 2)
	load(loose)
	load(loose)
	expect("a file in no source set, loaded each time", 4)

	// A re-export of the model reloads the context.
	extra := filepath.Join(root, "jars", "extra.jar")
	if err := os.WriteFile(extra, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	writeTwoModuleModel(t, root, appFile, "gradle-model", extra)
	if cp := load(appFile); !slices.Contains(cp, extra) {
		t.Fatalf("after the model changed, app classpath = %v, want %s", cp, extra)
	}
	expect("after the model changed", 5)

	// A jar a build writes later reloads the context.
	built := filepath.Join(root, "jars", "built-later.jar")
	writeTwoModuleModel(t, root, appFile, "gradle-model", built)
	load(appFile)
	load(appFile)
	expect("a missing jar", 6)
	if err := os.WriteFile(built, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if cp := load(appFile); !slices.Contains(cp, built) {
		t.Fatalf("after the jar was built, app classpath = %v, want %s", cp, built)
	}
	expect("after the jar was built", 7)
}

// A context that synthesizes R stubs reads res/ each time, so it is not cached.
func TestFIRModelCacheSkipsContextsWithMissingRJar(t *testing.T) {
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	writeTwoModuleModel(t, root, appFile, "gradle-model")
	model := filepath.Join(root, ".krit", "gradle-model", "model.json")
	data, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	app := file["projects"].([]any)[0].(map[string]any)["sourceSets"].([]any)[0].(map[string]any)
	app["generatedClasspath"] = []string{filepath.Join(root, "app", "build", "R", "R.jar")}
	if data, err = json.Marshal(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cache := newFIRModelCache()
	loads := 0
	cache.testLoads = func() { loads++ }
	for range 2 {
		if _, err := cache.load(appFile, config.NewConfig(), false, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 2 {
		t.Fatalf("%d context loads, want 2 (no caching while an R jar is missing)", loads)
	}
}
