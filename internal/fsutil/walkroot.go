package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
)

// WalkDirFollowingRoot is filepath.WalkDir, except that a root which is a
// symlink to a directory is walked: filepath.WalkDir reports such a root as
// a single entry and never descends, so a scan or daemon rooted at a
// symlinked checkout found no files (#1939). Paths reach fn spelled through
// root, as the caller named it, so they match a walk of the same tree by its
// real path apart from the prefix. Symlinks below the root are still not
// followed.
func WalkDirFollowingRoot(root string, fn fs.WalkDirFunc) error {
	target, ok := symlinkedDirTarget(root)
	if !ok {
		return filepath.WalkDir(root, fn)
	}
	cleanRoot := filepath.Clean(root)
	return filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		spelled := cleanRoot
		if rel, relErr := filepath.Rel(target, path); relErr == nil && rel != "." {
			spelled = filepath.Join(cleanRoot, rel)
		}
		return fn(spelled, d, err)
	})
}

// symlinkedDirTarget returns the resolved directory root points at when
// root itself is a symlink to a directory.
func symlinkedDirTarget(root string) (string, bool) {
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	target, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return "", false
	}
	return target, true
}
