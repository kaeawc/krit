package cache

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

func mkdirAll(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// An explicit --cache-dir does not move with the marked root, so its file
// name keys on the root: a root that moves between nested markers for the
// same scan path opens a different file (#1855).
func TestResolveCacheDirExplicitKeysOnMarkedRoot(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	module := filepath.Join(repo, "module")
	mkdirAll(t, filepath.Join(repo, ".hg"), module)
	cacheDir := filepath.Join(base, "cache")

	_, outer := ResolveCacheDir(cacheDir, []string{module})
	mkdirAll(t, filepath.Join(module, ".hg"))
	_, inner := ResolveCacheDir(cacheDir, []string{module})
	if outer == inner {
		t.Fatalf("root moved from %s to %s but the --cache-dir file stayed %s", repo, module, outer)
	}
}

// The default cache directory lives under the root's state directory, so
// its file name stays the scan-path hash alone.
func TestResolveCacheDirDefaultIgnoresRootKey(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	repo := filepath.Join(t.TempDir(), "repo")
	module := filepath.Join(repo, "module")
	mkdirAll(t, filepath.Join(repo, ".hg"), module)

	dir, got := ResolveCacheDir("", []string{module})
	if want := FilePath(dir, []string{module}); got != want {
		t.Fatalf("default cache file = %s, want %s", got, want)
	}
	if key := MarkedRootKey(dir, []string{module}); key != "" {
		t.Fatalf("default cache dir got root key %q, want none", key)
	}
}

// An unmarked scan reads absolute paths, so its --cache-dir name is unchanged.
func TestResolveCacheDirExplicitUnmarkedKeepsName(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	mkdirAll(t, src)
	cacheDir := filepath.Join(base, "cache")
	if _, got := ResolveCacheDir(cacheDir, []string{src}); got != FilePath(cacheDir, []string{src}) {
		t.Fatalf("unmarked --cache-dir file = %s, want %s", got, FilePath(cacheDir, []string{src}))
	}
}

// A --cache-dir that is an enclosing repository's default cache directory
// spells the root relative to that repository, so moving the checkout whole
// keeps the file name (#1814) while a nested-marker move still changes it.
func TestMarkedRootKeyRelocatesUnderEnclosingRepo(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	keyAt := func(base string) string {
		repo := filepath.Join(base, "repo")
		module := filepath.Join(repo, "module")
		mkdirAll(t, filepath.Join(repo, ".hg"), filepath.Join(module, ".hg"))
		return MarkedRootKey(DefaultDir(repo), []string{module})
	}
	a := keyAt(filepath.Join(t.TempDir(), "ci1"))
	b := keyAt(filepath.Join(t.TempDir(), "ci2", "nested"))
	if a != "module" || a != b {
		t.Fatalf("root keys = %q and %q, want both \"module\"", a, b)
	}
}

// storeHit writes an entry for writerFile under writerRoot into a shared store,
// then reports whether a cache keyed on readerRoot hits the file at
// readerFile, which has the same content.
func storeHit(t *testing.T, storeDir, writerRoot, writerFile, readerRoot, readerFile string) bool {
	t.Helper()
	for _, f := range []string{writerFile, readerFile} {
		mkdirAll(t, filepath.Dir(f))
		if err := os.WriteFile(f, []byte("package p\n\nclass A\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ruleSetHash := [16]byte{7}
	writer := &Cache{Files: make(map[string]FileEntry)}
	writer.AttachStore(store.New(storeDir), ruleSetHash)
	writer.SetStoreRoot(writerRoot)
	writer.UpdateEntryColumns(writerFile, &scanner.FindingColumns{})

	reader := &Cache{Files: make(map[string]FileEntry)}
	reader.AttachStore(store.New(storeDir), ruleSetHash)
	reader.SetStoreRoot(readerRoot)
	return reader.CheckFiles([]string{readerFile}, "any").TotalCached == 1
}

// Workspaces at different absolute paths sharing one --store-dir hit each
// other's entries: the key holds the root-relative path, not the root.
func TestStoreSharedAcrossWorkspacesHits(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "ci1", "repo")
	b := filepath.Join(base, "ci2", "nested", "repo")
	rel := filepath.Join("module", "src", "A.kt")
	if !storeHit(t, filepath.Join(base, "store"), a, filepath.Join(a, rel), b, filepath.Join(b, rel)) {
		t.Fatal("a second workspace missed the shared store for an unchanged file")
	}
}

// A checkout moved whole keeps its root-relative paths, so it still hits.
func TestStoreWholeCheckoutMoveHits(t *testing.T) {
	base := t.TempDir()
	before := filepath.Join(base, "old", "repo")
	after := filepath.Join(base, "new", "place", "repo")
	file := filepath.Join("src", "A.kt")
	if !storeHit(t, filepath.Join(before, ".krit", "store"), before, filepath.Join(before, file), after, filepath.Join(after, file)) {
		t.Fatal("a checkout moved whole missed its store")
	}
}

// A root that moves between nested markers changes the root-relative path
// rule excludes match, so the entry written under the outer root misses.
func TestStoreNestedMarkerMoveMisses(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	module := filepath.Join(repo, "module")
	file := filepath.Join(module, "src", "A.kt")
	if storeHit(t, filepath.Join(base, "store"), repo, file, module, file) {
		t.Fatal("the store served an entry written under the outer root after the root moved")
	}
}

// Without a marked root the key folds the absolute path, so files with the
// same content at two paths never share an entry (#2243).
func TestStoreUnmarkedKeysOnTheAbsolutePath(t *testing.T) {
	c := &Cache{}
	h := [32]byte{1, 2, 3}
	a, b := c.storeFileHash(h, "/any/A.kt"), c.storeFileHash(h, "/other/A.kt")
	if a == h || a == b {
		t.Fatalf("unmarked store keys = %x and %x for content %x, want two path-folded keys", a, b, h)
	}
}
