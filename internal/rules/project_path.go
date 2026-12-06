package rules

import (
	"path"
	"path/filepath"
	"strings"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// projectPath returns path as a path heuristic should read it: relative to
// the scanned project's root, slash-separated with a leading slash
// ("/app/src/main/Foo.kt", "/" for the root itself), when the run recorded a
// root and path lies under it; otherwise path unchanged. A heuristic that
// reads directory names then cannot see the folders above the checkout,
// which differ between machines and CI agents, so a verdict, and the
// per-file cache entry holding it, stays valid when the checkout moves
// (#1814).
func projectPath(ctx *api.Context, path string) string {
	if ctx == nil {
		return path
	}
	return ctx.Facts.ProjectPath(path)
}

// projectFolderName returns the name of dir as projectPath sees it: "/" for
// the project root itself, so a folder above the root never matches a
// folder name, and filepath.Base(dir) when no recorded root covers dir.
func projectFolderName(ctx *api.Context, dir string) string {
	return path.Base(filepath.ToSlash(projectPath(ctx, dir)))
}

// projectSegments splits projectPath(ctx, p) into slash-separated
// segments, so a heuristic that searches them for a folder name ("src")
// cannot find one above the project root. joinProjectSegments(prefix,
// segments[:n]) rebuilds the path of a leading run of them.
func projectSegments(ctx *api.Context, p string) (prefix string, segments []string) {
	rel := projectPath(ctx, p)
	if rel != p {
		prefix = projectRoot(ctx)
	}
	return prefix, strings.Split(filepath.ToSlash(rel), "/")
}

// joinProjectSegments returns the path that segments, a leading run of
// projectSegments' result, name.
func joinProjectSegments(prefix string, segments []string) string {
	joined := filepath.FromSlash(strings.Join(segments, "/"))
	if prefix == "" {
		return joined
	}
	return filepath.Join(prefix, joined)
}

// projectRoot returns the project root the run recorded, or "".
func projectRoot(ctx *api.Context) string {
	if ctx == nil {
		return ""
	}
	return ctx.Facts.ProjectRoot()
}

// isProjectTestFile is scanner.IsTestFile(projectPath(ctx, path)), except
// that a configured test marker spelled as an absolute path inside the
// project root still matches (scanner.IsTestFileIn). The verdict for the
// file under analysis is cached per file (filefacts.Cache.IsProjectTestFile).
func isProjectTestFile(ctx *api.Context, path string) bool {
	if ctx != nil && ctx.Facts != nil && ctx.File != nil && ctx.File.Path == path {
		return ctx.Facts.IsProjectTestFile(ctx.File)
	}
	return scanner.IsTestFileAt(projectRoot(ctx), path, projectPath(ctx, path))
}

// projectPathMarkers returns configured path markers ready to match a
// projectPath value: a marker spelled as an absolute path inside the
// project root becomes root-relative ("/work/repo/tools/" is "/tools/"),
// so it keeps matching under a marked root; the others are unchanged and
// match only folders inside the project. markers itself is returned when
// nothing changes.
func projectPathMarkers(ctx *api.Context, markers []string) []string {
	root := projectRoot(ctx)
	if root == "" {
		return markers
	}
	var out []string
	for i, m := range markers {
		rel := scanner.RootRelativeMarker(root, m)
		if rel == m && out == nil {
			continue
		}
		if out == nil {
			out = append(make([]string, 0, len(markers)), markers[:i]...)
		}
		out = append(out, rel)
	}
	if out == nil {
		return markers
	}
	return out
}
