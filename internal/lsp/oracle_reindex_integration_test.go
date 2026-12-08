package lsp

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/logger"
	"github.com/kaeawc/krit/internal/oracle"
)

// TestReindexWithKritFirDaemon edits a calling file on disk, re-indexes it
// through a real krit-fir daemon, and renames. It needs a JDK and the jar
// named by KRIT_FIR_JAR, so it skips without them and in -short mode.
func TestReindexWithKritFirDaemon(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping krit-fir daemon integration test in -short mode")
	}
	if _, err := exec.LookPath("java"); err != nil && os.Getenv("JAVA_HOME") == "" {
		t.Skip("skipping: no java on PATH and no JAVA_HOME")
	}
	jar := os.Getenv(oracle.BackendFIR.JarEnvVar())
	if _, err := os.Stat(jar); jar == "" || err != nil {
		t.Skipf("skipping: set %s to a built krit-fir.jar", oracle.BackendFIR.JarEnvVar())
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const (
		repoSrc = "package com.beta\n\nclass Repository {\n    fun load() {}\n}\n"
		useSrc  = "package com.app\n\nimport com.beta.Repository\n\nfun use(repo: Repository) {\n    repo.load()\n}\n"
		before  = "package com.app\n\nimport com.beta.Repository\n\nfun other(repo: Repository) {\n    repo.load()\n}\n"
		after   = "package com.app\n\nimport com.beta.Repository\n\nfun other(repo: Repository) {\n    println(1)\n    repo.load()\n}\n"
	)
	repoPath := filepath.Join(root, "com", "beta", "Repository.kt")
	usePath := filepath.Join(root, "com", "app", "Use.kt")
	otherPath := filepath.Join(root, "com", "app", "Other.kt")
	for path, src := range map[string]string{repoPath: repoSrc, usePath: useSrc, otherPath: before} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeSource(t, path, src)
	}

	d, err := oracle.ConnectOrStartDaemon(jar, []string{root}, nil, false)
	if err != nil {
		t.Fatalf("start krit-fir daemon: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	data, err := d.AnalyzeAll()
	if err != nil {
		t.Fatalf("analyzeAll: %v", err)
	}
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetLogger(logger.NewCapture(slog.LevelDebug))
	server.SetOracleIndex(oracle.BuildIndex(data))
	done := make(chan reindexResult, 16)
	server.reindexDone = func(path string, applied bool) { done <- reindexResult{path, applied} }
	server.setReindexAnalyzer(d, server.oracleIndex())
	t.Cleanup(func() { server.setReindexAnalyzer(nil, nil) })

	writeSource(t, otherPath, after)
	notify(server, "workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: pathToURI(otherPath), Type: FileChangeChanged}}})
	awaitReindex(t, done, otherPath)

	edit := runRename(t, server, pathToURI(usePath), useSrc, cursorAt(t, useSrc, "load()", 0), "fetch")
	if got, want := applyEdits(t, after, edit.Changes[pathToURI(otherPath)]), strings.Replace(after, "repo.load()", "repo.fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q (edits %+v)", got, want, edit.Changes)
	}
}
