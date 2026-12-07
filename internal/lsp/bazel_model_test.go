package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bazelTestWorkspace makes a Bazel workspace and returns its root and a jar.
func bazelTestWorkspace(t *testing.T) (root, jar string) {
	t.Helper()
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MODULE.bazel"), []byte("module(name = \"x\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	jar = filepath.Join(root, "lib.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, jar
}

func writeBazelModel(t *testing.T, root string, entries ...string) string {
	t.Helper()
	dir := filepath.Join(root, ".krit", "bazel-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"schema": 1, "projects": []map[string]any{{
		"path": ":", "dir": root, "sourceSets": []map[string]any{{"classpath": entries}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "model.json")
	if err := os.WriteFile(file, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func bazelTestServer(t *testing.T, root string) (*Server, *syncBuffer) {
	t.Helper()
	s := &Server{rootURI: pathToURI(root), docs: map[string]*Document{}, initialized: true}
	out := newSyncBuffer()
	s.writer = out
	return s, out
}

// shownMessages returns the window/showMessage texts sent so far.
func shownMessages(t *testing.T, out *syncBuffer) []string {
	t.Helper()
	msgs, err := collectMessages(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, raw := range msgs {
		var n struct {
			Method string            `json:"method"`
			Params ShowMessageParams `json:"params"`
		}
		if json.Unmarshal(raw, &n) == nil && n.Method == "window/showMessage" {
			shown = append(shown, n.Params.Message)
		}
	}
	return shown
}

func TestBazelModelMissingWarnsOnce(t *testing.T) {
	root, _ := bazelTestWorkspace(t)
	s, out := bazelTestServer(t, root)
	s.checkBazelModel()
	s.checkBazelModel()
	shown := shownMessages(t, out)
	if len(shown) != 1 || !strings.Contains(shown[0], "bazel run @krit//:export_model -- //...") {
		t.Fatalf("messages = %q, want one naming the export command", shown)
	}
}

func TestBazelModelStaleWarns(t *testing.T) {
	root, jar := bazelTestWorkspace(t)
	writeBazelModel(t, root, jar, filepath.Join(root, "gone.jar"))
	s, out := bazelTestServer(t, root)
	s.checkBazelModel()
	shown := shownMessages(t, out)
	if len(shown) != 1 || !strings.Contains(shown[0], "missing on disk") || !strings.Contains(shown[0], "export_model") {
		t.Fatalf("messages = %q, want one stale-model warning", shown)
	}
}

func TestBazelModelFreshHasNoWarningAndClasspathFromModel(t *testing.T) {
	root, jar := bazelTestWorkspace(t)
	writeBazelModel(t, root, jar)
	s, out := bazelTestServer(t, root)
	s.checkBazelModel()
	if shown := shownMessages(t, out); len(shown) != 0 {
		t.Fatalf("messages = %q, want none", shown)
	}
	if cp := lspClasspath(root, nil, nil, nil); !containsPath(cp, jar) {
		t.Fatalf("classpath = %v, want the model jar %s", cp, jar)
	}
}

// A model change reloads the classpath and warns again once it breaks.
func TestBazelModelDirChangeReloadsClasspath(t *testing.T) {
	root, jar := bazelTestWorkspace(t)
	other := filepath.Join(root, "other.jar")
	if err := os.WriteFile(other, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := writeBazelModel(t, root, jar)
	s, out := bazelTestServer(t, root)
	s.checkBazelModel()

	writeBazelModel(t, root, jar, other)
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(file), Type: FileChangeChanged}))
	if cp := lspClasspath(root, s.cfg, s.initClasspath, s.log); !containsPath(cp, other) {
		t.Fatalf("classpath after the model changed = %v, want %s", cp, other)
	}
	if shown := shownMessages(t, out); len(shown) != 0 {
		t.Fatalf("messages = %q, want none for a fresh model", shown)
	}

	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(filepath.Join(root, "BUILD.bazel")), Type: FileChangeChanged}))
	if shown := shownMessages(t, out); len(shown) != 1 {
		t.Fatalf("messages = %q, want one warning after the jar vanished", shown)
	}
}

// A Gradle workspace gets no Bazel message and no Bazel refresh.
func TestBazelModelGradleWorkspaceUnaffected(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, out := bazelTestServer(t, root)
	s.checkBazelModel()
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(filepath.Join(root, "BUILD")), Type: FileChangeChanged}))
	if shown := shownMessages(t, out); len(shown) != 0 {
		t.Fatalf("messages = %q, want none", shown)
	}
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
		if a, err := filepath.EvalSymlinks(p); err == nil {
			if b, err := filepath.EvalSymlinks(want); err == nil && a == b {
				return true
			}
		}
	}
	return false
}
