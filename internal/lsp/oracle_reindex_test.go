package lsp

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/logger"
	"github.com/kaeawc/krit/internal/oracle"
)

// fakeFileAnalyzer answers AnalyzeFiles with the records analyze returns for
// the nth call (from 0), in place of the krit-fir daemon.
type fakeFileAnalyzer struct {
	mu      sync.Mutex
	calls   int
	analyze func(n int, path string) *oracle.File
}

func (f *fakeFileAnalyzer) AnalyzeFiles(files []string) (*oracle.Data, error) {
	f.mu.Lock()
	n := f.calls
	f.calls++
	f.mu.Unlock()
	data := &oracle.Data{Files: map[string]*oracle.File{}}
	for _, path := range files {
		if file := f.analyze(n, path); file != nil {
			data.Files[path] = file
		}
	}
	return data, nil
}

// reindexResult is one finished re-index run.
type reindexResult struct {
	path    string
	applied bool
}

// reindexServer is renameOtherServer for Other.kt at path, with the daemon's
// refresh hook, an analyzer that answers with analyze, and a channel that
// receives each finished re-index run.
func reindexServer(t *testing.T, path, indexed string, analyze func(n int, path string) *oracle.File) (*Server, chan reindexResult) {
	t.Helper()
	oldDelay := reindexDebounceDelay
	reindexDebounceDelay = time.Millisecond
	t.Cleanup(func() { reindexDebounceDelay = oldDelay })
	server := renameOtherServer(t, path, indexed, "repo.load()")
	server.SetLogger(logger.NewCapture(slog.LevelDebug))
	done := make(chan reindexResult, 16)
	server.reindexDone = func(path string, applied bool) { done <- reindexResult{path, applied} }
	server.setReindexAnalyzer(&fakeFileAnalyzer{analyze: analyze})
	t.Cleanup(func() { server.setReindexAnalyzer(nil) })
	refresh := server.dropUnsavedRecords
	server.daemonRefresh.Store(&refresh)
	return server, done
}

// awaitReindex waits for a run on path that installed its records.
func awaitReindex(t *testing.T, done <-chan reindexResult, path string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case r := <-done:
			if r.path == path && r.applied {
				return
			}
		case <-timeout:
			t.Fatalf("no re-index of %s installed its records", path)
		}
	}
}

// otherFile returns the records the daemon reports for Other.kt holding src,
// with one call to Repository.load at the first `repo.load()`.
func otherFile(t *testing.T, src string) *oracle.File {
	t.Helper()
	key, et := firCallKey(t, src, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
	return &oracle.File{Package: "com.app", Expressions: map[string]*oracle.ExpressionType{key: et}}
}

func recvWithin(t *testing.T, ch <-chan int) int {
	t.Helper()
	select {
	case n := <-ch:
		return n
	case <-time.After(10 * time.Second):
		t.Fatal("no analysis started")
		return -1
	}
}

func writeSource(t *testing.T, path, src string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func notify(server *Server, method string, params any) {
	raw, _ := json.Marshal(params)
	req := &Request{JSONRPC: "2.0", Method: method, Params: raw}
	switch method {
	case "textDocument/didChange":
		server.handleDidChange(req)
	case "textDocument/didSave":
		server.handleDidSave(req)
	case "workspace/didChangeWatchedFiles":
		server.handleDidChangeWatchedFiles(req)
	}
}

const (
	reindexIndexed = renameOtherDecl + "    repo.load()\n}\n"
	// reindexEdited moves the call down a line, so the indexed span names another call.
	reindexEdited = renameOtherDecl + "    reap.load()\n    repo.load()\n}\n"
)

// Saving an edited calling file re-indexes it, so a rename that was refused
// after the edit edits the call at its new position.
func TestSaveReindexesEditedFileSoRenameEditsIt(t *testing.T) {
	oldDelay := oracleDebounceDelay
	oracleDebounceDelay = time.Millisecond
	defer func() { oracleDebounceDelay = oldDelay }()
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(_ int, p string) *oracle.File {
		disk, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return otherFile(t, string(disk))
	})
	// The edit hook signals each run, wrapping the daemon's.
	hooked := make(chan struct{}, 4)
	refresh := oracleRefreshFunc(func(uri string, content []byte) bool {
		defer func() { hooked <- struct{}{} }()
		return server.dropUnsavedRecords(uri, content)
	})
	server.daemonRefresh.Store(&refresh)
	uri := pathToURI(path)
	server.docs[uri] = indexedDoc(uri, reindexIndexed)

	notify(server, "textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: reindexEdited}},
	})
	<-hooked
	// The hook removed the records of the unsaved edit.
	wantDroppedRefusal(t, renameFromUse(t, server), path)

	writeSource(t, path, reindexEdited)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	awaitReindex(t, done, path)

	if got := server.oracleIndex().DroppedPaths(); len(got) != 0 {
		t.Fatalf("dropped files after the re-index = %v, want none", got)
	}
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if got, want := applyEdits(t, reindexEdited, edit.Changes[uri]), strings.Replace(reindexEdited, "repo.load()", "repo.fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

// A file changed on disk outside the editor is re-indexed when the client
// reports the change, so a rename edits it from its new records.
func TestWatchedFileChangeReindexesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(_ int, p string) *oracle.File {
		disk, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return otherFile(t, string(disk))
	})
	writeSource(t, path, reindexEdited)
	notify(server, "workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: pathToURI(path), Type: FileChangeChanged}}})
	awaitReindex(t, done, path)

	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if got, want := applyEdits(t, reindexEdited, edit.Changes[pathToURI(path)]), strings.Replace(reindexEdited, "repo.load()", "repo.fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

// A run that analyzed older content than a change reported while it ran
// installs nothing: the file stays dropped until the run for the newer
// content installs its records.
func TestReindexInstallsOnlyNewestChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	started := make(chan int, 4)
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	server, done := reindexServer(t, path, reindexIndexed, func(n int, _ string) *oracle.File {
		started <- n
		if n < len(release) {
			<-release[n]
		}
		if n == 0 {
			// The first run read the file before the second change.
			return otherFile(t, reindexIndexed)
		}
		return otherFile(t, reindexEdited)
	})
	event := DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: pathToURI(path), Type: FileChangeChanged}}}
	notify(server, "workspace/didChangeWatchedFiles", event)
	if n := recvWithin(t, started); n != 0 {
		t.Fatalf("first analysis is call %d", n)
	}
	writeSource(t, path, reindexEdited)
	notify(server, "workspace/didChangeWatchedFiles", event)
	close(release[0])
	if n := recvWithin(t, started); n != 1 {
		t.Fatalf("second analysis is call %d", n)
	}
	// The first run has finished; its older records must not be installed.
	idx := server.oracleIndex()
	if got := idx.DroppedPaths(); !slices.Contains(got, path) {
		t.Fatalf("dropped files = %v while the newest analysis runs, want %s kept dropped", got, path)
	}
	if refs := idx.FindReferencesByFQN("com.beta.Repository.load"); slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return r.File == path }) {
		t.Fatalf("records of the older analysis of %s were installed", path)
	}
	close(release[1])
	awaitReindex(t, done, path)
	refs := idx.FindReferencesByFQN("com.beta.Repository.load")
	if !slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return r.File == path && r.Line == 7 }) {
		t.Fatalf("references = %+v, want the newest record of %s at line 7", refs, path)
	}
}

// The edit hook keeps the records of a buffer that matches the file they were
// re-indexed from, so a hook that fires after the save removes nothing.
func TestEditHookKeepsRecordsOfBufferMatchingReindexedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(int, string) *oracle.File { return otherFile(t, reindexEdited) })
	writeSource(t, path, reindexEdited)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(path)}})
	awaitReindex(t, done, path)
	server.dropUnsavedRecords(pathToURI(path), []byte(reindexEdited))
	if got := indexedFileKeys(server.oracleIndex(), []string{path}); len(got) != 1 {
		t.Fatalf("records of %s after a hook for its saved text: keys %v", path, got)
	}
	// A buffer that differs from the file still loses them.
	server.dropUnsavedRecords(pathToURI(path), []byte(reindexEdited+"\n"))
	if got := server.oracleIndex().DroppedPaths(); !slices.Contains(got, path) {
		t.Fatalf("dropped files = %v after a hook for unsaved text, want %s", got, path)
	}
}

// Without an analyzer, a save schedules nothing and the file stays dropped.
func TestSaveWithoutAnalyzerKeepsFileDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server := renameOtherServer(t, path, reindexIndexed, "repo.load()")
	server.oracleIndex().RemoveFile(path)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(path)}})
	if len(server.reindexFiles) != 0 {
		t.Fatalf("a save without an analyzer scheduled re-indexes: %v", server.reindexFiles)
	}
	wantDroppedRefusal(t, renameFromUse(t, server), path)
}

// The daemon installs its refresh hook while requests are served (#2321).
func TestDaemonRefreshHookInstallIsRaceFree(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		refresh := server.dropUnsavedRecords
		server.daemonRefresh.Store(&refresh)
	}()
	for i := 0; i < 100; i++ {
		_ = server.oracleRefresh()
	}
	wg.Wait()
	if server.oracleRefresh() == nil {
		t.Fatal("the daemon's refresh hook is not in force")
	}
}
