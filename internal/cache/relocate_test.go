package cache

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// relocationTempDir is a temp dir whose path holds no rule path marker:
// t.TempDir() is named after the test, and "test" is one.
func relocationTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "krit-reloc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if rootAffectsRuleVerdicts(dir) {
		t.Skipf("temp dir %s contains a rule path marker", dir)
	}
	return dir
}

// seedRelocationRepo writes a two-file repository at root and an analysis
// cache for it under root/.krit/cache, as a scan there would leave it.
func seedRelocationRepo(t *testing.T, root string) (cachePath string, files []string) {
	t.Helper()
	return seedRelocationRepoMarked(t, root, true)
}

// seedRelocationRepoMarked is seedRelocationRepo with the project marker
// (settings.gradle.kts) optional.
func seedRelocationRepoMarked(t *testing.T, root string, marked bool) (cachePath string, files []string) {
	t.Helper()
	if marked {
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("rootProject.name = \"repo\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range map[string]string{"app/src/A.kt": "class A\n", "app/src/B.kt": "class B\n"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	c := &Cache{RuleHash: "rh", ScanPaths: []string{root}, Files: map[string]FileEntry{}}
	for _, p := range files {
		cols := scanner.CollectFindings([]scanner.Finding{{File: p, Line: 1, Col: 1, Rule: "R", RuleSet: "s", Severity: "warning", Message: "m"}})
		c.UpdateEntryColumns(p, &cols)
	}
	cachePath = FilePath(DefaultDir(root), []string{root})
	if err := c.Save(cachePath); err != nil {
		t.Fatal(err)
	}
	return cachePath, files
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// #1662: a .krit/cache restored into a checkout at another absolute path
// (another CI agent's workspace) hits for unchanged files, and its findings
// name the new checkout.
func TestAnalysisCacheHitsAfterRelocatingCheckout(t *testing.T) {
	base := relocationTempDir(t)
	rootA, rootB := filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "agent-2", "repo")
	cacheA, _ := seedRelocationRepo(t, rootA)
	_, filesB := seedRelocationRepo(t, rootB) // the same checkout at B ...
	cacheB := FilePath(DefaultDir(rootB), []string{rootB})
	if filepath.Base(cacheA) != filepath.Base(cacheB) {
		t.Fatalf("cache file names differ across roots: %s vs %s", filepath.Base(cacheA), filepath.Base(cacheB))
	}
	copyFile(t, cacheA, cacheB) // ... with agent 1's cache restored

	c := Load(cacheB)
	res := c.CheckFiles(filesB, "rh", rootB)
	if res.TotalCached != len(filesB) {
		t.Fatalf("relocated cache served %d of %d files", res.TotalCached, len(filesB))
	}
	for _, f := range res.CachedColumns.Findings() {
		if !strings.HasPrefix(f.File, rootB) {
			t.Fatalf("a cached finding names %s, not the new checkout", f.File)
		}
	}
}

// Rules apply path heuristics to absolute paths, so a cache must not follow
// a checkout into (or out of) a root where one could match.
func TestAnalysisCacheDiscardedWhenMovedUnderAHeuristicRoot(t *testing.T) {
	base := relocationTempDir(t)
	rootA, rootB := filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "samples", "repo")
	cacheA, _ := seedRelocationRepo(t, rootA)
	seedRelocationRepo(t, rootB) // the same checkout under samples/
	cacheB := FilePath(DefaultDir(rootB), []string{rootB})
	copyFile(t, cacheA, cacheB)
	if c := Load(cacheB); len(c.Files) != 0 {
		t.Fatalf("a cache moved under samples/ kept %d entries", len(c.Files))
	}
}

// Without a project marker, rules read absolute paths (the root is only the
// scanned directory), so the cache keeps absolute paths and a moved copy
// misses instead of serving verdicts computed at the old path.
func TestAnalysisCacheNotRelocatedWithoutProjectMarker(t *testing.T) {
	base := relocationTempDir(t)
	rootA, rootB := filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "agent-2", "repo")
	cacheA, _ := seedRelocationRepoMarked(t, rootA, false)
	_, filesB := seedRelocationRepoMarked(t, rootB, false)
	cacheB := FilePath(DefaultDir(rootB), []string{rootB})
	copyFile(t, cacheA, cacheB)
	if res := Load(cacheB).CheckFiles(filesB, "rh", rootB); res.TotalCached != 0 {
		t.Fatalf("an unmarked checkout's cache served %d files after a move", res.TotalCached)
	}
}

// A cache written before the project was marked holds verdicts computed on
// absolute paths; once a marker makes rules read root-relative paths, it is
// discarded rather than served (#1834). Without a marker it keeps hitting.
func TestAnalysisCacheDiscardedWhenRootBecomesMarked(t *testing.T) {
	root := filepath.Join(relocationTempDir(t), "repo")
	cachePath, files := seedRelocationRepoMarked(t, root, false)
	if res := Load(cachePath).CheckFiles(files, "rh", root); res.TotalCached != len(files) {
		t.Fatalf("unmarked cache served %d of %d files at its own unmarked root", res.TotalCached, len(files))
	}

	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("rootProject.name = \"repo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if marked := FilePath(DefaultDir(root), []string{root}); marked != cachePath {
		copyFile(t, cachePath, marked) // the same file under whatever name the marked root uses
		cachePath = marked
	}
	if c := Load(cachePath); len(c.Files) != 0 {
		t.Fatalf("a cache written before the root was marked kept %d entries", len(c.Files))
	}
}

// A cache outside the repository's default directory (--cache-dir) keeps
// absolute paths, as before.
func TestAnalysisCacheElsewhereKeepsAbsolutePaths(t *testing.T) {
	if got := relocationRoot(filepath.Join(t.TempDir(), "custom", "krit.cache")); got != "" {
		t.Fatalf("relocationRoot of a --cache-dir file = %q, want \"\"", got)
	}
}

// Every path segment a built-in rule tests a file path for must hit
// rulePathMarkers, so a root holding it is never relocated. Adding a rule
// with a new path heuristic fails here: add a marker that covers it.
func TestRulePathMarkersCoverRules(t *testing.T) {
	pathLine := regexp.MustCompile(`(?i)path|\.File\b|filename`)
	literal := regexp.MustCompile(`"([-/a-zA-Z0-9_.]{2,40})"`)
	marker := regexp.MustCompile(`^(/|-)?[-a-z0-9_.]+(/[-a-z0-9_.]+)*/?$`)
	checked := 0
	// The rules, plus the shared path classifiers they call.
	shared := map[string]bool{
		filepath.Join("..", "scanner", "testpath.go"):      true,
		filepath.Join("..", "fileignore", "docsample.go"):  true,
		filepath.Join("..", "fileignore", "fileignore.go"): true,
	}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		if !shared[p] && !strings.HasPrefix(p, filepath.Join("..", "rules")+string(filepath.Separator)) {
			return nil
		}
		if p == filepath.Join("..", "rules", "api", "docs.go") { // builds docs URLs, not path heuristics
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if !pathLine.MatchString(line) {
				continue
			}
			// A heuristic reading the project-relative path (projectPath,
			// held in a variable named inProject) cannot see the root's
			// folders, so its segments need no marker.
			if strings.Contains(line, "projectPath(") || strings.Contains(line, "inProject") {
				continue
			}
			// LastIndex finds the innermost segment (res/<folder>/ of a
			// resource file), which the folders above the root cannot supply;
			// len("...") is the offset arithmetic that follows it.
			if strings.Contains(line, "LastIndex(") || strings.Contains(line, "len(\"") {
				continue
			}
			for _, m := range literal.FindAllStringSubmatch(line, -1) {
				lit := strings.ToLower(m[1])
				// An unanchored literal counts only as a folder-name suffix
				// ("Main/" matches jvmMain/); "path/filepath" is an import.
				if !strings.HasPrefix(lit, "/") && !strings.HasPrefix(lit, "-") && !strings.HasSuffix(lit, "/") {
					continue
				}
				// A marker names a directory; a file name (".xml", ".kt") is
				// matched against the end of a path, never a root.
				if !marker.MatchString(lit) || strings.Count(lit, "/") < 1 || filepath.Ext(strings.TrimSuffix(lit, "/")) != "" && !strings.HasSuffix(lit, "/") {
					continue
				}
				if lit == "/" || lit == "//" || lit == "./" {
					continue
				}
				checked++
				probe := "/x/" + strings.Trim(lit, "/") + "/y"
				if !strings.HasPrefix(lit, "/") && !strings.HasPrefix(lit, "-") {
					probe = "/x/prefix" + strings.Trim(lit, "/") + "/y" // a suffix of a folder name
				}
				if !rootAffectsRuleVerdicts(probe) {
					t.Errorf("%s: path heuristic segment %q matches no rulePathMarkers entry", p, m[1])
				}
			}
		}
		return sc.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("found no path heuristic segments: the scan no longer recognizes the rules' heuristics")
	}
}

// A rule's path heuristic must read projectPath(ctx, file.Path), never the
// raw file.Path: the raw path holds the folders above the project root, so
// a checkout under /work/debug/ or /work/test/ would change the verdict,
// and a relocated cache entry would disagree with a fresh scan (#1814).
// The scan flags every call in internal/rules that passes a raw source or
// manifest path (file.Path, ctx.File.Path, m.Path, or a local holding one
// of them after filepath.ToSlash, strings.ToLower, ...) to a path
// heuristic: scanner.IsTestFile, a strings.Contains-style test against a
// folder literal, or a rules function whose body runs either on a string
// parameter.
func TestRulePathHeuristicsReadProjectPath(t *testing.T) {
	for _, f := range rawPathHeuristicFindings(t, filepath.Join("..", "rules"), true) {
		t.Error(f)
	}
}

// Each fixture under testdata/pathguard holds one raw-path pattern the scan
// must catch, and clean holds the root-relative and opted-out forms it must
// leave alone (#2242).
func TestRawPathHeuristicScanCatchesEachPattern(t *testing.T) {
	cases := map[string]int{
		"regexp":     2, // generatedDirRe.MatchString(file.Path), regexp.MatchString(`/build/`, file.Path)
		"split":      1, // strings.Split(file.Path, "/") then parts[i-1] == "src"
		"basedir":    1, // filepath.Base(filepath.Dir(file.Path)) == "values"
		"locallit":   1, // marker := "/fixtures/"; strings.Contains(file.Path, marker)
		"unanchored": 1, // strings.Contains(path, "sample")
		"srcpath":    1, // src.Path
		"separator":  1, // string(filepath.Separator) + "mocks" + ...
		"shadow":     1, // p := file.Path; { var p = "" }; strings.Contains(p, "/test/")
		"clean":      0,
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			got := rawPathHeuristicFindings(t, filepath.Join("testdata", "pathguard", name), false)
			if len(got) != want {
				t.Errorf("got %d findings, want %d:\n%s", len(got), want, strings.Join(got, "\n"))
			}
		})
	}
}

// rawPathHeuristicFindings runs the raw-path scan over the Go sources under
// root and returns one message per call that reads a raw path. requireHelpers
// fails the test when the scan finds no heuristic helper, which only the
// real rules are sure to hold.
func rawPathHeuristicFindings(t *testing.T, root string, requireHelpers bool) []string {
	t.Helper()
	var findings []string
	fset := token.NewFileSet()
	type parsed struct {
		dir  string
		file *ast.File
	}
	var files []parsed
	consts := map[string]string{}  // package-level string constants, by package dir + "." + name
	regexps := map[string]string{} // package-level compiled patterns, by package dir + "." + name
	optOuts := map[string]bool{}   // file:line of each rawPathOptOut comment
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); p != root && name == "testdata" || name == "ruletest" {
				return filepath.SkipDir
			}
			return nil
		}
		// Fixtures are named .go.txt so that tools loading ./... (gosec, go vet) skip them.
		if !strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".go.txt") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		dir := filepath.Dir(p)
		files = append(files, parsed{dir, f})
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if reason, ok := strings.CutPrefix(c.Text, "// "+rawPathOptOut); ok && strings.TrimSpace(reason) != "" {
					pos := fset.Position(c.Pos())
					optOuts[fmt.Sprintf("%s:%d", pos.Filename, pos.Line)] = true
				}
			}
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST && gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if s, ok := stringLiteral(vs.Values[i]); ok && gd.Tok == token.CONST {
						consts[dir+"."+name.Name] = s
					}
					if s, ok := compiledPattern(vs.Values[i]); ok {
						regexps[dir+"."+name.Name] = s
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("found no Go sources under %s", root)
	}

	// scope holds what a function body's locals carry: a raw path (vals),
	// a raw path's directory (dirs), one folder name (segs), or a string
	// constant (lits).
	type scope struct {
		vals, dirs, segs map[string]bool
		lits             map[string]string
	}
	newScope := func(vals map[string]bool) *scope {
		return &scope{vals: vals, dirs: map[string]bool{}, segs: map[string]bool{}, lits: map[string]string{}}
	}
	// stringValue evaluates e when it is a string built from literals,
	// constants, locals holding one, and filepath.Separator.
	var stringValue func(dir string, e ast.Expr, sc *scope) (string, bool)
	stringValue = func(dir string, e ast.Expr, sc *scope) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			return stringLiteral(v)
		case *ast.ParenExpr:
			return stringValue(dir, v.X, sc)
		case *ast.Ident:
			if s, ok := sc.lits[v.Name]; ok {
				return s, true
			}
			s, ok := consts[dir+"."+v.Name]
			return s, ok
		case *ast.SelectorExpr: // filepath.Separator, os.PathSeparator
			if v.Sel.Name == "Separator" || v.Sel.Name == "PathSeparator" {
				return "/", true
			}
		case *ast.BinaryExpr:
			if v.Op == token.ADD {
				x, okX := stringValue(dir, v.X, sc)
				y, okY := stringValue(dir, v.Y, sc)
				return x + y, okX && okY
			}
		case *ast.CallExpr:
			name := callName(v)
			if (name == "string" || name == "filepath.FromSlash" || name == "filepath.ToSlash") && len(v.Args) == 1 {
				return stringValue(dir, v.Args[0], sc)
			}
		}
		return "", false
	}
	// folderLiteral reports whether e is a string naming a folder
	// ("/debug/", "-test", "/src/test/", "/spotless/"), not a file name,
	// an extension or a bare separator. bare also accepts an unanchored
	// word ("sample"), which a substring test finds in any folder name.
	folderLiteral := func(dir string, e ast.Expr, sc *scope, bare bool) bool {
		s, ok := stringValue(dir, e, sc)
		if !ok {
			return false
		}
		lit := strings.ToLower(s)
		if strings.Trim(lit, "/.") == "" {
			return false
		}
		if !strings.HasPrefix(lit, "/") && !strings.HasPrefix(lit, "-") && !strings.HasSuffix(lit, "/") {
			return bare && folderName(lit)
		}
		// A file name or extension is matched against a path's end.
		return strings.HasSuffix(lit, "/") || strings.HasPrefix(lit, "/.") || filepath.Ext(lit) == ""
	}
	methodName := func(call *ast.CallExpr) string {
		if fn, ok := call.Fun.(*ast.SelectorExpr); ok {
			return fn.Sel.Name
		}
		return ""
	}
	stringsTests := map[string]bool{
		"strings.Contains": true, "strings.HasPrefix": true, "strings.HasSuffix": true,
		"strings.Index": true, "strings.LastIndex": true, "strings.Count": true,
	}
	// Substring tests find an unanchored word anywhere in the path.
	substringTests := map[string]bool{"strings.Contains": true, "strings.Index": true, "strings.Count": true}
	regexpMatches := map[string]bool{
		"MatchString": true, "FindString": true, "FindStringIndex": true, "FindStringSubmatch": true,
		"FindStringSubmatchIndex": true, "FindAllString": true, "FindAllStringIndex": true, "FindAllStringSubmatch": true,
	}
	// Wrappers keep their argument's folders.
	wrappers := map[string]bool{
		"filepath.ToSlash": true, "filepath.FromSlash": true, "filepath.Clean": true, "filepath.Dir": true,
		"filepath.Abs": true, "strings.ToLower": true, "strings.ReplaceAll": true, "strings.TrimPrefix": true,
		"path.Clean": true, "path.Dir": true, "scanner.LowerPath": true, "scanner.LowerSlashPath": true,
		"strings.Split": true, "strings.Fields": true, "strings.Join": true,
	}
	dirCalls := map[string]bool{"filepath.Dir": true, "path.Dir": true}
	external := map[string]bool{
		"scanner.IsTestFile": true, "fileignore.DocSamplePath": true, "fileignore.TestDataPath": true,
		"fileignore.DefaultPrunedWithinRepo": true,
	}
	// funcs and methods hold the rules functions that test folder names
	// on a string parameter, by package dir + "." + name, with the indexes
	// of those parameters.
	funcs, methods := map[string]map[int]bool{}, map[string]map[int]bool{}
	// pathPattern reports whether a regular expression can match a folder
	// name: it holds a separator, or it could not be read.
	pathPattern := func(dir string, call *ast.CallExpr, sc *scope) bool {
		if callName(call) == "regexp.MatchString" {
			if len(call.Args) == 0 {
				return false
			}
			s, ok := stringValue(dir, call.Args[0], sc)
			return !ok || strings.Contains(s, "/")
		}
		fn := call.Fun.(*ast.SelectorExpr)
		recv, ok := fn.X.(*ast.Ident)
		if !ok {
			return true
		}
		s, ok := regexps[dir+"."+recv.Name]
		return !ok || strings.Contains(s, "/")
	}
	// heuristicParams returns the argument indexes of a call to a rules
	// helper that test folder names, or nil.
	heuristicParams := func(dir string, call *ast.CallExpr) map[int]bool {
		if idx := funcs[dir+"."+callName(call)]; idx != nil {
			return idx
		}
		if _, ok := call.Fun.(*ast.SelectorExpr); ok {
			return methods[dir+"."+methodName(call)]
		}
		return nil
	}
	isHeuristicCall := func(dir string, call *ast.CallExpr, sc *scope) bool {
		name := callName(call)
		if external[name] {
			return true
		}
		if stringsTests[name] {
			for _, a := range call.Args {
				if folderLiteral(dir, a, sc, substringTests[name]) {
					return true
				}
			}
		}
		if name == "regexp.MatchString" || regexpMatches[methodName(call)] && !strings.HasPrefix(name, "strings.") {
			return pathPattern(dir, call, sc)
		}
		return false
	}
	// carries reports whether e holds a value of sc, or one isSource
	// accepts, possibly lowered, slash-converted, split or trimmed.
	// filepath.Base of a raw path is the file's own name, which the
	// folders above the root cannot change, so Base carries only a
	// directory (filepath.Base(filepath.Dir(file.Path))).
	var carries, carriesDir func(e ast.Expr, sc *scope, isSource func(ast.Expr) bool) bool
	carries = func(e ast.Expr, sc *scope, isSource func(ast.Expr) bool) bool {
		if isSource(e) {
			return true
		}
		switch v := e.(type) {
		case *ast.ParenExpr:
			return carries(v.X, sc, isSource)
		case *ast.Ident:
			return sc.vals[v.Name]
		case *ast.BinaryExpr: // "/" + path
			return v.Op == token.ADD && (carries(v.X, sc, isSource) || carries(v.Y, sc, isSource))
		case *ast.IndexExpr: // segments[i]
			return carries(v.X, sc, isSource)
		case *ast.SliceExpr: // path[idx+5:]
			return carries(v.X, sc, isSource)
		case *ast.CallExpr:
			name := callName(v)
			if wrappers[name] && len(v.Args) > 0 {
				return carries(v.Args[0], sc, isSource)
			}
			if (name == "filepath.Base" || name == "path.Base") && len(v.Args) > 0 {
				return carriesDir(v.Args[0], sc, isSource)
			}
		}
		return false
	}
	// carriesDir reports whether e holds the directory of a value carries accepts.
	carriesDir = func(e ast.Expr, sc *scope, isSource func(ast.Expr) bool) bool {
		switch v := e.(type) {
		case *ast.ParenExpr:
			return carriesDir(v.X, sc, isSource)
		case *ast.Ident:
			return sc.dirs[v.Name]
		case *ast.CallExpr:
			name := callName(v)
			if dirCalls[name] && len(v.Args) > 0 {
				return carries(v.Args[0], sc, isSource)
			}
			if wrappers[name] && len(v.Args) > 0 {
				return carriesDir(v.Args[0], sc, isSource)
			}
		}
		return false
	}
	// heuristicArgs calls report for every argument of a heuristic call in
	// body, and every operand compared with a folder name, that carries a
	// value of sc (updated through assignments) or one isSource accepts.
	heuristicArgs := func(dir string, body *ast.BlockStmt, sc *scope, isSource func(ast.Expr) bool, report func(what ast.Expr, testFile bool, arg ast.Expr)) {
		// segment reports whether e is one folder name: an element of a
		// split path, a filepath.Base, or a local holding one, possibly lowered.
		var segment func(e ast.Expr, sc *scope) bool
		segment = func(e ast.Expr, sc *scope) bool {
			switch v := e.(type) {
			case *ast.ParenExpr:
				return segment(v.X, sc)
			case *ast.IndexExpr:
				return true
			case *ast.Ident:
				return sc.segs[v.Name]
			case *ast.CallExpr:
				name := callName(v)
				if name == "filepath.Base" || name == "path.Base" {
					return true
				}
				return wrappers[name] && name != "strings.Split" && name != "strings.Fields" && len(v.Args) > 0 && segment(v.Args[0], sc)
			}
			return false
		}
		assign := func(name string, rhs ast.Expr) {
			sc.vals[name] = carries(rhs, sc, isSource)
			sc.dirs[name] = carriesDir(rhs, sc, isSource)
			sc.segs[name] = segment(rhs, sc)
			delete(sc.lits, name)
			if s, ok := stringValue(dir, rhs, sc); ok {
				sc.lits[name] = s
			}
			// markers := []string{"/test/", ...} holds the first folder name.
			if cl, ok := rhs.(*ast.CompositeLit); ok {
				for _, elt := range cl.Elts {
					if folderLiteral(dir, elt, sc, true) {
						sc.lits[name], _ = stringValue(dir, elt, sc)
						break
					}
				}
			}
		}
		// compared reports a path segment compared with a folder name
		// (parts[i] == "src").
		compared := func(what, x, y ast.Expr) {
			for _, pair := range [][2]ast.Expr{{x, y}, {y, x}} {
				if s, ok := stringValue(dir, pair[1], sc); ok && folderName(strings.Trim(strings.ToLower(s), "/")) && segment(pair[0], sc) && carries(pair[0], sc, isSource) {
					report(what, false, pair[0])
				}
			}
		}
		// binding is a local's state before a nested scope declared a name
		// that shadows it; frames restore it when the scope ends, so an
		// inner `p := ""` or `marker := "/fixtures/"` does not leak out.
		type binding struct {
			val, dir, seg, hasLit bool
			lit                   string
		}
		type frame struct {
			node  ast.Node
			saved map[string]binding
		}
		var nodes []ast.Node
		var frames []*frame
		declare := func(name string) {
			if len(frames) == 0 {
				return
			}
			top := frames[len(frames)-1]
			if _, ok := top.saved[name]; ok {
				return
			}
			lit, hasLit := sc.lits[name]
			top.saved[name] = binding{val: sc.vals[name], dir: sc.dirs[name], seg: sc.segs[name], lit: lit, hasLit: hasLit}
		}
		ast.Inspect(body, func(n ast.Node) bool {
			if n == nil {
				ended := nodes[len(nodes)-1]
				nodes = nodes[:len(nodes)-1]
				if len(frames) > 0 && frames[len(frames)-1].node == ended {
					for name, b := range frames[len(frames)-1].saved {
						sc.vals[name], sc.dirs[name], sc.segs[name] = b.val, b.dir, b.seg
						if b.hasLit {
							sc.lits[name] = b.lit
						} else {
							delete(sc.lits, name)
						}
					}
					frames = frames[:len(frames)-1]
				}
				return true
			}
			nodes = append(nodes, n)
			switch n.(type) {
			case *ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.CaseClause, *ast.FuncLit:
				if n != body {
					frames = append(frames, &frame{node: n, saved: map[string]binding{}})
				}
			}
			switch v := n.(type) {
			case *ast.RangeStmt: // for _, seg := range segments
				if id, ok := v.Value.(*ast.Ident); ok {
					if v.Tok == token.DEFINE {
						declare(id.Name)
					}
					assign(id.Name, &ast.IndexExpr{X: v.X})
					if x, ok := v.X.(*ast.Ident); ok {
						if s, ok := sc.lits[x.Name]; ok {
							sc.lits[id.Name] = s
						}
					}
				}
			case *ast.AssignStmt:
				if len(v.Rhs) == len(v.Lhs) {
					for i, lhs := range v.Lhs {
						if id, ok := lhs.(*ast.Ident); ok {
							if v.Tok == token.DEFINE {
								declare(id.Name)
							}
							assign(id.Name, v.Rhs[i])
						}
					}
				}
			case *ast.ValueSpec: // var marker = "/test/" or const marker = ...
				for i, id := range v.Names {
					declare(id.Name)
					if i < len(v.Values) {
						assign(id.Name, v.Values[i])
					} else {
						assign(id.Name, &ast.BasicLit{Kind: token.STRING, Value: `""`})
					}
				}
			case *ast.BinaryExpr:
				if v.Op == token.EQL || v.Op == token.NEQ {
					compared(v, v.X, v.Y)
				}
			case *ast.SwitchStmt: // switch parts[i] { case "src": }
				if v.Tag != nil {
					for _, stmt := range v.Body.List {
						for _, e := range stmt.(*ast.CaseClause).List {
							compared(v.Tag, v.Tag, e)
						}
					}
				}
			case *ast.CallExpr:
				params := heuristicParams(dir, v)
				if params != nil || isHeuristicCall(dir, v, sc) {
					for i, a := range v.Args {
						if (params == nil || params[i]) && carries(a, sc, isSource) {
							report(v.Fun, callName(v) == "scanner.IsTestFile", a)
						}
					}
				}
			}
			return true
		})
	}
	noSource := func(ast.Expr) bool { return false }

	// A function that runs a heuristic on one of its string parameters is
	// one; repeat until no more are found (printlnNonProductionPath calls
	// scanner.IsTestFile on its path).
	for changed := true; changed; {
		changed = false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				params := stringParams(fd)
				if len(params) == 0 {
					continue
				}
				set := funcs
				if fd.Recv != nil {
					set = methods
				}
				key := pf.dir + "." + fd.Name.Name
				for name, idx := range params {
					if set[key][idx] {
						continue
					}
					heuristicArgs(pf.dir, fd.Body, newScope(map[string]bool{name: true}), noSource, func(_ ast.Expr, _ bool, arg ast.Expr) {
						if optedOut(fset, optOuts, arg) || set[key][idx] {
							return
						}
						if set[key] == nil {
							set[key] = map[int]bool{}
						}
						set[key][idx] = true
						changed = true
					})
				}
			}
		}
	}
	if requireHelpers && len(funcs) == 0 {
		t.Fatal("found no path heuristic helpers: the scan no longer recognizes them")
	}

	// rawPath reports whether e is a source or manifest path as the
	// dispatcher holds it: absolute, folders above the root included.
	rawPath := func(e ast.Expr) bool {
		v, ok := e.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		owner := ""
		switch x := v.X.(type) {
		case *ast.Ident:
			owner = x.Name
		case *ast.SelectorExpr:
			owner = x.Sel.Name
		}
		owner = strings.ToLower(owner)
		switch v.Sel.Name {
		case "Path": // file.Path, ctx.File.Path, cls.file.Path, m.Path, src.Path
			return strings.HasSuffix(owner, "file") || owner == "f" || owner == "m" || strings.HasSuffix(owner, "manifest") ||
				owner == "src" || owner == "source"
		case "File": // an index symbol's or finding's path (sym.File); ctx.File is the parsed file
			return owner != "ctx"
		}
		return false
	}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			heuristicArgs(pf.dir, fd.Body, newScope(map[string]bool{}), rawPath, func(what ast.Expr, testFile bool, arg ast.Expr) {
				if optedOut(fset, optOuts, arg) {
					return
				}
				fix := "pass projectPath(ctx, file.Path) instead"
				if testFile {
					// isProjectTestFile also keeps configured absolute markers matching.
					fix = "call isProjectTestFile(ctx, file.Path) instead"
				}
				findings = append(findings, fmt.Sprintf("%s: %s reads folder names from the raw path %s, which holds the folders above the project root; %s, threading ctx into the helper if it lacks one, or mark a deliberate absolute-path read with a // %s<reason> comment",
					fset.Position(arg.Pos()), exprString(fset, what), exprString(fset, arg), fix, rawPathOptOut))
			})
		}
	}
	return findings
}

// rawPathOptOut starts a comment, on the line of a path heuristic or the
// line above it, that keeps the raw-path scan from flagging it; the reason
// after it must say why the absolute path is needed.
const rawPathOptOut = "rawpath-ok: "

// optedOut reports whether arg sits on, or right below, a rawPathOptOut comment.
func optedOut(fset *token.FileSet, optOuts map[string]bool, arg ast.Expr) bool {
	pos := fset.Position(arg.Pos())
	return optOuts[fmt.Sprintf("%s:%d", pos.Filename, pos.Line)] || optOuts[fmt.Sprintf("%s:%d", pos.Filename, pos.Line-1)]
}

// callName returns a call's function as written: "f", "pkg.F" or "x.M".
func callName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok {
			return x.Name + "." + fn.Sel.Name
		}
	}
	return ""
}

// stringLiteral returns the value of a string literal.
func stringLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// compiledPattern returns the pattern of regexp.MustCompile("..."),
// regexp.Compile or lazyre.New.
func compiledPattern(e ast.Expr) (string, bool) {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return "", false
	}
	switch callName(call) {
	case "regexp.MustCompile", "regexp.Compile", "lazyre.New", "lazyre.MustCompile":
		return stringLiteral(call.Args[0])
	}
	return "", false
}

// folderName reports whether s, lower-cased, could name a folder: it holds
// a letter and has no file extension.
func folderName(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || filepath.Ext(s) != "" {
		return false
	}
	return strings.ContainsFunc(s, func(r rune) bool { return r >= 'a' && r <= 'z' })
}

// stringParams returns the indexes of fd's string parameters, by name.
func stringParams(fd *ast.FuncDecl) map[string]int {
	params := map[string]int{}
	idx := 0
	for _, field := range fd.Type.Params.List {
		id, ok := field.Type.(*ast.Ident)
		for _, name := range field.Names {
			if ok && id.Name == "string" {
				params[name.Name] = idx
			}
			idx++
		}
		if len(field.Names) == 0 {
			idx++
		}
	}
	return params
}

func exprString(fset *token.FileSet, e ast.Expr) string {
	var b strings.Builder
	if err := printer.Fprint(&b, fset, e); err != nil {
		return "?"
	}
	return b.String()
}

// Common CI workspace roots must stay relocatable.
func TestCommonCIRootsAreRelocatable(t *testing.T) {
	for _, root := range []string{
		"/home/runner/work/app/app", "/builds/group/app", "/workspaces/app",
		"/var/lib/jenkins/workspace/app", "/Users/runner/work/app/app", `C:\a\app\app`,
	} {
		if rootAffectsRuleVerdicts(root) {
			t.Errorf("%s is treated as a heuristic root", root)
		}
	}
}

// A path under the root is stored repository-relative with forward slashes
// and re-rooted on load; any other path is stored exactly as given, so an
// outside-root Windows path keeps its separators and still hits (#1806).
func TestRelocatePathRoundTrip(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "ci1", "app")
	inside := filepath.Join(root, "sub", "Foo.kt")
	if got := relocatePath(root, inside); got != "sub/Foo.kt" {
		t.Fatalf("relocatePath(inside) = %q, want sub/Foo.kt", got)
	}
	moved := filepath.Join(string(filepath.Separator), "ci2", "app@2")
	if got := rerootPath(moved, relocatePath(root, inside)); got != filepath.Join(moved, "sub", "Foo.kt") {
		t.Fatalf("re-rooted inside path = %q", got)
	}
	for _, outside := range []string{
		filepath.Join(string(filepath.Separator), "elsewhere", "lib", "Bar.kt"),
		root + "-sibling" + string(filepath.Separator) + "Baz.kt",
		filepath.Join("relative", "Qux.kt"),
	} {
		if got := relocatePath(root, outside); got != outside {
			t.Errorf("relocatePath(%q) = %q, want it unchanged", outside, got)
		}
		if got := rerootPath(moved, relocatePath(root, outside)); filepath.IsAbs(outside) && got != outside {
			t.Errorf("round trip of %q = %q, want it unchanged", outside, got)
		}
	}
}

// The cache file a build wrote under the absolute-path name is removed once
// the repository-relative name takes over, instead of lingering forever.
func TestResolveCacheDirRemovesLegacyCacheFile(t *testing.T) {
	root := relocationTempDir(t)
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("rootProject.name = \"repo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := DefaultDir(root)
	legacy := legacyFilePath(dir, []string{root})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, current := ResolveCacheDir("", []string{root})
	if current == legacy {
		t.Skip("legacy and relocatable names coincide for this path")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy cache file %s still exists (stat err %v)", legacy, err)
	}
}
