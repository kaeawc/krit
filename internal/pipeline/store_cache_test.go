package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

// A rule hash can end in a suffix such as |libscope=<fingerprint>, which a
// classpath change in the Gradle model changes. The store key must change
// with it, so entries written under the old classpath miss (#2243).
func TestAttachAnalysisStoreKeysOnTheWholeRuleHash(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "A.kt")
	if err := os.WriteFile(src, []byte("package p\n\nclass A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := store.New(filepath.Join(dir, "store"))
	const before, after = "0123456789abcdef|libscope=one", "0123456789abcdef|libscope=two"
	writer := &cache.Cache{Files: map[string]cache.FileEntry{}}
	attachAnalysisStore(writer, st, before, []string{dir}, nil)
	writer.UpdateEntryColumns(src, &scanner.FindingColumns{})
	hits := func(ruleHash string) int {
		reader := &cache.Cache{Files: map[string]cache.FileEntry{}}
		attachAnalysisStore(reader, st, ruleHash, []string{dir}, nil)
		return reader.CheckFiles([]string{src}, ruleHash).TotalCached
	}
	if got := hits(before); got != 1 {
		t.Fatalf("same rule hash: %d hits, want 1", got)
	}
	if got := hits(after); got != 0 {
		t.Fatalf("rule hash with another library scope: %d hits, want 0", got)
	}
}

// In an unmarked tree, two files with the same content get their own store
// entries, so a rule whose findings depend on the path reports each file's
// own result (#2243).
func TestStoreUnmarkedTreeKeysOnThePath(t *testing.T) {
	dir := t.TempDir()
	body := []byte("package p\n\nclass A\n")
	first, second := filepath.Join(dir, "one", "A.kt"), filepath.Join(dir, "two", "A.kt")
	for _, p := range []string{first, second} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if root := markedRoot([]string{dir}); root != "" {
		t.Fatalf("markedRoot = %q, want an unmarked tree", root)
	}
	st := store.New(filepath.Join(dir, "store"))
	const ruleHash = "0123456789abcdef"
	writer := &cache.Cache{Files: map[string]cache.FileEntry{}}
	attachAnalysisStore(writer, st, ruleHash, []string{dir}, nil)
	writer.UpdateEntryColumns(first, &scanner.FindingColumns{})
	reader := &cache.Cache{Files: map[string]cache.FileEntry{}}
	attachAnalysisStore(reader, st, ruleHash, []string{dir}, nil)
	res := reader.CheckFiles([]string{first, second}, ruleHash)
	if !res.CachedPaths[first] || res.CachedPaths[second] {
		t.Fatalf("cached paths = %v, want only %s", res.CachedPaths, first)
	}
}
