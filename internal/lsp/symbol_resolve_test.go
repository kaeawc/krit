package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/kaeawc/krit/internal/oracle"
)

const (
	alphaRepoURI = "file:///tmp/proj/alpha/Repository.kt"
	betaRepoURI  = "file:///tmp/proj/beta/Repository.kt"
)

// buildSameNameFixture indexes two Repository classes in different packages,
// plus a library List that shares a simple name with kotlin.collections.List.
func buildSameNameFixture(extra map[string]*oracle.File) *oracle.Index {
	files := map[string]*oracle.File{
		"/tmp/proj/alpha/Repository.kt": {
			Package: "com.alpha",
			Declarations: []*oracle.Class{{
				FQN:     "com.alpha.Repository",
				Kind:    "class",
				Members: []*oracle.Member{{Name: "load", Kind: "function"}},
			}},
		},
		"/tmp/proj/beta/Repository.kt": {
			Package: "com.beta",
			Declarations: []*oracle.Class{{
				FQN:     "com.beta.Repository",
				Kind:    "class",
				Members: []*oracle.Member{{Name: "load", Kind: "function"}},
			}},
		},
	}
	for path, f := range extra {
		files[path] = f
	}
	return oracle.BuildIndex(&oracle.Data{
		Version: 1,
		Files:   files,
		Dependencies: map[string]*oracle.Class{
			"kotlin.collections.List": {FQN: "kotlin.collections.List", Kind: "interface", JARPath: "/tmp/kotlin-stdlib.jar"},
			"com.other.List":          {FQN: "com.other.List", Kind: "class", JARPath: "/tmp/other.jar"},
		},
	})
}

// cursorAt returns the position of the first occurrence of marker in src,
// offset by delta characters.
func cursorAt(t *testing.T, src, marker string, delta int) Position {
	t.Helper()
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("marker %q not in source", marker)
	}
	i += delta
	line := strings.Count(src[:i], "\n")
	col := i - (strings.LastIndex(src[:i], "\n") + 1)
	return Position{Line: uint32(line), Character: uint32(col)}
}

func runDefinition(t *testing.T, server *Server, uri, src string, pos Position) []Location {
	t.Helper()
	server.docs[uri] = &Document{URI: uri, Content: []byte(src)}
	paramsBytes, _ := json.Marshal(DefinitionParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: pos})
	var output bytes.Buffer
	server.writer = &output
	server.handleDefinition(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/definition", Params: paramsBytes})
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no response")
	}
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Result == nil {
		return nil
	}
	raw, _ := json.Marshal(resp.Result)
	var many []Location
	if err := json.Unmarshal(raw, &many); err == nil {
		return many
	}
	var one Location
	if err := json.Unmarshal(raw, &one); err != nil {
		t.Fatalf("unmarshal location: %v (%s)", err, raw)
	}
	return []Location{one}
}

func runHover(t *testing.T, server *Server, uri, src string, pos Position) string {
	t.Helper()
	server.docs[uri] = &Document{URI: uri, Content: []byte(src)}
	paramsBytes, _ := json.Marshal(HoverParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: pos})
	var output bytes.Buffer
	server.writer = &output
	server.handleHover(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/hover", Params: paramsBytes})
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no response")
	}
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Result == nil {
		return ""
	}
	raw, _ := json.Marshal(resp.Result)
	var hover Hover
	if err := json.Unmarshal(raw, &hover); err != nil {
		t.Fatalf("unmarshal hover: %v", err)
	}
	return hover.Contents.Value
}

func locURIs(locs []Location) []string {
	out := make([]string, 0, len(locs))
	for _, l := range locs {
		out = append(out, l.URI)
	}
	sort.Strings(out)
	return out
}

func TestDefinitionResolvesSameNamedClassesThroughImportsAndPackage(t *testing.T) {
	cases := []struct {
		name   string
		uri    string
		src    string
		marker string
		delta  int
		want   string
	}{
		{
			name:   "explicit import",
			uri:    "file:///tmp/proj/app/UseBeta.kt",
			src:    "package com.app\n\nimport com.beta.Repository\n\nfun use(r: Repository) = r\n",
			marker: "r: Repository", delta: 3,
			want: betaRepoURI,
		},
		{
			name:   "same package",
			uri:    "file:///tmp/proj/alpha/UseAlpha.kt",
			src:    "package com.alpha\n\nfun use(r: Repository) = r\n",
			marker: "r: Repository", delta: 3,
			want: alphaRepoURI,
		},
		{
			name:   "star import",
			uri:    "file:///tmp/proj/app/UseStar.kt",
			src:    "package com.app\n\nimport com.beta.*\n\nfun use(r: Repository) = r\n",
			marker: "r: Repository", delta: 3,
			want: betaRepoURI,
		},
		{
			name:   "import alias",
			uri:    "file:///tmp/proj/app/UseAlias.kt",
			src:    "package com.app\n\nimport com.alpha.Repository as AlphaRepo\n\nfun use(r: AlphaRepo) = r\n",
			marker: "r: AlphaRepo", delta: 3,
			want: alphaRepoURI,
		},
		{
			name:   "qualified reference",
			uri:    "file:///tmp/proj/app/UseQualified.kt",
			src:    "package com.app\n\nfun use(r: com.beta.Repository) = r\n",
			marker: "beta.Repository", delta: 5,
			want: betaRepoURI,
		},
		{
			name:   "explicit import beats same package",
			uri:    "file:///tmp/proj/alpha/UseBetaFromAlpha.kt",
			src:    "package com.alpha\n\nimport com.beta.Repository\n\nfun use(r: Repository) = r\n",
			marker: "r: Repository", delta: 3,
			want: betaRepoURI,
		},
		{
			name:   "same package beats star import",
			uri:    "file:///tmp/proj/alpha/UseAlphaOverStar.kt",
			src:    "package com.alpha\n\nimport com.beta.*\n\nfun use(r: Repository) = r\n",
			marker: "r: Repository", delta: 3,
			want: alphaRepoURI,
		},
		{
			name:   "default kotlin import",
			uri:    "file:///tmp/proj/app/UseList.kt",
			src:    "package com.app\n\nfun use(r: List<String>) = r\n",
			marker: "r: List", delta: 3,
			want: "krit-jar",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &Server{docs: make(map[string]*Document)}
			server.SetOracleIndex(buildSameNameFixture(nil))
			locs := runDefinition(t, server, tc.uri, tc.src, cursorAt(t, tc.src, tc.marker, tc.delta))
			if len(locs) != 1 {
				t.Fatalf("want one location, got %v", locURIs(locs))
			}
			if tc.want == "krit-jar" {
				ref, err := ParseJARURI(locs[0].URI)
				if err != nil {
					t.Fatalf("not a jar URI: %q", locs[0].URI)
				}
				if ref.FQN != "kotlin.collections.List" {
					t.Fatalf("resolved %q, want kotlin.collections.List", ref.FQN)
				}
				return
			}
			if locs[0].URI != tc.want {
				t.Fatalf("URI = %q, want %q", locs[0].URI, tc.want)
			}
		})
	}
}

func TestDefinitionAmbiguousSimpleNameReturnsEveryCandidate(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nfun use(r: Repository) = r\n"
	locs := runDefinition(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "r: Repository", 3))
	got := locURIs(locs)
	want := []string{alphaRepoURI, betaRepoURI}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDefinitionAmbiguousStarImportsReturnBoth(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nimport com.alpha.*\nimport com.beta.*\n\nfun use(r: Repository) = r\n"
	locs := runDefinition(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "r: Repository", 3))
	if len(locs) != 2 {
		t.Fatalf("want both candidates, got %v", locURIs(locs))
	}
}

func TestDefinitionPrefersOracleCallTargetAtPosition(t *testing.T) {
	src := "package com.app\n\nimport com.alpha.*\nimport com.beta.*\n\nfun use() = Repository()\n"
	pos := cursorAt(t, src, "Repository()", 0)
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				// Oracle positions are 1-based; FIR names a constructor call `<init>`.
				posKey(pos): {Type: "com.beta.Repository", CallTarget: "com.beta.Repository.<init>"},
			},
		},
	}))
	locs := runDefinition(t, server, "file:///tmp/proj/app/Use.kt", src, pos)
	if len(locs) != 1 || locs[0].URI != betaRepoURI {
		t.Fatalf("got %v, want [%s]", locURIs(locs), betaRepoURI)
	}
}

func TestDefinitionMemberCallOnUnknownReceiverStaysAmbiguous(t *testing.T) {
	// A top-level `load` in the same package must not win over members reached through a receiver.
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nfun use(r: Any) = make().load()\n"
	locs := runDefinition(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "load()", 0))
	if len(locs) != 2 {
		t.Fatalf("want both load members, got %v", locURIs(locs))
	}
}

func TestHoverResolvesSameNamedClassThroughImport(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nimport com.beta.Repository\n\nfun use(r: Repository) = r\n"
	got := runHover(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "r: Repository", 3))
	if !strings.Contains(got, "com.beta.Repository") {
		t.Fatalf("hover missing beta FQN: %q", got)
	}
	if strings.Contains(got, "com.alpha.Repository") {
		t.Fatalf("hover describes the wrong class: %q", got)
	}
}

func TestHoverAmbiguousSimpleNameDoesNotDescribeOneCandidate(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nfun use(r: Repository) = r\n"
	got := runHover(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "r: Repository", 3))
	if strings.Contains(got, "```kotlin") {
		t.Fatalf("ambiguous hover rendered a declaration: %q", got)
	}
	if !strings.Contains(got, "Ambiguous") || !strings.Contains(got, "com.alpha.Repository") || !strings.Contains(got, "com.beta.Repository") {
		t.Fatalf("ambiguous hover should name both candidates: %q", got)
	}
}

func TestReferencesUseResolvedDeclarationOnly(t *testing.T) {
	src := "package com.app\n\nimport com.beta.Repository\n\nfun use() = Repository()\n"
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Other.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				"3:5": {Type: "com.alpha.Repository", CallTarget: "com.alpha.Repository"},
				"4:5": {Type: "com.beta.Repository", CallTarget: "com.beta.Repository"},
			},
		},
	}))
	uri := "file:///tmp/proj/app/Use.kt"
	server.docs[uri] = &Document{URI: uri, Content: []byte(src)}
	paramsBytes, _ := json.Marshal(ReferenceParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     cursorAt(t, src, "Repository()", 0),
		Context:      ReferenceContext{IncludeDeclaration: false},
	})
	var output bytes.Buffer
	server.writer = &output
	server.handleReferences(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/references", Params: paramsBytes})
	msgs, _ := collectMessages(output.Bytes())
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw, _ := json.Marshal(resp.Result)
	var locs []Location
	if err := json.Unmarshal(raw, &locs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(locs) != 1 || locs[0].Range.Start.Line != 3 {
		t.Fatalf("want only the beta reference on line 4, got %+v", locs)
	}
}

func TestRenameAmbiguousSimpleNameIsRejected(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(nil))
	src := "package com.app\n\nfun use(r: Repository) = r\n"
	uri := "file:///tmp/proj/app/Use.kt"
	server.docs[uri] = &Document{URI: uri, Content: []byte(src)}
	paramsBytes, _ := json.Marshal(RenameParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     cursorAt(t, src, "r: Repository", 3),
		NewName:      "Store",
	})
	var output bytes.Buffer
	server.writer = &output
	server.handleRename(&Request{JSONRPC: "2.0", ID: float64(1), Method: "textDocument/rename", Params: paramsBytes})
	msgs, _ := collectMessages(output.Bytes())
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "ambiguous") {
		t.Fatalf("want an ambiguity error, got result=%v error=%v", resp.Result, resp.Error)
	}
}

// receiverFixture records `repo.load()` and `Repository.load()` on line 6 the
// way FIR does: each call keyed at the start of the whole expression.
const receiverSrc = "package com.app\n\nimport com.beta.Repository\n\nfun use(repo: Repository) {\n  repo.load(); Repository.load()\n}\n"

func receiverFixture() *oracle.Index {
	return buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				"6:3":  {Type: "kotlin.Unit", CallTarget: "com.beta.Repository.load"},
				"6:16": {Type: "kotlin.Unit", CallTarget: "com.beta.Repository.load"},
			},
		},
		"/tmp/proj/app/Other.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				"3:5": {Type: "kotlin.Unit", CallTarget: "com.beta.Repository.load"},
			},
		},
	})
}

func TestDefinitionOnCallReceiverDoesNotResolveToCallee(t *testing.T) {
	const uri = "file:///tmp/proj/app/Use.kt"
	cases := []struct {
		name, marker, want string
	}{
		{name: "receiver local", marker: "repo.load", want: uri},
		{name: "receiver class", marker: "Repository.load", want: betaRepoURI},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &Server{docs: make(map[string]*Document)}
			server.SetOracleIndex(receiverFixture())
			locs := runDefinition(t, server, uri, receiverSrc, cursorAt(t, receiverSrc, tc.marker, 0))
			if len(locs) != 1 || locs[0].URI != tc.want {
				t.Fatalf("got %+v, want one location in %s", locs, tc.want)
			}
		})
	}
}

func TestHoverOnCallReceiverClassDescribesClass(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(receiverFixture())
	got := runHover(t, server, "file:///tmp/proj/app/Use.kt", receiverSrc, cursorAt(t, receiverSrc, "Repository.load", 0))
	if strings.Contains(got, "load") {
		t.Fatalf("hover on the receiver describes the callee: %q", got)
	}
	if !strings.Contains(got, "com.beta.Repository") {
		t.Fatalf("hover missing the receiver class: %q", got)
	}
}

func TestDefinitionOnQualifiedCalleeUsesOracleTarget(t *testing.T) {
	// Without the oracle, `load` matches both Repository members.
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(receiverFixture())
	got := runHover(t, server, "file:///tmp/proj/app/Use.kt", receiverSrc, cursorAt(t, receiverSrc, "load(); Repository", 0))
	if !strings.Contains(got, "com.beta.Repository.load") || strings.Contains(got, "com.alpha") {
		t.Fatalf("hover on the callee = %q, want only com.beta.Repository.load", got)
	}
}

func TestRenameCallReceiverLocalStaysFileLocal(t *testing.T) {
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(receiverFixture())
	uri := "file:///tmp/proj/app/Use.kt"
	edit := runRename(t, server, uri, receiverSrc, cursorAt(t, receiverSrc, "repo.load", 0), "r2")
	if len(edit.Changes) != 1 || len(edit.Changes[uri]) != 2 {
		t.Fatalf("want the two `repo` occurrences in %s only, got %+v", uri, edit.Changes)
	}
	for _, e := range edit.Changes[uri] {
		if e.NewText != "r2" {
			t.Fatalf("unexpected edit %+v", e)
		}
	}
}

func TestRenameFromConstructorCallRenamesClass(t *testing.T) {
	src := "package com.beta\n\nclass Repository\n\nfun use() = Repository()\n"
	uri := betaRepoURI
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/beta/Repository.kt": {
			Package: "com.beta",
			Declarations: []*oracle.Class{{
				FQN:  "com.beta.Repository",
				Kind: "class",
				// FIR indexes the constructor as the member `<init>`.
				Members: []*oracle.Member{{Name: "<init>", Kind: "constructor"}},
			}},
			Expressions: map[string]*oracle.ExpressionType{
				"5:13": {Type: "com.beta.Repository", CallTarget: "com.beta.Repository.<init>"},
			},
		},
		"/tmp/proj/app/Other.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				"3:5": {Type: "com.beta.Repository", CallTarget: "com.beta.Repository.<init>"},
			},
		},
	}))
	edit := runRename(t, server, uri, src, cursorAt(t, src, "Repository()", 0), "Store")
	if len(edit.Changes) != 1 {
		t.Fatalf("rename must not emit constructor-only edits in other files: %+v", edit.Changes)
	}
	lines := map[uint32]bool{}
	for _, e := range edit.Changes[uri] {
		lines[e.Range.Start.Line] = true
	}
	if !lines[2] || !lines[4] {
		t.Fatalf("want the class declaration (line 3) and the call (line 5) renamed, got %+v", edit.Changes[uri])
	}
}

func TestDefinitionOracleColumnsAreUTF16(t *testing.T) {
	// The emoji is 4 UTF-8 bytes and 2 UTF-16 units before the call.
	src := "package com.app\n\nimport com.alpha.*\nimport com.beta.*\n\nfun use() = \"\U0001F600\" to Repository()\n"
	i := strings.Index(src, "Repository()")
	lineStart := strings.LastIndex(src[:i], "\n") + 1
	col := len(utf16.Encode([]rune(src[lineStart:i]))) + 1
	server := &Server{docs: make(map[string]*Document)}
	server.SetOracleIndex(buildSameNameFixture(map[string]*oracle.File{
		"/tmp/proj/app/Use.kt": {
			Package: "com.app",
			Expressions: map[string]*oracle.ExpressionType{
				fmt.Sprintf("6:%d", col): {Type: "com.beta.Repository", CallTarget: "com.beta.Repository.<init>"},
			},
		},
	}))
	locs := runDefinition(t, server, "file:///tmp/proj/app/Use.kt", src, cursorAt(t, src, "Repository()", 0))
	if len(locs) != 1 || locs[0].URI != betaRepoURI {
		t.Fatalf("got %v, want [%s]", locURIs(locs), betaRepoURI)
	}
}

// betaRepoSrc is the indexed text of the file declaring com.beta.Repository.load.
const betaRepoSrc = "package com.beta\n\nclass Repository {\n  fun load() {}\n}\n"

// openDeclaringFile opens the file declaring com.beta.Repository.load, which a
// workspace rename edits, unless the test opened it already.
func openDeclaringFile(server *Server) {
	server.docsMu.Lock()
	defer server.docsMu.Unlock()
	if _, ok := server.docs[betaRepoURI]; !ok {
		server.docs[betaRepoURI] = indexedDoc(betaRepoURI, betaRepoSrc)
	}
}

// putDoc opens doc under docsMu, which a diagnostic timer may read meanwhile.
func putDoc(server *Server, doc *Document) {
	server.docsMu.Lock()
	defer server.docsMu.Unlock()
	server.docs[doc.URI] = doc
}

func runRename(t *testing.T, server *Server, uri, src string, pos Position, newName string) WorkspaceEdit {
	t.Helper()
	openDeclaringFile(server)
	putDoc(server, indexedDoc(uri, src))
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
	if resp.Error != nil {
		t.Fatalf("rename error: %v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		t.Fatalf("unmarshal edit: %v", err)
	}
	return edit
}

func posKey(pos Position) string {
	return fmt.Sprintf("%d:%d", pos.Line+1, pos.Character+1)
}
