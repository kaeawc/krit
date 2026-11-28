package oracle

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// CompilationFingerprint keys the FIR check cache and the oracle cache. A
// class-output directory on the classpath was keyed by its own size and
// mtime, which a build that rewrites a class inside leaves unchanged (#2007).
func TestCompilationFingerprintFollowsClassDirectoryContents(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "com", "example")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	class := filepath.Join(pkgDir, "Upstream.class")
	if err := os.WriteFile(class, []byte("v1-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := CompilationFingerprint(nil, []string{dir}, "")
	if again := CompilationFingerprint(nil, []string{dir}, ""); again != before {
		t.Fatalf("unchanged directory fingerprinted differently: %s vs %s", before, again)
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

	if CompilationFingerprint(nil, []string{dir}, "") == before {
		t.Fatal("CompilationFingerprint missed a class rewritten inside a classpath directory")
	}
}
