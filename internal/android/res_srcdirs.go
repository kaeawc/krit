package android

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/lazyre"
	"github.com/kaeawc/krit/internal/scanner"
)

// A module build script names resource directories outside src/main/res with `res.srcDirs` (Groovy and Kotlin DSL,
// `=`, `+=`, call and `srcDir` forms), in a `sourceSets { <name> { ... } }` block, a `getByName("<name>")` /
// `named("<name>")` block, or on `sourceSets.<name>` / `sourceSets["<name>"]` directly.
var (
	resSrcDirsBlockRe  = lazyre.New(`(?s)(\w+)\s*\{[^{}]*?\bres(?:\.\s*(?:srcDirs?|setSrcDirs)|\s*\{\s*srcDirs?|\s*\{\s*setSrcDirs)\s*(?:=|\+=|\(|\s)\s*((?:\$\{[^}\n]*\}|[^}\n])+)`)
	resSrcDirsNamedRe  = lazyre.New(`(?s)(?:getByName|named|maybeCreate|create)\(\s*["']([A-Za-z0-9_]+)["']\s*\)\s*\{[^{}]*?\bres(?:\.\s*(?:srcDirs?|setSrcDirs)|\s*\{\s*srcDirs?)\s*(?:=|\+=|\(|\s)\s*((?:\$\{[^}\n]*\}|[^}\n])+)`)
	resSrcDirsDirectRe = lazyre.New(`sourceSets(?:\s*\.\s*(\w+)|\s*\[\s*["'](\w+)["']\s*\])\s*\.\s*res\s*\.\s*(?:srcDirs?|setSrcDirs)\s*(?:=|\+=|\(|\s)\s*((?:\$\{[^}\n]*\}|[^}\n])+)`)
	resQuotedPathRe    = lazyre.New(`["']([^"'$]*|\$\{?projectDir\}?/[^"']*)["']`)
)

// ResSrcDirsFromBuildScript lists the directories a module build script adds as resource directories of its non-test
// source sets (res.srcDirs and friends), as absolute paths, in declaration order. Directories that do not exist, or
// lie outside the module, are left out; a path built from anything but string literals is not followed.
func ResSrcDirsFromBuildScript(scriptPath, content string) []string {
	moduleDir := filepath.Dir(scriptPath)
	var out []string
	seen := map[string]bool{}
	add := func(sourceSet, args string) {
		if scanner.IsTestSourceSetName(sourceSet) {
			return
		}
		for _, m := range resQuotedPathRe.FindAllStringSubmatch(args, -1) {
			rel := strings.TrimPrefix(strings.TrimPrefix(m[1], "${projectDir}/"), "$projectDir/")
			if rel == "" || strings.Contains(rel, "$") {
				continue
			}
			dir := rel
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(moduleDir, filepath.FromSlash(rel))
			}
			dir = filepath.Clean(dir)
			if seen[dir] || !isDirUnder(dir, moduleDir) {
				continue
			}
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			seen[dir] = true
			out = append(out, dir)
		}
	}
	content = stripGradleLineComments(content)
	for _, m := range resSrcDirsBlockRe.FindAllStringSubmatch(content, -1) {
		add(m[1], m[2])
	}
	for _, m := range resSrcDirsNamedRe.FindAllStringSubmatch(content, -1) {
		add(m[1], m[2])
	}
	for _, m := range resSrcDirsDirectRe.FindAllStringSubmatch(content, -1) {
		add(m[1]+m[2], m[3])
	}
	return out
}

// stripGradleLineComments blanks `//` comments, which no pattern here wants to read; a `//` inside a string literal
// (a URL) is left alone.
func stripGradleLineComments(content string) string {
	if !strings.Contains(content, "//") {
		return content
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		inString := byte(0)
		for j := 0; j < len(line); j++ {
			c := line[j]
			switch {
			case inString != 0:
				switch c {
				case '\\':
					j++
				case inString:
					inString = 0
				}
			case c == '"' || c == '\'':
				inString = c
			case c == '/' && j+1 < len(line) && line[j+1] == '/':
				lines[i] = line[:j]
				j = len(line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func isDirUnder(dir, root string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// FlatLayoutResDir returns the res directory beside an AndroidManifest.xml that is not inside src/<set>/ (the Eclipse
// ADT layout, `<module>/AndroidManifest.xml` with `<module>/res`), or "" when the layout is the Gradle one or the
// directory does not exist.
func FlatLayoutResDir(manifestPath string) string {
	dir := filepath.Dir(manifestPath)
	if filepath.Base(filepath.Dir(dir)) == "src" {
		return ""
	}
	res := filepath.Join(dir, "res")
	if info, err := os.Stat(res); err != nil || !info.IsDir() {
		return ""
	}
	return res
}
