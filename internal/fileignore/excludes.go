package fileignore

import (
	"path/filepath"
	"strings"
)

// ExcludedByPatternUnder reports whether a user exclude pattern (--exclude, config excludes) drops path, found
// while walking root. A pattern matches the file's base name as a glob, or, with its leading and trailing stars
// trimmed, as a substring of the path below root, so `**/build/**` never matches a project checked out under an
// ancestor named build (#1701). A pattern spelled as an absolute path inside root still matches. A path outside
// root, or an empty root, is matched in full: a file named on the command line is matched as the user spelled it.
func ExcludedByPatternUnder(root, path string, excludes []string) bool {
	if len(excludes) == 0 {
		return false
	}
	slash := normalizeSlash(path)
	rel, underRoot := slash, false
	if root != "" {
		if r, err := filepath.Rel(root, path); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			rel, underRoot = "/"+normalizeSlash(r), true
		}
	}
	for _, pattern := range excludes {
		if matched, _ := filepath.Match(pattern, filepath.Base(path)); matched {
			return true
		}
		marker := strings.Trim(pattern, "*")
		if underRoot {
			marker = rootRelativeMarker(root, marker)
		}
		if strings.Contains(rel, marker) {
			return true
		}
	}
	return false
}

// rootRelativeMarker returns a marker spelled as an absolute path inside root in the root-relative form the
// path is matched in ("/work/repo/gen/" under root /work/repo is "/gen/"); any other marker is returned as is.
func rootRelativeMarker(root, marker string) string {
	slashRoot := strings.TrimSuffix(normalizeSlash(root), "/")
	slash := normalizeSlash(marker)
	if slashRoot == "" {
		return marker
	}
	if rest, ok := strings.CutPrefix(slash, slashRoot+"/"); ok {
		return "/" + rest
	}
	if slash == slashRoot {
		return "/"
	}
	return marker
}

func normalizeSlash(p string) string {
	return strings.ReplaceAll(filepath.ToSlash(p), `\`, "/")
}
