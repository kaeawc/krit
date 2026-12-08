package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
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
	server.setReindexAnalyzer(&fakeFileAnalyzer{analyze: analyze}, server.oracleIndex())
	t.Cleanup(func() { server.setReindexAnalyzer(nil, nil) })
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

// awaitNotStale waits until the open buffer at uri has no edits pending for
// the oracle.
func awaitNotStale(t *testing.T, server *Server, uri string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		server.docsMu.Lock()
		stale := server.docs[uri].oracleStale
		server.docsMu.Unlock()
		if !stale {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is still stale", uri)
		}
		time.Sleep(time.Millisecond)
	}
}

// awaitRun returns the next finished re-index run on path.
func awaitRun(t *testing.T, done <-chan reindexResult, path string) reindexResult {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case r := <-done:
			if r.path == path {
				return r
			}
		case <-timeout:
			t.Fatalf("no re-index of %s finished", path)
			return reindexResult{}
		}
	}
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
	putDoc(server, indexedDoc(uri, reindexIndexed))

	notify(server, "textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: reindexEdited}},
	})
	<-hooked
	// The hook signals before finishOracleRefresh clears the stale mark.
	awaitNotStale(t, server, uri)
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

// reindexEntries returns how many files hold re-index state.
func reindexEntries(server *Server) int {
	server.reindexMu.Lock()
	defer server.reindexMu.Unlock()
	return len(server.reindexFiles)
}

// When the daemon cannot build the index, the source index it falls back to
// gets no re-index records: one file's calls would make a workspace rename
// edit only that file. Rename stays file-local with its warning.
func TestSourceIndexFallbackSaveKeepsRenameFileLocal(t *testing.T) {
	oldDelay := reindexDebounceDelay
	reindexDebounceDelay = time.Millisecond
	t.Cleanup(func() { reindexDebounceDelay = oldDelay })
	root := t.TempDir()
	repoSrc := "package com.beta\n\nclass Repository {\n    fun load() {}\n}\n"
	callerSrc := "package com.app\n\nimport com.beta.Repository\n\nfun use(repo: Repository) {\n    repo.load()\n}\n"
	repoPath := filepath.Join(root, "com", "beta", "Repository.kt")
	aPath := filepath.Join(root, "com", "app", "A.kt")
	bPath := filepath.Join(root, "com", "app", "B.kt")
	for path, src := range map[string]string{repoPath: repoSrc, aPath: callerSrc, bPath: callerSrc} {
		writeLSPTestFile(t, path, src)
	}
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	analyzer := &fakeFileAnalyzer{analyze: func(_ int, p string) *oracle.File {
		key, et := firCallKey(t, callerSrc, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
		return &oracle.File{Package: "com.app", Expressions: map[string]*oracle.ExpressionType{key: et}}
	}}
	// The daemon built an earlier index, so re-indexes were bound to it.
	daemonIdx := oracle.BuildIndex(&oracle.Data{Files: map[string]*oracle.File{}})
	server.setReindexAnalyzer(analyzer, daemonIdx)
	server.SetOracleIndex(daemonIdx)
	t.Cleanup(func() { server.setReindexAnalyzer(nil, nil) })

	// The next build falls back to the source indexer and reports no daemon index.
	indexer := OracleWorkspaceIndexer{Fallback: SourceWorkspaceIndexer{}, Built: func(*oracle.Daemon, *oracle.Index) {
		t.Error("Built called for a fallback index")
	}}
	srcIdx, err := indexer.BuildWorkspaceIndex(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	server.SetOracleIndex(srcIdx)

	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(aPath)}})
	if n := reindexEntries(server); n != 0 {
		t.Fatalf("a save into a source index scheduled %d re-indexes", n)
	}
	if refs := srcIdx.FindReferencesByFQN("com.beta.Repository.load"); slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return !r.IsDeclaration }) {
		t.Fatalf("source index holds call references %+v", refs)
	}

	repoURI := pathToURI(repoPath)
	server.docs[repoURI] = indexedDoc(repoURI, repoSrc)
	params, _ := json.Marshal(RenameParams{TextDocument: TextDocumentIdentifier{URI: repoURI}, Position: cursorAt(t, repoSrc, "load", 0), NewName: "fetch"})
	var output bytes.Buffer
	server.writer = &output
	server.handleRename(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/rename", Params: params})
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) != 2 {
		t.Fatalf("want a file-local edit and a warning, got %d messages: %s", len(msgs), output.String())
	}
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil || resp.Error != nil {
		t.Fatalf("rename response %s: %v", msgs[0], err)
	}
	raw, _ := json.Marshal(resp.Result)
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		t.Fatal(err)
	}
	if len(edit.Changes) != 1 || len(edit.Changes[repoURI]) == 0 {
		t.Fatalf("rename edits %+v, want only %s", edit.Changes, repoURI)
	}
	if !strings.Contains(string(msgs[1]), "Rename limited to the current file") {
		t.Fatalf("second message %s, want the file-local warning", msgs[1])
	}
}

// A save that arrives while the startup build runs, before any index is
// installed, is re-indexed once the daemon's index is installed.
func TestSaveDuringStartupBuildIsReindexedOnInstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(int, string) *oracle.File { return otherFile(t, reindexEdited) })
	built := server.oracleIndex()
	server.setReindexAnalyzer(nil, nil)
	server.SetOracleIndex(nil)

	readAt := time.Now()
	writeSource(t, path, reindexEdited)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(path)}})
	server.setReindexAnalyzer(&fakeFileAnalyzer{analyze: func(int, string) *oracle.File { return otherFile(t, reindexEdited) }}, built)
	server.setOracleIndexReadAt(built, readAt)
	awaitReindex(t, done, path)

	refs := built.FindReferencesByFQN("com.beta.Repository.load")
	if !slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return r.File == path && r.Line == 7 }) {
		t.Fatalf("references = %+v, want the saved record of %s at line 7", refs, path)
	}
	if n := reindexEntries(server); n != 0 {
		t.Fatalf("%d files keep re-index state after their run finished", n)
	}
}

// A re-index cut short by a new daemon index, built from files read before the
// save, runs again against the new index.
func TestReindexCutShortByNewIndexRunsAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	started := make(chan int, 4)
	release := make(chan struct{})
	server, done := reindexServer(t, path, reindexIndexed, func(n int, _ string) *oracle.File {
		started <- n
		if n == 0 {
			<-release
		}
		return otherFile(t, reindexEdited)
	})
	analyzer := server.reindexAnalyzer
	readAt := time.Now()
	writeSource(t, path, reindexEdited)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(path)}})
	if n := recvWithin(t, started); n != 0 {
		t.Fatalf("first analysis is call %d", n)
	}
	// A new build, started before the save, finishes while the run is in flight.
	next := renameOtherServer(t, path, reindexIndexed, "repo.load()").oracleIndex()
	server.setReindexAnalyzer(analyzer, next)
	server.setOracleIndexReadAt(next, readAt)
	close(release)
	awaitReindex(t, done, path)

	refs := next.FindReferencesByFQN("com.beta.Repository.load")
	if !slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return r.File == path && r.Line == 7 }) {
		t.Fatalf("references = %+v, want the saved record of %s at line 7 in the new index", refs, path)
	}
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if got, want := applyEdits(t, reindexEdited, edit.Changes[pathToURI(path)]), strings.Replace(reindexEdited, "repo.load()", "repo.fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

// A buffer edited while its saved file is analyzed no longer matches the
// records, so the run installs none and the file stays dropped.
func TestReindexKeepsFileDroppedWhenBufferEditedDuringAnalysis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexEdited)
	started := make(chan int, 4)
	release := make(chan struct{})
	server, done := reindexServer(t, path, reindexIndexed, func(n int, _ string) *oracle.File {
		started <- n
		<-release
		return otherFile(t, reindexEdited)
	})
	uri := pathToURI(path)
	putDoc(server, indexedDoc(uri, reindexEdited))
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	recvWithin(t, started)
	// The buffer loses the call while the saved text is analyzed, and the edit
	// hook removes the records before the run finishes.
	server.docsMu.Lock()
	server.docs[uri].Content = []byte(renameOtherDecl + "}\n")
	server.docsMu.Unlock()
	server.dropUnsavedRecords(uri, []byte(renameOtherDecl+"}\n"))
	close(release)
	if r := awaitRun(t, done, path); r.applied {
		t.Fatal("the run installed records of text the buffer no longer holds")
	}
	if got := server.oracleIndex().DroppedPaths(); !slices.Contains(got, path) {
		t.Fatalf("dropped files = %v, want %s kept dropped", got, path)
	}
}

// An edit hook that compared stale disk text before a save cannot remove the
// records the save's re-index installs afterwards.
func TestOlderEditHookCannotRemoveNewerReindex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(int, string) *oracle.File { return otherFile(t, reindexEdited) })
	uri := pathToURI(path)
	putDoc(server, indexedDoc(uri, reindexEdited))
	decided := make(chan struct{})
	resume := make(chan struct{})
	server.dropDecided = func(string) {
		close(decided)
		<-resume
	}
	hookDone := make(chan struct{})
	go func() {
		defer close(hookDone)
		server.dropUnsavedRecords(uri, []byte(reindexEdited))
	}()
	<-decided
	server.dropDecided = nil
	// The hook read the old disk text; the save of the buffer arrives now.
	writeSource(t, path, reindexEdited)
	go notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	// Without ordering against the hook, the re-index would install here.
	installed := false
	select {
	case r := <-done:
		installed = r.applied
	case <-time.After(300 * time.Millisecond):
	}
	close(resume)
	<-hookDone
	if !installed {
		awaitReindex(t, done, path)
	}
	if got := server.oracleIndex().DroppedPaths(); slices.Contains(got, path) {
		t.Fatalf("dropped files = %v, want the re-indexed %s kept", got, path)
	}
}

// blockingRelease is a daemon handle whose Release waits until release closes,
// as Release does while an AnalyzeFiles call holds the daemon.
type blockingRelease struct{ release chan struct{} }

func (b blockingRelease) Release() error {
	<-b.release
	return nil
}

// Shutdown answers while the daemon is busy with a re-index (#2321).
func TestShutdownDoesNotWaitForBusyDaemon(t *testing.T) {
	oldWait := daemonReleaseWait
	daemonReleaseWait = 10 * time.Millisecond
	t.Cleanup(func() { daemonReleaseWait = oldWait })
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics(), writer: &bytes.Buffer{}}
	server.SetLogger(logger.NewCapture(slog.LevelDebug))
	release := make(chan struct{})
	defer close(release)
	server.oracleDaemon = blockingRelease{release}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.handleShutdown(&Request{JSONRPC: "2.0", ID: float64(1), Method: "shutdown"})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waited for the busy daemon's release")
	}
}

// A file deleted on disk while open stays dropped while the buffer holds its
// text, and closing the tab re-indexes it (#2321).
func TestClosingDeletedOpenFileReindexesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(int, string) *oracle.File { return otherFile(t, reindexIndexed) })
	server.writer = &bytes.Buffer{}
	uri := pathToURI(path)
	putDoc(server, indexedDoc(uri, reindexIndexed))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	notify(server, "workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: uri, Type: FileChangeDeleted}}})
	if r := awaitRun(t, done, path); r.applied {
		t.Fatal("the run installed records while the buffer still holds the deleted file's text")
	}
	raw, _ := json.Marshal(DidCloseTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	server.handleDidClose(&Request{JSONRPC: "2.0", Method: "textDocument/didClose", Params: raw})
	awaitReindex(t, done, path)
	if got := server.oracleIndex().DroppedPaths(); slices.Contains(got, path) {
		t.Fatalf("dropped files = %v after closing the deleted file, want %s cleared", got, path)
	}
}

// An edit hook for buffer text that a later edit replaced leaves the records
// to the hook for the current text, so it cannot remove the records the save
// of that text installed (#2321).
func TestEditHookForReplacedBufferKeepsSavedRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	writeSource(t, path, reindexIndexed)
	server, done := reindexServer(t, path, reindexIndexed, func(int, string) *oracle.File { return otherFile(t, reindexEdited) })
	uri := pathToURI(path)
	putDoc(server, indexedDoc(uri, reindexEdited))
	writeSource(t, path, reindexEdited)
	notify(server, "textDocument/didSave", DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	awaitReindex(t, done, path)
	// The hook read the buffer before its last edit and the save.
	server.dropUnsavedRecords(uri, []byte(reindexIndexed))
	if got := server.oracleIndex().DroppedPaths(); slices.Contains(got, path) {
		t.Fatalf("dropped files = %v, want the saved records of %s kept", got, path)
	}
	// A hook for the current buffer text still removes records it does not match.
	server.docsMu.Lock()
	server.docs[uri].Content = []byte(reindexIndexed)
	server.docsMu.Unlock()
	server.dropUnsavedRecords(uri, []byte(reindexIndexed))
	if got := server.oracleIndex().DroppedPaths(); !slices.Contains(got, path) {
		t.Fatalf("dropped files = %v after a hook for unsaved text, want %s", got, path)
	}
}

// The key cache finds keys a re-index adds, without rebuilding for removals.
func TestFileKeyCacheFollowsAddedKeys(t *testing.T) {
	decl := func(fqn string) *oracle.File {
		return &oracle.File{Declarations: []*oracle.Class{{FQN: fqn, Kind: "class"}}}
	}
	idx := oracle.BuildIndex(&oracle.Data{Files: map[string]*oracle.File{"/p/A.kt": decl("p.A")}})
	var keys fileKeyCache
	if got := keys.match(idx, []string{"/p/A.kt"}); !slices.Equal(got, []string{"/p/A.kt"}) {
		t.Fatalf("keys of A.kt = %v", got)
	}
	idx.ApplyFileUpdate("/p/B.kt", decl("p.B"))
	if got := keys.match(idx, []string{"/p/B.kt"}); !slices.Equal(got, []string{"/p/B.kt"}) {
		t.Fatalf("keys of the added B.kt = %v", got)
	}
	built := keys.byCanon
	idx.RemoveFile("/p/A.kt")
	if got := keys.match(idx, []string{"/p/A.kt"}); !slices.Equal(got, []string{"/p/A.kt"}) {
		t.Fatalf("keys of the dropped A.kt = %v", got)
	}
	if reflect.ValueOf(keys.byCanon).Pointer() != reflect.ValueOf(built).Pointer() {
		t.Fatal("a removal rebuilt the key cache")
	}
}
