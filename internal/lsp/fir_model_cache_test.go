package lsp

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// editAppSourceSet rewrites the app source set of the Gradle model
// writeTwoModuleModel wrote under root.
func editAppSourceSet(t *testing.T, root string, edit func(app map[string]any)) {
	t.Helper()
	model := filepath.Join(root, ".krit", "gradle-model", "model.json")
	data, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	edit(file["projects"].([]any)[0].(map[string]any)["sourceSets"].([]any)[0].(map[string]any))
	if data, err = json.Marshal(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, data, 0o644); err != nil {
		t.Fatal(err)
	}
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
	cache.testLoads = func(string) { loads++ }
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
	editAppSourceSet(t, root, func(app map[string]any) {
		app["generatedClasspath"] = []string{filepath.Join(root, "app", "build", "R", "R.jar")}
	})
	cache := newFIRModelCache()
	loads := 0
	cache.testLoads = func(string) { loads++ }
	for range 2 {
		if _, err := cache.load(appFile, config.NewConfig(), false, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 2 {
		t.Fatalf("%d context loads, want 2 (no caching while an R jar is missing)", loads)
	}
}

// A generated root a build creates after the first load reaches the next
// FIR pass.
func TestFIRModelCacheReloadsWhenAGeneratedRootAppears(t *testing.T) {
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	writeTwoModuleModel(t, root, appFile, "gradle-model")
	generated := filepath.Join(root, "app", "build", "generated", "ksp", "main", "kotlin")
	editAppSourceSet(t, root, func(app map[string]any) { app["generatedSourceDirs"] = []string{generated} })
	cache := newFIRModelCache()
	loads := 0
	cache.testLoads = func(string) { loads++ }
	cfg := config.NewConfig()
	roots := func() []string {
		t.Helper()
		m, err := cache.load(appFile, cfg, false, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return m.SourceDirs
	}
	if dirs := roots(); slices.Contains(dirs, generated) {
		t.Fatalf("before the build, roots = %v include %s", dirs, generated)
	}
	roots()
	if loads != 1 {
		t.Fatalf("%d context loads before the build, want 1", loads)
	}
	if err := os.MkdirAll(generated, 0o755); err != nil {
		t.Fatal(err)
	}
	if dirs := roots(); !slices.Contains(dirs, generated) {
		t.Fatalf("after the build, roots = %v, want %s", dirs, generated)
	}
	if loads != 2 {
		t.Fatalf("%d context loads after the build, want 2", loads)
	}
}

func writeSrcjar(t *testing.T, path, body string, mtime time.Time) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create("gen/Gen.kt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// A rebuilt srcjar reloads the context, which unpacks the new archive.
func TestFIRModelCacheReloadsWhenASrcjarIsRebuilt(t *testing.T) {
	t.Setenv("KRIT_HOME", t.TempDir())
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	writeTwoModuleModel(t, root, appFile, "gradle-model")
	jar := filepath.Join(root, "app", "build", "gen.srcjar")
	writeSrcjar(t, jar, "package gen\nclass Gen\n", time.Unix(1_700_000_000, 0))
	editAppSourceSet(t, root, func(app map[string]any) { app["generatedSourceJars"] = []string{jar} })
	cache := newFIRModelCache()
	loads := 0
	cache.testLoads = func(string) { loads++ }
	cfg := config.NewConfig()
	generated := func() []string {
		t.Helper()
		m, err := cache.load(appFile, cfg, false, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return m.GeneratedSourceDirs
	}
	before := generated()
	generated()
	if loads != 1 || len(before) != 1 {
		t.Fatalf("%d context loads, generated roots %v; want 1 load and 1 root", loads, before)
	}
	writeSrcjar(t, jar, "package gen\nclass Gen\nclass More\n", time.Unix(1_700_000_100, 0))
	after := generated()
	if loads != 2 {
		t.Fatalf("%d context loads after the rebuild, want 2", loads)
	}
	if len(after) != 1 || after[0] == before[0] {
		t.Fatalf("generated roots after the rebuild = %v, want one root other than %v", after, before)
	}
}

// A newer key for the same source sets replaces the old context, and the
// contexts of one model are capped.
func TestFIRModelCacheEvictsSupersededAndOldestContexts(t *testing.T) {
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	writeTwoModuleModel(t, root, appFile, "gradle-model")
	cache := newFIRModelCache()
	contexts := func() int {
		t.Helper()
		cache.mu.Lock()
		defer cache.mu.Unlock()
		n := 0
		for _, entry := range cache.entries {
			n += len(entry.contexts)
		}
		return n
	}
	for range 3 {
		if _, err := cache.load(appFile, config.NewConfig(), false, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if n := contexts(); n != 1 {
		t.Fatalf("%d contexts after three krit.yml reloads, want 1", n)
	}

	entry := &firModelEntry{contexts: map[string]*firModelSlot{}}
	for i := range maxFIRModelContexts + 3 {
		entry.tick++
		entry.contexts[fmt.Sprint(i)] = &firModelSlot{used: entry.tick}
		evictOldestLocked(entry)
	}
	if len(entry.contexts) != maxFIRModelContexts {
		t.Fatalf("%d contexts, want %d", len(entry.contexts), maxFIRModelContexts)
	}
	for i := range 3 {
		if entry.contexts[fmt.Sprint(i)] != nil {
			t.Fatalf("context %d, the least recently used, was kept", i)
		}
	}
}

// Concurrent loads of one context share a single load, and a slow load does
// not block another source set's load.
func TestFIRModelCacheLoadsOutsideTheLock(t *testing.T) {
	root := t.TempDir()
	appFile := filepath.Join(root, "app", "src", "main", "kotlin", "App.kt")
	otherFile, _, _ := writeTwoModuleModel(t, root, appFile, "gradle-model")
	cache := newFIRModelCache()
	release := make(chan struct{})
	appStarted := make(chan struct{})
	var appLoads atomic.Int32
	cache.testLoads = func(path string) {
		if path == appFile {
			if appLoads.Add(1) == 1 {
				close(appStarted)
			}
			<-release
		}
	}
	cfg := config.NewConfig()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			if _, err := cache.load(appFile, cfg, false, io.Discard); err != nil {
				errs <- err
			}
		})
	}
	<-appStarted
	if _, err := cache.load(otherFile, cfg, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if n := appLoads.Load(); n != 1 {
		t.Fatalf("%d loads of the app context, want 1", n)
	}
}
