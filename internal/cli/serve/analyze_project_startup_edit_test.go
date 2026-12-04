package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/devjar"
)

// TestAnalyzeProject_EditBeforeWatcherCoversTreeIsSeen makes the #1862 window
// deterministic. An earlier daemon left a findings bundle on disk. A new daemon
// serves its first scan from a subdirectory, with the scan path pointing at the
// parent, while the watcher's initial walk is still running; that scan replays
// the bundle and records its file stats as clean. A file is then edited before
// the walk registers its directory, so no watcher event withdraws that record,
// and the walk finishes. The next scan must still match a clean one, and the
// scan after that, with no edits, must replay the bundle without extra work.
func TestAnalyzeProject_EditBeforeWatcherCoversTreeIsSeen(t *testing.T) {
	// No JVM helper: this is about source findings, and a shared oracle
	// daemon would make the test depend on what else is running.
	t.Setenv(devjar.DirEnv, t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Old mtimes, so the bundle records real stats rather than racily clean ones.
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{
		writeKotlinFile(t, sub, "A.kt", "package p\n\nfun a() {}\n"),
		writeKotlinFile(t, root, "B.kt", "package p\n\nfun b() {}\n"),
	} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	var socket string
	call := func(noCache bool) daemon.AnalyzeProjectResult {
		t.Helper()
		var res daemon.AnalyzeProjectResult
		if err := daemon.Call(socket, daemon.VerbAnalyzeProject, daemon.AnalyzeProjectArgs{
			NoFir: true, AllRules: true, NoCache: noCache, Cwd: sub, Paths: []string{".."},
		}, &res); err != nil {
			t.Fatalf("analyze-project: %v", err)
		}
		return res
	}
	findings := func(r daemon.AnalyzeProjectResult) string {
		t.Helper()
		var shape struct {
			Findings json.RawMessage `json:"findings"`
		}
		if err := json.Unmarshal(r.Findings, &shape); err != nil {
			t.Fatal(err)
		}
		return string(shape.Findings)
	}

	// An earlier daemon's scan leaves the findings bundle on disk.
	prevSocket, prev := startServerWith(t, root, time.Second)
	socket = prevSocket
	call(false)
	prev.workspace.DrainBackgroundSaves()

	var state *daemonState
	socket, state = startServerWith(t, root, time.Second)
	covered := false
	state.setWatcherCovers(func() bool { return covered })
	if first := call(false); !first.Stats.Cold || !first.Stats.FindingsBundleHit {
		t.Fatalf("the new daemon's first scan must be cold and replay the bundle, got %+v", first.Stats)
	}
	writeKotlinFile(t, root, "B.kt", "package p\n\nfun b() {}\n\nfun c() {}\n")
	covered = true // the walk finished without seeing the edit

	got := call(false)
	if got.Stats.DirtyFiles != 0 {
		t.Fatalf("the edit must not be in the dirty set, got %+v", got.Stats)
	}
	clean := findings(call(true))
	if findings(got) != clean {
		t.Fatalf("scan after the watcher walk misses the edit:\n got: %s\nwant: %s", findings(got), clean)
	}

	// Pin: once a scan began covered, an unchanged tree does no extra work.
	call(false)
	idle := call(false)
	if !idle.Stats.FindingsBundleHit || idle.Stats.DirtyFiles != 0 {
		t.Fatalf("an unchanged tree after a covered scan must replay the bundle, got %+v", idle.Stats)
	}
	if findings(idle) != clean {
		t.Fatalf("idle scan differs from a clean scan:\n got: %s\nwant: %s", findings(idle), clean)
	}
}
