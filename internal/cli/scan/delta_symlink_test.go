package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// symlinkedRepo is a physical repository directory, a symlink to it, and a
// symlink inside it to a directory outside it.
func symlinkedRepo(t *testing.T) (repo, link, outside string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(root, "repo")
	outside = filepath.Join(root, "cache")
	for _, d := range []string{filepath.Join(repo, "app/src"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link = filepath.Join(root, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "linked-cache")); err != nil {
		t.Fatal(err)
	}
	return repo, link, outside
}

// git names the repository by its physical path, so a path spelled through a
// symlink to it maps into the base worktree like the physical one (#2261).
func TestMapPathToWorktreeThroughASymlink(t *testing.T) {
	repo, link, outside := symlinkedRepo(t)
	tmp := "/base"
	for _, tc := range []struct{ path, want string }{
		{filepath.Join(repo, "app/src"), "/base/app/src"},
		{filepath.Join(link, "app/src"), "/base/app/src"},
		{link, "/base"},
		{filepath.Join(link, "app/src/New.kt"), "/base/app/src/New.kt"},
		// A symlink in the repository keeps its place there.
		{filepath.Join(link, "linked-cache"), "/base/linked-cache"},
		{outside, outside},
	} {
		if got := mapPathToWorktree(repo, tmp, tc.path); got != tc.want {
			t.Errorf("mapPathToWorktree(%s) = %q, want %q", tc.path, got, tc.want)
		}
	}
	// Unchanged: a repository root spelled lexically matches without resolving.
	if got := mapPathToWorktree("/repo", tmp, "/repo/app/src"); got != "/base/app/src" {
		t.Errorf("lexical mapping = %q", got)
	}
}

// A scan path the base scan cannot map into its worktree is an error, not a
// base scan of this checkout that hides every finding (#2261).
func TestCheckDeltaScanPaths(t *testing.T) {
	repo, link, outside := symlinkedRepo(t)
	if err := checkDeltaScanPaths(repo, []string{repo, filepath.Join(link, "app")}); err != nil {
		t.Fatalf("paths in the repository: %v", err)
	}
	err := checkDeltaScanPaths(repo, []string{link, outside})
	if err == nil || !strings.Contains(err.Error(), outside) || !strings.Contains(err.Error(), "outside the git repository") {
		t.Fatalf("path outside the repository: err = %v", err)
	}
}

// A model discovered through a symlinked scan path is rebased into the
// worktree, as from the physical path (#2261).
func TestDeltaForwardsTheModelThroughASymlinkedScanPath(t *testing.T) {
	fx := newDeltaModelFixture(t, "gradle-model")
	repo, err := filepath.EvalSymlinks(fx.repo)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if _, err := forwardModelToBase(freshScanFlags(t), []string{link}, repo, fx.tmp, fx.scratch); err != nil {
		t.Fatal(err)
	}
	set := readForwardedModel(t, filepath.Join(fx.tmp, ".krit", "gradle-model", "model.json")).Projects[0].SourceSets[0]
	if want := filepath.ToSlash(filepath.Join(fx.tmp, "app/src/main/kotlin")); set.SourceDirs[0] != want {
		t.Fatalf("source dir = %q, want the worktree's %q", set.SourceDirs[0], want)
	}
}

// A top-level entry whose name starts with ".." is inside the repository (#2261).
func TestRepoRelativePathKeepsDotDotNamedEntries(t *testing.T) {
	root := t.TempDir()
	got, err := repoRelativePath(root, filepath.Join(root, "..generated", "A.kt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("..generated", "A.kt"); got != want {
		t.Fatalf("repoRelativePath = %q, want %q", got, want)
	}
}
