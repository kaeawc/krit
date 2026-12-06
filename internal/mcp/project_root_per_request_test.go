package mcp

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/config"
)

const rootTestCode = "package p\n\nfun timeout(): Int {\n    val millis = 3000\n    return millis\n}\n"

func newPerRootTestServer(t *testing.T) *Server {
	t.Helper()
	s := NewServer(bufio.NewReader(nil), io.Discard)
	s.firNoticeCheck = func(context.Context, []string, *config.Config) error { return nil }
	s.buildDispatcher()
	return s
}

// writeTestFolderProject writes a marked project checked out under a test/
// folder, so a file in it reads as a test source unless the root is known.
func writeTestFolderProject(t *testing.T, base, name string) (root, path string) {
	t.Helper()
	root = filepath.Join(base, "test", name)
	if err := os.MkdirAll(filepath.Join(root, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(root, "app", "src", "main", "kotlin", "p", "Timeouts.kt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(rootTestCode), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func resultText(res ToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

// Impact mode reads paths relative to the buffer's or project's marked root,
// as analyze mode does, so on a fresh server a project under a test/ folder
// is not taken for test sources (#2246).
func TestImpactUsesMarkedRoot(t *testing.T) {
	root, path := writeTestFolderProject(t, t.TempDir(), "proj")

	s := newPerRootTestServer(t)
	res := s.analyzeImpact(analyzeArgs{Code: rootTestCode, Path: path, Rules: []string{"MagicNumber"}})
	if res.IsError || !strings.Contains(resultText(res), "MagicNumber") {
		t.Fatalf("impact on a buffer under a marked root: no MagicNumber finding:\n%s", resultText(res))
	}

	s = newPerRootTestServer(t)
	res = s.analyzeImpact(analyzeArgs{Paths: []string{root}, Rules: []string{"MagicNumber"}})
	if res.IsError || !strings.Contains(resultText(res), "MagicNumber") {
		t.Fatalf("impact on a marked project: no MagicNumber finding:\n%s", resultText(res))
	}
}

// Each marked root gets its own analyzer and the shared one is never re-rooted,
// so no request reads a root an earlier request left behind (#2246).
func TestEachRootGetsItsOwnAnalyzer(t *testing.T) {
	base := t.TempDir()
	rootA, pathA := writeTestFolderProject(t, base, "alpha")
	rootB, pathB := writeTestFolderProject(t, base, "beta")

	s := newPerRootTestServer(t)
	for _, path := range []string{pathA, pathB} {
		if res := s.analyzeCode(analyzeArgs{Code: rootTestCode, Path: path}); res.IsError {
			t.Fatalf("code analysis of %s failed: %+v", path, res)
		}
	}
	if res := s.analyzeProject(analyzeArgs{Paths: []string{rootA}}); res.IsError {
		t.Fatalf("project scan failed: %+v", res)
	}
	if got := s.analyzer.Dispatcher.ProjectRoot(); got != "" {
		t.Fatalf("the shared analyzer's root changed to %q", got)
	}
	a, b := s.analyzerFor([]string{pathA}), s.analyzerFor([]string{rootB})
	if a == b || a == s.analyzer || b == s.analyzer {
		t.Fatal("distinct marked roots should use distinct analyzers")
	}
	if got := a.Dispatcher.ProjectRoot(); got != rootA {
		t.Errorf("root for %s = %q, want %q", pathA, got, rootA)
	}
	if got := b.Dispatcher.ProjectRoot(); got != rootB {
		t.Errorf("root for %s = %q, want %q", rootB, got, rootB)
	}
	if s.analyzerFor([]string{rootA}) != a {
		t.Error("a root's analyzer should be reused across requests")
	}
	if s.analyzerFor(nil) != s.analyzer {
		t.Error("a request with no marked root should use the shared unrooted analyzer")
	}
}
