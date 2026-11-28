package gradlemodel

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A classpath entry that is a class-output directory keeps its own size and
// mtime when a build rewrites the classes inside, so the fingerprint has to
// follow the contents (#2007).
func TestClasspathDirectoryFingerprintFollowsItsClasses(t *testing.T) {
	dir := t.TempDir()
	class := writeClassDirClass(t, dir, "v1-bytes")
	before := ClasspathFingerprint([]string{dir})
	contentBefore := ClasspathContentFingerprint([]string{dir})
	if again := ClasspathFingerprint([]string{dir}); again != before {
		t.Fatalf("unchanged directory fingerprinted differently: %s vs %s", before, again)
	}

	rewriteClassKeepingDirStats(t, dir, class, "v2-bytes")

	if ClasspathFingerprint([]string{dir}) == before {
		t.Fatal("ClasspathFingerprint missed a class rewritten inside a classpath directory")
	}
	if ClasspathContentFingerprint([]string{dir}) == contentBefore {
		t.Fatal("ClasspathContentFingerprint missed a class rewritten inside a classpath directory")
	}
}

func writeClassDirClass(t *testing.T, dir, content string) string {
	t.Helper()
	pkgDir := filepath.Join(dir, "com", "example")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	class := filepath.Join(pkgDir, "Upstream.class")
	if err := os.WriteFile(class, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return class
}

// rewriteClassKeepingDirStats overwrites class with same-length bytes and a
// later mtime, then restores the mtimes of every directory from its parent up
// to root, as a build that recompiles one class in place leaves them.
func rewriteClassKeepingDirStats(t *testing.T, root, class, content string) {
	t.Helper()
	type dirTime struct {
		dir string
		mod time.Time
	}
	var dirs []dirTime
	for d := filepath.Dir(class); ; d = filepath.Dir(d) {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dirTime{d, info.ModTime()})
		if d == root {
			break
		}
	}
	if err := os.WriteFile(class, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(class, later, later); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if err := os.Chtimes(d.dir, d.mod, d.mod); err != nil {
			t.Fatal(err)
		}
	}
}
