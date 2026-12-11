package oracle

import (
	"os"
	"path/filepath"
	"strings"
)

// scannedJavaFiles returns the `.java` files named directly in scanPaths that
// no root in roots holds and that belong in a JVM compilation (#2353). A
// Bazel `krit_aspect` action scans a target's files rather than its
// directories, so FindSourceDirs finds no `kotlin`/`java` root, and a
// Kotlin file calling same-target Java would not resolve. krit-fir walks
// each root it is sent, and a walk of a file yields that file, so the file
// itself is the root that puts it in the compile.
func scannedJavaFiles(scanPaths, roots []string) []string {
	var out []string
	seen := map[string]bool{}
	rootKeys := sourceRootKeys(roots)
	for _, p := range scanPaths {
		if !strings.HasSuffix(p, ".java") {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		key := SourceDirKey(p)
		if seen[key] || underAnyRoot(key, rootKeys) || !InJVMCompilableSourceSet(p) {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// sourceRootKeys returns the cleaned absolute key (SourceDirKey) of each
// root, computed once so containment checks do not re-normalize per file.
func sourceRootKeys(roots []string) []string {
	keys := make([]string, 0, len(roots))
	for _, root := range roots {
		if k := SourceDirKey(root); k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

// underAnyRoot reports whether the cleaned absolute path abs lies strictly
// below one of rootKeys (see sourceRootKeys).
func underAnyRoot(abs string, rootKeys []string) bool {
	for _, r := range rootKeys {
		if r != abs && strings.HasPrefix(abs, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// isSourceFileRoot reports whether a source root is a single source file
// rather than a directory (see scannedJavaFiles).
func isSourceFileRoot(root string) bool {
	if !strings.HasSuffix(root, ".java") && !strings.HasSuffix(root, ".kt") {
		return false
	}
	info, err := os.Stat(root)
	return err == nil && info.Mode().IsRegular()
}

// CompilesKotlinRoots reports whether roots can contribute Kotlin to a
// compilation: some root is not a lone `.java` file. Roots that are only
// scanned Java files give a check's compile its Java context, but on their
// own leave an oracle compile nothing to analyze, so the oracle's callers
// treat them as no source roots, as they did before those files were roots.
func CompilesKotlinRoots(roots []string) bool {
	for _, root := range roots {
		if !strings.HasSuffix(root, ".java") || !isSourceFileRoot(root) {
			return true
		}
	}
	return false
}
