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

func TestRenameTopLevelFunctionEditsDeclarationAndCalls(t *testing.T) {
	src := "package com.shop\n\nfun load() {}\n"
	useSrc := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	server, repo, use := overrideFixture(t, src, useSrc, "", "com.shop.load")
	edit := runRename(t, server, pathToURI(use), useSrc, cursorAt(t, useSrc, "load()", 0), "fetch")
	if got, want := applyEdits(t, src, edit.Changes[pathToURI(repo)]), strings.Replace(src, "load", "fetch", 1); got != want {
		t.Fatalf("renamed declaration = %q, want %q", got, want)
	}
	if len(edit.Changes[pathToURI(use)]) != 2 {
		t.Fatalf("want the import and call edited, got %+v", edit.Changes)
	}
}

// A declaration the files do not show once is never skipped while its calls are
// edited.
func TestRenameTopLevelFunctionRefusesWhenDeclarationNotFound(t *testing.T) {
	useSrc := "package com.app\n\nimport com.shop.load\n\nfun use() = load()\n"
	for name, src := range map[string]string{
		"missing":    "package com.shop\n\nfun other() {}\n",
		"overloaded": "package com.shop\n\nfun load() {}\nfun load(id: Int) {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			server, _, use := overrideFixture(t, src, useSrc, "", "com.shop.load")
			rpcErr := renameError(t, server, pathToURI(use), useSrc, cursorAt(t, useSrc, "load()", 0), "fetch")
			if rpcErr == nil || !strings.Contains(rpcErr.Message, "cannot rename load: its declaration is not indexed") {
				t.Fatalf("want the not-indexed refusal, got %+v", rpcErr)
			}
		})
	}
}
