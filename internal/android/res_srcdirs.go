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
	resSrcDirsBlockRe  = lazyre.New(`(?s)(\w+)\s*\{[^{}]*?\bres(?:\.\s*(?:srcDirs?|setSrcDirs)|\s*\{\s*srcDirs?|\s*\{\s*setSrcDirs)\s*(?:=|\+=|\(|\s)\s*()`)
	resSrcDirsNamedRe  = lazyre.New(`(?s)(?:getByName|named|maybeCreate|create)\(\s*["']([A-Za-z0-9_]+)["']\s*\)\s*\{[^{}]*?\bres(?:\.\s*(?:srcDirs?|setSrcDirs)|\s*\{\s*srcDirs?)\s*(?:=|\+=|\(|\s)\s*()`)
	resSrcDirsDirectRe = lazyre.New(`sourceSets(?:\s*\.\s*(\w+)|\s*\[\s*["'](\w+)["']\s*\])\s*\.\s*res\s*\.\s*(?:srcDirs?|setSrcDirs)\s*(?:=|\+=|\(|\s)\s*()`)
	resQuotedPathRe    = lazyre.New(`["']([^"'$]*|\$\{?projectDir\}?/[^"']*)["']`)
	// The Variant API adds resource directories by code (`sources.res?.addStaticSourceDirectory(...)`).
	resVariantAPIRe = lazyre.New(`\b(?:res|getRes\(\))\s*\??\s*\.\s*add(?:Static|Generated)SourceDirector(?:y|ies)\b`)
)

// ResSrcDirsFromBuildScript lists the directories a module build script adds as resource directories of its non-test
// source sets (res.srcDirs and friends), as absolute paths, in declaration order. Directories that do not exist, or
// lie outside the module, are left out; a path built from anything but string literals is not followed.
func ResSrcDirsFromBuildScript(scriptPath, content string) []string {
	moduleDir := filepath.Dir(scriptPath)
	var out []string
	seen := map[string]bool{}
	forEachResSrcDirs(content, func(sourceSet, args string) {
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
	})
	return out
}

// DeclaredResSrcDirs lists every directory a module build script adds as a resource directory of a non-test source
// set, as cleaned absolute paths, including those outside the module and those that do not exist. unresolved is true
// when a declaration names a directory this cannot follow, such as a variable or a path built with `$`, or the
// script adds one through the Variant API.
func DeclaredResSrcDirs(scriptPath, content string) (dirs []string, unresolved bool) {
	unresolved = resVariantAPIRe.MatchString(stripGradleLineComments(content))
	moduleDir := filepath.Dir(scriptPath)
	seen := map[string]bool{}
	forEachResSrcDirs(content, func(sourceSet, args string) {
		if scanner.IsTestSourceSetName(sourceSet) {
			return
		}
		matches := resQuotedPathRe.FindAllStringSubmatch(args, -1)
		if len(matches) == 0 {
			unresolved = true
		}
		for _, m := range matches {
			rel := strings.TrimPrefix(strings.TrimPrefix(m[1], "${projectDir}/"), "$projectDir/")
			if rel == "" || strings.Contains(rel, "$") {
				unresolved = true
				continue
			}
			dir := rel
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(moduleDir, filepath.FromSlash(rel))
			}
			if dir = filepath.Clean(dir); !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	})
	return dirs, unresolved
}

// forEachResSrcDirs calls add with the source set name and the argument text of every resource directory declaration
// in a build script.
func forEachResSrcDirs(content string, add func(sourceSet, args string)) {
	content = stripGradleLineComments(content)
	for _, re := range []*lazyre.Regexp{resSrcDirsBlockRe, resSrcDirsNamedRe} {
		for _, m := range re.FindAllStringSubmatchIndex(content, -1) {
			add(content[m[2]:m[3]], resSrcDirsArgs(content, m[4]))
		}
	}
	for _, m := range resSrcDirsDirectRe.FindAllStringSubmatchIndex(content, -1) {
		name := ""
		if m[2] >= 0 {
			name = content[m[2]:m[3]]
		} else if m[4] >= 0 {
			name = content[m[4]:m[5]]
		}
		add(name, resSrcDirsArgs(content, m[6]))
	}
}

// stripGradleLineComments blanks `//` and `/* */` comments, which no pattern here wants to read, keeping newlines so
// a statement still ends where it did; a comment marker inside a string literal (a URL) is left alone.
func stripGradleLineComments(content string) string {
	if !strings.Contains(content, "/") {
		return content
	}
	out := []byte(content)
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == '"' || out[i] == '\'':
			i = skipQuoted(content, i)
		case strings.HasPrefix(content[i:], "//"):
			i = blankUntil(out, i, strings.IndexByte(content[i:], '\n'))
		case strings.HasPrefix(content[i:], "/*"):
			end := strings.Index(content[i+2:], "*/")
			if end >= 0 {
				end += 2
			}
			i = blankUntil(out, i, end)
		}
	}
	return string(out)
}

// skipQuoted returns the index of the quote closing the string literal that opens at i, or the end of its line or
// of the content when it is unterminated.
func skipQuoted(content string, i int) int {
	quote := content[i]
	for i++; i < len(content); i++ {
		switch content[i] {
		case '\\':
			i++
		case quote:
			return i
		case '\n':
			return i
		}
	}
	return len(content)
}

// blankUntil overwrites the comment starting at i with spaces, keeping newlines, up to i+length (to the end when
// length is negative), and returns the index of its last byte.
func blankUntil(out []byte, i, length int) int {
	stop := len(out)
	if length >= 0 {
		stop = i + length
	}
	for j := i; j < stop && j < len(out); j++ {
		if out[j] != '\n' {
			out[j] = ' '
		}
	}
	return stop - 1
}

// resSrcDirsArgs returns the argument text starting at i: a bracketed or parenthesized list (which may span lines, and
// follow a call name such as listOf), else the rest of the statement, which ends at a newline, ';' or '}'.
func resSrcDirsArgs(content string, i int) string {
	start := i
	depth := 0
	if callOpensBefore(content, i) {
		depth = 1 // the call's own parenthesis, which the pattern consumed
	}
	for ; i < len(content); i++ {
		switch c := content[i]; c {
		case '"', '\'':
			i = skipQuoted(content, i)
		case '[', '(', '{':
			depth++
		case ']', ')', '}':
			if depth == 0 {
				return content[start:i]
			}
			if depth--; depth == 0 {
				return content[start : i+1]
			}
		case '\n', ';':
			if depth == 0 {
				return content[start:i]
			}
		}
	}
	return content[start:]
}

// callOpensBefore reports whether the last non-blank byte before i is '('.
func callOpensBefore(content string, i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch content[j] {
		case ' ', '\t', '\r', '\n':
		case '(':
			return true
		default:
			return false
		}
	}
	return false
}

// isDirUnder reports whether dir lies strictly inside root once symlinks are resolved, so a link out of the module is
// not followed.
func isDirUnder(dir, root string) bool {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// FlatLayoutResDir returns the res directory beside an AndroidManifest.xml that is not inside src/<set>/ (the Eclipse
// ADT layout, `<module>/AndroidManifest.xml` with `<module>/res`), or "" when the layout is the Gradle one or the
// directory does not exist.
func FlatLayoutResDir(manifestPath string) string {
	dir := filepath.Dir(manifestPath)
	for _, part := range strings.Split(filepath.ToSlash(dir), "/") {
		if part == "src" {
			return "" // src/<set>/AndroidManifest.xml, or a manifest deeper in a source tree
		}
	}
	res := filepath.Join(dir, "res")
	if info, err := os.Stat(res); err != nil || !info.IsDir() {
		return ""
	}
	return res
}
