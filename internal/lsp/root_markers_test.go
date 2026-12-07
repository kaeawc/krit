package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/rules"
)

// openRootTestDoc registers path as an open document of s.
func openRootTestDoc(s *Server, path string, content []byte) string {
	uri := pathToURI(path)
	s.docsMu.Lock()
	s.docs[uri] = &Document{URI: uri, Content: content}
	s.docsMu.Unlock()
	return uri
}

func watchedFilesRequest(t *testing.T, changes ...FileEvent) *Request {
	t.Helper()
	params, err := json.Marshal(DidChangeWatchedFilesParams{Changes: changes})
	if err != nil {
		t.Fatal(err)
	}
	return &Request{JSONRPC: "2.0", Method: "workspace/didChangeWatchedFiles", Params: params}
}

// publishedRules returns the rule codes of the last publishDiagnostics sent
// for uri, and whether one was sent.
func publishedRules(t *testing.T, out []byte, uri string) ([]string, bool) {
	t.Helper()
	msgs, err := collectMessages(out)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	found := false
	for _, raw := range msgs {
		var n struct {
			Method string                   `json:"method"`
			Params PublishDiagnosticsParams `json:"params"`
		}
		if json.Unmarshal(raw, &n) != nil || n.Method != "textDocument/publishDiagnostics" || n.Params.URI != uri {
			continue
		}
		found = true
		rules = rules[:0]
		for _, d := range n.Params.Diagnostics {
			rules = append(rules, d.Code)
		}
	}
	return rules, found
}

func containsRule(rules []string, rule string) bool {
	for _, r := range rules {
		if r == rule || strings.HasSuffix(r, "/"+rule) {
			return true
		}
	}
	return false
}

// A marker created while the server runs gives an open document its new root
// once the client reports it, and the document's diagnostics are re-published.
func TestWatchedMarkerCreatedGivesDocumentItsNewRoot(t *testing.T) {
	workspace := t.TempDir()
	project := filepath.Join(workspace, "app")
	path, content := writeRootedProject(t, project)
	marker := filepath.Join(project, "settings.gradle.kts")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	s := newRootTestServer(t, workspace)
	out := newSyncBuffer()
	s.writer = out
	uri := openRootTestDoc(s, path, content)
	if _, cols, ok := s.analyzeGo(uri, content); !ok || hasRule(cols, "InvalidPackageDeclaration") {
		t.Fatal("fixture: without a marker the document should not report InvalidPackageDeclaration")
	}

	if err := os.WriteFile(marker, []byte("rootProject.name = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(marker), Type: FileChangeCreated}))

	s.analyzeMu.Lock()
	root := s.analyzerForLocked(path).Dispatcher.ProjectRoot()
	s.analyzeMu.Unlock()
	if root != project {
		t.Fatalf("root after the marker was created = %q, want %q", root, project)
	}
	rules, ok := publishedRules(t, out.Bytes(), uri)
	if !ok || !containsRule(rules, "InvalidPackageDeclaration") {
		t.Fatalf("re-published rules = %v (sent %v), want InvalidPackageDeclaration", rules, ok)
	}

	// Deleting it again puts the document back under no root.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(marker), Type: FileChangeDeleted}))
	s.analyzeMu.Lock()
	root = s.analyzerForLocked(path).Dispatcher.ProjectRoot()
	s.analyzeMu.Unlock()
	if root != "" {
		t.Fatalf("root after the marker was deleted = %q, want none", root)
	}
}

// A change to a file that is not a root marker keeps the memoized roots.
func TestWatchedNonMarkerChangeKeepsRoots(t *testing.T) {
	workspace := t.TempDir()
	path, content := writeRootedProject(t, filepath.Join(workspace, "app"))
	s := newRootTestServer(t, workspace)
	s.writer = newSyncBuffer()
	openRootTestDoc(s, path, content)
	s.analyzeMu.Lock()
	before := s.analyzerForLocked(path)
	s.analyzeMu.Unlock()

	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(filepath.Join(workspace, "app", "README.md")), Type: FileChangeCreated}))

	s.analyzeMu.Lock()
	defer s.analyzeMu.Unlock()
	if s.dirRoots == nil || s.analyzerForLocked(path) != before {
		t.Fatal("a non-marker change dropped the memoized root or analyzer")
	}
}

// writeKritYML writes dir/krit.yml and restores the default rule state after
// the test, as the rules package's state is process-global.
func writeKritYML(t *testing.T, dir, body string) string {
	t.Helper()
	t.Cleanup(func() { rules.ApplyConfig(config.NewConfig()) })
	p := filepath.Join(dir, "krit.yml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const disableInvalidPackage = "naming:\n  InvalidPackageDeclaration:\n    active: false\n"

// A document under a marked root with its own krit.yml uses that config; a
// document of another root keeps the workspace config, in either order.
func TestRootKritYMLAppliesToItsOwnDocuments(t *testing.T) {
	workspace := t.TempDir()
	alphaDir := filepath.Join(workspace, "alpha")
	betaDir := filepath.Join(workspace, "beta")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	betaPath, betaContent := writeRootedProject(t, betaDir)
	writeKritYML(t, alphaDir, disableInvalidPackage)

	s := newRootTestServer(t, workspace)
	for range 2 {
		if _, cols, ok := s.analyzeGo(pathToURI(alphaPath), alphaContent); !ok || hasRule(cols, "InvalidPackageDeclaration") {
			t.Fatal("alpha's krit.yml turns InvalidPackageDeclaration off, but alpha reported it")
		}
		if _, cols, ok := s.analyzeGo(pathToURI(betaPath), betaContent); !ok || !hasRule(cols, "InvalidPackageDeclaration") {
			t.Fatal("beta has no krit.yml and should report InvalidPackageDeclaration under the workspace config")
		}
	}
}

// A change to a root's krit.yml rebuilds that root's analyzer, and the
// root's open documents are re-published under the new config.
func TestWatchedRootKritYMLChangeRebuildsItsAnalyzer(t *testing.T) {
	workspace := t.TempDir()
	alphaDir := filepath.Join(workspace, "alpha")
	betaDir := filepath.Join(workspace, "beta")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	betaPath, betaContent := writeRootedProject(t, betaDir)
	cfgPath := writeKritYML(t, alphaDir, disableInvalidPackage)

	s := newRootTestServer(t, workspace)
	out := newSyncBuffer()
	s.writer = out
	alphaURI := openRootTestDoc(s, alphaPath, alphaContent)
	openRootTestDoc(s, betaPath, betaContent)
	s.analyzeGo(alphaURI, alphaContent)
	s.analyzeMu.Lock()
	betaBefore := s.analyzerForLocked(betaPath)
	s.analyzeMu.Unlock()

	writeKritYML(t, alphaDir, "naming:\n  InvalidPackageDeclaration:\n    active: true\n")
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(cfgPath), Type: FileChangeChanged}))

	rules, ok := publishedRules(t, out.Bytes(), alphaURI)
	if !ok || !containsRule(rules, "InvalidPackageDeclaration") {
		t.Fatalf("alpha re-published rules = %v (sent %v), want InvalidPackageDeclaration after re-enabling it", rules, ok)
	}
	s.analyzeMu.Lock()
	defer s.analyzeMu.Unlock()
	if s.analyzerForLocked(betaPath) != betaBefore {
		t.Fatal("a change to alpha's krit.yml rebuilt beta's analyzer")
	}
}

// Saving a root's krit.yml rebuilds its analyzer for clients that do not
// watch files.
func TestDidSaveRootKritYMLRebuildsItsAnalyzer(t *testing.T) {
	workspace := t.TempDir()
	alphaDir := filepath.Join(workspace, "alpha")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	cfgPath := writeKritYML(t, alphaDir, disableInvalidPackage)

	s := newRootTestServer(t, workspace)
	s.writer = newSyncBuffer()
	alphaURI := openRootTestDoc(s, alphaPath, alphaContent)
	s.analyzeGo(alphaURI, alphaContent)

	writeKritYML(t, alphaDir, "")
	params, _ := json.Marshal(DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(cfgPath)}})
	s.handleMessage(&Request{JSONRPC: "2.0", Method: "textDocument/didSave", Params: params})

	if _, cols, ok := s.analyzeGo(alphaURI, alphaContent); !ok || !hasRule(cols, "InvalidPackageDeclaration") {
		t.Fatal("after saving an empty krit.yml alpha should report InvalidPackageDeclaration again")
	}
}

func runInitialize(t *testing.T, capabilities map[string]interface{}) []json.RawMessage {
	t.Helper()
	var input bytes.Buffer
	input.Write(buildRequest(1, "initialize", map[string]interface{}{
		"processId":             1,
		"rootUri":               pathToURI(t.TempDir()),
		"capabilities":          capabilities,
		"initializationOptions": map[string]interface{}{"indexOnInitialize": false, "fir": "off"},
	}))
	input.Write(buildRequest(nil, "initialized", map[string]interface{}{}))
	// The client's answer to the registration must get no reply.
	input.Write(buildMessage([]byte(`{"jsonrpc":"2.0","id":"krit/watchRootMarkers","result":null}`)))
	var output bytes.Buffer
	s := NewServer(bufio.NewReader(&input), &output)
	s.Run()
	msgs, err := collectMessages(output.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// A client that registers watchers dynamically is asked to watch root
// markers after initialized; its response gets no reply.
func TestInitializedRegistersMarkerWatchers(t *testing.T) {
	msgs := runInitialize(t, map[string]interface{}{
		"workspace": map[string]interface{}{"didChangeWatchedFiles": map[string]interface{}{"dynamicRegistration": true}},
	})
	var registration string
	for _, raw := range msgs {
		if strings.Contains(string(raw), `"client/registerCapability"`) {
			registration = string(raw)
		}
		if strings.Contains(string(raw), `"id":"krit/watchRootMarkers"`) && !strings.Contains(string(raw), `"method"`) {
			t.Fatalf("server replied to the client's response: %s", raw)
		}
	}
	if registration == "" {
		t.Fatal("no client/registerCapability request was sent")
	}
	for _, want := range []string{"workspace/didChangeWatchedFiles", "settings.gradle.kts", ".git", "krit.yml", "**/*.kt", "**/*.java"} {
		if !strings.Contains(registration, want) {
			t.Errorf("registration %s does not mention %q", registration, want)
		}
	}
}

// A client without dynamic watcher registration is not asked to watch.
func TestInitializedWithoutWatcherSupportRegistersNothing(t *testing.T) {
	for _, raw := range runInitialize(t, map[string]interface{}{}) {
		if strings.Contains(string(raw), "client/registerCapability") {
			t.Fatalf("registered watchers with a client that does not support them: %s", raw)
		}
	}
}

// Re-applying a root's config rewrites the rule registry, and hover, code actions and completion read it without
// analyzeMu, so they must not race (#2246). Run with -race.
func TestRegistryReadersDoNotRaceConfigReapply(t *testing.T) {
	s := newRootTestServer(t, t.TempDir())
	other := config.NewConfig()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, _ = lookupHoverRuleMeta("MagicNumber")
			_, _ = lookupCodeActionFixLevel("MagicNumber")
			_ = registeredRuleNames()
		}
	}()
	for i := 0; i < 50; i++ {
		s.analyzeMu.Lock()
		if i%2 == 0 {
			s.applyConfigLocked(other)
		} else {
			s.applyConfigLocked(nil)
		}
		s.analyzeMu.Unlock()
	}
	close(stop)
	wg.Wait()
}

// hoverAt returns the hover text of the first line of the open document uri.
func hoverAt(t *testing.T, s *Server, out *syncBuffer, uri string) string {
	t.Helper()
	before := len(out.Bytes())
	params, _ := json.Marshal(HoverParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: Position{Line: 0, Character: 9}})
	s.handleMessage(&Request{JSONRPC: "2.0", ID: 7, Method: "textDocument/hover", Params: params})
	return string(out.Bytes()[before:])
}

// Hover shows the severity of the document's own root config, as its
// diagnostic does, not the workspace config's.
func TestHoverSeverityUsesDocumentRootConfig(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "ws")
	wsPath, wsContent := writeRootedProject(t, workspace)
	writeKritYML(t, workspace, "naming:\n  InvalidPackageDeclaration:\n    severity: warning\n")
	// A document outside the workspace folder, in a root with its own krit.yml.
	alphaDir := filepath.Join(t.TempDir(), "alpha")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	writeKritYML(t, alphaDir, "naming:\n  InvalidPackageDeclaration:\n    severity: error\n")

	s := newRootTestServer(t, workspace)
	out := newSyncBuffer()
	s.writer = out
	alphaURI := openRootTestDoc(s, alphaPath, alphaContent)
	wsURI := openRootTestDoc(s, wsPath, wsContent)
	s.analyzeAndPublish(alphaURI, alphaContent)
	s.analyzeAndPublish(wsURI, wsContent)

	if got := hoverAt(t, s, out, alphaURI); !strings.Contains(got, "current: error") {
		t.Fatalf("alpha hover = %s, want current: error", got)
	}
	if got := hoverAt(t, s, out, wsURI); !strings.Contains(got, "current: warning") {
		t.Fatalf("workspace document hover = %s, want current: warning", got)
	}
}

// Saving the workspace folder's own krit.yml reloads it before re-publishing.
func TestDidSaveWorkspaceKritYMLReloadsWorkspaceConfig(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "ws")
	path, content := writeRootedProject(t, workspace)
	cfgPath := writeKritYML(t, workspace, disableInvalidPackage)

	s := newRootTestServer(t, workspace)
	out := newSyncBuffer()
	s.writer = out
	uri := openRootTestDoc(s, path, content)
	if _, cols, ok := s.analyzeGo(uri, content); !ok || hasRule(cols, "InvalidPackageDeclaration") {
		t.Fatal("fixture: the workspace krit.yml turns InvalidPackageDeclaration off")
	}

	writeKritYML(t, workspace, "naming:\n  InvalidPackageDeclaration:\n    active: true\n")
	params, _ := json.Marshal(DidSaveTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: pathToURI(cfgPath)}})
	s.handleMessage(&Request{JSONRPC: "2.0", Method: "textDocument/didSave", Params: params})
	if r, ok := publishedRules(t, out.Bytes(), uri); !ok || !containsRule(r, "InvalidPackageDeclaration") {
		t.Fatalf("re-published rules = %v (sent %v), want InvalidPackageDeclaration after re-enabling it", r, ok)
	}

	// Removing the file returns to the defaults.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	s.handleMessage(watchedFilesRequest(t, FileEvent{URI: pathToURI(cfgPath), Type: FileChangeDeleted}))
	s.analyzeMu.Lock()
	stale := s.cfg != nil
	s.analyzeMu.Unlock()
	if stale {
		t.Fatal("after deleting the workspace krit.yml its config is still loaded")
	}
	if _, cols, ok := s.analyzeGo(uri, content); !ok || !hasRule(cols, "InvalidPackageDeclaration") {
		t.Fatal("after deleting the workspace krit.yml the default rules should apply")
	}
}

// Closing the last document under a root evicts its analyzer, and a reopen
// rebuilds it; closing one of two documents keeps it (#2255).
func TestDidCloseEvictsRootAnalyzerOfLastDocument(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "ws")
	writeRootedProject(t, workspace)
	alphaDir := filepath.Join(t.TempDir(), "alpha")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	secondPath := filepath.Join(alphaDir, "sub", "Bar.kt")
	if err := os.WriteFile(secondPath, []byte("package alpha.sub\n\nclass Bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newRootTestServer(t, workspace)
	s.writer = newSyncBuffer()
	firstURI := openRootTestDoc(s, alphaPath, alphaContent)
	secondURI := openRootTestDoc(s, secondPath, []byte("package alpha.sub\n\nclass Bar\n"))
	s.analyzeAndPublish(firstURI, alphaContent)
	hasRoot := func() bool {
		s.analyzeMu.Lock()
		defer s.analyzeMu.Unlock()
		_, ok := s.rootAnalyzers[s.dirRootLocked(alphaDir)]
		return ok
	}
	if !hasRoot() {
		t.Fatal("no analyzer for the opened root")
	}
	closeDoc := func(uri string) {
		params, _ := json.Marshal(DidCloseTextDocumentParams{TextDocument: TextDocumentIdentifier{URI: uri}})
		s.handleDidClose(&Request{JSONRPC: "2.0", Method: "textDocument/didClose", Params: params})
	}
	closeDoc(firstURI)
	if !hasRoot() {
		t.Fatal("analyzer evicted while another document is open under the root")
	}
	closeDoc(secondURI)
	if hasRoot() {
		t.Fatal("analyzer kept after the last document closed")
	}

	reopened := openRootTestDoc(s, alphaPath, alphaContent)
	s.analyzeAndPublish(reopened, alphaContent)
	if !hasRoot() {
		t.Fatal("analyzer not rebuilt on reopen")
	}
	s.analyzeMu.Lock()
	kept := s.rootAnalyzers[s.dirRootLocked(workspace)] == s.analyzer
	s.analyzeMu.Unlock()
	if !kept {
		t.Fatal("workspace analyzer missing")
	}
}
