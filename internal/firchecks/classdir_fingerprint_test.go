package firchecks

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A class-output directory on the classpath was fingerprinted as "missing"
// (ContentHash cannot read a directory), so rewriting its classes kept the
// FIR cache's verdicts (#2007).
func TestClasspathFingerprintFollowsClassDirectoryContents(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "com", "example")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	class := filepath.Join(pkgDir, "Upstream.class")
	if err := os.WriteFile(class, []byte("v1-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := ClasspathFingerprint([]string{dir})
	if before == ClasspathFingerprint([]string{filepath.Join(dir, "absent")}) {
		t.Fatal("a class directory fingerprints like a missing entry")
	}

	pkgInfo, _ := os.Stat(pkgDir)
	rootInfo, _ := os.Stat(dir)
	if err := os.WriteFile(class, []byte("v2-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(class, later, later); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(pkgDir, pkgInfo.ModTime(), pkgInfo.ModTime())
	_ = os.Chtimes(dir, rootInfo.ModTime(), rootInfo.ModTime())

	if ClasspathFingerprint([]string{dir}) == before {
		t.Fatal("ClasspathFingerprint missed a class rewritten inside a classpath directory")
	}
}
