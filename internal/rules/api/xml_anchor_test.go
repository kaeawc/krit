package api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAnchorXMLColumn(t *testing.T) {
	dir := t.TempDir()
	xmlPath := filepath.Join(dir, "a.xml")
	if err := os.WriteFile(xmlPath, []byte("<a>\n    <b/>\n</a>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ktPath := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(ktPath, []byte("fun f() {\n    g()\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		file      string
		line, col int
		want      int
	}{
		{"indented element", xmlPath, 2, 1, 5},
		{"explicit column kept", xmlPath, 2, 3, 3},
		{"unindented line", xmlPath, 1, 1, 1},
		{"other languages untouched", ktPath, 2, 1, 1},
		{"missing file", filepath.Join(dir, "none.xml"), 2, 1, 1},
	}
	for _, c := range cases {
		if got := anchorXMLColumn(c.file, c.line, c.col, nil); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// The line cache is scoped to one scan: ResetXMLLineCache, called when an
// analysis begins, makes the next scan read edited files again, so a new
// indentation moves the anchored column and a new line count moves every span
// (#1852, #1882).
func TestXMLLinesFollowEditsAcrossScans(t *testing.T) {
	path := filepath.Join(t.TempDir(), "strings.xml")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ResetXMLLineCache()
	write("<resources>\n    <string name=\"a\">A</string>\n</resources>\n")
	if got := anchorXMLColumn(path, 2, 1, nil); got != 5 {
		t.Fatalf("first read: column %d, want 5", got)
	}

	// Within one scan the file is read once, even when it is rewritten just after, even in the same instant
	// and with the same size and mtime (a just-saved file, touch -r, rsync).
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write("<resources>\n  <string name=\"a\">A</string>\n</resources>\n")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := anchorXMLColumn(path, 2, 1, nil); got != 5 {
		t.Fatalf("same scan: column %d, want the lines the scan first read (5)", got)
	}

	ResetXMLLineCache()
	if got := anchorXMLColumn(path, 2, 1, nil); got != 3 {
		t.Fatalf("after re-indenting, next scan: column %d, want 3", got)
	}
	write("<?xml version=\"1.0\"?>\n<resources>\n  <string name=\"a\">A</string>\n</resources>\n")
	ResetXMLLineCache()
	if start, end := xmlSpan(path, 3, 3); start != 36 || end != 43 {
		t.Fatalf("after adding a line: span %d-%d, want 36-43", start, end)
	}
}

// A scan that changed nothing keeps every entry, so many findings in one file
// read it once; a reset drops them, so a deleted or renamed file is not held
// by the next scan.
func TestXMLLineCacheIsBoundedByTheScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone.xml")
	if err := os.WriteFile(path, []byte("<a>\n  <b/>\n</a>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ResetXMLLineCache()
	anchorXMLColumn(path, 2, 1, nil)
	cached := func() bool { _, ok := xmlLineCache.Load(path); return ok }
	if !cached() {
		t.Fatal("a finding's file lines should be cached for the rest of the scan")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ResetXMLLineCache()
	if cached() {
		t.Fatal("a reset must drop entries of files no later scan reads")
	}
}

// The indent comes from the analyzed buffer, not from the file on disk, when
// the scan analyzes an editor buffer (LSP, daemon buffer analysis).
func TestAnchorXMLColumnReadsTheBuffer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "build.gradle.kts")
	if err := os.WriteFile(path, []byte("plugins {\n    foo()\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ResetXMLLineCache()
	if got := anchorXMLColumn(path, 2, 1, []string{"plugins {", "foo()", "}"}); got != 1 {
		t.Fatalf("buffer without indent: column %d, want 1", got)
	}
	if got := anchorXMLColumn(path, 2, 1, []string{"plugins {", "  foo()", "}"}); got != 3 {
		t.Fatalf("buffer with indent: column %d, want 3", got)
	}
	if got := anchorXMLColumn(path, 9, 1, []string{"plugins {"}); got != 1 {
		t.Fatalf("line past the buffer: column %d, want 1", got)
	}
}

func BenchmarkXMLLinesManyFindings(b *testing.B) {
	path := filepath.Join(b.TempDir(), "strings.xml")
	var content []byte
	for i := 0; i < 1000; i++ {
		content = append(content, []byte("  <string name=\"s\">value value value value</string>\n")...)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		ResetXMLLineCache()
		for line := 1; line <= 1000; line++ {
			anchorXMLColumn(path, line, 1, nil)
			xmlSpan(path, line, 3)
		}
	}
}
