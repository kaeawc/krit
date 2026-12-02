package pipeline

import (
	"path/filepath"
	"testing"
)

func TestUnderSourceDirsKeepsOnlySourceSetFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "lib", "src", "main", "kotlin")
	files := []string{
		filepath.Join(dir, "a", "A.kt"),
		filepath.Join(dir, "B.kt"),
		filepath.Join(root, "lib", "build.gradle.kts"),
		filepath.Join(root, "tools", "script.kts"),
		filepath.Join(dir, "testData", "C.kt"),
	}
	got := underSourceDirs(files, []string{dir})
	if len(got) != 2 || got[0] != files[0] || got[1] != files[1] {
		t.Fatalf("got %v", got)
	}
}

// A checkout under a folder named testData is still analysed: only the part below the source directory counts
// (#1701).
func TestUnderSourceDirsIgnoresTestDataAboveTheSourceDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "testData", "repo", "lib", "src", "main", "kotlin")
	files := []string{filepath.Join(dir, "A.kt"), filepath.Join(dir, "test-resources", "B.kt")}
	got := underSourceDirs(files, []string{dir})
	if len(got) != 1 || got[0] != files[0] {
		t.Fatalf("got %v, want only %s", got, files[0])
	}
}
