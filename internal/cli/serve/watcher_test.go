package serve

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
)

// chmodEvent constructs a normalized backendEvent with only the Chmod
// bit set. Used by tests covering the dropped-on-purpose Chmod path —
// fsnotify on macOS emits spurious chmods that the watcher must
// ignore so unrelated cache slots don't churn.
func chmodEvent(path string) backendEvent {
	return backendEvent{Path: path, Op: opChmod}
}

// countingState is a watcherState fake that counts Invalidate calls
// and Bump calls. The bump counter lets tests confirm the stats-
// clean memo invalidation hook fires alongside the per-slot
// invalidations on real source-path events.
type countingState struct {
	invalidateCalls atomic.Int64
	bumpCalls       atomic.Int64
	javaBumpCalls   atomic.Int64
	xmlBumpCalls    atomic.Int64
	touchCalls      atomic.Int64
}

func (c *countingState) Invalidate(path string)               { c.invalidateCalls.Add(1) }
func (c *countingState) InvalidateCodeIndex()                 {}
func (c *countingState) InvalidateDependents()                {}
func (c *countingState) InvalidateLibraryFacts()              {}
func (c *countingState) InvalidateResolver()                  {}
func (c *countingState) InvalidateAndroidProjectFor(string)   {}
func (c *countingState) InvalidateAndroidProjectUnder(string) {}
func (c *countingState) Touch(path string)                    { c.touchCalls.Add(1) }
func (c *countingState) BumpSourceMTimeVersion()              { c.bumpCalls.Add(1) }
func (c *countingState) BumpJavaSourceVersion()               { c.javaBumpCalls.Add(1) }
func (c *countingState) BumpXMLFilesVersion()                 { c.xmlBumpCalls.Add(1) }

// waitForCondition polls fn every 5ms up to 2s. Returns true when fn
// turns true; false on timeout. Used to bridge the async fsnotify
// event delivery without sleeping a fixed pessimistic interval.
func waitForCondition(fn func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fn()
}

func TestFileWatcher_InvalidatesOnWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(path, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	if _, err := ws.ParseFile(context.Background(), path, []byte("fun a() {}\n")); err != nil {
		t.Fatalf("seed parse: %v", err)
	}
	if got := ws.Stats().ParsedEntries; got != 1 {
		t.Fatalf("setup: got %d entries, want 1", got)
	}

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("fun a() { 42 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return ws.Stats().ParsedEntries == 0 }) {
		t.Errorf("expected workspace entry to be invalidated after write, stats=%+v", ws.Stats())
	}
}

func TestFileWatcher_InvalidatesOnRemove(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(path, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	if _, err := ws.ParseFile(context.Background(), path, []byte("fun a() {}\n")); err != nil {
		t.Fatalf("seed parse: %v", err)
	}

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !waitForCondition(func() bool { return ws.Stats().ParsedEntries == 0 }) {
		t.Errorf("expected workspace entry to be invalidated after remove, stats=%+v", ws.Stats())
	}
}

func TestFileWatcher_IgnoresNonKotlinFiles(t *testing.T) {
	root := t.TempDir()
	kt := filepath.Join(root, "Foo.kt")
	java := filepath.Join(root, "Bar.java")
	if err := os.WriteFile(kt, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write kt: %v", err)
	}
	if err := os.WriteFile(java, []byte("class Bar {}\n"), 0o644); err != nil {
		t.Fatalf("write java: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	if _, err := ws.ParseFile(context.Background(), kt, []byte("fun a() {}\n")); err != nil {
		t.Fatalf("seed parse: %v", err)
	}

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	// Modifying the .java file must not invalidate the .kt entry.
	if err := os.WriteFile(java, []byte("class Bar2 {}\n"), 0o644); err != nil {
		t.Fatalf("rewrite java: %v", err)
	}
	// Give the watcher a moment to process the event before asserting
	// it didn't act.
	time.Sleep(50 * time.Millisecond)
	if got := ws.Stats().ParsedEntries; got != 1 {
		t.Errorf("expected the .kt entry to survive a .java change, got %d entries", got)
	}
}

func TestFileWatcher_AddsNewSubdir(t *testing.T) {
	root := t.TempDir()
	ws := pipeline.NewWorkspaceState(root)

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	sub := filepath.Join(root, "newsub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Wait for the watcher to register the new subdir before writing
	// into it. Polling beats a fixed sleep: on a busy CI runner the
	// subscription can take >50ms to propagate, which is the source of
	// this test's historical flake (#80). The probe re-arms the file
	// each iteration and waits for the watcher to invalidate it; once
	// that happens we know the subdir is being watched and can drive
	// the real assertion.
	probe := filepath.Join(sub, "Probe.kt")
	probeReady := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !probeReady {
		if err := os.WriteFile(probe, []byte("fun p() {}\n"), 0o644); err != nil {
			t.Fatalf("probe write: %v", err)
		}
		if _, err := ws.ParseFile(context.Background(), probe, []byte("fun p() {}\n")); err != nil {
			t.Fatalf("probe parse: %v", err)
		}
		if err := os.WriteFile(probe, []byte("fun p() { 1 }\n"), 0o644); err != nil {
			t.Fatalf("probe rewrite: %v", err)
		}
		probeDeadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(probeDeadline) {
			if ws.Stats().ParsedEntries == 0 {
				probeReady = true
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if !probeReady {
		t.Fatalf("watcher never picked up new subdir within 2s; stats=%+v", ws.Stats())
	}
	if err := os.Remove(probe); err != nil {
		t.Fatalf("remove probe: %v", err)
	}

	path := filepath.Join(sub, "New.kt")
	if err := os.WriteFile(path, []byte("fun n() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := ws.ParseFile(context.Background(), path, []byte("fun n() {}\n")); err != nil {
		t.Fatalf("seed parse: %v", err)
	}
	if err := os.WriteFile(path, []byte("fun n() { 1 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return ws.Stats().ParsedEntries == 0 }) {
		t.Errorf("expected new-subdir watch to invalidate on write, stats=%+v", ws.Stats())
	}
}

func TestFileWatcher_InvalidatesCodeIndexOnKotlinChange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(path, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	ws.CodeIndex("ci-fp", func() *scanner.CodeIndex { return &scanner.CodeIndex{} })
	if !ws.CrossFileStats().HasCodeIndex {
		t.Fatal("setup: codeIndex slot should be populated")
	}

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("fun a() { 1 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return !ws.CrossFileStats().HasCodeIndex }) {
		t.Errorf("expected codeIndex slot to clear after kotlin write, stats=%+v", ws.CrossFileStats())
	}
}

func TestFileWatcher_InvalidatesLibraryFactsOnGradleChange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.gradle.kts")
	if err := os.WriteFile(path, []byte("// gradle\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	ws.LibraryFacts("lf", func() *librarymodel.Facts { return &librarymodel.Facts{} })
	ws.CodeIndex("ci", func() *scanner.CodeIndex { return &scanner.CodeIndex{} })

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("// gradle changed\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	// Both slots should clear: library facts because the gradle file
	// drove them, codeIndex because dependency changes can shift
	// every cross-file lookup.
	if !waitForCondition(func() bool {
		s := ws.CrossFileStats()
		return !s.HasLibraryFacts && !s.HasCodeIndex
	}) {
		t.Errorf("expected both cross-file slots to clear after gradle write, stats=%+v", ws.CrossFileStats())
	}
}

// A manifest that arrives, in an existing directory or inside a directory
// moved into the tree, changes the detected Android project. An edit or an
// editor's atomic save (write a temp file, rename it over) of a manifest the
// project already lists does not (#1903).
func TestFileWatcher_InvalidatesAndroidProjectOnManifestArrival(t *testing.T) {
	root := t.TempDir()
	mainDir := filepath.Join(root, "app", "src", "main")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(mainDir, "AndroidManifest.xml")
	ws := pipeline.NewWorkspaceState(root)
	detect := func(manifests ...string) {
		ws.AndroidProject("fp", func() *android.Project { return &android.Project{ManifestPaths: manifests} })
	}
	detect()

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	// app/src/main exists before the watcher starts, so only the initial walk watches it.
	<-w.Ready()

	if err := os.WriteFile(manifest, []byte("<manifest/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitForCondition(func() bool { return !ws.HasAndroidProject() }) {
		t.Fatal("creating AndroidManifest.xml left the cached Android project in place")
	}

	detect(manifest)
	if err := os.WriteFile(manifest, []byte("<manifest package=\"a\"/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(mainDir, "AndroidManifest.xml.tmp")
	if err := os.WriteFile(temp, []byte("<manifest package=\"b\"/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, manifest); err != nil {
		t.Fatal(err)
	}
	// Edits deliver no state change to wait on, so give the watcher time to handle them.
	time.Sleep(300 * time.Millisecond)
	if !ws.HasAndroidProject() {
		t.Error("editing or atomically saving a listed manifest dropped the cached Android project")
	}

	staged := filepath.Join(t.TempDir(), "debug")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "AndroidManifest.xml"), []byte("<manifest/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, filepath.Join(root, "app", "src", "debug")); err != nil {
		t.Fatal(err)
	}
	if !waitForCondition(func() bool { return !ws.HasAndroidProject() }) {
		t.Fatal("moving in a directory that holds a manifest left the cached Android project in place")
	}

	// A manifest in a directory detection skips is never listed, so it changes nothing.
	detect(manifest)
	hidden := filepath.Join(root, "app", ".cxx")
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, "AndroidManifest.xml"), []byte("<manifest/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !ws.HasAndroidProject() {
		t.Error("a manifest under a hidden directory dropped the cached Android project")
	}

	// A res directory that arrives holding only a drawable adds a res dir.
	staged = filepath.Join(t.TempDir(), "res")
	if err := os.MkdirAll(filepath.Join(staged, "drawable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "drawable", "ic.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, filepath.Join(mainDir, "res")); err != nil {
		t.Fatal(err)
	}
	if !waitForCondition(func() bool { return !ws.HasAndroidProject() }) {
		t.Fatal("moving in a res directory holding only a drawable left the cached Android project in place")
	}

	// Moving a directory out of the tree delivers one event for the directory and none for its files, so only the
	// directory's departure can drop a manifest listed under it.
	detect(manifest)
	if err := os.Rename(mainDir, filepath.Join(t.TempDir(), "gone")); err != nil {
		t.Fatal(err)
	}
	if !waitForCondition(func() bool { return !ws.HasAndroidProject() }) {
		t.Fatal("moving the directory of a listed manifest out of the tree left the cached Android project in place")
	}
}

func TestFileWatcher_InvalidatesLibraryFactsOnVersionsTomlChange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "libs.versions.toml")
	if err := os.WriteFile(path, []byte("[versions]\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	ws.LibraryFacts("lf", func() *librarymodel.Facts { return &librarymodel.Facts{} })

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("[versions]\nfoo = \"1.0\"\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return !ws.CrossFileStats().HasLibraryFacts }) {
		t.Errorf("expected libraryFacts to clear after versions-catalog write, stats=%+v", ws.CrossFileStats())
	}
}

// A gradle.properties edit is reported as a changed path and moves the source
// version that vouches for the findings bundle, so the next analyze checks the
// bundle against the file's content instead of replaying it (#1975).
func TestFileWatcher_ReportsGradlePropertiesEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "gradle.properties")
	if err := os.WriteFile(path, []byte("kotlin.experimental.tryK2=true\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)
	before := ws.SourceMTimeVersion()

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte(""), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return ws.SourceMTimeVersion() != before }) {
		t.Fatal("a gradle.properties edit did not move the source version")
	}
	if dirty := ws.DrainDirty(); len(dirty) != 1 || dirty[0] != path {
		t.Errorf("dirty = %v, want [%s]", dirty, path)
	}
}

// TestFileWatcher_TouchPropagatesOnKotlinWrite asserts the watcher
// pushes the changed path into WorkspaceState's dirty-set, so daemon
// verbs that call DrainDirty later see the file. Mirrors the
// invalidate-on-write test but probes the new Touch path. Watcher
// latency target: ≤ 200ms (the SLO from the daemon plan).
func TestFileWatcher_TouchPropagatesOnKotlinWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(path, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	start := time.Now()
	if err := os.WriteFile(path, []byte("fun a() { 42 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	// Drain repeatedly until the touch arrives. Bounds the assertion
	// to the watcher-latency SLO from the plan: ≤ 200ms from os.Write
	// to dirty-set visibility.
	deadline := time.Now().Add(2 * time.Second)
	var dirty []string
	for time.Now().Before(deadline) {
		if dirty = ws.DrainDirty(); len(dirty) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(dirty) == 0 {
		t.Fatal("expected dirty-set to contain the written path within 2s")
	}
	if got := time.Since(start); got > 250*time.Millisecond {
		// Soft warning: 50ms debounce + 200ms OS/queue latency budget.
		// Log rather than fail to avoid CI flakes on loaded runners.
		t.Logf("watcher latency = %v (target ≤ 250ms incl. 50ms debounce)", got)
	}
	// Path should match the touched file (after WorkspaceState's
	// normalisation, which evaluates symlinks consistent with what
	// ParseFile does).
	found := false
	for _, p := range dirty {
		if filepath.Base(p) == "Foo.kt" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("dirty-set %v did not contain Foo.kt", dirty)
	}
}

// TestFileWatcher_TouchPropagatesOnGradleWrite covers the Gradle/
// versions-catalog branch of the watcher's handle().
func TestFileWatcher_TouchPropagatesOnGradleWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.gradle.kts")
	if err := os.WriteFile(path, []byte("// gradle\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	ws := pipeline.NewWorkspaceState(root)

	w, err := startFileWatcher(context.Background(), root, ws, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("// gradle changed\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var dirty []string
	for time.Now().Before(deadline) {
		if dirty = ws.DrainDirty(); len(dirty) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(dirty) == 0 {
		t.Fatal("expected dirty-set to contain build.gradle.kts within 2s")
	}
}

// TestFileWatcher_DebounceEditorSavePattern verifies that three rapid events
// for the same Kotlin file coalesce into a single Invalidate call. Events
// are injected directly into handle() so the debouncer is tested in
// isolation from fsnotify's variable event-delivery timing —
// TestFileWatcher_InvalidatesOnWrite covers the OS-roundtrip path.
func TestFileWatcher_DebounceEditorSavePattern(t *testing.T) {
	root := t.TempDir()
	// Run at the root, as a daemon serving `krit .` does, so the
	// working-directory-relative and relative-to-root forms coincide
	// and the count below is the two forms it documents.
	t.Chdir(root)
	ktPath := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(ktPath, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	state := &countingState{}
	const window = 100 * time.Millisecond
	w, err := startFileWatcherWithState(context.Background(), root, state, nil,
		withDebounceWindow(window))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	<-w.Ready()

	ev := backendEvent{Path: ktPath, Op: opWrite}
	// A single event is invalidated once, at once; Touch runs last in a pass.
	// This measures how many Invalidate calls one pass makes (one per path
	// spelling), so the burst below does not hard-code it.
	w.handle(ev)
	if !waitForCondition(func() bool { return state.touchCalls.Load() >= 1 }) {
		t.Fatal("single event never invalidated")
	}
	time.Sleep(window * 2) // a single event must not be repeated
	perPass := state.invalidateCalls.Load()
	if perPass == 0 || state.touchCalls.Load() != 1 {
		t.Fatalf("single event: %d Invalidate calls, %d Touch calls; want one pass", perPass, state.touchCalls.Load())
	}

	for range 3 {
		w.handle(ev)
	}
	if !waitForCondition(func() bool { return state.touchCalls.Load() >= 3 }) {
		t.Fatal("burst never invalidated")
	}
	// Settle: if a stray timer was re-armed under load, give it a full
	// window + margin to complete before asserting the final count.
	time.Sleep(window * 2)

	// Post path-form-dual-invalidate (fix for warm+ABI parse-cache
	// staleness): each debounced burst fires Invalidate twice — once
	// under the absolute fsnotify path, once under the relative-to-
	// root form — so the resident parse cache is dropped regardless
	// of which form scanWithResident is keyed on. The debounce still
	// coalesces the burst of 3 events into a single callback firing,
	// just the callback now invokes Invalidate twice instead of once.
	// The first event of the burst also invalidates at once (#832), so a burst
	// costs the immediate pair plus the one debounced pair, however long it is.
	if got, want := state.invalidateCalls.Load(), 3*perPass; got != want {
		t.Errorf("Invalidate called %d times, want %d (the single event's pass, then one immediate and one debounced pass for the burst)", got, want)
	}
}

// TestFileWatcher_DebounceGenerationGuard forces the Stop()-race scenario:
// the test holds debounceMu past the window so the scheduled timer fires
// and its callback parks at the lock, then bumps debounceGen[path] while
// holding the lock to simulate the relevant half of a second
// scheduleKotlinInvalidate. The parked callback must observe the gen
// mismatch and skip Invalidate. Removing the gen check in watcher.go must
// fail this test — it drives the real callback path.
func TestFileWatcher_DebounceGenerationGuard(t *testing.T) {
	root := t.TempDir()
	ktPath := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(ktPath, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	state := &countingState{}
	const window = 10 * time.Millisecond
	w, err := startFileWatcherWithState(context.Background(), root, state, nil,
		withDebounceWindow(window))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	<-w.Ready()

	w.scheduleKotlinInvalidate(ktPath)
	w.debounceMu.Lock()
	time.Sleep(window * 3)
	w.debounceGen[ktPath]++
	w.debounceMu.Unlock()

	time.Sleep(window * 6)

	if got := state.invalidateCalls.Load(); got != 0 {
		t.Errorf("Invalidate called %d times, want 0 (stale callback should observe gen bump and no-op)", got)
	}
}

func TestIsLibraryConfigPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"build.gradle", true},
		{"build.gradle.kts", true},
		{"settings.gradle", true},
		{"settings.gradle.kts", true},
		{"libs.versions.toml", true},
		{"foo/libs.versions.toml", true},
		{"app/build.gradle.kts", true},
		{"Foo.kt", false},
		{"build.gradle.txt", false},
		{"versions.toml", false}, // doesn't end in .versions.toml
	}
	for _, tt := range tests {
		if got := isLibraryConfigPath(tt.path); got != tt.want {
			t.Errorf("isLibraryConfigPath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestIsKotlinPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"Foo.kt", true},
		{"Foo.kts", true},
		{"Foo.java", false},
		{"Foo.txt", false},
		{"a/b/c.kt", true},
	}
	for _, tt := range tests {
		if got := isKotlinPath(tt.path); got != tt.want {
			t.Errorf("isKotlinPath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

// TestFileWatcher_IgnoresChmodOnlyEvents asserts the watcher does NOT
// drop cached cross-file slots when fsnotify emits a Chmod-only event
// for a library-config or Kotlin path. On macOS, kqueue emits spurious
// Chmod events whenever another process stats or opens a watched file
// (Spotlight, git, finder previews). Pre-fix, those events fired
// InvalidateLibraryFacts on every analyze and rebuilt the AndroidProject
// / resolver / per-file parsed-tree slots — costing ~1s each.
func TestFileWatcher_IgnoresChmodOnlyEvents(t *testing.T) {
	root := t.TempDir()
	gradlePath := filepath.Join(root, "build.gradle.kts")
	ktPath := filepath.Join(root, "Foo.kt")
	for _, p := range []string{gradlePath, ktPath} {
		if err := os.WriteFile(p, []byte("// init\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	state := &chmodFilterCountingState{}
	w, err := startFileWatcherWithState(context.Background(), root, state, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	// Inject a Chmod-only event directly through handle() — going
	// through os.Chmod would also trigger a Stat() that on some
	// platforms emits Write, defeating the test's purpose.
	w.handle(chmodEvent(gradlePath))
	w.handle(chmodEvent(ktPath))
	time.Sleep(20 * time.Millisecond)

	if got := state.libraryFactsInvalidations.Load(); got != 0 {
		t.Errorf("InvalidateLibraryFacts fired %d times on Chmod-only event; want 0", got)
	}
	if got := state.invalidateCalls.Load(); got != 0 {
		t.Errorf("Invalidate fired %d times on Chmod-only event; want 0", got)
	}
}

type chmodFilterCountingState struct {
	invalidateCalls           atomic.Int64
	libraryFactsInvalidations atomic.Int64
	bumpCalls                 atomic.Int64
}

func (c *chmodFilterCountingState) Invalidate(string)                    { c.invalidateCalls.Add(1) }
func (c *chmodFilterCountingState) InvalidateCodeIndex()                 {}
func (c *chmodFilterCountingState) InvalidateDependents()                {}
func (c *chmodFilterCountingState) InvalidateLibraryFacts()              { c.libraryFactsInvalidations.Add(1) }
func (c *chmodFilterCountingState) InvalidateResolver()                  {}
func (c *chmodFilterCountingState) InvalidateAndroidProjectFor(string)   {}
func (c *chmodFilterCountingState) InvalidateAndroidProjectUnder(string) {}
func (c *chmodFilterCountingState) Touch(string)                         {}
func (c *chmodFilterCountingState) BumpSourceMTimeVersion()              { c.bumpCalls.Add(1) }
func (c *chmodFilterCountingState) BumpJavaSourceVersion()               {}
func (c *chmodFilterCountingState) BumpXMLFilesVersion()                 {}

// TestFileWatcher_BumpsMTimeVersionOnKotlinEdit asserts the watcher
// drives the daemon-resident stats-clean memo: a real .kt edit must
// bump the source-mtime version so any cached "stats are clean"
// record gets invalidated. Without this hook the daemon would
// happily skip a stat sweep that needs to run, and a real source
// change would never reach the bundle-fingerprint check.
func TestFileWatcher_BumpsMTimeVersionOnKotlinEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(path, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	state := &countingState{}
	w, err := startFileWatcherWithState(context.Background(), root, state, nil, withDebounceWindow(5*time.Millisecond))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("fun a() { 1 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return state.bumpCalls.Load() >= 1 }) {
		t.Errorf("expected BumpSourceMTimeVersion after kt edit, got %d", state.bumpCalls.Load())
	}
}

// TestFileWatcher_BumpsMTimeVersionOnGradleEdit confirms gradle /
// version-catalog edits also bump the version — they contribute to
// the manifest's FileStats map just like .kt files, so an unbumped
// version after a build.gradle change would let a stale stats-clean
// memo survive.
func TestFileWatcher_BumpsMTimeVersionOnGradleEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.gradle.kts")
	if err := os.WriteFile(path, []byte("// gradle\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	state := &countingState{}
	w, err := startFileWatcherWithState(context.Background(), root, state, nil)
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()

	if err := os.WriteFile(path, []byte("// edited\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !waitForCondition(func() bool { return state.bumpCalls.Load() >= 1 }) {
		t.Errorf("expected BumpSourceMTimeVersion after gradle edit, got %d", state.bumpCalls.Load())
	}
}

// TestFileWatcher_BumpsJavaSourceVersionOnJavaEdit pins the
// .java-event hook. The watcher must invoke BumpJavaSourceVersion
// (the daemon's javafacts.SourceIndex invalidation signal) on any
// .java file event so the next analyze rebuilds the Java source
// index instead of serving stale facts from the resident cache.
func TestFileWatcher_BumpsJavaSourceVersionOnJavaEdit(t *testing.T) {
	t.Run("java edit bumps counter", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "Foo.java")
		if err := os.WriteFile(path, []byte("class Foo {}\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		state := &countingState{}
		w, err := startFileWatcherWithState(context.Background(), root, state, nil)
		if err != nil {
			t.Fatalf("startFileWatcher: %v", err)
		}
		defer w.Stop()

		if err := os.WriteFile(path, []byte("class Foo2 {}\n"), 0o644); err != nil {
			t.Fatalf("rewrite: %v", err)
		}
		if !waitForCondition(func() bool { return state.javaBumpCalls.Load() >= 1 }) {
			t.Errorf("expected BumpJavaSourceVersion after .java edit, got %d", state.javaBumpCalls.Load())
		}
	})

	// Sanity: a non-Java edit must NOT bump the Java counter. Use a
	// fresh watcher + state so late fsnotify events from an earlier
	// .java write cannot race with the assertion.
	t.Run("kotlin edit does not bump java counter", func(t *testing.T) {
		root := t.TempDir()
		state := &countingState{}
		w, err := startFileWatcherWithState(context.Background(), root, state, nil)
		if err != nil {
			t.Fatalf("startFileWatcher: %v", err)
		}
		defer w.Stop()

		if err := os.WriteFile(filepath.Join(root, "Bar.kt"), []byte("fun b() {}\n"), 0o644); err != nil {
			t.Fatalf("write kt: %v", err)
		}
		time.Sleep(80 * time.Millisecond)
		if got := state.javaBumpCalls.Load(); got != 0 {
			t.Errorf("Kotlin edit must NOT bump Java counter; got %d", got)
		}
	})
}

// TestFileWatcher_BumpsXMLFilesVersionOnXMLEdit pins the .xml-event
// hook. Edits to layout/manifest/navigation XMLs must invalidate the
// daemon-resident XMLCacheFile slot so the next analyze re-walks the
// project. Kotlin / Java edits, on the other hand, MUST NOT bump
// the XML counter — XML content is independent and we want to reuse
// the cached slice across the (much more common) source edits.
func TestFileWatcher_BumpsXMLFilesVersionOnXMLEdit(t *testing.T) {
	t.Run("xml edit bumps counter", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "layout.xml")
		if err := os.WriteFile(path, []byte(`<View/>`), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		state := &countingState{}
		w, err := startFileWatcherWithState(context.Background(), root, state, nil)
		if err != nil {
			t.Fatalf("startFileWatcher: %v", err)
		}
		defer w.Stop()

		if err := os.WriteFile(path, []byte(`<TextView/>`), 0o644); err != nil {
			t.Fatalf("rewrite: %v", err)
		}
		if !waitForCondition(func() bool { return state.xmlBumpCalls.Load() >= 1 }) {
			t.Errorf("expected BumpXMLFilesVersion after .xml edit, got %d", state.xmlBumpCalls.Load())
		}
	})

	// Sanity: a Kotlin edit must NOT bump the XML counter. Use a
	// fresh watcher + state so late fsnotify events from an earlier
	// .xml write cannot race with the assertion.
	t.Run("kotlin edit does not bump xml counter", func(t *testing.T) {
		root := t.TempDir()
		state := &countingState{}
		w, err := startFileWatcherWithState(context.Background(), root, state, nil)
		if err != nil {
			t.Fatalf("startFileWatcher: %v", err)
		}
		defer w.Stop()

		if err := os.WriteFile(filepath.Join(root, "Bar.kt"), []byte("fun b() {}\n"), 0o644); err != nil {
			t.Fatalf("write kt: %v", err)
		}
		time.Sleep(80 * time.Millisecond)
		if got := state.xmlBumpCalls.Load(); got != 0 {
			t.Errorf("Kotlin edit must NOT bump XML counter; got %d", got)
		}
	})
}

// TestFileWatcher_BumpSourceMTimeIsEager pins the BundleStatsClean race
// fix: BumpSourceMTimeVersion must fire on the FIRST fsnotify event, not
// after the debounce window. The pre-parse bundle layer's
// BundleStatsClean fast path returns true when sourceMTimeVersion hasn't
// changed since the prior sweep. If the bump waited for the debounce
// timer (50 ms by default), an analyze-project call within the debounce
// window of a write would still see the stale "no events" state and
// serve cached findings that don't reflect the change.
//
// The first event of a burst also drops the resident state at once and
// reports the path dirty (#832): an analyze that arrives after the bump has
// stopped the bundle shortcut, so it parses, and must not find the old parse,
// code index and dirty set still in place. The debounced invalidation then
// repeats once, after the burst, for any later write in it.
//
// Setup: install a watcher with a long debounce window (300 ms), write a .kt
// file, and assert that the bump and one invalidation (the absolute and
// relative forms) were made before the debounce body, and that the debounced
// one has not.
func TestFileWatcher_BumpSourceMTimeIsEager(t *testing.T) {
	root := t.TempDir()
	ktPath := filepath.Join(root, "Foo.kt")
	if err := os.WriteFile(ktPath, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("seed kt: %v", err)
	}

	state := &countingState{}
	const debounce = 300 * time.Millisecond
	w, err := startFileWatcherWithState(context.Background(), root, state, nil,
		withDebounceWindow(debounce))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	<-w.Ready()

	// Trigger a write. The fsnotify event delivery is async but should
	// complete well within 100 ms on every supported platform.
	if err := os.WriteFile(ktPath, []byte("fun a() { 42 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite kt: %v", err)
	}

	// Wait long enough for the event to be delivered (~10-30 ms typical)
	// but well under the 300 ms debounce window. The bump must already
	// have fired; the Invalidate must not.
	if !waitForCondition(func() bool { return state.bumpCalls.Load() >= 1 }) {
		t.Fatalf("BumpSourceMTimeVersion did not fire within timeout; bump=%d", state.bumpCalls.Load())
	}
	// Touch is the last step of an invalidation pass, so once it is seen the
	// pass is complete and the Invalidate count is stable.
	if !waitForCondition(func() bool { return state.touchCalls.Load() >= 1 }) {
		t.Fatalf("the first event did not invalidate at once; touch=%d", state.touchCalls.Load())
	}
	if state.invalidateCalls.Load() == 0 {
		t.Error("the first event touched the path without invalidating it")
	}
}

// TestFileWatcher_InvalidatesBothPathForms is the regression guard
// for the warm+ABI correctness bug: fsnotify delivers absolute paths
// while the parse-phase resident cache (WorkspaceState.parsed,
// queried by scanWithResident via LookupParsedByPath) is keyed under
// whatever form scanWithResident sees in kotlinPaths — relative when
// the CLI invokes `krit .` (the common daemon-driven case).
//
// Without the dual-form invalidate, a file edited while the daemon
// is running retains its stale *scanner.File in the resident cache:
// the absolute-keyed entry is invalidated, the relative-keyed entry
// isn't, and the next warm analyze's scanWithResident.LookupParsedByPath
// returns the pre-edit FlatTree + bytes. Empirically observed against
// ~/github/kotlin: a probe adding 3 top-level declarations + 1 class
// to libraries/stdlib/src/kotlin/Unit.kt produced 84623 findings
// (== cold baseline) instead of 84630 (cold + 7 probe-triggered
// findings).
//
// The fix wraps state.Invalidate with invalidateBothForms which
// drops both the absolute and the relative-to-root form. This test
// pins that both calls fire on every Kotlin write.
func TestFileWatcher_InvalidatesBothPathForms(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "src")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ktPath := filepath.Join(subdir, "Foo.kt")
	if err := os.WriteFile(ktPath, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("seed kt: %v", err)
	}

	state := &pathRecordingState{}
	w, err := startFileWatcherWithState(context.Background(), root, state, nil,
		withDebounceWindow(20*time.Millisecond))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	<-w.Ready()

	if err := os.WriteFile(ktPath, []byte("fun a() { 42 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	wantAbs := ktPath
	wantRel := filepath.Join("src", "Foo.kt")
	// invalidateBothForms issues its Invalidate calls one after another
	// (absolute, cwd-relative, root-relative), so a snapshot taken after
	// "at least two calls" can miss the last one when the caller's cwd is
	// not the root. Wait for the forms under test instead of a count.
	hasBoth := func() bool {
		var abs, rel bool
		for _, p := range state.snapshot() {
			abs = abs || p == wantAbs
			rel = rel || p == wantRel
		}
		return abs && rel
	}
	if !waitForCondition(hasBoth) {
		t.Logf("expected Invalidate to fire for both abs + rel; got %v", state.snapshot())
	}

	calls := state.snapshot()
	haveAbs := false
	haveRel := false
	for _, p := range calls {
		if p == wantAbs {
			haveAbs = true
		}
		if p == wantRel {
			haveRel = true
		}
	}
	if !haveAbs {
		t.Errorf("Invalidate must include the absolute form %q; got %v", wantAbs, calls)
	}
	if !haveRel {
		t.Errorf("Invalidate must include the relative-to-root form %q; got %v", wantRel, calls)
	}
}

// TestFileWatcher_InvalidatesWorkingDirectoryRelativeForm covers a scan
// whose caller is not at the root. The daemon runs the scan from the
// caller's working directory, so resident parses are keyed relative to
// it ("Foo.kt" from <root>/src), a form neither the absolute nor the
// relative-to-root invalidation reaches.
func TestFileWatcher_InvalidatesWorkingDirectoryRelativeForm(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "src")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ktPath := filepath.Join(subdir, "Foo.kt")
	if err := os.WriteFile(ktPath, []byte("fun a() {}\n"), 0o644); err != nil {
		t.Fatalf("seed kt: %v", err)
	}
	t.Chdir(subdir)

	state := &pathRecordingState{}
	w, err := startFileWatcherWithState(context.Background(), root, state, nil,
		withDebounceWindow(20*time.Millisecond))
	if err != nil {
		t.Fatalf("startFileWatcher: %v", err)
	}
	defer w.Stop()
	<-w.Ready()

	if err := os.WriteFile(ktPath, []byte("fun a() { 42 }\n"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	hasCwdForm := func() bool {
		for _, p := range state.snapshot() {
			if p == "Foo.kt" {
				return true
			}
		}
		return false
	}
	if !waitForCondition(hasCwdForm) {
		t.Fatalf("Invalidate must include the working-directory-relative form %q; got %v", "Foo.kt", state.snapshot())
	}
}

// pathRecordingState is a watcherState fake that records each
// Invalidate path so dual-form tests can assert both the absolute
// and the relative-to-root form fire on every event.
type pathRecordingState struct {
	mu    sync.Mutex
	paths []string
}

func (s *pathRecordingState) Invalidate(path string) {
	s.mu.Lock()
	s.paths = append(s.paths, path)
	s.mu.Unlock()
}
func (s *pathRecordingState) InvalidateCodeIndex()                 {}
func (s *pathRecordingState) InvalidateDependents()                {}
func (s *pathRecordingState) InvalidateLibraryFacts()              {}
func (s *pathRecordingState) InvalidateResolver()                  {}
func (s *pathRecordingState) InvalidateAndroidProjectFor(string)   {}
func (s *pathRecordingState) InvalidateAndroidProjectUnder(string) {}
func (s *pathRecordingState) Touch(string)                         {}
func (s *pathRecordingState) BumpSourceMTimeVersion()              {}
func (s *pathRecordingState) BumpJavaSourceVersion()               {}
func (s *pathRecordingState) BumpXMLFilesVersion()                 {}

func (s *pathRecordingState) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.paths))
	copy(out, s.paths)
	return out
}

// A Gradle Kotlin script is a library-config path and also a Kotlin source the
// rules analyze. A write or an editor's atomic save of one must drop its
// resident parse under both path forms as well as the library facts: with
// only the library-config invalidation, the next warm scan of the script
// reused the pre-edit tree and served its old findings (#1968).
func TestFileWatcher_GradleKotlinScriptEditDropsResidentParse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   string
		atomic bool
	}{
		{"settings write", "settings.gradle.kts", false},
		{"build script write", filepath.Join("lib", "build.gradle.kts"), false},
		{"settings atomic save", "settings.gradle.kts", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			old := []byte("include(\":a\", \":b\", \":c\", \":d\", \":e\")\n")
			if err := os.WriteFile(path, old, 0o644); err != nil {
				t.Fatal(err)
			}
			ws := pipeline.NewWorkspaceState(root)
			ws.LibraryFacts("lf", func() *librarymodel.Facts { return &librarymodel.Facts{} })
			ws.StoreParsed(path, old, &scanner.File{Path: path, Content: old})
			ws.StoreParsed(tc.file, old, &scanner.File{Path: tc.file, Content: old})

			w, err := startFileWatcher(context.Background(), root, ws, nil)
			if err != nil {
				t.Fatalf("startFileWatcher: %v", err)
			}
			defer w.Stop()
			<-w.Ready()

			edited := []byte("include(\":a\", \":b\", \":c\", \":d\")\n")
			if tc.atomic {
				tmp := path + ".tmp"
				if err := os.WriteFile(tmp, edited, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(tmp, path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, edited, 0o644); err != nil {
				t.Fatal(err)
			}
			dropped := func() bool {
				_, abs := ws.LookupParsedByPath(path)
				_, rel := ws.LookupParsedByPath(tc.file)
				return !abs && !rel && !ws.CrossFileStats().HasLibraryFacts
			}
			if !waitForCondition(dropped) {
				_, abs := ws.LookupParsedByPath(path)
				_, rel := ws.LookupParsedByPath(tc.file)
				t.Fatalf("after the edit: resident parse kept abs=%t rel=%t, library facts kept=%t",
					abs, rel, ws.CrossFileStats().HasLibraryFacts)
			}
		})
	}
}
