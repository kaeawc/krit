package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/kaeawc/krit/internal/oracle"
)

const renameUseURI = "file:///tmp/proj/app/Use.kt"

// renameUseSrc holds one call of com.beta.Repository.load in each shape FIR
// keys at the start of the whole call expression. The emoji makes UTF-16
// columns differ from byte columns on its line.
const renameUseSrc = "package com.app\n" +
	"\n" +
	"import com.beta.Repository\n" +
	"\n" +
	"fun use(repo: Repository, a: Holder) {\n" +
	"  repo.load()\n" +
	"  repo?.load()\n" +
	"  a.b().load()\n" +
	"  repo\n" +
	"    .load()\n" +
	"  println(\"\U0001F600\"); repo.load()\n" +
	"}\n" +
	"\n" +
	"fun Repository.self() {\n" +
	"  load()\n" +
	"}\n"

// firCallKey returns the oracle expression key and payload FIR records for the
// call expression starting at the nth occurrence of marker in src, spanning
// callText: 1-based line and UTF-16 column of the call start, plus its bytes.
func firCallKey(t *testing.T, src, marker string, nth int, callText, target string) (string, *oracle.ExpressionType) {
	t.Helper()
	start := -1
	from := 0
	for i := 0; i <= nth; i++ {
		j := strings.Index(src[from:], marker)
		if j < 0 {
			t.Fatalf("occurrence %d of %q not in source", nth, marker)
		}
		start = from + j
		from = start + 1
	}
	if !strings.HasPrefix(src[start:], callText) {
		t.Fatalf("call text %q does not start at %q", callText, marker)
	}
	line := strings.Count(src[:start], "\n") + 1
	lineStart := strings.LastIndex(src[:start], "\n") + 1
	col := len(utf16.Encode([]rune(src[lineStart:start]))) + 1
	return fmt.Sprintf("%d:%d", line, col), &oracle.ExpressionType{
		Type:               "kotlin.Unit",
		StartByte:          start,
		EndByte:            start + len(callText),
		CallTarget:         target,
		CallTargetResolved: true,
	}
}

func renameUseExpressions(t *testing.T) map[string]*oracle.ExpressionType {
	t.Helper()
	const target = "com.beta.Repository.load"
	calls := []struct {
		marker   string
		nth      int
		callText string
	}{
		{"repo.load()", 0, "repo.load()"},
		{"repo?.load()", 0, "repo?.load()"},
		{"a.b().load()", 0, "a.b().load()"},
		{"repo\n    .load()", 0, "repo\n    .load()"},
		{"repo.load()", 1, "repo.load()"},
		{"load()\n}", 1, "load()"},
	}
	out := map[string]*oracle.ExpressionType{}
	for _, c := range calls {
		key, et := firCallKey(t, renameUseSrc, c.marker, c.nth, c.callText, target)
		out[key] = et
	}
	// `a.b()` starts where `a.b().load()` does, so FIR keys it by its end byte.
	key, et := firCallKey(t, renameUseSrc, "a.b()", 0, "a.b()", "com.app.Holder.b")
	out[key+fmt.Sprintf("@%d", et.EndByte)] = et
	return out
}

// applyEdits applies LSP edits to src, last edit first.
func applyEdits(t *testing.T, src string, edits []TextEdit) string {
	t.Helper()
	type span struct {
		start, end int
		text       string
	}
	spans := make([]span, 0, len(edits))
	for _, e := range edits {
		start := PositionToByteOffset([]byte(src), e.Range.Start)
		end := PositionToByteOffset([]byte(src), e.Range.End)
		spans = append(spans, span{start, end, e.NewText})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	out := src
	for _, s := range spans {
		out = out[:s.start] + s.text + out[s.end:]
	}
	return out
}

func renameError(t *testing.T, server *Server, uri, src string, pos Position, newName string) *RPCError {
	t.Helper()
	server.docs[uri] = &Document{URI: uri, Content: []byte(src)}
	paramsBytes, _ := json.Marshal(RenameParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: pos, NewName: newName})
	var output bytes.Buffer
	server.writer = &output
	server.handleRename(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/rename", Params: paramsBytes})
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no response")
	}
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return resp.Error
}

func TestRenameMethodEditsCalleeNameInEveryCallShape(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
	}))
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if len(edit.Changes) != 1 {
		t.Fatalf("want edits in Use.kt only, got %+v", edit.Changes)
	}
	edits := edit.Changes[renameUseURI]
	if len(edits) != 6 {
		t.Fatalf("want 6 edits, got %d: %+v", len(edits), edits)
	}
	got := applyEdits(t, renameUseSrc, edits)
	want := strings.ReplaceAll(renameUseSrc, "load()", "fetch()")
	if got != want {
		t.Fatalf("renamed source:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenameMethodReadsUnopenedFileFromDisk(t *testing.T) {
	dir := t.TempDir()
	otherPath := filepath.Join(dir, "Other.kt")
	otherSrc := "package com.app\n\nfun other(repo: com.beta.Repository) = repo.load()\n"
	if err := os.WriteFile(otherPath, []byte(otherSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	key, et := firCallKey(t, otherSrc, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
		otherPath:              {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{key: et}},
	}))
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	otherEdits := edit.Changes[pathToURI(otherPath)]
	if len(otherEdits) != 1 {
		t.Fatalf("want one edit in %s, got %+v", otherPath, edit.Changes)
	}
	if got, want := applyEdits(t, otherSrc, otherEdits), strings.Replace(otherSrc, "load()", "fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

func TestRenameMethodRefusesWhenCalleeIsNotTheOldName(t *testing.T) {
	src := renameUseSrc + "\nfun stale(repo: Repository) = repo.save()\n"
	exprs := renameUseExpressions(t)
	// The oracle is stale: it still records a `load` call where the buffer now calls `save`.
	key, et := firCallKey(t, src, "repo.save()", 0, "repo.save()", "com.beta.Repository.load")
	exprs[key] = et
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: exprs},
	}))
	rpcErr := renameError(t, server, renameUseURI, src, cursorAt(t, src, "load()\n  repo?", 0), "fetch")
	if rpcErr == nil {
		t.Fatal("want the rename refused, got an edit")
	}
	line := strings.Count(src[:strings.Index(src, "repo.save()")], "\n") + 1
	if want := fmt.Sprintf("/tmp/proj/app/Use.kt:%d", line); !strings.Contains(rpcErr.Message, want) {
		t.Fatalf("error %q does not name %s", rpcErr.Message, want)
	}
}

func TestRenameMethodRefusesWhenReferencedFileIsUnreadable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "Gone.kt")
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
		missing: {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{
			"3:5": {Type: "kotlin.Unit", CallTarget: "com.beta.Repository.load"},
		}},
	}))
	rpcErr := renameError(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, missing+":3") {
		t.Fatalf("want the rename refused naming %s:3, got %+v", missing, rpcErr)
	}
}

func TestRenameMethodChainOfSameCalleeUsesRecordedSpans(t *testing.T) {
	src := "package com.app\n\nimport com.beta.Repository\n\nfun use(repo: Repository) = repo.load().load()\n"
	const target = "com.beta.Repository.load"
	innerKey, inner := firCallKey(t, src, "repo.load()", 0, "repo.load()", target)
	outerKey, outer := firCallKey(t, src, "repo.load().load()", 0, "repo.load().load()", target)
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{
			innerKey: inner,
			outerKey + fmt.Sprintf("@%d", outer.EndByte): outer,
		}},
	}))
	edit := runRename(t, server, renameUseURI, src, cursorAt(t, src, "load()", 0), "fetch")
	if got, want := applyEdits(t, src, edit.Changes[renameUseURI]), strings.ReplaceAll(src, "load()", "fetch()"); got != want {
		t.Fatalf("renamed source = %q, want %q", got, want)
	}
}

const (
	renameOtherURI  = "file:///tmp/proj/app/Other.kt"
	renameOtherPath = "/tmp/proj/app/Other.kt"
	renameOtherDecl = "package com.app\n\nimport com.beta.Repository\n\nfun other(repo: Repository) {\n"
)

// renameOtherServer indexes Use.kt and Other.kt, with Other.kt's calls given
// by indexedSrc and calls, each a marker that is also the recorded call text.
func renameOtherServer(t *testing.T, otherPath, indexedSrc string, calls ...string) *Server {
	t.Helper()
	exprs := map[string]*oracle.ExpressionType{}
	for _, c := range calls {
		key, et := firCallKey(t, indexedSrc, c, 0, c, "com.beta.Repository.load")
		exprs[key] = et
	}
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
		otherPath:              {Package: "com.app", Expressions: exprs},
	}))
	return server
}

func renameFromUse(t *testing.T, server *Server) *RPCError {
	t.Helper()
	return renameError(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
}

func TestRenameMethodRefusesStaleOffsetOnAnotherSameNameCall(t *testing.T) {
	indexed := renameOtherDecl + "    repo.load()\n}\n"
	server := renameOtherServer(t, renameOtherPath, indexed, "repo.load()")
	// A call was inserted above, so the stale 6:5 record now lands on `cache.load()`.
	current := renameOtherDecl + "    cache.load()\n    repo.load()\n}\n"
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(current)}
	rpcErr := renameFromUse(t, server)
	if rpcErr == nil || !strings.Contains(rpcErr.Message, renameOtherPath+":6") {
		t.Fatalf("want the rename refused naming %s:6, got %+v", renameOtherPath, rpcErr)
	}
}

func TestRenameMethodEditsCallWithMatchingSpan(t *testing.T) {
	src := renameOtherDecl + "    repo.load()\n}\n"
	server := renameOtherServer(t, renameOtherPath, src, "repo.load()")
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(src)}
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	if got, want := applyEdits(t, src, edit.Changes[renameOtherURI]), strings.Replace(src, "load()", "fetch()", 1); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

func TestRenameMethodRefusesBufferEditedSinceIndexing(t *testing.T) {
	indexed := renameOtherDecl + "    repo.load()\n}\n"
	server := renameOtherServer(t, renameOtherPath, indexed, "repo.load()")
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(indexed)}
	// The inserted call has the same length as the recorded one, so only freshness catches it.
	current := renameOtherDecl + "    reap.load()\n    repo.load()\n}\n"
	params, _ := json.Marshal(DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: renameOtherURI, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: current}},
	})
	server.handleDidChange(&Request{JSONRPC: "2.0", Method: "textDocument/didChange", Params: params})
	rpcErr := renameFromUse(t, server)
	if rpcErr == nil || !strings.Contains(rpcErr.Message, renameOtherPath+":6") || !strings.Contains(rpcErr.Message, "wait a moment") {
		t.Fatalf("want a wait-and-retry refusal naming %s:6, got %+v", renameOtherPath, rpcErr)
	}
}

func TestRenameMethodRefusesOpenBufferThatDiffersFromIndexedDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	indexed := renameOtherDecl + "    repo.load()\n}\n"
	if err := os.WriteFile(path, []byte(indexed), 0o600); err != nil {
		t.Fatal(err)
	}
	server := renameOtherServer(t, path, indexed, "repo.load()")
	uri := pathToURI(path)
	server.docs[uri] = &Document{URI: uri, Content: []byte(renameOtherDecl + "    reap.load()\n    repo.load()\n}\n")}
	if rpcErr := renameFromUse(t, server); rpcErr == nil || !strings.Contains(rpcErr.Message, "wait a moment") {
		t.Fatalf("want a wait-and-retry refusal, got %+v", rpcErr)
	}
}

func TestRenameMethodRefusesDiskFileChangedAfterIndexing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	src := renameOtherDecl + "    repo.load()\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	server := renameOtherServer(t, path, src, "repo.load()")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if rpcErr := renameFromUse(t, server); rpcErr == nil || !strings.Contains(rpcErr.Message, "reports the change") {
		t.Fatalf("want a disk-change refusal, got %+v", rpcErr)
	}
}

func TestRenameMethodFindsOpenBufferByPercentEncodedURI(t *testing.T) {
	cases := []struct{ name, path, uri string }{
		{"space", "/tmp/My Proj/app/Other.kt", "file:///tmp/My%20Proj/app/Other.kt"},
		{"windows drive", `C:\proj\app\Other.kt`, "file:///c%3A/proj/app/Other.kt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := renameOtherDecl + "    repo.load()\n}\n"
			server := renameOtherServer(t, tc.path, src, "repo.load()")
			server.docs[tc.uri] = &Document{URI: tc.uri, Content: []byte(src)}
			edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
			edits, ok := edit.Changes[tc.uri]
			if !ok {
				t.Fatalf("want edits keyed by the open buffer's URI %s, got %v", tc.uri, mapKeys(edit.Changes))
			}
			if got, want := applyEdits(t, src, edits), strings.Replace(src, "load()", "fetch()", 1); got != want {
				t.Fatalf("renamed Other.kt = %q, want %q", got, want)
			}
		})
	}
}

func TestPathToURIPercentEncodes(t *testing.T) {
	cases := map[string]string{
		"/tmp/My Proj/A.kt":    "file:///tmp/My%20Proj/A.kt",
		"/tmp/a#b/A.kt":        "file:///tmp/a%23b/A.kt",
		`C:\proj\A.kt`:         "file:///C:/proj/A.kt",
		"file:///tmp/a%20b.kt": "file:///tmp/a%20b.kt",
	}
	for in, want := range cases {
		if got := pathToURI(in); got != want {
			t.Errorf("pathToURI(%q) = %q, want %q", in, got, want)
		}
	}
	if got := uriToPath(pathToURI("/tmp/My Proj/A.kt")); got != "/tmp/My Proj/A.kt" {
		t.Errorf("uriToPath(pathToURI) = %q, want the path back", got)
	}
}

func TestRenameMethodEditsInfixGenericAndTrailingLambdaCalls(t *testing.T) {
	src := renameOtherDecl + "    repo load 1\n    repo.load<Int>()\n    repo.load { 1 }\n}\n"
	server := renameOtherServer(t, renameOtherPath, src, "repo load 1", "repo.load<Int>()", "repo.load { 1 }")
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(src)}
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	want := strings.NewReplacer(" load ", " fetch ", ".load<", ".fetch<", ".load {", ".fetch {").Replace(src)
	if got := applyEdits(t, src, edit.Changes[renameOtherURI]); got != want {
		t.Fatalf("renamed Other.kt = %q, want %q", got, want)
	}
}

func TestRenameMethodRefusesCallsItCannotEdit(t *testing.T) {
	cases := []struct{ name, line, call, at string }{
		{"backticked", "    repo.`load`()\n", "repo.`load`()", ""},
		{"operator", "    repo + 1\n", "repo + 1", ""},
		// FIR keys this record at the label, which is not a callee.
		{"named argument label", "    println(load = 1)\n", "load = 1", "load"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := renameOtherDecl + tc.line + "}\n"
			exprs := map[string]*oracle.ExpressionType{}
			if tc.at == "" {
				key, et := firCallKey(t, src, tc.call, 0, tc.call, "com.beta.Repository.load")
				exprs[key] = et
			} else {
				key, _ := firCallKey(t, src, tc.call, 0, tc.at, "com.beta.Repository.load")
				exprs[key] = &oracle.ExpressionType{Type: "kotlin.Unit", CallTarget: "com.beta.Repository.load"}
			}
			server := &Server{docs: make(map[string]*Document)}
			server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
				"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
				renameOtherPath:        {Package: "com.app", Expressions: exprs},
			}))
			server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(src)}
			if rpcErr := renameFromUse(t, server); rpcErr == nil || !strings.Contains(rpcErr.Message, renameOtherPath+":6") {
				t.Fatalf("want the rename refused naming %s:6, got %+v", renameOtherPath, rpcErr)
			}
		})
	}
}

// An edit made while the startup index builds is refreshed against the index
// once it is installed, so its disk-based records never name the wrong call.
func TestRenameMethodIgnoresRefreshThatRanBeforeIndexInstalled(t *testing.T) {
	old := oracleDebounceDelay
	oracleDebounceDelay = 20 * time.Millisecond
	defer func() { oracleDebounceDelay = old }()
	indexed := renameOtherDecl + "    repo.load()\n}\n"
	exprs := map[string]*oracle.ExpressionType{}
	key, et := firCallKey(t, indexed, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
	exprs[key] = et
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.OracleRefresh = func(uri string, _ []byte) {
		if idx := server.oracleIndex(); idx != nil {
			idx.RemoveFile(uriToPath(uri))
		}
	}
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(indexed)}
	current := renameOtherDecl + "    reap.load()\n    repo.load()\n}\n"
	params, _ := json.Marshal(DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: renameOtherURI, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: current}},
	})
	server.handleDidChange(&Request{JSONRPC: "2.0", Method: "textDocument/didChange", Params: params})
	// The refresh runs while no index is installed.
	time.Sleep(200 * time.Millisecond)
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
		renameOtherPath:        {Package: "com.app", Expressions: exprs},
	}))
	rpcErr := renameFromUse(t, server)
	if rpcErr != nil {
		return
	}
	edit := runRename(t, server, renameUseURI, renameUseSrc, cursorAt(t, renameUseSrc, "load()\n  repo?", 0), "fetch")
	got := applyEdits(t, current, edit.Changes[renameOtherURI])
	if strings.Contains(got, "reap.fetch()") {
		t.Fatalf("renamed the wrong call: %q", got)
	}
}

// An edit made before the refresh hook exists is refreshed when an index is
// installed, so the buffer is not refused until the next keystroke.
func TestInstallingIndexRefreshesBuffersEditedBeforeHook(t *testing.T) {
	indexed := renameOtherDecl + "    repo.load()\n}\n"
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.docs[renameOtherURI] = &Document{URI: renameOtherURI, Content: []byte(indexed)}
	current := renameOtherDecl + "    reap.load()\n    repo.load()\n}\n"
	params, _ := json.Marshal(DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: renameOtherURI, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: current}},
	})
	server.handleDidChange(&Request{JSONRPC: "2.0", Method: "textDocument/didChange", Params: params})
	var refreshed []string
	server.OracleRefresh = func(uri string, _ []byte) {
		refreshed = append(refreshed, uri)
		if idx := server.oracleIndex(); idx != nil {
			idx.RemoveFile(uriToPath(uri))
		}
	}
	exprs := map[string]*oracle.ExpressionType{}
	key, et := firCallKey(t, indexed, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
	exprs[key] = et
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {Package: "com.app", Expressions: renameUseExpressions(t)},
		renameOtherPath:        {Package: "com.app", Expressions: exprs},
	}))
	if len(refreshed) != 1 || refreshed[0] != renameOtherURI {
		t.Fatalf("refreshed %v, want [%s]", refreshed, renameOtherURI)
	}
	doc := server.docs[renameOtherURI]
	if doc.oracleStale || !doc.oracleRefreshed {
		t.Fatalf("stale=%v refreshed=%v, want a fresh buffer", doc.oracleStale, doc.oracleRefreshed)
	}
	if rpcErr := renameFromUse(t, server); rpcErr != nil {
		t.Fatalf("rename refused after the index refreshed the buffer: %+v", rpcErr)
	}
}

// A file changed outside the editor is refused until the client reports the
// change, which drops the file's records.
func TestRenameMethodRefusesDiskChangeUntilWatchedFileEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Other.kt")
	src := renameOtherDecl + "    repo.load()\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	server := renameOtherServer(t, path, src, "repo.load()")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	rpcErr := renameFromUse(t, server)
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "reports the change") {
		t.Fatalf("want a refusal that says what clears it, got %+v", rpcErr)
	}
	params, _ := json.Marshal(DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: pathToURI(path), Type: FileChangeChanged}}})
	server.handleDidChangeWatchedFiles(&Request{JSONRPC: "2.0", Method: "workspace/didChangeWatchedFiles", Params: params})
	if rpcErr := renameFromUse(t, server); rpcErr != nil {
		t.Fatalf("rename still refused after the watched-file event: %+v", rpcErr)
	}
	if refs := server.oracleIndex().FindReferencesByFQN("com.beta.Repository.load"); slices.ContainsFunc(refs, func(r oracle.ReferenceLocation) bool { return r.File == path }) {
		t.Fatalf("records for %s kept after the watched-file event", path)
	}
}
