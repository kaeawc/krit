package rules

import (
	"path/filepath"
	"regexp"
	"strings"
)

var kotlinFileRe = regexp.MustCompile(`\.kts?$`)

var todoRe = regexp.MustCompile(`TODO`)

// Every check here reads a root-relative path, a file name or file content,
// or carries an explicit opt-out, so none of them is a finding.
func cleanChecks(ctx *Context, file *File, root string) bool {
	rel := projectPath(ctx, file.Path)
	parts := strings.Split(rel, "/")
	inSrc := len(parts) > 1 && parts[1] == "src"
	inSample := strings.Contains(rel, "sample")
	values := filepath.Base(filepath.Dir(rel)) == "values"
	marker := "/fixtures/"
	fixture := strings.Contains(RootRelativePath(root, file.Path), marker)
	sep := strings.Contains(rel, string(filepath.Separator)+"mocks"+string(filepath.Separator))
	script := filepath.Base(file.Path) == "build.gradle.kts"
	kotlin := strings.HasSuffix(file.Path, ".kt") || kotlinFileRe.MatchString(file.Path)
	todo := todoRe.MatchString(file.Content)
	empty := file.Path == ""
	// rawpath-ok: the fixture reads a folder the user named by absolute path.
	absolute := strings.Contains(file.Path, "/configured/")
	return inSrc || inSample || values || fixture || sep || script || kotlin || todo || empty || absolute
}
