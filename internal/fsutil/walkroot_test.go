package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func walkedPaths(t *testing.T, root string) []string {
	t.Helper()
	var got []string
	err := WalkDirFollowingRoot(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		got = append(got, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A root that is a symlink to a directory is walked, with every path
// spelled through the link; a symlinked directory below the root is not
// followed (#1939, #1911).
func TestWalkDirFollowingRootDescendsIntoASymlinkedRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	for _, dir := range []string{"src", "other"} {
		if err := os.MkdirAll(filepath.Join(real, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(real, "src", "A.kt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "other", "B.kt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// A nested link back to a sibling: still not followed.
	if err := os.Symlink(filepath.Join(real, "other"), filepath.Join(real, "src", "loop")); err != nil {
		t.Fatal(err)
	}

	want := []string{
		link,
		filepath.Join(link, "other"),
		filepath.Join(link, "other", "B.kt"),
		filepath.Join(link, "src"),
		filepath.Join(link, "src", "A.kt"),
		filepath.Join(link, "src", "loop"),
	}
	if got := walkedPaths(t, link); !slices.Equal(got, want) {
		t.Fatalf("walk of the symlinked root:\n got %q\nwant %q", got, want)
	}
	// A plain directory root walks as filepath.WalkDir does.
	var plain []string
	_ = filepath.WalkDir(real, func(path string, _ fs.DirEntry, _ error) error {
		plain = append(plain, path)
		return nil
	})
	if got := walkedPaths(t, real); !slices.Equal(got, plain) {
		t.Fatalf("walk of a real directory:\n got %q\nwant %q", got, plain)
	}
}

// A symlink to a file is reported as itself, as filepath.WalkDir does.
func TestWalkDirFollowingRootLeavesAFileSymlinkAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := t.TempDir()
	file := filepath.Join(base, "A.kt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "L.kt")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if got := walkedPaths(t, link); !slices.Equal(got, []string{link}) {
		t.Fatalf("walk of a file symlink = %q, want [%q]", got, link)
	}
}
