package gradlemodel

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/hashutil"
)

// PartialExportFile is the marker kritExportModel leaves in a model directory whenever it rewrites a model, and a
// build that exports or confirms every model in the directory removes. While it is there, a model in the directory
// may predate the build's current inputs, so `krit gradle-model key --write` refuses to stamp the directory.
const PartialExportFile = "export.partial"

// PartialExport reports whether modelDir holds the PartialExportFile marker.
func PartialExport(modelDir string) bool {
	_, err := os.Stat(filepath.Join(modelDir, PartialExportFile))
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

// userHomePrefix labels an input in the Gradle user home, so the key does not depend on where that home is.
const userHomePrefix = "$GRADLE_USER_HOME/"

// gradleUserHome returns the Gradle user home: $GRADLE_USER_HOME, else ~/.gradle, or "" when neither is known.
func gradleUserHome() string {
	if home := os.Getenv("GRADLE_USER_HOME"); home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".gradle")
	}
	return ""
}

// userHomeInputs lists the Gradle user home files every build reads: gradle.properties, init.gradle(.kts) and the
// scripts in init.d, labelled with userHomePrefix and sorted.
func userHomeInputs() []string {
	home := gradleUserHome()
	if home == "" {
		return nil
	}
	var out []string
	for _, name := range []string{"gradle.properties", "init.gradle", "init.gradle.kts"} {
		if info, err := os.Stat(filepath.Join(home, name)); err == nil && info.Mode().IsRegular() {
			out = append(out, userHomePrefix+name)
		}
	}
	entries, err := os.ReadDir(filepath.Join(home, "init.d"))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if isRegularFile(filepath.Join(home, "init.d", entry.Name()), entry) {
			out = append(out, userHomePrefix+"init.d/"+entry.Name())
		}
	}
	return out
}

// inputPath returns the file an input label names: a path under root, or one in the Gradle user home.
func inputPath(root, rel string) string {
	if rest, ok := strings.CutPrefix(rel, userHomePrefix); ok {
		return filepath.Join(gradleUserHome(), filepath.FromSlash(rest))
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

var (
	catalogFromRe = regexp.MustCompile(`\bfrom\s*\(\s*files?\s*\(`)
	stringArgRe   = regexp.MustCompile(`^\s*(?:"([^"$\\\n]*)"|'([^'$\\\n]*)')\s*([,)])`)
)

// settingsCatalogFiles returns the catalog files a settings script imports with `from(files("..."))`, as cleaned
// absolute paths, and literal false when an import names a file this cannot read as a plain string.
func settingsCatalogFiles(script, content string) (files []string, literal bool) {
	literal = true
	dir := filepath.Dir(script)
	for _, loc := range catalogFromRe.FindAllStringIndex(content, -1) {
		rest := content[loc[1]:]
		for {
			m := stringArgRe.FindStringSubmatch(rest)
			if m == nil {
				literal = false
				break
			}
			path := m[1] + m[2]
			if path == "" {
				literal = false
				break
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, filepath.FromSlash(path))
			}
			files = append(files, filepath.Clean(path))
			rest = rest[len(m[0]):]
			if m[3] == ")" {
				break
			}
		}
	}
	return files, literal
}

// inputFact flags what an input's content does that a stamp cannot pin or a model cannot show.
type inputFact uint8

const (
	// factUnpinned: a dynamic or SNAPSHOT version, or mavenLocal(), which re-resolve with no file change.
	factUnpinned inputFact = 1 << iota
	// factResDir: a resource directory declaration (res.srcDir(s), the Variant API's add*SourceDirectory on res).
	factResDir
)

var (
	// A `+` version may be followed by an `@ext` or a `:classifier`.
	dynamicVersionRe = regexp.MustCompile(`["':][0-9A-Za-z._\-]*\+[@:"']`)
	latestVersionRe  = regexp.MustCompile(`["':]latest\.[A-Za-z]`)
	versionRangeRe   = regexp.MustCompile(`["':][\[\(\]]\s*(?:[0-9][0-9A-Za-z._\-]*\s*,|,\s*[0-9])`)
	snapshotRe       = regexp.MustCompile(`-SNAPSHOT\b`)
	// A bare "-SNAPSHOT" literal, with the `+` before it when it is appended to a version.
	bareSnapshotRe = regexp.MustCompile(`(?:\+\s*)?(?:"-SNAPSHOT"|'-SNAPSHOT')`)
	// A build script's own `version = "1.0-SNAPSHOT"` (Groovy `version '1.0-SNAPSHOT'`) is not a dependency.
	projectVersionRe = regexp.MustCompile(`(?m)^[ \t]*(?:project\.)?version[ \t]*=?[ \t]*(?:"[^"\n]*"|'[^'\n]*')[ \t;]*$`)
	// A properties value that is a version: `1.+`, `+`, `1.0-SNAPSHOT`, `latest.release` or a range.
	propertyVersionRe = regexp.MustCompile(`^(?:[0-9][0-9A-Za-z.\-]*(?:\+|-SNAPSHOT)|\+|latest\.\w+|[\[(][^,]*,[^\])]*[\])])$`)
	// A properties value that is a coordinate, `group:name:version`, with no spaces.
	propertyCoordinateRe = regexp.MustCompile(`^[\w.\-]+:[\w.\-]+:\S+$`)
	mavenLocalRe         = regexp.MustCompile(`\bmavenLocal\s*\(`)
	// The Variant API methods match on any receiver, so an alias (`val r = variant.sources.res`) still counts.
	resDirRe   = regexp.MustCompile(`\b(?:res|getRes\(\))\s*\??\s*\.\s*(?:srcDirs?|setSrcDirs)\b|\badd(?:Static|Generated)SourceDirector(?:y|ies)\b`)
	resBlockRe = regexp.MustCompile(`\bres\s*\{[^}]*\bsrcDirs?\b`)
)

// scanFacts reads the facts of one input's content as text, skipping lines that are only comments. Every input is
// checked for an unpinned version, so a `-SNAPSHOT`, `latest.`, `+` or range anywhere counts, not only in a
// coordinate: a false positive only keeps the project-wide check. Only scripts, catalogs and build-logic sources are
// checked for resource directories.
func scanFacts(path string, data []byte) inputFact {
	name := filepath.Base(path)
	text := withoutComments(name, data)
	if name == "build.gradle" || name == "build.gradle.kts" {
		text = withoutProjectVersion(text)
	}
	var facts inputFact
	if strings.HasSuffix(name, ".properties") {
		if propertiesUnpinned(text) {
			facts |= factUnpinned
		}
	} else {
		text = withoutSnapshotSuffixTests(text)
		if unpinnedIn(text) {
			facts |= factUnpinned
		}
	}
	catalog := strings.HasSuffix(name, ".toml") || name == "versions.properties"
	if (catalog || scriptOrSource(name)) && (contains(text, "rcDir") || contains(text, "SourceDirector")) &&
		(resDirRe.Match(text) || resBlockRe.Match(text)) {
		facts |= factResDir
	}
	return facts
}

// withoutSnapshotSuffixTests removes the bare "-SNAPSHOT" literals that are a suffix test (`endsWith("-SNAPSHOT")`),
// not a version. One appended to a version (`base + "-SNAPSHOT"`) stays.
func withoutSnapshotSuffixTests(text []byte) []byte {
	if !contains(text, "-SNAPSHOT") {
		return text
	}
	return bareSnapshotRe.ReplaceAllFunc(text, func(m []byte) []byte {
		if m[0] == '+' {
			return m
		}
		return nil
	})
}

// withoutProjectVersion removes a build script's own `version = "..."` lines, unless the value is itself dynamic,
// `latest.` or a range, or the line continues a multi-line dependency (the line before ends with `,` or `(`).
func withoutProjectVersion(text []byte) []byte {
	var out []byte
	last := 0
	for _, loc := range projectVersionRe.FindAllIndex(text, -1) {
		line := text[loc[0]:loc[1]]
		prev := bytes.TrimRight(text[:loc[0]], " \t\r\n")
		if bytes.HasSuffix(prev, []byte(",")) || bytes.HasSuffix(prev, []byte("(")) ||
			dynamicVersionRe.Match(line) || latestVersionRe.Match(line) || versionRangeRe.Match(line) {
			continue
		}
		out = append(out, text[last:loc[0]]...)
		last = loc[1]
	}
	return append(out, text[last:]...)
}

// propertiesUnpinned reports whether a properties file has a value that is a dynamic, range, latest or SNAPSHOT
// version, or a coordinate with one. The project's own `version` and `VERSION_NAME` are exempt, and a value that
// only contains a `+` (a base64 secret) is not a version.
func propertiesUnpinned(text []byte) bool {
	for line := range bytes.Lines(text) {
		i := bytes.IndexAny(line, "=:")
		if i <= 0 {
			continue
		}
		switch key := string(bytes.TrimSpace(line[:i])); key {
		case "version", "VERSION_NAME":
			continue
		}
		value := bytes.TrimSpace(line[i+1:])
		if propertyVersionRe.Match(value) ||
			(propertyCoordinateRe.Match(value) && unpinnedIn(append(append([]byte(`"`), value...), '"'))) {
			return true
		}
	}
	return false
}

// unpinnedIn reports whether text names a version a stamp cannot pin. Each regexp runs only when its literal part is
// present, which most files lack.
func unpinnedIn(text []byte) bool {
	return (contains(text, "+") && dynamicVersionRe.Match(text)) ||
		(contains(text, "latest.") && latestVersionRe.Match(text)) ||
		(contains(text, ",") && versionRangeRe.Match(text)) ||
		(contains(text, "-SNAPSHOT") && snapshotRe.Match(text)) ||
		(contains(text, "mavenLocal") && mavenLocalRe.Match(text))
}

// appliedScript is one `apply from` target as written: a path relative to the applying script's directory, or to
// the build root when rootRel. path is "" when the target is not a literal file path (an expression or a URL).
type appliedScript struct {
	path    string
	rootRel bool
}

var (
	// `apply from: '...'`, `apply(from = ...)`, `apply { from(...) }`, also on a Gradle receiver (group 1): `project.`,
	// `rootProject.`, `gradle.`, `settings.`, `this.` or `project("...").`; not a Kotlin `.apply { }` scope function on
	// any other receiver. A copy spec's `.apply { from() }` may match too, which only over-matches.
	applyFromRe = regexp.MustCompile(`(?:^|[^.\w])(?:(rootProject|project\s*\([^()\n]*\)|project|gradle|settings|this)\s*\.\s*)?apply\s*(?:\(|\{|\s)\s*(?:[^()\n]*?,\s*)?from\s*(?:=|:|\()\s*`)
	applyArgRe  = regexp.MustCompile(`^((?:rootProject\.|project\.)?file\s*\(\s*)?(?:"([^"\\\n]*)"|'([^'\\\n]*)')`)
	// What may follow the literal on its line: closing brackets, a semicolon, blanks. Anything else (`+ suffix`,
	// `.toString()`, `, to: x`) means the argument is an expression.
	applyArgEndRe = regexp.MustCompile(`^[ \t)};]*(?:\r?\n|$)`)
	rootDirRefs   = []string{"$rootDir/", "${rootDir}/", "${rootProject.rootDir}/", "${rootProject.projectDir}/"}
)

// appliedScripts lists the `apply from` targets of a Gradle script.
func appliedScripts(data []byte) []appliedScript {
	if !contains(data, "apply") || !contains(data, "from") {
		return nil
	}
	text := string(withoutCommentSpans(data))
	var out []appliedScript
	for _, loc := range applyFromRe.FindAllStringSubmatchIndex(text, -1) {
		target := parseAppliedScript(text[loc[1]:])
		// `rootProject.apply` resolves a relative path against the build root, like `rootProject.file`.
		if loc[2] >= 0 && target.path != "" {
			switch recv := text[loc[2]:loc[3]]; {
			case recv == "rootProject" || recv == "gradle":
				target.rootRel = true
			case strings.HasPrefix(recv, "project") && recv != "project":
				// A relative path resolves against another project's directory, which this cannot tell.
				if !target.rootRel {
					target = appliedScript{}
				}
			}
		}
		out = append(out, target)
	}
	return out
}

func parseAppliedScript(arg string) appliedScript {
	m := applyArgRe.FindStringSubmatch(arg)
	if m == nil || !applyArgEndRe.MatchString(arg[len(m[0]):]) {
		return appliedScript{}
	}
	target := appliedScript{path: m[2] + m[3], rootRel: strings.HasPrefix(m[1], "rootProject.")}
	for _, ref := range rootDirRefs {
		if rest, ok := strings.CutPrefix(target.path, ref); ok {
			target = appliedScript{path: rest, rootRel: true}
			break
		}
	}
	if target.path == "" || strings.Contains(target.path, "$") || strings.Contains(target.path, "://") {
		return appliedScript{}
	}
	return target
}

// readsApplies reports whether an input may hold `apply from`: any file but a JVM source, catalog, properties file,
// lockfile or XML file.
func readsApplies(name string) bool {
	for _, ext := range []string{".kt", ".java", ".toml", ".properties", ".lockfile", ".xml"} {
		if strings.HasSuffix(name, ext) {
			return false
		}
	}
	return true
}

func contains(text []byte, lit string) bool { return bytes.Contains(text, []byte(lit)) }

// withoutComments returns data without its comments. A script or source is read lexically, so `/* x */ apply ...`
// keeps the statement. Any other file (properties, TOML, lockfiles) loses only the lines that are a comment.
func withoutComments(name string, data []byte) []byte {
	if strings.HasSuffix(name, ".properties") || strings.HasSuffix(name, ".toml") || !scriptOrSource(name) {
		return withoutCommentLines(data)
	}
	return withoutCommentSpans(data)
}

// withoutCommentLines returns data without the lines that are only a comment (//, /*, *, #).
func withoutCommentLines(data []byte) []byte {
	var code bytes.Buffer
	for line := range bytes.Lines(data) {
		trimmed := bytes.TrimSpace(line)
		if bytes.HasPrefix(trimmed, []byte("//")) || bytes.HasPrefix(trimmed, []byte("*")) ||
			bytes.HasPrefix(trimmed, []byte("/*")) || bytes.HasPrefix(trimmed, []byte("#")) {
			continue
		}
		code.Write(line)
	}
	return code.Bytes()
}

// withoutCommentSpans returns data without its `//` and `/* */` comments, which it finds outside string literals. A
// block comment becomes one space and a line comment keeps its newline. It over-keeps on an odd literal (a slashy
// string), which only keeps text a scan reads.
func withoutCommentSpans(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		c := data[i]
		switch {
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return append(out, ' ')
			}
			i += end + 4
			out = append(out, ' ')
		case c == '"' || c == '\'':
			end := stringEnd(data, i)
			out = append(out, data[i:end]...)
			i = end
		default:
			out = append(out, c)
			i++
		}
	}
	return out
}

// stringEnd returns the index after the string literal that starts at data[start]. A triple-quoted string may span
// lines; any other ends at its closing quote or at the end of its line.
func stringEnd(data []byte, start int) int {
	quote := data[start]
	if bytes.HasPrefix(data[start:], bytes.Repeat([]byte{quote}, 3)) {
		if end := bytes.Index(data[start+3:], bytes.Repeat([]byte{quote}, 3)); end >= 0 {
			return start + 3 + end + 3
		}
		return len(data)
	}
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case quote:
			return i + 1
		case '\n':
			return i
		}
	}
	return len(data)
}

// scriptOrSource reports whether a file name is a Gradle script or a JVM source build logic may hold.
func scriptOrSource(name string) bool {
	for _, ext := range []string{".gradle", ".gradle.kts", ".kts", ".kt", ".java", ".groovy"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

// inputsMemo keeps each input's hash and facts for the life of the process, so a daemon re-reads only the inputs
// whose size, modification time or inode changed. Like hashutil.Memo it stores nothing for a file modified within
// hashutil.RacyWindow, so a same-size rewrite inside one timestamp tick is read again. It is never persisted.
var inputsMemo = struct {
	sync.Mutex
	entries map[string]inputsMemoEntry
}{entries: map[string]inputsMemoEntry{}}

type inputsMemoEntry struct {
	size, modNano int64
	inode         uint64
	sum           string
	facts         inputFact
	applies       []appliedScript
}

// readInput returns the content hash, the facts and the `apply from` targets of the file at path, through
// inputsMemo when memo is set.
func readInput(path string, memo bool) (inputsMemoEntry, error) {
	info, err := os.Stat(path)
	if err != nil {
		return inputsMemoEntry{}, err
	}
	inode, _ := hashutil.InodeOf(info)
	key := inputsMemoEntry{size: info.Size(), modNano: info.ModTime().UnixNano(), inode: inode}
	trusted := memo && hashutil.StatTrustedNow(info)
	if trusted {
		inputsMemo.Lock()
		e, ok := inputsMemo.entries[path]
		inputsMemo.Unlock()
		if ok && e.size == key.size && e.modNano == key.modNano && e.inode == key.inode {
			return e, nil
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return inputsMemoEntry{}, err
	}
	key.sum, key.facts = hashutil.HashHex(data), scanFacts(path, data)
	if readsApplies(filepath.Base(path)) {
		key.applies = appliedScripts(data)
	}
	if trusted {
		inputsMemo.Lock()
		inputsMemo.entries[path] = key
		inputsMemo.Unlock()
	}
	return key, nil
}

// StampState is what a model directory's stamp says about the build at a root.
type StampState struct {
	// Current: the directory has a stamp whose key is the build's current InputsKey, and no PartialExportFile.
	Current bool
	// Unpinned names an input whose dependencies a stamp cannot pin: it uses a dynamic, range, latest or SNAPSHOT
	// version or mavenLocal(), or the settings import a version catalog this cannot name. "" when there is none.
	Unpinned string
	// SharedResources names a build-logic input (buildSrc, an included build, a script plugin or a Gradle user home
	// init script) that declares a resource directory, which may then be any project's. "" when there is none.
	SharedResources string
}

// InputsStampState checks the stamp in modelDir against the build under root by listing and hashing the inputs again,
// so a new input counts too. It reads them through inputsMemo, so a daemon re-reads only inputs whose stat changed;
// an edit that keeps a file's size, modification time and inode is not seen until the process restarts.
func InputsStampState(modelDir, root string) StampState {
	stamped := ReadInputsKey(modelDir)
	if stamped == "" || PartialExport(modelDir) {
		return StampState{}
	}
	hashed, err := hashInputs(root, true)
	if err != nil || hashed.key != stamped {
		return StampState{}
	}
	return StampState{Current: true, Unpinned: hashed.unpinned, SharedResources: hashed.sharedResources}
}

// isBuildLogicInput reports whether an input configures other projects rather than being one project's own script:
// it is under a build-logic root, is a Gradle user home file, or is a script plugin (a Gradle script that is not a
// settings or build script).
func isBuildLogicInput(rel string, buildRoots []string) bool {
	if strings.HasPrefix(rel, userHomePrefix) {
		return true
	}
	for _, dir := range buildRoots {
		if strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	_, name := splitRel(rel)
	switch name {
	case "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts":
		return false
	}
	return strings.HasSuffix(name, ".gradle") || strings.HasSuffix(name, ".gradle.kts")
}
