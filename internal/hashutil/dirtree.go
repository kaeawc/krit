package hashutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DirTreeHash fingerprints a directory by its contents: the slash-separated
// relative path and content hash of every regular file under it, in lexical
// order. It is for classpath entries that are class-output directories
// (build/classes/kotlin/main), whose own size and modification time do not
// change when a build overwrites the classes inside (#2007). The paths are
// relative to dir, so the same classes under another checkout fingerprint
// the same. File hashes go through Default(), which reuses a hash while the
// file's stat is unchanged, so an unchanged tree costs one stat per file.
//
// A root that is a symlink is followed; symlinks inside the tree are skipped.
func DirTreeHash(dir string) (string, error) {
	root := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		root = resolved
	}
	var b strings.Builder
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == root {
				return walkErr
			}
			b.WriteString("unreadable\x00")
			b.WriteString(relSlash(root, path))
			b.WriteByte(0)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel := relSlash(root, path)
		hx, err := Default().HashFile(path, nil)
		if err != nil {
			hx = "unreadable"
		}
		b.WriteString(rel)
		b.WriteByte(0)
		b.WriteString(hx)
		b.WriteByte(0)
		return nil
	})
	if err != nil {
		return "", err
	}
	return HashHex([]byte(b.String())), nil
}

// IsDir reports whether path names a directory, following symlinks.
func IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
