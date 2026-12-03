package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/logger"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
)

// firSample has one Go finding (PrintlnInProduction on line 4) and no `!!`.
const firSample = "package sample\n\nfun greet(name: String?) {\n    println(name)\n}\n"

type firTestServer struct {
	s    *Server
	out  *syncBuffer
	logs *syncBuffer
	root string
	uri  string
	path string
	jar  string
}

// newFIRTestServer starts a server whose FIR checks use checker, on a saved
// sample file in a JVM source set.
func newFIRTestServer(t *testing.T, mode string, checker firchecks.FirChecker) *firTestServer {
	t.Helper()
	oldDelay := firDebounceDelay
	firDebounceDelay = 10 * time.Millisecond
	t.Cleanup(func() { firDebounceDelay = oldDelay })

	root := t.TempDir()
	path := filepath.Join(root, "app", "src", "main", "kotlin", "Sample.kt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(firSample), 0o644); err != nil {
		t.Fatal(err)
	}
	// A stand-in jar, so the pass sees the jar path a real check would use.
	jar := filepath.Join(root, "krit-fir.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(oracle.BackendFIR.JarEnvVar(), jar)
	out := newSyncBuffer()
	logs := newSyncBuffer()
	s := NewServer(bufio.NewReader(strings.NewReader("")), out)
	s.log = logger.New(logger.Config{Writer: logs, Format: logger.FormatText, Level: slog.LevelInfo})
	s.rootURI = pathToURI(root)
	s.fir.configure(mode, 0)
	s.fir.testChecker = checker
	// The Java preflight notice is covered by fir_notice_test.go.
	s.firPreflightOnce.Do(func() {})
	s.loadConfigAndBuildDispatcher()
	s.initialized = true
	t.Cleanup(s.fir.cancelAll)
	return &firTestServer{s: s, out: out, logs: logs, root: root, uri: pathToURI(path), path: path, jar: jar}
}

func (ts *firTestServer) notify(t *testing.T, method string, params any) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	ts.s.handleMessage(&Request{JSONRPC: "2.0", Method: method, Params: raw})
}

func (ts *firTestServer) open(t *testing.T) {
	ts.notify(t, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": ts.uri, "languageId": "kotlin", "version": 1, "text": firSample,
	}})
}

func (ts *firTestServer) save(t *testing.T) {
	ts.notify(t, "textDocument/didSave", map[string]any{"textDocument": map[string]any{"uri": ts.uri}})
}

func (ts *firTestServer) change(t *testing.T, version int, text string) {
	ts.notify(t, "textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": ts.uri, "version": version},
		"contentChanges": []map[string]any{{"text": text}},
	})
}

// publishes returns the rule codes of every publishDiagnostics for the file, in order.
func (ts *firTestServer) publishes(t *testing.T) [][]string {
	t.Helper()
	msgs, err := collectMessages(ts.out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, msg := range msgs {
		var n struct {
			Method string                   `json:"method"`
			Params PublishDiagnosticsParams `json:"params"`
		}
		if json.Unmarshal(msg, &n) != nil || n.Method != "textDocument/publishDiagnostics" || n.Params.URI != ts.uri {
			continue
		}
		codes := []string{}
		for _, d := range n.Params.Diagnostics {
			// Codes are "<rule set>/<rule>".
			codes = append(codes, d.Code[strings.LastIndex(d.Code, "/")+1:])
		}
		out = append(out, codes)
	}
	return out
}

// waitPublishes waits until the file has had n publishes and returns them.
func (ts *firTestServer) waitPublishes(t *testing.T, n int) [][]string {
	t.Helper()
	ts.out.waitUntil(5*time.Second, func([]byte) bool { return false || ts.countLocked() >= n })
	got := ts.publishes(t)
	if len(got) < n {
		t.Fatalf("publishes = %v, want at least %d", got, n)
	}
	return got
}

// countLocked counts publishes from inside waitUntil, which holds the buffer lock.
func (ts *firTestServer) countLocked() int {
	data := ts.out.buf.Bytes()
	msgs, _ := collectMessages(data)
	count := 0
	for _, msg := range msgs {
		var n struct {
			Method string                   `json:"method"`
			Params PublishDiagnosticsParams `json:"params"`
		}
		if json.Unmarshal(msg, &n) == nil && n.Method == "textDocument/publishDiagnostics" && n.Params.URI == ts.uri {
			count++
		}
	}
	return count
}

func (ts *firTestServer) firFinding(rule string, line int) scanner.Finding {
	return scanner.Finding{File: ts.path, Line: line, Col: 5, Rule: rule, RuleSet: "fir", Severity: "warning", Message: "from FIR"}
}

// funcChecker answers each Check with the next function of calls.
type funcChecker struct {
	mu    sync.Mutex
	calls []func() []scanner.Finding
	n     int
}

func (c *funcChecker) Check(files []string, _, _, rules []string, _ firchecks.RuleConfigs, _ firchecks.FileFacts) (*firchecks.Result, error) {
	c.mu.Lock()
	i := c.n
	c.n++
	c.mu.Unlock()
	fake := firchecks.NewFakeFirChecker()
	if i < len(c.calls) {
		fake.Findings = c.calls[i]()
	}
	return fake.Check(files, nil, nil, rules, nil, firchecks.FileFacts{})
}

func (c *funcChecker) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestSameSourceTextIgnoresBOMAndLineEndings(t *testing.T) {
	cases := []struct {
		name         string
		disk, buffer string
		want         bool
	}{
		{"identical", "val a = 1\n", "val a = 1\n", true},
		{"crlf on disk", "val a = 1\r\nval b = 2\r\n", "val a = 1\nval b = 2\n", true},
		{"bom on disk", "\uFEFFval a = 1\n", "val a = 1\n", true},
		{"bom and crlf", "\uFEFFval a = 1\r\n", "val a = 1\n", true},
		{"unsaved edit", "val a = 1\n", "val a = 2\n", false},
		{"unsaved edit with crlf", "val a = 1\r\n", "val a = 2\n", false},
	}
	for _, tc := range cases {
		if got := sameSourceText([]byte(tc.disk), []byte(tc.buffer)); got != tc.want {
			t.Errorf("%s: sameSourceText = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFIRDropsGoFindingAfterSave(t *testing.T) {
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	ts.open(t)
	got := ts.waitPublishes(t, 2)
	if !slices.Contains(got[0], "PrintlnInProduction") {
		t.Fatalf("didOpen Go publish = %v, want PrintlnInProduction", got[0])
	}
	if slices.Contains(got[1], "PrintlnInProduction") {
		t.Fatalf("FIR publish = %v, want the Go finding FIR does not confirm dropped", got[1])
	}
	ts.save(t)
	got = ts.waitPublishes(t, 3)
	if slices.Contains(got[2], "PrintlnInProduction") {
		t.Fatalf("didSave FIR publish = %v, want PrintlnInProduction dropped", got[2])
	}
	if len(checker.Called) != 2 || len(checker.Called[0]) != 1 || checker.Called[0][0] != ts.path {
		t.Fatalf("checker calls = %v, want two checks of %s", checker.Called, ts.path)
	}
}

func TestFIROnlyFindingAppearsAfterSave(t *testing.T) {
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	checker.Findings = []scanner.Finding{ts.firFinding("PrintlnInProduction", 4), ts.firFinding("UnsafeCallOnNullableType", 4)}
	ts.open(t)
	got := ts.waitPublishes(t, 2)
	if slices.Contains(got[0], "UnsafeCallOnNullableType") {
		t.Fatalf("Go publish = %v, want no FIR-only finding", got[0])
	}
	if !slices.Contains(got[1], "UnsafeCallOnNullableType") || !slices.Contains(got[1], "PrintlnInProduction") {
		t.Fatalf("FIR publish = %v, want the confirmed Go finding and the FIR-only finding", got[1])
	}
}

func TestFIRDidChangePublishesGoImmediately(t *testing.T) {
	oldDebounce := debounceDelay
	debounceDelay = 10 * time.Millisecond
	t.Cleanup(func() { debounceDelay = oldDebounce })
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	ts.open(t)
	ts.waitPublishes(t, 2)
	ts.change(t, 2, firSample+"\nfun other() { println(1) }\n")
	got := ts.waitPublishes(t, 3)
	if n := strings.Count(strings.Join(got[2], ","), "PrintlnInProduction"); n != 2 {
		t.Fatalf("didChange publish = %v, want the Go findings of the edited buffer", got[2])
	}
	time.Sleep(50 * time.Millisecond)
	if len(checker.Called) != 1 {
		t.Fatalf("checker ran %d times, want only the didOpen check (didChange does not run FIR)", len(checker.Called))
	}
}

func TestFIROffAndNoModelKeepGoDiagnostics(t *testing.T) {
	for _, mode := range []string{firModeOff, firModeAuto} {
		t.Run(mode, func(t *testing.T) {
			checker := firchecks.NewFakeFirChecker()
			ts := newFIRTestServer(t, mode, checker)
			ts.open(t)
			ts.save(t)
			ts.waitPublishes(t, 1)
			time.Sleep(100 * time.Millisecond)
			got := ts.publishes(t)
			if len(got) != 1 || !slices.Contains(got[0], "PrintlnInProduction") {
				t.Fatalf("publishes = %v, want one Go publish", got)
			}
			if len(checker.Called) != 0 {
				t.Fatalf("checker ran %d times; %s without a build model must not run FIR", len(checker.Called), mode)
			}
		})
	}
}

func TestFIRNewerSaveCancelsInFlightCheck(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	checker := &funcChecker{}
	ts := newFIRTestServer(t, firModeOn, checker)
	checker.calls = []func() []scanner.Finding{
		func() []scanner.Finding {
			close(started)
			<-release
			return []scanner.Finding{ts.firFinding("StaleFinding", 4)}
		},
		func() []scanner.Finding { return []scanner.Finding{ts.firFinding("UnsafeCallOnNullableType", 4)} },
	}
	ts.open(t)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first check never started")
	}
	ts.save(t)
	time.Sleep(50 * time.Millisecond)
	close(release)
	got := ts.waitPublishes(t, 2)
	for _, codes := range got {
		if slices.Contains(codes, "StaleFinding") {
			t.Fatalf("publishes = %v: the cancelled check was published", got)
		}
	}
	if !slices.Contains(got[len(got)-1], "UnsafeCallOnNullableType") {
		t.Fatalf("last publish = %v, want the newer check's verdict", got[len(got)-1])
	}
	if checker.count() != 2 {
		t.Fatalf("checker ran %d times, want 2", checker.count())
	}
}

func TestFIRGatedFileNoticeOncePerSession(t *testing.T) {
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	checker.ErrorFiles[ts.path] = "Unresolved reference 'Widget'"
	ts.open(t)
	ts.waitPublishes(t, 2)
	ts.save(t)
	got := ts.waitPublishes(t, 3)
	if !slices.Contains(got[2], "PrintlnInProduction") {
		t.Fatalf("gated publish = %v, want Go findings to stand", got[2])
	}
	data := string(ts.out.Bytes())
	if n := strings.Count(data, "window/showMessage"); n != 1 {
		t.Fatalf("showMessage count = %d, want 1: %s", n, data)
	}
	if !strings.Contains(data, "gated by compile errors") || !strings.Contains(data, "Unresolved reference") {
		t.Fatalf("notice does not name the cause: %s", data)
	}
}

// A mistyped option is logged and the other options still apply.
func TestInitializationOptionsMistypedFieldKeepsTheRest(t *testing.T) {
	var output strings.Builder
	init := buildRequest(1, "initialize", map[string]any{
		"rootUri":               "file:///tmp/fir-init-mistyped",
		"capabilities":          map[string]any{},
		"initializationOptions": map[string]any{"fir": false, "configPath": "/tmp/fir-init-mistyped/krit.yml", "firLatencyBudgetSeconds": 9},
	})
	s := NewServer(bufio.NewReader(strings.NewReader(string(init))), &output)
	s.Run()
	if s.configPath != "/tmp/fir-init-mistyped/krit.yml" {
		t.Fatalf("configPath = %q; a mistyped fir dropped the other options", s.configPath)
	}
	if s.fir.budget != 9*time.Second {
		t.Fatalf("budget = %v, want 9s", s.fir.budget)
	}
}

// Go analysis from FIR checks and the message loop shares one resolver and
// analyzer; concurrent calls must not race (run with -race).
func TestAnalyzeGoConcurrentCallsAreSerialized(t *testing.T) {
	var output strings.Builder
	s := NewServer(bufio.NewReader(strings.NewReader("")), &output)
	s.loadConfigAndBuildDispatcher()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			uri := "file:///tmp/concurrent/F" + string(rune('A'+i)) + ".kt"
			content := []byte("package demo\n\nclass F" + string(rune('A'+i)) + " {\n  fun f(s: String) = s ?: \"x\"\n}\n")
			if _, _, ok := s.analyzeGo(uri, content); !ok {
				t.Errorf("analyzeGo(%s) failed", uri)
			}
		}(i)
	}
	wg.Wait()
}

func TestFIRInitializationOptions(t *testing.T) {
	cases := []struct {
		mode   string
		budget int
		want   string
		wantD  time.Duration
	}{
		{"", 0, firModeAuto, defaultFIRBudget},
		{"OFF", 5, firModeOff, 5 * time.Second},
		{"on", 0, firModeOn, defaultFIRBudget},
		{"sometimes", -1, firModeAuto, defaultFIRBudget},
	}
	for _, c := range cases {
		f := newFIRDiagnostics()
		f.configure(c.mode, c.budget)
		if f.mode != c.want || f.budget != c.wantD {
			t.Errorf("configure(%q, %d) = %s, %v; want %s, %v", c.mode, c.budget, f.mode, f.budget, c.want, c.wantD)
		}
	}
	var output strings.Builder
	init := buildRequest(1, "initialize", map[string]any{
		"rootUri":               "file:///tmp/fir-init",
		"capabilities":          map[string]any{},
		"initializationOptions": map[string]any{"fir": "off", "firLatencyBudgetSeconds": 7},
	})
	s := NewServer(bufio.NewReader(strings.NewReader(string(init))), &output)
	s.Run()
	if s.fir.mode != firModeOff || s.fir.budget != 7*time.Second {
		t.Fatalf("initialize options gave %s, %v; want off, 7s", s.fir.mode, s.fir.budget)
	}
	if !strings.Contains(output.String(), `"save":{"includeText":false}`) {
		t.Fatalf("initialize result does not ask for didSave: %s", output.String())
	}
}

// writeModel exports a build model for the sample file's source set, with a
// compiler plugin, and returns the plugin jar.
func (ts *firTestServer) writeModel(t *testing.T) string {
	t.Helper()
	plugin := filepath.Join(ts.root, "plugins", "widget-plugin.jar")
	files := map[string]string{
		filepath.Join(ts.root, "settings.gradle.kts"): "include(\":app\")\n",
		plugin: "plugin",
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{{
		"path": ":app", "dir": filepath.Join(ts.root, "app"),
		"sourceSets": []map[string]any{{
			"name": "main", "kind": "main", "platform": "jvm",
			"sourceDirs": []string{filepath.Dir(ts.path)},
			"kotlin": map[string]any{
				"compilerPluginClasspath": []string{plugin},
				"compilerPluginOptions":   []string{"plugin:widget:mode=strict"},
			},
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	files[filepath.Join(ts.root, ".krit", "gradle-model", "model.json")] = string(model)
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return plugin
}

// waitLog waits until the server log contains want.
func (ts *firTestServer) waitLog(t *testing.T, want string) {
	t.Helper()
	if !ts.logs.waitUntil(5*time.Second, func(b []byte) bool { return strings.Contains(string(b), want) }) {
		t.Fatalf("log never contained %q:\n%s", want, ts.logs.Bytes())
	}
}

// blockFirst returns a channel closed when the first check starts and a
// release function that lets it return StaleFinding.
func blockFirst(t *testing.T, ts *firTestServer, checker *funcChecker, later ...func() []scanner.Finding) (started chan struct{}, release func()) {
	t.Helper()
	started = make(chan struct{})
	gate := make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	checker.calls = append([]func() []scanner.Finding{func() []scanner.Finding {
		close(started)
		<-gate
		return []scanner.Finding{ts.firFinding("StaleFinding", 4)}
	}}, later...)
	return started, release
}

func waitStarted(t *testing.T, started chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first check never started")
	}
}

func noStalePublish(t *testing.T, got [][]string) {
	t.Helper()
	for _, codes := range got {
		if slices.Contains(codes, "StaleFinding") {
			t.Fatalf("publishes = %v: a superseded check was published", got)
		}
	}
}

// The settings split and the source-set isolation read the krit-fir jar and
// the compile target from the pass's checker, so the LSP must hand the pass
// the production checker the model built, compiler plugins included.
func TestFIRPassGivesSettingsSplitAndIsolationTheProductionChecker(t *testing.T) {
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	plugin := ts.writeModel(t)
	checker.ErrorFiles[ts.path] = "Redeclaration: class Sample"

	type recheck struct{ kind, jar, request string }
	var mu sync.Mutex
	var rechecks []recheck
	var missing []string
	record := func(kind string) func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		return func(_ context.Context, jarPath string, _ []string, request []byte) ([]byte, []string, error) {
			mu.Lock()
			defer mu.Unlock()
			rechecks = append(rechecks, recheck{kind, jarPath, string(request)})
			return nil, nil, nil
		}
	}
	ts.s.fir.testPassHook = func(opts *firchecks.PassOptions) {
		mu.Lock()
		defer mu.Unlock()
		if opts.SettingsSplitter == nil {
			missing = append(missing, "settings splitter")
		}
		if opts.Isolator == nil {
			missing = append(missing, "source-set isolator")
		}
		opts.SettingsSplitter = record("split")
		opts.Isolator = record("isolate")
	}
	ts.open(t)
	ts.waitPublishes(t, 2)

	mu.Lock()
	defer mu.Unlock()
	if len(missing) > 0 {
		t.Fatalf("the LSP pass has no %v for a file with a build model", missing)
	}
	kinds := map[string]bool{}
	for _, r := range rechecks {
		kinds[r.kind] = true
		if r.jar != ts.jar {
			t.Errorf("%s recheck got jar %q, want %q", r.kind, r.jar, ts.jar)
		}
		if !strings.Contains(r.request, plugin) {
			t.Errorf("%s recheck request lacks the source set's compiler plugin %s:\n%s", r.kind, plugin, r.request)
		}
	}
	if !kinds["split"] || !kinds["isolate"] {
		t.Fatalf("rechecks = %v, want a settings split and a source-set isolation", rechecks)
	}
}

// FIR compiles the file on disk, so a buffer with unsaved edits keeps its Go
// diagnostics until it is saved.
func TestFIRSkipsUnsavedBuffer(t *testing.T) {
	checker := firchecks.NewFakeFirChecker()
	ts := newFIRTestServer(t, firModeOn, checker)
	dirty := firSample + "\nfun other() { println(1) }\n"
	ts.notify(t, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": ts.uri, "languageId": "kotlin", "version": 1, "text": dirty,
	}})
	ts.waitPublishes(t, 1)
	ts.notify(t, "workspace/didChangeConfiguration", map[string]any{"settings": map[string]any{}})
	ts.waitPublishes(t, 2)
	time.Sleep(100 * time.Millisecond)
	got := ts.publishes(t)
	if len(got) != 2 {
		t.Fatalf("publishes = %v, want the didOpen and didChangeConfiguration Go publishes only", got)
	}
	for _, codes := range got {
		if n := strings.Count(strings.Join(codes, ","), "PrintlnInProduction"); n != 2 {
			t.Fatalf("publishes = %v, want the Go findings of the unsaved buffer", got)
		}
	}
	if len(checker.Called) != 0 {
		t.Fatalf("checker ran %d times on a buffer that differs from the file on disk", len(checker.Called))
	}
	ts.waitLog(t, "unsaved edits")

	if err := os.WriteFile(ts.path, []byte(dirty), 0o644); err != nil {
		t.Fatal(err)
	}
	ts.save(t)
	ts.waitPublishes(t, 3)
	if len(checker.Called) != 1 {
		t.Fatalf("checker ran %d times after the save, want 1", len(checker.Called))
	}
}

// A check past its budget keeps running in krit-fir. Saves made meanwhile
// wait for it without spending their own budget, and only the newest waits.
func TestFIRBudgetExpiryQueuesOnlyTheNewestSave(t *testing.T) {
	checker := &funcChecker{}
	ts := newFIRTestServer(t, firModeOn, checker)
	ts.s.fir.budget = 100 * time.Millisecond
	started, release := blockFirst(t, ts, checker,
		func() []scanner.Finding { return []scanner.Finding{ts.firFinding("UnsafeCallOnNullableType", 4)} },
		func() []scanner.Finding { return []scanner.Finding{ts.firFinding("ThirdCheck", 4)} },
	)
	ts.open(t)
	waitStarted(t, started)
	ts.waitLog(t, "latency budget")

	ts.save(t)
	ts.waitLog(t, "waits for an earlier FIR check")
	ts.save(t)
	// Longer than the budget: a waiting save must not run out its budget.
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(string(ts.logs.Bytes()), "latency budget"); n != 1 {
		t.Fatalf("latency budget logged %d times, want once for the running check:\n%s", n, ts.logs.Bytes())
	}
	release()
	got := ts.waitPublishes(t, 2)
	noStalePublish(t, got)
	if !slices.Contains(got[len(got)-1], "UnsafeCallOnNullableType") {
		t.Fatalf("last publish = %v, want the newest save's verdict", got[len(got)-1])
	}
	time.Sleep(50 * time.Millisecond)
	if checker.count() != 2 {
		t.Fatalf("checker ran %d times, want 2: the superseded waiting save must not run", checker.count())
	}
}

// didClose abandons a running check; the next didOpen checks again once
// krit-fir has finished the abandoned one.
func TestFIRDidCloseCancelsRunningCheck(t *testing.T) {
	checker := &funcChecker{}
	ts := newFIRTestServer(t, firModeOn, checker)
	started, release := blockFirst(t, ts, checker,
		func() []scanner.Finding { return []scanner.Finding{ts.firFinding("UnsafeCallOnNullableType", 4)} },
	)
	ts.open(t)
	waitStarted(t, started)
	ts.notify(t, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": ts.uri}})
	ts.waitLog(t, "FIR check cancelled")
	release()
	time.Sleep(50 * time.Millisecond)
	closed := len(ts.publishes(t))
	ts.open(t)
	got := ts.waitPublishes(t, closed+2)
	noStalePublish(t, got)
	if !slices.Contains(got[len(got)-1], "UnsafeCallOnNullableType") {
		t.Fatalf("last publish = %v, want the reopened file's verdict", got[len(got)-1])
	}
}

// An edit during a check makes its verdict stale: the edited buffer's Go
// diagnostics stay.
func TestFIRDidChangeDuringCheckKeepsEditedDiagnostics(t *testing.T) {
	oldDebounce := debounceDelay
	debounceDelay = 10 * time.Millisecond
	t.Cleanup(func() { debounceDelay = oldDebounce })
	checker := &funcChecker{}
	ts := newFIRTestServer(t, firModeOn, checker)
	started, release := blockFirst(t, ts, checker)
	ts.open(t)
	waitStarted(t, started)
	ts.change(t, 2, firSample+"\nfun other() { println(1) }\n")
	ts.waitPublishes(t, 2)
	release()
	time.Sleep(100 * time.Millisecond)
	got := ts.publishes(t)
	noStalePublish(t, got)
	if n := strings.Count(strings.Join(got[len(got)-1], ","), "PrintlnInProduction"); n != 2 {
		t.Fatalf("last publish = %v, want the edited buffer's Go findings", got[len(got)-1])
	}
}
