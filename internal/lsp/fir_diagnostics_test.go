package lsp

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/scanner"
)

// firSample has one Go finding (PrintlnInProduction on line 4) and no `!!`.
const firSample = "package sample\n\nfun greet(name: String?) {\n    println(name)\n}\n"

type firTestServer struct {
	s    *Server
	out  *syncBuffer
	uri  string
	path string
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
	out := newSyncBuffer()
	s := NewServer(bufio.NewReader(strings.NewReader("")), out)
	s.rootURI = pathToURI(root)
	s.fir.configure(mode, 0)
	s.fir.testChecker = checker
	// The Java preflight notice is covered by fir_notice_test.go.
	s.firPreflightOnce.Do(func() {})
	s.loadConfigAndBuildDispatcher()
	s.initialized = true
	t.Cleanup(s.fir.cancelAll)
	return &firTestServer{s: s, out: out, uri: pathToURI(path), path: path}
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
