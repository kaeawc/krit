// Package rstub synthesizes the R class of an Android module from its res/
// directories, for FIR sessions on a checkout whose R jars were never built
// (#2131).
//
// AGP compiles each module's R class from its merged resources into an R jar.
// On an unbuilt checkout the Gradle model lists that jar but the file does not
// exist, so every Kotlin file that references R fails with Unresolved
// reference. A stub declares the same fields as the library R AGP would write:
// one nested class per resource type, non-final `int` fields, and `int[]`
// arrays plus index fields for styleables. The values are not AGP's ids, which
// only matters to code that compares them, and krit-fir never runs code.
//
// The stub is a Java source file in a content-addressed directory under
// $KRIT_HOME/rstubs (~/.krit/rstubs by default), like an extracted srcjar
// (internal/srcjar): krit-fir reads Java under source roots for resolution
// only, never checks it, and the directory name changes whenever the stub's
// content does. Each module keeps one such directory.
package rstub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/fsutil"
)

// fileTypes are the res/ directory types whose files each declare one
// resource, named after the file.
var fileTypes = map[string]bool{
	"anim": true, "animator": true, "color": true, "drawable": true, "font": true,
	"interpolator": true, "layout": true, "menu": true, "mipmap": true,
	"navigation": true, "raw": true, "transition": true, "xml": true,
}

// valueTypes maps a values/ element to the R type it declares.
var valueTypes = map[string]string{
	"anim": "anim", "animator": "animator", "array": "array", "attr": "attr",
	"bool": "bool", "color": "color", "dimen": "dimen", "drawable": "drawable",
	"font": "font", "fraction": "fraction", "id": "id", "integer": "integer",
	"integer-array": "array", "interpolator": "interpolator", "layout": "layout",
	"menu": "menu", "mipmap": "mipmap", "plurals": "plurals", "raw": "raw",
	"string": "string", "string-array": "array", "style": "style",
	"transition": "transition", "xml": "xml",
}

// Symbols are the resource names one R class declares.
type Symbols struct {
	// Names maps an R type (string, drawable, id, ...) to its field names.
	Names map[string]map[string]bool
	// Styleables maps a declare-styleable name to its attributes, as written
	// (android:text keeps its prefix).
	Styleables map[string]map[string]bool
}

// NewSymbols returns an empty symbol set.
func NewSymbols() *Symbols {
	return &Symbols{Names: map[string]map[string]bool{}, Styleables: map[string]map[string]bool{}}
}

func (s *Symbols) add(typ, name string) {
	if name == "" {
		return
	}
	field := FieldName(name)
	if !javaIdentifier(field) {
		slog.Debug("rstub: skipped a resource whose field name is not a Java identifier", "type", typ, "name", name)
		return
	}
	if s.Names[typ] == nil {
		s.Names[typ] = map[string]bool{}
	}
	s.Names[typ][field] = true
}

func (s *Symbols) addStyleable(name string, attrs []string) {
	if name == "" {
		return
	}
	if !javaIdentifier(FieldName(name)) {
		slog.Debug("rstub: skipped a styleable whose field name is not a Java identifier", "name", name)
		return
	}
	set := s.Styleables[name]
	if set == nil {
		set = map[string]bool{}
		s.Styleables[name] = set
	}
	for _, attr := range attrs {
		if attr == "" {
			continue
		}
		if !javaIdentifier(FieldName(name) + "_" + FieldName(attr)) {
			slog.Debug("rstub: skipped a styleable attr whose field name is not a Java identifier", "styleable", name, "attr", attr)
			continue
		}
		set[attr] = true
	}
}

// javaKeywords are the reserved words and literals that cannot name a Java field.
var javaKeywords = map[string]bool{
	"_": true, "abstract": true, "assert": true, "boolean": true, "break": true, "byte": true, "case": true,
	"catch": true, "char": true, "class": true, "const": true, "continue": true, "default": true, "do": true,
	"double": true, "else": true, "enum": true, "extends": true, "false": true, "final": true, "finally": true,
	"float": true, "for": true, "goto": true, "if": true, "implements": true, "import": true, "instanceof": true,
	"int": true, "interface": true, "long": true, "native": true, "new": true, "null": true, "package": true,
	"private": true, "protected": true, "public": true, "return": true, "short": true, "static": true,
	"strictfp": true, "super": true, "switch": true, "synchronized": true, "this": true, "throw": true,
	"throws": true, "transient": true, "true": true, "try": true, "void": true, "volatile": true, "while": true,
}

// javaIdentifier reports whether name can name a Java field. AAPT2 rejects a resource whose name
// cannot, so the stub leaves it out rather than write a file that does not compile. The first
// character is a letter, _ or $; each later one is also a digit, a combining mark, a letter number
// or a connector, which both javac and AAPT2 accept (other currency signs only javac does).
func javaIdentifier(name string) bool {
	if name == "" || javaKeywords[name] {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_' || r == '$' || unicode.IsLetter(r):
		case i > 0 && unicode.In(r, unicode.Nd, unicode.Nl, unicode.Mn, unicode.Mc, unicode.Pc):
		default:
			return false
		}
	}
	return true
}

// Merge adds other's names to s, as AGP merges a dependency's resources into a
// non-namespaced R class.
func (s *Symbols) Merge(other *Symbols) {
	if other == nil {
		return
	}
	for typ, names := range other.Names {
		for name := range names {
			s.add(typ, name)
		}
	}
	for name, attrs := range other.Styleables {
		s.addStyleable(name, slices.Collect(maps.Keys(attrs)))
	}
}

// Empty reports whether s declares nothing.
func (s *Symbols) Empty() bool { return s == nil || len(s.Names) == 0 && len(s.Styleables) == 0 }

// FieldName is the Java field AGP declares for a resource name: `.`, `-` and
// `:` become `_` (Theme.App is Theme_App, android:text is android_text).
func FieldName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '-', ':':
			return '_'
		}
		return r
	}, name)
}

var (
	memoMu sync.Mutex
	// memo maps a res directory to its last file listing and the symbols
	// parsed from it, so the several model loads of one run parse each
	// directory once. An edited directory replaces its entry, so the memo holds
	// one entry per directory however long the process runs.
	memo = map[string]memoEntry{}

	// readFile and now are os.ReadFile and time.Now, replaced by tests.
	readFile = os.ReadFile
	now      = time.Now
	// ctimeSupported is platformCtime, replaced by tests.
	ctimeSupported = platformCtime
)

type memoEntry struct {
	listing string
	symbols *Symbols
	// files holds each parsed XML file's last read, by <type dir>/<file name>.
	files map[string]fileMemo
}

// fileMemo is one read of a parsed res file.
type fileMemo struct {
	// ctime is the inode change time, 0 where none is read; a 0 ctime is never trusted.
	size, mtime, ctime int64
	// read is when the file was read; zero when it could not be.
	read    time.Time
	sum     string
	symbols *Symbols
}

// trusted reports whether a file with info still holds what m read, without reading it again: its
// size, mtime and ctime match and the mtime is before the second m was read in. A write in that
// second can keep size and mtime and still change the contents, as racy git describes, so it is
// read again. The ctime catches a write that restores the old mtime, so where no ctime is read
// (Windows) no file is trusted and every parsed file is read again.
//
// Limits: FAT stores mtime in 2-second units, so a same-size write in the second after the read
// can get an mtime before that read's second; and a network file system whose clock runs behind
// the host's can stamp a later write with an earlier mtime. Either can be trusted wrongly where
// the write leaves the ctime alone.
func (m fileMemo) trusted(info fs.FileInfo) bool {
	mtime := info.ModTime()
	return !m.read.IsZero() && m.ctime != 0 && m.size == info.Size() && m.mtime == mtime.UnixNano() &&
		m.ctime == changeTime(info) && mtime.Before(m.read.Truncate(time.Second))
}

// changeTime is info's ctime where ctimeSupported, else 0.
func changeTime(info fs.FileInfo) int64 {
	if !ctimeSupported {
		return 0
	}
	return fileCtime(info)
}

// Collect returns the resources declared under the res directories. A
// directory that does not exist declares nothing; a file that cannot be
// read or parsed is skipped, and its resources stay unresolved as they would
// without a stub. A file-type resource such as a layout keeps its field.
func Collect(resDirs []string) *Symbols {
	symbols, _ := Scan(resDirs)
	return symbols
}

// Scan is Collect plus a fingerprint of the directories' file listing (names,
// sizes and modification times, and the contents of the XML files it parses).
// The fingerprint changes whenever a resource file is added, removed or edited,
// and Scan parses only directories whose listing changed since the last call.
// An XML file whose size, mtime and ctime match its last read, and whose mtime
// is before the second of that read, is not read again: its last hash stands
// in. Where no ctime is read (Windows), every XML file is read again.
func Scan(resDirs []string) (*Symbols, string) {
	out := NewSymbols()
	h := sha256.New()
	for _, dir := range resDirs {
		symbols, listing := collectDir(dir)
		fmt.Fprintf(h, "%d\x00%s\x00", len(listing), listing)
		out.Merge(symbols)
	}
	return out, hex.EncodeToString(h.Sum(nil))
}

func collectDir(resDir string) (*Symbols, string) {
	entries, err := os.ReadDir(resDir)
	if err != nil {
		return nil, resDir
	}
	memoMu.Lock()
	cached := memo[resDir]
	memoMu.Unlock()
	files := map[string]fileMemo{}
	// own holds the symbols of each file, in listing order.
	var own []*Symbols
	var key strings.Builder
	key.WriteString(resDir)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		typ, _, _ := strings.Cut(entry.Name(), "-")
		if typ != "values" && !fileTypes[typ] {
			continue
		}
		dir := filepath.Join(resDir, entry.Name())
		children, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, child := range children {
			info, err := child.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			rel := entry.Name() + "/" + child.Name()
			fmt.Fprintf(&key, "\x00%s\x00%d\x00%d", rel, info.Size(), info.ModTime().UnixNano())
			if !parsed(typ, child.Name()) {
				// A values file that is not XML, such as notes.txt, declares nothing.
				if typ == "values" {
					continue
				}
				symbols := NewSymbols()
				symbols.add(typ, resourceName(child.Name()))
				own = append(own, symbols)
				continue
			}
			f, ok := cached.files[rel]
			if !ok || !f.trusted(info) {
				f = readResFile(filepath.Join(dir, child.Name()), typ, info)
			}
			files[rel] = f
			if f.read.IsZero() {
				key.WriteString("\x00unreadable")
			} else {
				// Size and time miss an edit that keeps both within a second, so the key holds the contents' hash.
				fmt.Fprintf(&key, "\x00%s", f.sum)
			}
			own = append(own, f.symbols)
		}
	}
	listing := key.String()
	out := cached.symbols
	if cached.listing != listing || out == nil {
		out = NewSymbols()
		for _, symbols := range own {
			out.Merge(symbols)
		}
	}
	memoMu.Lock()
	memo[resDir] = memoEntry{listing: listing, symbols: out, files: files}
	memoMu.Unlock()
	return out, listing
}

// readResFile reads and parses one XML res file of type typ. A file that cannot be read declares
// only what its name does: a values file nothing, another type its own field.
func readResFile(path, typ string, info fs.FileInfo) fileMemo {
	f := fileMemo{size: info.Size(), mtime: info.ModTime().UnixNano(), ctime: changeTime(info), symbols: NewSymbols()}
	if typ != "values" {
		f.symbols.add(typ, resourceName(info.Name()))
	}
	read := now()
	data, err := readFile(path)
	if err != nil {
		return f
	}
	f.read = read
	sum := sha256.Sum256(data)
	f.sum = hex.EncodeToString(sum[:16])
	if typ == "values" {
		collectValues(data, f.symbols)
	} else {
		// Layouts, menus, navigation graphs and other XML resources declare ids with @+id/.
		collectIDs(data, f.symbols)
	}
	return f
}

// resourceName is the resource a file declares: its name up to the first dot (bg_tile.9.png is bg_tile).
func resourceName(file string) string {
	name, _, _ := strings.Cut(file, ".")
	return name
}

// parsed reports whether a res file of type typ is parsed for the names it declares: values XML,
// and the XML files of other types but raw, which can declare ids.
func parsed(typ, name string) bool {
	if typ == "values" {
		return strings.HasSuffix(name, ".xml")
	}
	_, ext, _ := strings.Cut(name, ".")
	return typ != "raw" && strings.HasSuffix(ext, "xml")
}

// memoSize is the number of res directories the memo holds, for tests.
func memoSize() int {
	memoMu.Lock()
	defer memoMu.Unlock()
	return len(memo)
}

func collectValues(data []byte, out *Symbols) {
	root, err := android.ParseXMLAST(context.Background(), data)
	if err != nil || root == nil || root.Tag != "resources" {
		return
	}
	for _, el := range root.Children {
		name := el.Attr("name")
		switch el.Tag {
		case "declare-styleable":
			var attrs []string
			for _, attr := range el.ChildrenByTag("attr") {
				attrName := attr.Attr("name")
				attrs = append(attrs, attrName)
				if !strings.Contains(attrName, ":") {
					out.add("attr", attrName)
				}
				collectEnumIDs(attr, out)
			}
			out.addStyleable(name, attrs)
		case "item":
			if typ := valueTypes[el.Attr("type")]; typ != "" {
				out.add(typ, name)
			}
		case "attr":
			if !strings.Contains(name, ":") {
				out.add("attr", name)
			}
			collectEnumIDs(el, out)
		default:
			if typ := valueTypes[el.Tag]; typ != "" {
				out.add(typ, name)
			}
		}
		collectTextIDs(el, out)
	}
}

// collectTextIDs adds the R.id field AAPT2 declares for each @+id/ reference in the text of el and
// its descendants, such as a style item's value.
func collectTextIDs(el *android.XMLNode, out *Symbols) {
	if id, ok := strings.CutPrefix(strings.TrimSpace(el.Text), "@+id/"); ok {
		out.add("id", id)
	}
	for _, child := range el.Children {
		collectTextIDs(child, out)
	}
}

// collectEnumIDs adds the R.id field aapt declares for each enum or flag value
// of an attr.
func collectEnumIDs(attr *android.XMLNode, out *Symbols) {
	for _, child := range attr.Children {
		if child.Tag == "enum" || child.Tag == "flag" {
			out.add("id", child.Attr("name"))
		}
	}
}

func collectIDs(data []byte, out *Symbols) {
	if !bytes.Contains(data, []byte("@+id/")) {
		return
	}
	root, err := android.ParseXMLAST(context.Background(), data)
	if err != nil {
		return
	}
	var walk func(*android.XMLNode)
	walk = func(n *android.XMLNode) {
		for _, attr := range n.Attrs {
			if id, ok := strings.CutPrefix(attr.Value, "@+id/"); ok {
				out.add("id", id)
			}
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
}

// JavaSource renders the R class of namespace for symbols. The output is
// deterministic: types, fields and styleable attributes are sorted.
func JavaSource(namespace string, symbols *Symbols) []byte {
	var b bytes.Buffer
	b.WriteString("// Synthesized by krit from res/ because the module's R jar is missing (#2131). Not AGP output.\n")
	fmt.Fprintf(&b, "package %s;\n\npublic final class R {\n    private R() {}\n", namespace)
	for _, typ := range slices.Sorted(maps.Keys(symbolTypes(symbols))) {
		fmt.Fprintf(&b, "\n    public static final class %s {\n        private %s() {}\n", typ, typ)
		if typ == "styleable" {
			writeStyleables(&b, symbols.Styleables)
		} else {
			for _, name := range slices.Sorted(maps.Keys(symbols.Names[typ])) {
				fmt.Fprintf(&b, "        public static int %s;\n", name)
			}
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n")
	return b.Bytes()
}

func symbolTypes(symbols *Symbols) map[string]bool {
	types := map[string]bool{}
	for typ, names := range symbols.Names {
		if len(names) > 0 {
			types[typ] = true
		}
	}
	if len(symbols.Styleables) > 0 {
		types["styleable"] = true
	}
	return types
}

// writeStyleables declares each styleable's array and its attrs' index fields. Two of them can map
// to one field name (styleable Widget_title and attr title of Widget, or Theme.App and Theme_App);
// each name is declared once, the arrays first and then in sorted order, so the class compiles.
func writeStyleables(b *bytes.Buffer, styleables map[string]map[string]bool) {
	names := slices.Sorted(maps.Keys(styleables))
	arrays := map[string]bool{}
	for _, name := range names {
		arrays[FieldName(name)] = true
	}
	declared := map[string]bool{}
	for _, name := range names {
		field := FieldName(name)
		if declared[field] {
			slog.Debug("rstub: skipped a styleable whose field another styleable declares", "styleable", name, "field", field)
			continue
		}
		declared[field] = true
		fmt.Fprintf(b, "        public static int[] %s;\n", field)
		for _, attr := range slices.Sorted(maps.Keys(styleables[name])) {
			index := field + "_" + FieldName(attr)
			if declared[index] || arrays[index] {
				slog.Debug("rstub: skipped a styleable attr whose field is already declared", "styleable", name, "attr", attr, "field", index)
				continue
			}
			declared[index] = true
			fmt.Fprintf(b, "        public static int %s;\n", index)
		}
	}
}

// Root is the directory stubs are written under: $KRIT_HOME/rstubs, or
// ~/.krit/rstubs.
func Root() (string, error) {
	dir, err := fsutil.UserStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "rstubs"), nil
}

// namespacePattern is a Java package name: dot-separated identifiers.
var namespacePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)

// ValidNamespace reports whether namespace is a Java package name, so it can
// name the stub's package and the directories under its root.
func ValidNamespace(namespace string) bool { return namespacePattern.MatchString(namespace) }

// staleTempAge is how old a leftover temporary directory must be before a
// write pass deletes it; a younger one may belong to a writer still running.
const staleTempAge = time.Hour

// siblingGrace is how long a module's superseded stub root stays on disk after
// a newer one is published: another krit process may still compile against it.
const siblingGrace = time.Hour

// staleModuleAge is how long a module directory may go unused before a write
// pass deletes it, such as one for a removed worktree or project.
const staleModuleAge = 30 * 24 * time.Hour

// ModuleKey names the directory under root that holds one module's stub: the
// SHA-256 of the build root and the Gradle project path.
func ModuleKey(buildRoot, projectPath string) string {
	sum := sha256.Sum256([]byte(buildRoot + "\x00" + projectPath))
	return hex.EncodeToString(sum[:16])
}

// Write stores source as <namespace>/R.java in root/<moduleKey>/<hash>, where
// hash is the SHA-256 of namespace and source, and returns that directory, a
// Java source root. The same stub maps to the same root on every run, which
// keeps FIR caches warm; any change maps to a new one, which changes every
// cache key that hashes source roots. Publishing a root, new or reused, removes
// the module's other roots once they are older than siblingGrace, so each
// module keeps one stub on disk; a reused root is touched first.
func Write(root, moduleKey, namespace string, source []byte) (string, error) {
	if !ValidNamespace(namespace) {
		return "", fmt.Errorf("namespace %q is not a Java package name", namespace)
	}
	if !hexName(moduleKey) {
		return "", fmt.Errorf("module key %q is not a hex digest", moduleKey)
	}
	sum := sha256.Sum256(append([]byte(namespace+"\x00"), source...))
	name := hex.EncodeToString(sum[:16])
	moduleDir := filepath.Join(root, moduleKey)
	dir := filepath.Join(moduleDir, name)
	if _, err := os.Stat(dir); err == nil {
		Touch(dir)
		removeSiblings(root, moduleDir, name, time.Now().Add(-siblingGrace))
		return dir, nil
	}
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, moduleKey+"-"+name+".tmp-")
	if err != nil {
		return "", err
	}
	file := filepath.Join(tmp, filepath.FromSlash(strings.ReplaceAll(namespace, ".", "/")), "R.java")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if err := os.WriteFile(file, source, 0o644); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.RemoveAll(tmp)
		// Another run published the same content first.
		if _, statErr := os.Stat(dir); statErr != nil {
			return "", err
		}
	}
	removeSiblings(root, moduleDir, name, time.Now().Add(-siblingGrace))
	return dir, nil
}

// Touch marks a stub root and its module directory as in use now, so neither
// a sibling cleanup nor SweepModules removes them.
func Touch(dir string) {
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	_ = os.Chtimes(filepath.Dir(dir), now, now)
}

func hexName(name string) bool {
	if name == "" {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

// removeSiblings deletes the module's stub roots other than keep that were
// last modified before before.
func removeSiblings(root, moduleDir, keep string, before time.Time) {
	entries, err := os.ReadDir(moduleDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() == keep {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(before) {
			discard(root, filepath.Join(moduleDir, entry.Name()))
		}
	}
}

var (
	sweptMu sync.Mutex
	// swept holds the roots SweepModules already swept in this process.
	swept = map[string]bool{}
)

// SweepModules deletes the module directories under root that no write pass
// used for 30 days, at most once per root per process. A module directory's
// modification time is that of its newest stub root, since publishing or
// touching a root updates it, so the sweep reads only root's listing.
func SweepModules(root string) {
	sweptMu.Lock()
	done := swept[root]
	swept[root] = true
	sweptMu.Unlock()
	if !done {
		sweepModules(root, time.Now().Add(-staleModuleAge))
	}
}

func sweepModules(root string, before time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !hexName(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(before) {
			discard(root, filepath.Join(root, entry.Name()))
		}
	}
}

// discard removes path so that a concurrent writer never sees it half
// deleted: it is renamed to a temporary name under root first, and a path
// another process already removed is not an error.
func discard(root, path string) {
	trash, err := os.MkdirTemp(root, "discard.tmp-")
	if err != nil {
		return
	}
	target := filepath.Join(trash, "x")
	if err := os.Rename(path, target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(trash)
		return
	}
	_ = os.RemoveAll(trash)
}

// SweepTemp deletes the temporary directories under root that a crashed or
// killed writer left behind, once they are older than an hour.
func SweepTemp(root string) {
	sweepTemp(root, time.Now().Add(-staleTempAge))
}

func sweepTemp(root string, before time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.Contains(entry.Name(), ".tmp-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue
		}
	}
}

// ErrNoNamespace is returned by Namespace when a module declares none.
var ErrNoNamespace = errors.New("no namespace")

// Namespace is the module's R package: `android { namespace }` from its build
// script, else the package attribute of src/main/AndroidManifest.xml (AGP 7 and
// older read it from there).
func Namespace(moduleDir string) (string, error) {
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		cfg, err := android.ParseBuildGradle(filepath.Join(moduleDir, name))
		if err == nil && cfg.Namespace != "" {
			return cfg.Namespace, nil
		}
	}
	for _, manifest := range []string{filepath.Join(moduleDir, "src", "main", "AndroidManifest.xml"), filepath.Join(moduleDir, "AndroidManifest.xml")} {
		if m, err := android.ParseManifest(manifest); err == nil && m.Package != "" {
			return m.Package, nil
		}
	}
	return "", ErrNoNamespace
}

// ResDirs lists the module's resource directories that exist among
// ResDirCandidates.
func ResDirs(moduleDir string, sourceRoots, sourceSets []string) []string {
	return ExistingDirs(ResDirCandidates(moduleDir, sourceRoots, sourceSets))
}

// ResDirCandidates lists where the module's resource directories can be, whether
// or not they exist: the res/ beside each source root under src/<set>/
// (src/main/res, src/debug/res, ...), src/<set>/res for each named source set
// (a variant's build type and flavors), the directories its build script adds
// with res.srcDirs, and the res/ of a flat layout, beside the module's
// AndroidManifest.xml.
func ResDirCandidates(moduleDir string, sourceRoots, sourceSets []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(dir string) {
		dir = filepath.Clean(dir)
		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	add(filepath.Join(moduleDir, "src", "main", "res"))
	for _, root := range sourceRoots {
		set := filepath.Dir(root)
		if filepath.Base(filepath.Dir(set)) == "src" {
			add(filepath.Join(set, "res"))
		}
	}
	for _, set := range sourceSets {
		if set != "" && !strings.ContainsAny(set, `/\.`) {
			add(filepath.Join(moduleDir, "src", set, "res"))
		}
	}
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		script := filepath.Join(moduleDir, name)
		if data, err := os.ReadFile(script); err == nil {
			for _, dir := range android.ResSrcDirsFromBuildScript(script, string(data)) {
				add(dir)
			}
		}
	}
	if !slices.Contains(strings.Split(filepath.ToSlash(moduleDir), "/"), "src") {
		// android.FlatLayoutResDir, without its check that the directory exists.
		add(filepath.Join(moduleDir, "res"))
	}
	return out
}

// ExistingDirs is the directories among dirs that exist, in order.
func ExistingDirs(dirs []string) []string {
	var out []string
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, dir)
		}
	}
	return out
}

// ParseRTxt reads the symbols of an AAR's R.txt, the symbol list AGP ships in every Android
// library archive: one `int <type> <field> <value>` line per resource, and for each styleable an
// `int[] styleable <field> { ... }` line followed by `int styleable <field>_<attr> <index>` lines.
// The names are already field names (Theme_App, android_text). A styleable attr's index field is
// given to the longest styleable whose field it extends, so the rendered class declares the same
// fields. Lines of another shape are skipped.
func ParseRTxt(data []byte) *Symbols {
	out := NewSymbols()
	var indexes []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		kind, typ, name := fields[0], fields[1], fields[2]
		switch {
		case kind == "int[]" && typ == "styleable":
			out.addStyleable(name, nil)
		case kind == "int" && typ == "styleable":
			indexes = append(indexes, name)
		case kind == "int" && javaIdentifier(typ):
			out.add(typ, name)
		}
	}
	for _, index := range indexes {
		field := index
		owner := ""
		for styleable := range out.Styleables {
			if len(styleable) > len(owner) && len(field) > len(styleable)+1 && strings.HasPrefix(field, styleable+"_") {
				owner = styleable
			}
		}
		if owner == "" {
			slog.Debug("rstub: skipped an R.txt styleable index with no styleable", "field", field)
			continue
		}
		out.addStyleable(owner, []string{field[len(owner)+1:]})
	}
	return out
}
