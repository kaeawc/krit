package pipeline

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The daemon's --diff filter lists untracked, unignored files as changed,
// like the in-process one (#1958), so a daemon-routed --diff and a
// --no-daemon one report the same findings.
func TestGitChangedFilesIncludesUntrackedFiles(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "build/\n")
	write("src/A.kt", "package a\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-qm", "base"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.email=k@example.com", "-c", "user.name=k"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write("src/New.kt", "package a\n")
	write("build/Gen.kt", "package g\n")
	t.Chdir(repo)

	changed, err := GitChangedFiles("HEAD", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	if !changed[filepath.Join(repo, "src/New.kt")] {
		t.Errorf("GitChangedFiles misses the untracked src/New.kt: %v", changed)
	}
	if changed[filepath.Join(repo, "build/Gen.kt")] {
		t.Errorf("GitChangedFiles lists an ignored file: %v", changed)
	}
}
