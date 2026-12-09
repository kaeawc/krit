package oracle

// Relocatable cache entries (#1662).
//
// A CI job may restore `.krit/` from a build that ran in a checkout at another
// absolute path. The paths an entry records about other files (its dependency
// closure and the smart-cast declaration files of its facts) are therefore
// stored relative to the repository root the invocation was given, and
// resolved against the current root when the entry is read. Paths outside the
// root stay absolute. Root "" stores and reads every path as written, the
// layout of the root-less exported helpers.
//
// FilePath is not rewritten: a hit is always projected onto the caller's path,
// and an absolute FilePath is how a relative-root skip marker is told apart
// (isRelativeSkipPoison).

import (
	"path/filepath"

	"github.com/kaeawc/krit/internal/fsutil"
)

// entryRoot is the root entry paths are spelled under: repoDir made absolute
// and clean, or "" to keep paths as written.
func entryRoot(repoDir string) string {
	if repoDir == "" {
		return ""
	}
	return filepath.Clean(AbsolutePath(repoDir))
}

// storedEntryPath spells p for an entry written under root: relative to root
// with forward slashes when p lies under it, else absolute.
func storedEntryPath(root, p string) string {
	if root == "" || p == "" {
		return p
	}
	return fsutil.RelSlash(root, AbsolutePath(p))
}

// resolvedEntryPath is the inverse of storedEntryPath: a relative stored path
// names a file under root.
func resolvedEntryPath(root, p string) string {
	if root == "" || p == "" {
		return p
	}
	native := filepath.FromSlash(p)
	if filepath.IsAbs(native) {
		return native
	}
	return filepath.Join(root, native)
}

// mapEntryPaths returns paths with each entry passed through f, or paths
// itself when root is "" or it is empty. The input is never modified.
func mapEntryPaths(root string, paths []string, f func(root, p string) string) []string {
	if root == "" || len(paths) == 0 {
		return paths
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = f(root, p)
	}
	return out
}

// mapSmartCastDecls is mapEntryPaths for smart-cast declaration files, which
// may hold UnknownSmartCastDeclaration rather than a path.
func mapSmartCastDecls(root string, decls []string, f func(root, p string) string) []string {
	return mapEntryPaths(root, decls, func(root, p string) string {
		if p == UnknownSmartCastDeclaration {
			return p
		}
		return f(root, p)
	})
}

// storedCacheEntry is the copy of entry that is persisted under root. entry
// and the facts it points to are shared with the assembled oracle, so they
// are copied rather than rewritten.
func storedCacheEntry(root string, entry *CacheEntry) *CacheEntry {
	return mapCacheEntryPaths(root, entry, storedEntryPath)
}

// resolvedCacheEntry is the copy of a loaded entry with its recorded paths
// resolved against root, the repository root of the current checkout.
func resolvedCacheEntry(root string, entry *CacheEntry) *CacheEntry {
	return mapCacheEntryPaths(root, entry, resolvedEntryPath)
}

func mapCacheEntryPaths(root string, entry *CacheEntry, f func(root, p string) string) *CacheEntry {
	if root == "" || entry == nil {
		return entry
	}
	out := *entry
	out.Closure.DepPaths = mapEntryPaths(root, entry.Closure.DepPaths, f)
	out.FileResult = mapFileSmartCastDecls(root, entry.FileResult, f)
	return &out
}

// mapFileSmartCastDecls returns file with every smart-cast declaration path
// passed through f, copying only the facts that carry one.
func mapFileSmartCastDecls(root string, file *File, f func(root, p string) string) *File {
	if file == nil || !fileHasSmartCastDecls(file) {
		return file
	}
	out := *file
	if len(file.Diagnostics) > 0 {
		out.Diagnostics = make([]*Diagnostic, len(file.Diagnostics))
		for i, d := range file.Diagnostics {
			if d != nil && len(d.SmartCastDecls) > 0 {
				c := *d
				c.SmartCastDecls = mapSmartCastDecls(root, d.SmartCastDecls, f)
				d = &c
			}
			out.Diagnostics[i] = d
		}
	}
	if len(file.Expressions) > 0 {
		out.Expressions = make(map[string]*ExpressionType, len(file.Expressions))
		for k, et := range file.Expressions {
			if et != nil && len(et.SmartCastDecls) > 0 {
				c := *et
				c.SmartCastDecls = mapSmartCastDecls(root, et.SmartCastDecls, f)
				et = &c
			}
			out.Expressions[k] = et
		}
	}
	return &out
}

func fileHasSmartCastDecls(file *File) bool {
	for _, d := range file.Diagnostics {
		if d != nil && len(d.SmartCastDecls) > 0 {
			return true
		}
	}
	for _, et := range file.Expressions {
		if et != nil && len(et.SmartCastDecls) > 0 {
			return true
		}
	}
	return false
}
