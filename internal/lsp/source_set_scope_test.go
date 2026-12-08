package lsp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

const (
	scopeWidgetSrc   = "package com.%s\n\nclass Widget {\n  fun render() {}\n}\n"
	scopeCallerSrc   = "package com.%s\n\nfun draw(w: Widget) {\n  w.render()\n}\n"
	scopeConsumerSrc = "package com.consumer\n\nfun use() = make().render()\n"
)

// scopeFixture is a workspace of two independent modules, alpha and beta,
// each declaring a Widget with a render member and calling it, and a
// consumer module that depends on alpha only.
type scopeFixture struct {
	server   *Server
	paths    map[string]string
	consumer string
}

// newScopeFixture writes the fixture's sources and its build model in the
// Gradle or Bazel shape, and indexes it. betaCallsAlpha records beta's call
// with alpha's FQN, the way a class with alpha's FQN declared in beta would.
func newScopeFixture(t *testing.T, modelName string, betaCallsAlpha bool) *scopeFixture {
	t.Helper()
	root := t.TempDir()
	f := &scopeFixture{paths: map[string]string{}}
	srcDir := func(module string) string { return filepath.Join(root, module, "src", "main", "kotlin") }
	texts := map[string]string{}
	for _, module := range []string{"alpha", "beta"} {
		widget := filepath.Join(srcDir(module), "Widget.kt")
		caller := filepath.Join(srcDir(module), "Caller.kt")
		f.paths[module+"/Widget"], f.paths[module+"/Caller"] = widget, caller
		texts[widget] = strings.ReplaceAll(scopeWidgetSrc, "%s", module)
		texts[caller] = strings.ReplaceAll(scopeCallerSrc, "%s", module)
	}
	f.consumer = filepath.Join(srcDir("consumer"), "Use.kt")
	texts[f.consumer] = scopeConsumerSrc

	marker, projectPath := "settings.gradle.kts", func(module string) string { return ":" + module }
	if modelName == "bazel-model" {
		marker, projectPath = "MODULE.bazel", func(module string) string { return "//" + module + ":" + module }
	}
	var projects []map[string]any
	for _, module := range []string{"alpha", "beta", "consumer"} {
		set := map[string]any{"name": "main", "kind": "main", "platform": "jvm", "sourceDirs": []string{srcDir(module)}}
		if module == "consumer" {
			set["projectDeps"] = []string{projectPath("alpha")}
		}
		if modelName == "bazel-model" {
			var files []string
			for path := range texts {
				if filepath.Dir(path) == srcDir(module) {
					files = append(files, path)
				}
			}
			slices.Sort(files)
			set["sourceFiles"] = files
		}
		projects = append(projects, map[string]any{"path": projectPath(module), "dir": filepath.Join(root, module), "sourceSets": []map[string]any{set}})
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": projects})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{filepath.Join(root, marker): "", filepath.Join(root, ".krit", modelName, "model.json"): string(model)}
	for path, text := range texts {
		files[path] = text
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	indexed := map[string]*oracle.File{}
	for _, module := range []string{"alpha", "beta"} {
		indexed[f.paths[module+"/Widget"]] = &oracle.File{
			Package: "com." + module,
			Declarations: []*oracle.Class{{
				FQN: "com." + module + ".Widget", Kind: "class",
				Members: []*oracle.Member{{Name: "render", Kind: "function", Line: 4, Column: 3}},
			}},
		}
		target := "com." + module + ".Widget.render"
		if module == "beta" && betaCallsAlpha {
			target = "com.alpha.Widget.render"
		}
		caller := f.paths[module+"/Caller"]
		key, et := firCallKey(t, texts[caller], "w.render()", 0, "w.render()", target)
		indexed[caller] = &oracle.File{Package: "com." + module, Expressions: map[string]*oracle.ExpressionType{key: et}}
	}
	f.server = &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	f.server.setOracleIndexReadAt(oracle.BuildIndex(&oracle.Data{Version: 1, Files: indexed}), time.Now().Add(time.Minute))
	for path, text := range texts {
		putDoc(f.server, indexedDoc(pathToURI(path), text))
	}
	return f
}

// request runs one handler on the consumer's render call and returns its response.
func (f *scopeFixture) request(t *testing.T, method string, params any) Response {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	f.server.writer = &output
	req := &Request{JSONRPC: "2.0", ID: float64(1), Method: method, Params: raw}
	if method == "textDocument/rename" {
		f.server.handleRename(req)
	} else {
		f.server.handleReferences(req)
	}
	msgs, _ := collectMessages(output.Bytes())
	if len(msgs) == 0 {
		t.Fatal("no response")
	}
	var resp Response
	if err := json.Unmarshal(msgs[0], &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func (f *scopeFixture) cursor(t *testing.T) Position {
	return cursorAt(t, scopeConsumerSrc, "render()", 0)
}

// A member call the oracle did not type resolves by simple name; references
// and rename from the consumer keep only the render that the consumer's
// module can see (#2313).
func TestReferencesFromSimpleNameKeepTheVisibleDeclaration(t *testing.T) {
	for _, modelName := range []string{"gradle-model", "bazel-model"} {
		t.Run(modelName, func(t *testing.T) {
			f := newScopeFixture(t, modelName, false)
			resp := f.request(t, "textDocument/references", ReferenceParams{
				TextDocument: TextDocumentIdentifier{URI: pathToURI(f.consumer)},
				Position:     f.cursor(t),
				Context:      ReferenceContext{IncludeDeclaration: true},
			})
			raw, _ := json.Marshal(resp.Result)
			var locs []Location
			if err := json.Unmarshal(raw, &locs); err != nil {
				t.Fatal(err)
			}
			got := locURIs(locs)
			want := []string{pathToURI(f.paths["alpha/Caller"]), pathToURI(f.paths["alpha/Widget"])}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("references = %v, want %v", got, want)
			}
		})
	}
}

// A rename from the untyped consumer call, which the oracle did not index,
// is refused: narrowing picks alpha's render, but its edits would leave the
// call under the cursor unchanged.
func TestRenameFromUnindexedSimpleNameUseIsRefused(t *testing.T) {
	for _, modelName := range []string{"gradle-model", "bazel-model"} {
		t.Run(modelName, func(t *testing.T) {
			f := newScopeFixture(t, modelName, false)
			resp := f.request(t, "textDocument/rename", RenameParams{
				TextDocument: TextDocumentIdentifier{URI: pathToURI(f.consumer)},
				Position:     f.cursor(t),
				NewName:      "paint",
			})
			requireUnindexedRenameError(t, resp)
		})
	}
}

// A rename from a call the oracle typed edits that call and the declaration
// of its FQN.
func TestRenameFromIndexedCallEditsTheCursorUse(t *testing.T) {
	f := newScopeFixture(t, "gradle-model", false)
	caller := f.paths["alpha/Caller"]
	resp := f.request(t, "textDocument/rename", RenameParams{
		TextDocument: TextDocumentIdentifier{URI: pathToURI(caller)},
		Position:     cursorAt(t, strings.ReplaceAll(scopeCallerSrc, "%s", "alpha"), "render()", 0),
		NewName:      "paint",
	})
	want := []string{pathToURI(caller), pathToURI(f.paths["alpha/Widget"])}
	slices.Sort(want)
	if got := renameEditURIs(t, resp); !slices.Equal(got, want) {
		t.Fatalf("rename edits %v, want %v", got, want)
	}
}

func requireUnindexedRenameError(t *testing.T, resp Response) {
	t.Helper()
	const want = `cannot rename "render": the use under the cursor is not indexed`
	if resp.Error == nil || resp.Error.Code != -32803 || resp.Error.Message != want {
		t.Fatalf("rename error = %+v, result = %v; want -32803 %q", resp.Error, resp.Result, want)
	}
}

func renameEditURIs(t *testing.T, resp Response) []string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rename error: %v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		t.Fatal(err)
	}
	var got []string
	for uri := range edit.Changes {
		got = append(got, uri)
	}
	slices.Sort(got)
	return got
}

// The references of the chosen declaration are the oracle's uses of its FQN,
// kept even in a module the build model says cannot see it.
func TestReferencesFromSimpleNameKeepEveryUseOfTheChosenFQN(t *testing.T) {
	f := newScopeFixture(t, "gradle-model", true)
	resp := f.request(t, "textDocument/references", ReferenceParams{
		TextDocument: TextDocumentIdentifier{URI: pathToURI(f.consumer)},
		Position:     f.cursor(t),
		Context:      ReferenceContext{IncludeDeclaration: false},
	})
	raw, _ := json.Marshal(resp.Result)
	var locs []Location
	if err := json.Unmarshal(raw, &locs); err != nil {
		t.Fatal(err)
	}
	want := []string{pathToURI(f.paths["alpha/Caller"]), pathToURI(f.paths["beta/Caller"])}
	slices.Sort(want)
	if got := locURIs(locs); !slices.Equal(got, want) {
		t.Fatalf("references = %v, want %v", got, want)
	}
}

// fixturesScope is :p declaring Widget.render in its testFixtures and calling
// it from its tests, :q calling it from main through
// implementation(testFixtures(project(":p"))), which the model records as a
// plain dependency on :p, and :r, which :q does not depend on, declaring and
// calling its own Widget.render.
type fixturesScope struct {
	server                                     *Server
	widget, pTest, qCall, qUse, rWidget, rCall string
}

const fixturesUseSrc = "package com.q\n\nfun use() = make().render()\n"

func newFixturesScope(t *testing.T) *fixturesScope {
	t.Helper()
	root := t.TempDir()
	dir := func(module, set string) string { return filepath.Join(root, module, "src", set, "kotlin") }
	f := &fixturesScope{
		widget:  filepath.Join(dir("p", "testFixtures"), "Widget.kt"),
		pTest:   filepath.Join(dir("p", "test"), "Caller.kt"),
		qCall:   filepath.Join(dir("q", "main"), "Caller.kt"),
		qUse:    filepath.Join(dir("q", "main"), "Use.kt"),
		rWidget: filepath.Join(dir("r", "main"), "Widget.kt"),
		rCall:   filepath.Join(dir("r", "main"), "Caller.kt"),
	}
	texts := map[string]string{
		f.widget:  strings.ReplaceAll(scopeWidgetSrc, "%s", "p"),
		f.pTest:   strings.ReplaceAll(scopeCallerSrc, "%s", "p"),
		f.qCall:   "package com.q\n\nimport com.p.Widget\n\nfun draw(w: Widget) {\n  w.render()\n}\n",
		f.qUse:    fixturesUseSrc,
		f.rWidget: strings.ReplaceAll(scopeWidgetSrc, "%s", "r"),
		f.rCall:   strings.ReplaceAll(scopeCallerSrc, "%s", "r"),
	}
	set := func(module, name string, deps ...string) map[string]any {
		return map[string]any{"name": name, "kind": name, "platform": "jvm", "sourceDirs": []string{dir(module, name)}, "projectDeps": deps}
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{
		{"path": ":p", "dir": filepath.Join(root, "p"), "sourceSets": []map[string]any{set("p", "main"), set("p", "test"), set("p", "testFixtures")}},
		{"path": ":q", "dir": filepath.Join(root, "q"), "sourceSets": []map[string]any{set("q", "main", ":p")}},
		{"path": ":r", "dir": filepath.Join(root, "r"), "sourceSets": []map[string]any{set("r", "main")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{filepath.Join(root, "settings.gradle.kts"): "", filepath.Join(root, ".krit", "gradle-model", "model.json"): string(model)}
	for path, text := range texts {
		files[path] = text
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	indexed := map[string]*oracle.File{}
	for widget, pkg := range map[string]string{f.widget: "com.p", f.rWidget: "com.r"} {
		indexed[widget] = &oracle.File{
			Package: pkg,
			Declarations: []*oracle.Class{{
				FQN: pkg + ".Widget", Kind: "class",
				Members: []*oracle.Member{{Name: "render", Kind: "function", Line: 4, Column: 3}},
			}},
		}
	}
	for caller, pkg := range map[string]string{f.pTest: "com.p", f.qCall: "com.q", f.rCall: "com.r"} {
		target := "com.p.Widget.render"
		if caller == f.rCall {
			target = "com.r.Widget.render"
		}
		key, et := firCallKey(t, texts[caller], "w.render()", 0, "w.render()", target)
		indexed[caller] = &oracle.File{Package: pkg, Expressions: map[string]*oracle.ExpressionType{key: et}}
	}
	f.server = &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	f.server.setOracleIndexReadAt(oracle.BuildIndex(&oracle.Data{Version: 1, Files: indexed}), time.Now().Add(time.Minute))
	for path, text := range texts {
		putDoc(f.server, indexedDoc(pathToURI(path), text))
	}
	return f
}

// An untyped call in :q:main matches both renders by simple name; :q sees only
// :p's testFixtures one, so references cover its uses in :p:test and :q:main
// and none of :r's, and rename refuses only because the call is not indexed.
func TestSimpleNameFromMainPicksTheTestFixturesDeclaration(t *testing.T) {
	f := newFixturesScope(t)
	sf := &scopeFixture{server: f.server}
	uri := pathToURI(f.qUse)
	pos := cursorAt(t, fixturesUseSrc, "render()", 0)

	file, ok := f.server.getDocumentFlatFile(uri)
	if !ok {
		t.Fatal("document not open")
	}
	res, ok := f.server.resolveVisibleSymbol(f.server.oracleIndex(), file, uri, pos)
	if !ok || res.ambiguous || len(res.decls) != 1 || res.decls[0].FQN != "com.p.Widget.render" {
		t.Fatalf("resolved %+v (ok %v), want only com.p.Widget.render", res, ok)
	}

	resp := sf.request(t, "textDocument/references", ReferenceParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: pos, Context: ReferenceContext{IncludeDeclaration: true}})
	raw, _ := json.Marshal(resp.Result)
	var locs []Location
	if err := json.Unmarshal(raw, &locs); err != nil {
		t.Fatal(err)
	}
	want := []string{pathToURI(f.widget), pathToURI(f.pTest), pathToURI(f.qCall)}
	slices.Sort(want)
	if got := locURIs(locs); !slices.Equal(got, want) {
		t.Fatalf("references = %v, want %v", got, want)
	}

	requireUnindexedRenameError(t, sf.request(t, "textDocument/rename", RenameParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: pos, NewName: "paint"}))
}

// A reference the oracle resolved by FQN is exact and is not filtered.
func TestReferencesFromOracleTargetAreNotScoped(t *testing.T) {
	f := newScopeFixture(t, "gradle-model", true)
	caller := f.paths["beta/Caller"]
	src := strings.ReplaceAll(scopeCallerSrc, "%s", "beta")
	resp := f.request(t, "textDocument/references", ReferenceParams{
		TextDocument: TextDocumentIdentifier{URI: pathToURI(caller)},
		Position:     cursorAt(t, src, "render()", 0),
		Context:      ReferenceContext{IncludeDeclaration: false},
	})
	raw, _ := json.Marshal(resp.Result)
	var locs []Location
	if err := json.Unmarshal(raw, &locs); err != nil {
		t.Fatal(err)
	}
	want := []string{pathToURI(f.paths["alpha/Caller"]), pathToURI(caller)}
	slices.Sort(want)
	if got := locURIs(locs); !slices.Equal(got, want) {
		t.Fatalf("references = %v, want %v", got, want)
	}
}

// Definition and hover of a simple-name match show only the declaration the
// consumer's module can see.
func TestDefinitionAndHoverFromSimpleNamePickTheVisibleDeclaration(t *testing.T) {
	for _, modelName := range []string{"gradle-model", "bazel-model"} {
		t.Run(modelName, func(t *testing.T) {
			f := newScopeFixture(t, modelName, false)
			uri := pathToURI(f.consumer)
			locs := runDefinition(t, f.server, uri, scopeConsumerSrc, f.cursor(t))
			if got, want := locURIs(locs), []string{pathToURI(f.paths["alpha/Widget"])}; !slices.Equal(got, want) {
				t.Fatalf("definition = %v, want %v", got, want)
			}
			hover := runHover(t, f.server, uri, scopeConsumerSrc, f.cursor(t))
			if !strings.Contains(hover, "com.alpha.Widget.render") || strings.Contains(hover, "com.beta") || strings.Contains(hover, "Ambiguous") {
				t.Fatalf("hover = %q, want only com.alpha.Widget.render", hover)
			}
		})
	}
}
