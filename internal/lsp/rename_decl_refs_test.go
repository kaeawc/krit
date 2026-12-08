package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	declRepoSrc = "package com.shop\n\nclass Repository {\n  fun load() {}\n}\n"
	declUseSrc  = "package com.app\n\nimport com.shop.Repository\n\nfun use(repo: Repository) = repo.load()\n"
	declSelfSrc = "package com.shop\n\nfun Repository.reload() {\n  load()\n}\n"
	declLoadFQN = "com.shop.Repository.load"
)

// declFixture writes a method declared in Repository.kt and called from
// Use.kt (qualified) and Self.kt (unqualified) to disk, and indexes it.
func declFixture(t *testing.T) (server *Server, repo, use, self string) {
	t.Helper()
	dir := t.TempDir()
	repo, use, self = filepath.Join(dir, "Repository.kt"), filepath.Join(dir, "Use.kt"), filepath.Join(dir, "Self.kt")
	for path, src := range map[string]string{repo: declRepoSrc, use: declUseSrc, self: declSelfSrc} {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	useKey, useCall := firCallKey(t, declUseSrc, "repo.load()", 0, "repo.load()", declLoadFQN)
	selfKey, selfCall := firCallKey(t, declSelfSrc, "load()\n}", 0, "load()", declLoadFQN)
	server = &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(oracle.BuildIndex(&oracle.Data{Version: 1, Files: map[string]*oracle.File{
		repo: {Package: "com.shop", Declarations: []*oracle.Class{{
			FQN: "com.shop.Repository", Kind: "class",
			Members: []*oracle.Member{{Name: "load", Kind: "function"}},
		}}},
		use:  {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{useKey: useCall}},
		self: {Package: "com.shop", Expressions: map[string]*oracle.ExpressionType{selfKey: selfCall}},
	}}))
	return server, repo, use, self
}

func TestRenameMethodEditsDeclarationAndCallsInOtherFilesOnce(t *testing.T) {
	server, repo, use, self := declFixture(t)
	useURI := pathToURI(use)
	edit := runRename(t, server, useURI, declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	if len(edit.Changes) != 3 {
		t.Fatalf("want edits in 3 files, got %+v", edit.Changes)
	}
	for path, src := range map[string]string{repo: declRepoSrc, use: declUseSrc, self: declSelfSrc} {
		edits := edit.Changes[pathToURI(path)]
		if len(edits) != 1 {
			t.Fatalf("want one edit in %s, got %+v", path, edits)
		}
		want := strings.Replace(src, "load()", "fetch()", 1)
		if path == self {
			want = strings.Replace(src, "  load()", "  fetch()", 1)
		}
		if got := applyEdits(t, src, edits); got != want {
			t.Fatalf("renamed %s = %q, want %q", filepath.Base(path), got, want)
		}
	}
}

// The declaration is edited in its open buffer, and only once when the
// rename starts from it.
func TestRenameMethodFromOpenDeclaringBufferEditsDeclarationOnce(t *testing.T) {
	server, repo, _, _ := declFixture(t)
	repoURI := pathToURI(repo)
	edit := runRename(t, server, repoURI, declRepoSrc, cursorAt(t, declRepoSrc, "load", 0), "fetch")
	edits := edit.Changes[repoURI]
	if len(edits) != 1 {
		t.Fatalf("want one edit in the declaring buffer, got %+v", edit.Changes)
	}
	if got, want := applyEdits(t, declRepoSrc, edits), strings.Replace(declRepoSrc, "load", "fetch", 1); got != want {
		t.Fatalf("renamed declaration = %q, want %q", got, want)
	}
}

func TestRenameMethodRefusesDroppedFileThatCalledIt(t *testing.T) {
	server, _, use, self := declFixture(t)
	server.oracleIndex().RemoveFile(self)
	rpcErr := renameError(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	wantDroppedRefusal(t, rpcErr, self)
}

// Indexing a dropped file again lets rename use its fresh records.
func TestRenameMethodUsesDroppedFileOnceIndexedAgain(t *testing.T) {
	server, _, use, self := declFixture(t)
	idx := server.oracleIndex()
	idx.RemoveFile(self)
	key, call := firCallKey(t, declSelfSrc, "load()\n}", 0, "load()", declLoadFQN)
	idx.ApplyFileUpdate(self, &oracle.File{Package: "com.shop", Expressions: map[string]*oracle.ExpressionType{key: call}})
	edit := runRename(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	if len(edit.Changes[pathToURI(self)]) != 1 {
		t.Fatalf("want Self.kt edited from its new records, got %+v", edit.Changes)
	}
}

func TestRenameMethodRefusesDeclarationItCannotTellApart(t *testing.T) {
	server, repo, use, _ := declFixture(t)
	overloaded := "package com.shop\n\nclass Repository {\n  fun load() {}\n  fun load(id: Int) {}\n}\n"
	if err := os.WriteFile(repo, []byte(overloaded), 0o600); err != nil {
		t.Fatal(err)
	}
	server.SetOracleIndex(server.oracleIndex())
	rpcErr := renameError(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, repo) || !strings.Contains(rpcErr.Message, "2 declarations") {
		t.Fatalf("want the rename refused naming the overloads in %s, got %+v", repo, rpcErr)
	}
}

func TestRenameMethodRefusesUnreadableDeclaringFile(t *testing.T) {
	server, repo, use, _ := declFixture(t)
	if err := os.Remove(repo); err != nil {
		t.Fatal(err)
	}
	rpcErr := renameError(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, repo+": the declaration") {
		t.Fatalf("want the rename refused naming %s, got %+v", repo, rpcErr)
	}
}

func runReferences(t *testing.T, server *Server, uri, src string, pos Position, includeDecl bool) []Location {
	t.Helper()
	server.docs[uri] = indexedDoc(uri, src)
	params, _ := json.Marshal(ReferenceParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
		Context:      ReferenceContext{IncludeDeclaration: includeDecl},
	})
	var output bytes.Buffer
	server.writer = &output
	server.handleReferences(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/references", Params: params})
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no response")
	}
	var resp struct {
		Result []Location `json:"result"`
	}
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return resp.Result
}

// rangeText returns the text a single-line range covers in src.
func rangeText(src string, r Range) string {
	start := PositionToByteOffset([]byte(src), r.Start)
	end := PositionToByteOffset([]byte(src), r.End)
	return src[start:end]
}

func TestReferencesReturnCalleeAndDeclarationNameRanges(t *testing.T) {
	server, repo, use, self := declFixture(t)
	locs := runReferences(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), true)
	srcs := map[string]string{pathToURI(repo): declRepoSrc, pathToURI(use): declUseSrc, pathToURI(self): declSelfSrc}
	if len(locs) != 3 {
		t.Fatalf("want the declaration and 2 calls, got %+v", locs)
	}
	for _, loc := range locs {
		src, ok := srcs[loc.URI]
		if !ok {
			t.Fatalf("reference in unexpected file %s", loc.URI)
		}
		delete(srcs, loc.URI)
		if got := rangeText(src, loc.Range); got != "load" {
			t.Fatalf("reference in %s covers %q, want the name load", loc.URI, got)
		}
	}
}

// A reference in a file rename would refuse keeps the oracle's position in
// that file.
func TestReferencesKeepRecordedPositionInUnreadableFile(t *testing.T) {
	server, _, use, self := declFixture(t)
	if err := os.Remove(self); err != nil {
		t.Fatal(err)
	}
	locs := runReferences(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), false)
	var selfLocs []Location
	for _, loc := range locs {
		if loc.URI == pathToURI(self) {
			selfLocs = append(selfLocs, loc)
		}
	}
	want := Range{Start: Position{Line: 3, Character: 2}, End: Position{Line: 3, Character: 6}}
	if len(locs) != 2 || len(selfLocs) != 1 || selfLocs[0].Range != want {
		t.Fatalf("want the Self.kt call at its recorded position %+v, got %+v", want, locs)
	}
}

// A backticked package segment and method name still match the index FQN, and
// the rename keeps the backticks on the declaration.
func TestRenameBacktickedMethodAndPackageAcrossFiles(t *testing.T) {
	repoSrc := "package com.`shop`\n\nclass Repository {\n  fun `load`() {}\n}\n"
	dir := t.TempDir()
	repo, use := filepath.Join(dir, "Repository.kt"), filepath.Join(dir, "Use.kt")
	for path, src := range map[string]string{repo: repoSrc, use: declUseSrc} {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	useKey, useCall := firCallKey(t, declUseSrc, "repo.load()", 0, "repo.load()", declLoadFQN)
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(oracle.BuildIndex(&oracle.Data{Version: 1, Files: map[string]*oracle.File{
		repo: {Package: "com.shop", Declarations: []*oracle.Class{{
			FQN: "com.shop.Repository", Kind: "class",
			Members: []*oracle.Member{{Name: "load", Kind: "function"}},
		}}},
		use: {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{useKey: useCall}},
	}}))
	edit := runRename(t, server, pathToURI(use), declUseSrc, cursorAt(t, declUseSrc, "load()", 0), "fetch")
	if got, want := applyEdits(t, repoSrc, edit.Changes[pathToURI(repo)]), strings.Replace(repoSrc, "`load`", "`fetch`", 1); got != want {
		t.Fatalf("renamed declaration = %q, want %q", got, want)
	}
	if got, want := applyEdits(t, declUseSrc, edit.Changes[pathToURI(use)]), strings.Replace(declUseSrc, "load()", "fetch()", 1); got != want {
		t.Fatalf("renamed call = %q, want %q", got, want)
	}
}

// A file's references use one URI spelling, also for a reference whose call
// is no longer at its recorded position (#2321).
func TestReferencesUseOneURIPerFile(t *testing.T) {
	path := "/tmp/proj/app/Other.kt"
	src := renameOtherDecl + "    repo.load()\n}\n"
	good, goodET := firCallKey(t, src, "repo.load()", 0, "repo.load()", "com.beta.Repository.load")
	stale, staleET := firCallKey(t, src, "other(", 0, "other(", "com.beta.Repository.load")
	idx := buildSameNameFixture(map[string]*oracle.File{
		path: {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{good: goodET, stale: staleET}},
	})
	decl, ok := idx.FindDeclarationByFQN("com.beta.Repository.load")
	if !ok {
		t.Fatal("no declaration of load")
	}
	const spelled = "file:///tmp/proj/app/%4Fther.kt"
	load := func(p string) (string, *scanner.File, error) {
		if p != path {
			return pathToURI(p), nil, os.ErrNotExist
		}
		file, err := pipeline.ParseSingle(context.Background(), p, []byte(src))
		return spelled, file, err
	}
	var n int
	for _, loc := range workspaceReferences(idx, []*oracle.DeclLocation{decl}, false, "load", load, nil) {
		if uriToPath(loc.URI) != path {
			continue
		}
		n++
		if loc.URI != spelled {
			t.Fatalf("reference URI = %q, want the buffer's %q", loc.URI, spelled)
		}
	}
	if n != 2 {
		t.Fatalf("%d references in %s, want 2", n, path)
	}
}

// Rename says why it refuses a Java-declared member or an expect or actual
// declaration (#2321).
func TestRenameRefusalNamesJavaAndExpectActual(t *testing.T) {
	const ktPath = "/tmp/proj/common/Clock.kt"
	const ktSrc = "package com.time\n\nexpect class Clock {\n  fun now(): Long\n}\n"
	load := func(p string) (string, *scanner.File, error) {
		file, err := pipeline.ParseSingle(context.Background(), p, []byte(ktSrc))
		return pathToURI(p), file, err
	}
	java := &oracle.DeclLocation{FQN: "com.time.Timer.now", File: "/tmp/proj/Timer.java", Line: 3}
	if err := refuseOverrideFamily(newRenameFiles(load), []*oracle.DeclLocation{java}, "now"); err == nil || !strings.Contains(err.Error(), "declared in Java") {
		t.Fatalf("Java member refusal = %v", err)
	}
	expect := &oracle.DeclLocation{FQN: "com.time.Clock.now", File: ktPath, Line: 4}
	if err := refuseOverrideFamily(newRenameFiles(load), []*oracle.DeclLocation{expect}, "now"); err == nil || !strings.Contains(err.Error(), "expect or actual") {
		t.Fatalf("expect member refusal = %v", err)
	}
}
