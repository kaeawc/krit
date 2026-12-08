package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
)

// overrideFixture indexes a declaration of fqn in Repository.kt (repoSrc) and a
// call to it in Use.kt, and returns the server and the Use.kt path.
func overrideFixture(t *testing.T, repoSrc, useSrc, owner, fqn string) (*Server, string, string) {
	t.Helper()
	dir := t.TempDir()
	repo, use := filepath.Join(dir, "Repository.kt"), filepath.Join(dir, "Use.kt")
	for path, src := range map[string]string{repo: repoSrc, use: useSrc} {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	call := "repo.load()"
	if owner == "" {
		call = "load()"
	}
	key, expr := firCallKey(t, useSrc, call, 0, call, fqn)
	decl := &oracle.Class{FQN: owner, Kind: "class", Members: []*oracle.Member{{Name: "load", Kind: "function"}}}
	decls := []*oracle.Class{decl}
	if owner == "" {
		// The index knows the file through an unrelated class, not the function.
		decls = []*oracle.Class{{FQN: "com.shop.Unrelated", Kind: "class"}}
	}
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(oracle.BuildIndex(&oracle.Data{Version: 1, Files: map[string]*oracle.File{
		repo: {Package: "com.shop", Declarations: decls},
		use:  {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{key: expr}},
	}}))
	return server, repo, use
}

const overrideUseSrc = "package com.app\n\nimport com.shop.Repository\n\nfun use(repo: Repository) = repo.load()\n"

func TestRenameRefusesOverrideFamilyMembers(t *testing.T) {
	cases := map[string]string{
		"open":      "package com.shop\n\nopen class Repository {\n  open fun load() {}\n}\n",
		"abstract":  "package com.shop\n\nabstract class Repository {\n  abstract fun load()\n}\n",
		"interface": "package com.shop\n\ninterface Repository {\n  fun load()\n}\n",
		"override":  "package com.shop\n\nclass Repository : Base() {\n  override fun load() {}\n}\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			server, _, use := overrideFixture(t, src, overrideUseSrc, "com.shop.Repository", declLoadFQN)
			rpcErr := renameError(t, server, pathToURI(use), overrideUseSrc, cursorAt(t, overrideUseSrc, "load()", 0), "fetch")
			if rpcErr == nil || !strings.Contains(rpcErr.Message, "cannot rename load: it is part of an override family") {
				t.Fatalf("want the override family refusal, got %+v", rpcErr)
			}
		})
	}
}

func TestRenameFinalMemberStillRenamesAcrossFiles(t *testing.T) {
	src := "package com.shop\n\nopen class Repository {\n  fun load() {}\n}\n"
	server, repo, use := overrideFixture(t, src, overrideUseSrc, "com.shop.Repository", declLoadFQN)
	edit := runRename(t, server, pathToURI(use), overrideUseSrc, cursorAt(t, overrideUseSrc, "load()", 0), "fetch")
	if got, want := applyEdits(t, src, edit.Changes[pathToURI(repo)]), strings.Replace(src, "load", "fetch", 1); got != want {
		t.Fatalf("renamed declaration = %q, want %q", got, want)
	}
	if len(edit.Changes[pathToURI(use)]) != 1 {
		t.Fatalf("want the call edited, got %+v", edit.Changes)
	}
}

// A top-level function has no indexed declaration, so no file of the workspace
// is edited: an import-only file, an alias, an extension overload in an
// unindexed file, or CRLF text would otherwise be left uncompilable.
func TestRenameTopLevelFunctionRefusesWithoutWorkspaceEdits(t *testing.T) {
	cases := map[string]struct{ decl, use string }{
		"declared":           {"package com.shop\n\nfun load() {}\n", "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"},
		"callable reference": {"package com.shop\n\nfun load() {}\n", "package com.app\n\nimport com.shop.load\n\nval f = ::load\nfun use() = load()\n"},
		"aliased import":     {"package com.shop\n\nfun load() {}\n", "package com.app\n\nimport com.shop.load\nimport com.shop.load as l\n\nfun use() = load()\n"},
		"extension overload": {"package com.shop\n\nfun load() {}\nfun Int.load() {}\n", "package com.app\n\nimport com.shop.load\n\nfun use() = load() + 1.load()\n"},
		"crlf":               {"package com.shop\r\n\r\nfun load() {}\r\n", "package com.app\r\n\r\nimport com.shop.load\r\n\r\nfun use() = load()\r\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			server, _, use := overrideFixture(t, c.decl, c.use, "", "com.shop.load")
			rpcErr := renameError(t, server, pathToURI(use), c.use, cursorAt(t, c.use, "load()", 0), "fetch")
			if rpcErr == nil || !strings.Contains(rpcErr.Message, "cannot rename load: its declaration is not indexed; krit renames top-level functions only within the current file") {
				t.Fatalf("want the not-indexed refusal, got %+v", rpcErr)
			}
		})
	}
}

// Members of an object nested in an interface are final, so they rename.
func TestRenameFinalMemberOfObjectInInterfaceRenames(t *testing.T) {
	for name, c := range map[string]struct{ src, owner string }{
		"object":    {"package com.shop\n\ninterface Repository {\n  object Impl {\n    fun load() {}\n  }\n}\n", "com.shop.Repository.Impl"},
		"companion": {"package com.shop\n\ninterface Repository {\n  companion object {\n    fun load() {}\n  }\n}\n", "com.shop.Repository.Companion"},
	} {
		src := c.src
		t.Run(name, func(t *testing.T) {
			server, repo, use := overrideFixture(t, src, overrideUseSrc, c.owner, c.owner+".load")
			edit := runRename(t, server, pathToURI(use), overrideUseSrc, cursorAt(t, overrideUseSrc, "load()", 0), "fetch")
			if got, want := applyEdits(t, src, edit.Changes[pathToURI(repo)]), strings.Replace(src, "load", "fetch", 1); got != want {
				t.Fatalf("renamed declaration = %q, want %q", got, want)
			}
		})
	}
}

// The oracle's target for a call to an unindexed top-level function wins over a
// same-named indexed member the resolver's simple-name fallback would pick.
func TestRenameUnindexedTargetIgnoresSameNamedIndexedMember(t *testing.T) {
	decl := "package com.shop\n\nfun load() {}\n"
	member := "package com.other\n\nclass Repository {\n  fun load() {}\n}\n"
	useSrc := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	dir := t.TempDir()
	declPath, memberPath, use := filepath.Join(dir, "Load.kt"), filepath.Join(dir, "Repository.kt"), filepath.Join(dir, "Use.kt")
	for path, src := range map[string]string{declPath: decl, memberPath: member, use: useSrc} {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key, expr := firCallKey(t, useSrc, "load()", 0, "load()", "com.shop.load")
	server := &Server{docs: make(map[string]*Document), fir: newFIRDiagnostics()}
	server.SetOracleIndex(oracle.BuildIndex(&oracle.Data{Version: 1, Files: map[string]*oracle.File{
		memberPath: {Package: "com.other", Declarations: []*oracle.Class{{FQN: "com.other.Repository", Kind: "class", Members: []*oracle.Member{{Name: "load", Kind: "function"}}}}},
		use:        {Package: "com.app", Expressions: map[string]*oracle.ExpressionType{key: expr}},
	}}))
	rpcErr := renameError(t, server, pathToURI(use), useSrc, cursorAt(t, useSrc, "load()", 0), "fetch")
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "its declaration is not indexed") {
		t.Fatalf("want the not-indexed refusal, got %+v", rpcErr)
	}
}
