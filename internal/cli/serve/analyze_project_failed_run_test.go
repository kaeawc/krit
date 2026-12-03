package serve

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/devjar"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("client went away") }

// TestAnalyzeProject_FailedRunKeepsDrainedDirtyPaths: a warm analyze drains the watcher's dirty set before it runs.
// When it fails (here, the client's connection breaks while the result streams), the drained paths must be dirty
// again, or the next scan trusts an empty set and replays the edited file's old findings (#2162).
func TestAnalyzeProject_FailedRunKeepsDrainedDirtyPaths(t *testing.T) {
	t.Setenv(devjar.DirEnv, t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	socket, state := startServerForTest(t)
	path := writeKotlinFile(t, state.root, "Lib.kt", "package demo\n\nclass Box\n")
	call := func() daemon.AnalyzeProjectResult {
		t.Helper()
		var res daemon.AnalyzeProjectResult
		if err := daemon.Call(socket, daemon.VerbAnalyzeProject,
			daemon.AnalyzeProjectArgs{NoFir: true, AllRules: true}, &res); err != nil {
			t.Fatalf("analyze-project: %v", err)
		}
		return res
	}
	hasFindingAtLine := func(res daemon.AnalyzeProjectResult, line string) bool {
		return strings.Contains(string(res.Findings), `"line":`+line+`,`)
	}
	call() // cold
	if res := call(); !hasFindingAtLine(res, "3") {
		t.Fatalf("seed run has no finding on the class declaration at line 3:\n%s", res.Findings)
	}

	writeKotlinFile(t, state.root, filepath.Base(path), "package demo\n\n\n\nclass Box\n")
	// What the watcher does on a write: bump the source version, drop the resident state, mark the path dirty.
	state.workspace.BumpSourceMTimeVersion()
	state.workspace.Invalidate(path)
	state.workspace.Touch(path)

	raw, err := json.Marshal(daemon.AnalyzeProjectArgs{NoFir: true, AllRules: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := handleAnalyzeProject(context.Background(), state, raw)
	if err != nil {
		t.Fatalf("handleAnalyzeProject: %v", err)
	}
	if err := result.(daemon.RawResponseWriter).WriteRawResponse(context.Background(), failingWriter{}); err == nil {
		t.Fatal("the streamed run did not fail")
	}
	if n := state.workspace.DirtyCount(); n != 1 {
		t.Fatalf("after the failed run %d paths are dirty, want the drained one back", n)
	}

	after := call()
	if !hasFindingAtLine(after, "5") || hasFindingAtLine(after, "3") {
		t.Errorf("the scan after a failed run reports stale findings (stats %+v):\n%s", after.Stats, after.Findings)
	}
}
