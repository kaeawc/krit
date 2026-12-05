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
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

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
	if s.Names[typ] == nil {
		s.Names[typ] = map[string]bool{}
	}
	s.Names[typ][FieldName(name)] = true
}

func (s *Symbols) addStyleable(name string, attrs []string) {
	if name == "" {
		return
	}
	set := s.Styleables[name]
	if set == nil {
		set = map[string]bool{}
		s.Styleables[name] = set
	}
	for _, attr := range attrs {
		if attr != "" {
			set[attr] = true
		}
	}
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
)

type memoEntry struct {
	listing string
	symbols *Symbols
}

// Collect returns the resources declared under the res directories. A
// directory that does not exist declares nothing; a file that cannot be
// read or parsed is skipped, and its resources stay unresolved as they would
// without a stub.
func Collect(resDirs []string) *Symbols {
	symbols, _ := Scan(resDirs)
	return symbols
}

// Scan is Collect plus a fingerprint of the directories' file listing (names,
// sizes and modification times, and the contents of the XML files it parses).
// The fingerprint changes whenever a resource file is added, removed or edited,
// and Scan parses only directories whose listing changed since the last call.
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
	// data holds the contents of an XML file the symbols are parsed from; nil for others.
	type file struct {
		typ, name string
		data      []byte
	}
	var files []file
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
			f := file{typ: typ, name: child.Name()}
			fmt.Fprintf(&key, "\x00%s/%s\x00%d\x00%d", entry.Name(), child.Name(), info.Size(), info.ModTime().UnixNano())
			if parsed(typ, child.Name()) {
				// Size and time miss an edit that keeps both, so the key holds the contents' hash.
				data, err := os.ReadFile(filepath.Join(dir, child.Name()))
				if err != nil {
					continue
				}
				sum := sha256.Sum256(data)
				fmt.Fprintf(&key, "\x00%x", sum[:16])
				f.data = data
			}
			files = append(files, f)
		}
	}
	listing := key.String()
	memoMu.Lock()
	cached, ok := memo[resDir]
	memoMu.Unlock()
	if ok && cached.listing == listing {
		return cached.symbols, listing
	}
	out := NewSymbols()
	for _, f := range files {
		switch f.typ {
		case "values":
			if f.data != nil {
				collectValues(f.data, out)
			}
		default:
			name, _, _ := strings.Cut(f.name, ".")
			out.add(f.typ, name)
			// Layouts, menus, navigation graphs and other XML resources declare ids with @+id/.
			if f.data != nil {
				collectIDs(f.data, out)
			}
		}
	}
	memoMu.Lock()
	memo[resDir] = memoEntry{listing: listing, symbols: out}
	memoMu.Unlock()
	return out, listing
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

func writeStyleables(b *bytes.Buffer, styleables map[string]map[string]bool) {
	for _, name := range slices.Sorted(maps.Keys(styleables)) {
		field := FieldName(name)
		fmt.Fprintf(b, "        public static int[] %s;\n", field)
		for _, attr := range slices.Sorted(maps.Keys(styleables[name])) {
			fmt.Fprintf(b, "        public static int %s_%s;\n", field, FieldName(attr))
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
func ResDirs(moduleDir string, sourceRoots []string) []string {
	return ExistingDirs(ResDirCandidates(moduleDir, sourceRoots))
}

// ResDirCandidates lists where the module's resource directories can be, whether
// or not they exist: the res/ beside each source root under src/<set>/
// (src/main/res, src/debug/res, ...), the directories its build script adds with
// res.srcDirs, and the res/ of a flat layout, beside the module's
// AndroidManifest.xml.
func ResDirCandidates(moduleDir string, sourceRoots []string) []string {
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
