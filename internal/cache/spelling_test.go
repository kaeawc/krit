package cache

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

// A hit names the file the way the request spelled it, not the way the run
// that wrote the entry did. The daemon scans "." from the repo root, then
// ".." from a module directory: the entry holds the first scan's relative
// name, which the second read against its own directory as
// lib/app/src/Main.kt, a file that does not exist (#1975).
func TestCheckFilesNamesAHitFileAsTheRequestSpelledIt(t *testing.T) {
	repo := t.TempDir()
	lib := filepath.Join(repo, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(repo, "app", "Main.kt")
	if err := os.MkdirAll(filepath.Dir(main), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("fun main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "unrelated.kt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	c := &Cache{Files: make(map[string]FileEntry)}
	c.SetHeader("1", "rules", []string{repo})
	cols := scanner.CollectFindings([]scanner.Finding{{File: "app/Main.kt", Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"}})
	c.UpdateEntryColumns("app/Main.kt", &cols)

	abs := func(p string) string { a, _ := filepath.Abs(p); return a }
	if _, ok := c.Files[abs("app/Main.kt")]; !ok {
		t.Fatal("entry not recorded under the absolute path")
	}

	// The same file asked for from lib/, spelled ../app/Main.kt.
	t.Chdir(lib)
	for name, check := range map[string]func() *Result{
		"CheckFiles": func() *Result { return c.CheckFiles([]string{"../app/Main.kt"}, "rules", "..") },
		"CheckFilesIncremental": func() *Result {
			return c.CheckFilesIncremental([]string{"../app/Main.kt"}, nil, "rules", "..")
		},
	} {
		res := check()
		if !res.CachedPaths["../app/Main.kt"] {
			t.Fatalf("%s: no hit for the file: %+v", name, res.CachedPaths)
		}
		got := res.CachedColumns.Findings()
		if len(got) != 1 || got[0].File != "../app/Main.kt" {
			t.Errorf("%s: hit names %+v, want the request's spelling ../app/Main.kt", name, got)
		}
	}
}

// Findings of another file in an entry keep the name they were stored under.
func TestCheckFilesLeavesOtherFilesInAnEntryAlone(t *testing.T) {
	repo := t.TempDir()
	file := filepath.Join(repo, "A.kt")
	if err := os.WriteFile(file, []byte("class A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(repo, "gradle.properties")
	c := &Cache{Files: make(map[string]FileEntry)}
	c.SetHeader("1", "rules", []string{repo})
	cols := scanner.CollectFindings([]scanner.Finding{
		{File: file, Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"},
		{File: sibling, Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"},
	})
	c.UpdateEntryColumns(file, &cols)

	res := c.CheckFiles([]string{file}, "rules", repo)
	var files []string
	for _, f := range res.CachedColumns.Findings() {
		files = append(files, f.File)
	}
	if len(files) != 2 || files[0] != file || files[1] != sibling {
		t.Errorf("hit names %v, want [%s %s]", files, file, sibling)
	}
}

// A store hit names the file as the request spells it, not as the writer did
// (#2144). Another file with the same bytes keys its own entry, so it misses
// instead of replaying this file's findings (#2243).
func TestStoreHitNamesTheRequestedFile(t *testing.T) {
	repo := t.TempDir()
	a := filepath.Join(repo, "a", "Dup.kt")
	b := filepath.Join(repo, "b", "Dup.kt")
	for _, path := range []string{a, b} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("class Dup\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)

	var ruleSetHash [16]byte
	writer := &Cache{Files: make(map[string]FileEntry)}
	writer.AttachStore(store.New(t.TempDir()), ruleSetHash)
	cols := scanner.CollectFindings([]scanner.Finding{
		{File: "a/Dup.kt", Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"},
		{File: "gradle.properties", Line: 2, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "other file"},
	})
	writer.UpdateEntryColumns("a/Dup.kt", &cols)

	for name, spelling := range map[string]struct{ file, want, wantOther string }{
		"relative a": {"a/Dup.kt", "a/Dup.kt", "gradle.properties"},
		"absolute a": {a, a, filepath.Join(repo, "gradle.properties")},
	} {
		res := writer.CheckFiles([]string{spelling.file}, "rules", repo)
		got := res.CachedColumns.Findings()
		if len(got) != 2 || got[0].File != spelling.want || got[1].File != spelling.wantOther {
			t.Errorf("%s: hit names %+v, want %s and %s", name, got, spelling.want, spelling.wantOther)
		}
	}
	for _, file := range []string{"b/Dup.kt", b} {
		if res := writer.CheckFiles([]string{file}, "rules", repo); res.TotalCached != 0 {
			t.Errorf("%s: served a's entry for the same content at another path", file)
		}
	}
}

// Another file an entry names is stored absolute and respelled like the
// request: relative to the working directory when the request spelled its file
// relative, so a scan from the project root and one from a subdirectory print
// the paths a fresh analysis would (#2144).
func TestFileEntryRespellsOtherFilesLikeTheRequest(t *testing.T) {
	repo := t.TempDir()
	lib := filepath.Join(repo, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, "app", "A.kt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("class A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	c := &Cache{Files: make(map[string]FileEntry)}
	c.SetHeader("1", "rules", []string{repo})
	cols := scanner.CollectFindings([]scanner.Finding{
		{File: "app/A.kt", Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"},
		{File: "gradle.properties", Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"},
	})
	c.UpdateEntryColumns("app/A.kt", &cols)

	namesFrom := func(dir, request string) []string {
		t.Chdir(dir)
		res := c.CheckFiles([]string{request}, "rules", repo)
		var names []string
		for _, f := range res.CachedColumns.Findings() {
			names = append(names, f.File)
		}
		return names
	}
	if got := namesFrom(repo, "app/A.kt"); len(got) != 2 || got[0] != "app/A.kt" || got[1] != "gradle.properties" {
		t.Errorf("from the project root: %v", got)
	}
	if got := namesFrom(lib, "../app/A.kt"); len(got) != 2 || got[0] != "../app/A.kt" || got[1] != "../gradle.properties" {
		t.Errorf("from a subdirectory: %v", got)
	}
}
