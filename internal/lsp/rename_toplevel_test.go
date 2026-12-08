package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
)

const (
	loadFQN    = "com.shop.load"
	loadSig    = "com/shop/load||||"
	intLoadSig = "com/shop/load|||kotlin/Int|"
)

// tlFile is a workspace file for a top-level rename test. An unindexed file
// is written to disk but has no oracle records.
type tlFile struct {
	src       string
	pkg       string
	unindexed bool
	top       []*oracle.TopLevel
	exprs     map[string]*oracle.ExpressionType
}

// tlDecl records the top-level declaration whose name is the first name in
// the first occurrence of marker in src.
func tlDecl(t *testing.T, src, marker, name, kind, vis, fqn, sig string) *oracle.TopLevel {
	t.Helper()
	i := strings.Index(src, marker)
	j := strings.Index(marker, name)
	if i < 0 || j < 0 {
		t.Fatalf("declaration %q of %q not in source", marker, name)
	}
	return &oracle.TopLevel{Name: name, Kind: kind, Visibility: vis, FQN: fqn, Signature: sig, NameStartByte: i + j, NameEndByte: i + j + len(name)}
}

// tlUses records calls (callText) and callable references (`::` in callText)
// of the overload sig of fqn, one per marker occurrence.
func tlUses(t *testing.T, src string, fqn, sig string, uses ...string) map[string]*oracle.ExpressionType {
	t.Helper()
	out := map[string]*oracle.ExpressionType{}
	seen := map[string]int{}
	for _, use := range uses {
		key, et := firCallKey(t, src, use, seen[use], use, fqn)
		seen[use]++
		et.CallTargetSignature = sig
		if strings.Contains(use, "::") {
			et.CallTarget, et.CallTargetResolved = "", false
			et.ReferenceTarget, et.ReferenceTargetSignature = fqn, sig
			et.CallTargetSignature = ""
		}
		out[key] = et
	}
	return out
}

func mergeExprs(maps ...map[string]*oracle.ExpressionType) map[string]*oracle.ExpressionType {
	out := map[string]*oracle.ExpressionType{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// tlServer writes files under a temp dir and indexes the indexed ones. It
// returns the server and each file's path by name.
func tlServer(t *testing.T, files map[string]tlFile) (*Server, map[string]string) {
	t.Helper()
	return tlServerIn(t, t.TempDir(), files)
}

// tlServerIn is tlServer with the files under dir.
func tlServerIn(t *testing.T, dir string, files map[string]tlFile) (*Server, map[string]string) {
	t.Helper()
	paths := map[string]string{}
	data := &oracle.Data{Version: 1, Files: map[string]*oracle.File{}}
	for name, f := range files {
		path := filepath.Join(dir, name)
		paths[name] = path
		if err := os.WriteFile(path, []byte(f.src), 0o600); err != nil {
			t.Fatal(err)
		}
		if !f.unindexed {
			data.Files[path] = &oracle.File{Package: f.pkg, TopLevel: f.top, Expressions: f.exprs}
		}
	}
	server := &Server{rootURI: pathToURI(dir), docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(oracle.BuildIndex(data))
	return server, paths
}

// wantRenamed checks that edit turns each named file's source into want.
func wantRenamed(t *testing.T, edit WorkspaceEdit, files map[string]tlFile, paths map[string]string, want map[string]string) {
	t.Helper()
	for name, path := range paths {
		edits := edit.Changes[pathToURI(path)]
		w, ok := want[name]
		if !ok {
			if len(edits) > 0 {
				t.Errorf("%s: want no edits, got %+v", name, edits)
			}
			continue
		}
		if got := applyEdits(t, files[name].src, edits); got != w {
			t.Errorf("%s renamed to\n%q\nwant\n%q", name, got, w)
		}
	}
}

const loadDeclSrc = "package com.shop\n\nfun load() {}\n"

func loadDeclFile(t *testing.T, src string) tlFile {
	return tlFile{src: src, pkg: "com.shop", top: []*oracle.TopLevel{tlDecl(t, src, "fun load()", "load", "function", "public", loadFQN, loadSig)}}
}

// A file that only imports the function and names it by `::load` is edited too.
func TestRenameTopLevelEditsImportOnlyFileWithCallableReference(t *testing.T) {
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	other := "package com.app\n\nimport com.shop.load\n\nval f = ::load\nval g = listOf(1).map { ::load }\n"
	files := map[string]tlFile{
		"Load.kt":  loadDeclFile(t, loadDeclSrc),
		"Use.kt":   {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
		"Other.kt": {src: other, pkg: "com.app", exprs: tlUses(t, other, loadFQN, loadSig, "::load", "::load")},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt":  strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":   strings.ReplaceAll(use, "load", "fetch"),
		"Other.kt": strings.ReplaceAll(other, "load", "fetch"),
	})
}

// An aliased import is rewritten, and uses through the alias keep it.
func TestRenameTopLevelKeepsImportAlias(t *testing.T) {
	use := "package com.app\n\nimport com.shop.load\nimport com.shop.load as l\n\nfun use() {\n  load()\n  l()\n  val f = ::l\n}\n"
	files := map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Use.kt":  {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()", "l()", "::l")},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":  "package com.app\n\nimport com.shop.fetch\nimport com.shop.fetch as l\n\nfun use() {\n  fetch()\n  l()\n  val f = ::l\n}\n",
	})
}

// `fun Int.load()` shares the FQN: its uses keep their name, and a file whose
// one import serves both overloads refuses, whether or not the extension's
// file is indexed.
func TestRenameTopLevelExtensionOverloadInAnotherFile(t *testing.T) {
	ext := "package com.shop\n\nfun Int.load() {}\n"
	extFile := tlFile{src: ext, pkg: "com.shop", top: []*oracle.TopLevel{tlDecl(t, ext, "Int.load()", "load", "function", "public", loadFQN, intLoadSig)}}
	imported := "package com.app\n\nimport com.shop.load\n\nfun use() {\n  load()\n  1.load()\n}\n"
	importedExprs := mergeExprs(tlUses(t, imported, loadFQN, loadSig, "load()"), tlUses(t, imported, loadFQN, intLoadSig, "1.load()"))
	for name, unindexed := range map[string]bool{"indexed": false, "unindexed": true} {
		t.Run("import/"+name, func(t *testing.T) {
			f := extFile
			f.unindexed = unindexed
			server, paths := tlServer(t, map[string]tlFile{
				"Load.kt": loadDeclFile(t, loadDeclSrc),
				"Ext.kt":  f,
				"Use.kt":  {src: imported, pkg: "com.app", exprs: importedExprs},
			})
			rpcErr := renameError(t, server, pathToURI(paths["Use.kt"]), imported, cursorAt(t, imported, "load()", 0), "fetch")
			if rpcErr == nil || !strings.Contains(rpcErr.Message, "also uses another overload") {
				t.Fatalf("want the shared-import refusal, got %+v", rpcErr)
			}
		})
	}
	samePkg := "package com.shop\n\nfun use() {\n  load()\n  1.load()\n}\n"
	files := map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Ext.kt":  extFile,
		"Use.kt":  {src: samePkg, pkg: "com.shop", exprs: mergeExprs(tlUses(t, samePkg, loadFQN, loadSig, "load()"), tlUses(t, samePkg, loadFQN, intLoadSig, "1.load()"))},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), samePkg, cursorAt(t, samePkg, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":  strings.Replace(samePkg, "load()", "fetch()", 1),
	})
}

func TestRenameTopLevelEditsCRLFFiles(t *testing.T) {
	decl := "package com.shop\r\n\r\nfun load() {}\r\n"
	use := "package com.app\r\n\r\nimport com.shop.load\r\n\r\nfun use() = load()\r\n"
	files := map[string]tlFile{
		"Load.kt": loadDeclFile(t, decl),
		"Use.kt":  {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(decl, "load", "fetch"),
		"Use.kt":  strings.ReplaceAll(use, "load", "fetch"),
	})
}

// Renaming from the declaration edits it and its uses.
func TestRenameTopLevelFromDeclaration(t *testing.T) {
	use := "package com.shop\n\nfun use() = load()\n"
	files := map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Use.kt":  {src: use, pkg: "com.shop", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Load.kt"]), loadDeclSrc, cursorAt(t, loadDeclSrc, "load", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":  strings.ReplaceAll(use, "load", "fetch"),
	})
}

const helperSig = "com/shop/helper||||"

// helperFile declares helper in src and records the call after it.
func helperFile(t *testing.T, src, vis string) tlFile {
	key, et := firCallKey(t, src, "helper()", 1, "helper()", "com.shop.helper")
	et.CallTargetSignature = helperSig
	return tlFile{
		src: src, pkg: "com.shop",
		top:   []*oracle.TopLevel{tlDecl(t, src, "fun helper()", "helper", "function", vis, "com.shop.helper", helperSig)},
		exprs: map[string]*oracle.ExpressionType{key: et},
	}
}

// Two files' private helpers share FQN and signature; each file sees only its own.
func TestRenameTopLevelPrivateHelperEditsOnlyItsFile(t *testing.T) {
	a := "package com.shop\n\nprivate fun helper() {}\nfun a() = helper()\n"
	b := "package com.shop\n\nprivate fun helper() {}\nfun b() = helper()\n"
	files := map[string]tlFile{"A.kt": helperFile(t, a, "private"), "B.kt": helperFile(t, b, "private")}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["A.kt"]), a, cursorAt(t, a, "helper()\n", 0), "assist")
	wantRenamed(t, edit, files, paths, map[string]string{"A.kt": strings.ReplaceAll(a, "helper", "assist")})
}

// Internal helpers of two modules are indistinguishable, so the rename refuses.
func TestRenameTopLevelInternalDuplicateRefuses(t *testing.T) {
	a := "package com.shop\n\ninternal fun helper() {}\nfun a() = helper()\n"
	b := "package com.shop\n\ninternal fun helper() {}\nfun b() = helper()\n"
	server, paths := tlServer(t, map[string]tlFile{"A.kt": helperFile(t, a, "internal"), "B.kt": helperFile(t, b, "internal")})
	rpcErr := renameError(t, server, pathToURI(paths["A.kt"]), a, cursorAt(t, a, "helper()\n", 0), "assist")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "is ambiguous: it matches 2 declarations") {
		t.Fatalf("want the ambiguity refusal, got %+v", rpcErr)
	}
}

// Property reads are not recorded, so a top-level property refuses.
func TestRenameTopLevelPropertyRefuses(t *testing.T) {
	src := "package com.shop\n\nval limit = 3\n"
	server, paths := tlServer(t, map[string]tlFile{"Limit.kt": {src: src, pkg: "com.shop", top: []*oracle.TopLevel{
		tlDecl(t, src, "val limit", "limit", "property", "public", "com.shop.limit", "com/shop/limit||||"),
	}}})
	rpcErr := renameError(t, server, pathToURI(paths["Limit.kt"]), src, cursorAt(t, src, "limit", 0), "max")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "does not rename top-level properties") {
		t.Fatalf("want the property refusal, got %+v", rpcErr)
	}
}

// A use without a recorded overload cannot be told apart from the others.
func TestRenameTopLevelRefusesUseWithoutSignature(t *testing.T) {
	use := "package com.shop\n\nfun use() {\n  load()\n  load()\n}\n"
	exprs := tlUses(t, use, loadFQN, loadSig, "load()", "load()")
	for _, et := range exprs {
		if et.StartByte > strings.Index(use, "load()")+1 {
			et.CallTargetSignature = ""
		}
	}
	server, paths := tlServer(t, map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Use.kt":  {src: use, pkg: "com.shop", exprs: exprs},
	})
	rpcErr := renameError(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "did not record which overload") {
		t.Fatalf("want the unknown-overload refusal, got %+v", rpcErr)
	}
}

// An unused import in a file without oracle records is renamed too, since an
// import of a missing name does not compile.
func TestRenameTopLevelEditsImportInUnindexedFile(t *testing.T) {
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	unused := "package com.app\n\nimport com.shop.load\n"
	files := map[string]tlFile{
		"Load.kt":   loadDeclFile(t, loadDeclSrc),
		"Use.kt":    {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
		"Unused.kt": {src: unused, unindexed: true},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt":   strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":    strings.ReplaceAll(use, "load", "fetch"),
		"Unused.kt": strings.ReplaceAll(unused, "load", "fetch"),
	})
}

// Without a workspace root the files importing the function are unknown.
func TestRenameTopLevelRefusesWithoutWorkspaceRoot(t *testing.T) {
	use := "package com.shop\n\nfun use() = load()\n"
	server, paths := tlServer(t, map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Use.kt":  {src: use, pkg: "com.shop", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
	})
	server.rootURI = ""
	rpcErr := renameError(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "the workspace root is unknown") {
		t.Fatalf("want the missing-root refusal, got %+v", rpcErr)
	}
}

// wantUnrecordedRefusal checks that renaming load from Use.kt refuses because
// of the file named culprit.
func wantUnrecordedRefusal(t *testing.T, files map[string]tlFile, culprit, message string) {
	t.Helper()
	server, paths := tlServer(t, files)
	use := files["Use.kt"].src
	rpcErr := renameError(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, message) || !strings.Contains(rpcErr.Message, culprit) {
		t.Fatalf("want a refusal naming %s with %q, got %+v", culprit, message, rpcErr)
	}
}

const noRecords = "uses it but has no oracle records"

// A file without oracle records that calls the function refuses, since its
// renamed import would leave the call broken, whether it names it directly,
// through an alias, or from the same package without an import.
func TestRenameTopLevelRefusesUnrecordedUses(t *testing.T) {
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	for name, other := range map[string]string{
		"import":       "package com.app\n\nimport com.shop.load\n\nfun other() = load()\n",
		"alias":        "package com.app\n\nimport com.shop.load as l\n\nfun other() = l()\n",
		"same package": "package com.shop\n\nfun other() = load()\n",
		"star import":  "package com.app\n\nimport com.shop.*\n\nfun other() = load()\n",
		"qualified":    "package com.app\n\nfun other() = com.shop.load()\n",
	} {
		t.Run(name, func(t *testing.T) {
			wantUnrecordedRefusal(t, map[string]tlFile{
				"Load.kt":  loadDeclFile(t, loadDeclSrc),
				"Use.kt":   {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
				"Other.kt": {src: other, unindexed: true},
			}, "Other.kt", noRecords)
		})
	}
}

// An unrecorded file whose one import serves another overload refuses too,
// though no recorded use marks it as using that overload.
func TestRenameTopLevelRefusesUnrecordedOverloadUse(t *testing.T) {
	ext := "package com.shop\n\nfun Int.load() {}\n"
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	other := "package com.app\n\nimport com.shop.load\n\nfun other() = 1.load()\n"
	wantUnrecordedRefusal(t, map[string]tlFile{
		"Load.kt":  loadDeclFile(t, loadDeclSrc),
		"Ext.kt":   {src: ext, pkg: "com.shop", top: []*oracle.TopLevel{tlDecl(t, ext, "Int.load()", "load", "function", "public", loadFQN, intLoadSig)}},
		"Use.kt":   {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
		"Other.kt": {src: other, unindexed: true},
	}, "Other.kt", noRecords)
}

// Same-package files that only mention the name in comments, strings or
// other declarations' names are not uses.
func TestRenameTopLevelIgnoresNonUseMentions(t *testing.T) {
	use := "package com.shop\n\nfun use() = load()\n"
	other := "package com.shop\n\n// load\nclass Box {\n  fun load() = \"load\"\n}\n"
	files := map[string]tlFile{
		"Load.kt":  loadDeclFile(t, loadDeclSrc),
		"Use.kt":   {src: use, pkg: "com.shop", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
		"Other.kt": {src: other, unindexed: true},
	}
	server, paths := tlServer(t, files)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":  strings.ReplaceAll(use, "load", "fetch"),
	})
}

// Java callers are not renamed, so a Java file naming the function refuses.
func TestRenameTopLevelRefusesJavaCaller(t *testing.T) {
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	wantUnrecordedRefusal(t, map[string]tlFile{
		"Load.kt":     loadDeclFile(t, loadDeclSrc),
		"Use.kt":      {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
		"Caller.java": {src: "class Caller {\n  void f() { com.shop.LoadKt.load(); }\n}\n", unindexed: true},
	}, "Caller.java", "krit does not rename Java callers")
}

// A workspace root spelled through a symlink lists each indexed file once,
// under the oracle's spelling.
func TestRenameTopLevelSymlinkedRootEditsEachFileOnce(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	use := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	files := map[string]tlFile{
		"Load.kt": loadDeclFile(t, loadDeclSrc),
		"Use.kt":  {src: use, pkg: "com.app", exprs: tlUses(t, use, loadFQN, loadSig, "load()")},
	}
	server, paths := tlServerIn(t, dir, files)
	server.rootURI = pathToURI(link)
	edit := runRename(t, server, pathToURI(paths["Use.kt"]), use, cursorAt(t, use, "load()", 0), "fetch")
	if len(edit.Changes) != 2 {
		t.Fatalf("want edits in 2 files, got %d: %+v", len(edit.Changes), edit.Changes)
	}
	wantRenamed(t, edit, files, paths, map[string]string{
		"Load.kt": strings.ReplaceAll(loadDeclSrc, "load", "fetch"),
		"Use.kt":  strings.ReplaceAll(use, "load", "fetch"),
	})
}
