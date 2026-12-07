package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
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
