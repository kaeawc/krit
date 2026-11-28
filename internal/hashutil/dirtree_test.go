package hashutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// RewriteClassKeepingDirStat overwrites a class file in dir with new bytes
// of the same length and restores the directory's own mtime, as a build that
// recompiles a class in place does.
func rewriteClassKeepingDirStat(t *testing.T, dir, rel, content string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, rel)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// A later mtime on the file, as a real rebuild leaves it.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func writeClass(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDirTreeHashFollowsClassContents(t *testing.T) {
	dir := t.TempDir()
	writeClass(t, dir, "com/example/A.class", "AAAA")
	writeClass(t, dir, "com/example/B.class", "BBBB")

	before, err := DirTreeHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := DirTreeHash(dir); again != before {
		t.Fatalf("unchanged tree hashed differently: %s vs %s", before, again)
	}
	rewriteClassKeepingDirStat(t, filepath.Join(dir, "com", "example"), "A.class", "CCCC")
	after, err := DirTreeHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("rewriting a class inside the directory left its hash unchanged")
	}
}

func TestDirTreeHashIgnoresWhereTheTreeLives(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, dir := range []string{a, b} {
		writeClass(t, dir, "com/example/A.class", "AAAA")
	}
	ha, _ := DirTreeHash(a)
	hb, _ := DirTreeHash(b)
	if ha != hb {
		t.Fatalf("same classes under two roots hashed differently: %s vs %s", ha, hb)
	}
	writeClass(t, b, "com/example/Extra.class", "E")
	if hb2, _ := DirTreeHash(b); hb2 == ha {
		t.Fatal("adding a class left the hash unchanged")
	}
}
