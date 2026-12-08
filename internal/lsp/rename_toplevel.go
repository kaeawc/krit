package lsp

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
)

// topLevelRenameTarget resolves a rename at pos to the top-level declaration
// the oracle recorded for the name under the cursor: the declaration itself,
// or the overload a call or callable reference there resolved to. It returns
// false when the oracle recorded neither, and every match, marked ambiguous,
// when more than one declaration fits.
func topLevelRenameTarget(idx *oracle.Index, file *scanner.File, uri string, pos Position) (resolvedSymbol, bool) {
	sym, ok := symbolAtPosition(file, pos)
	if !ok || file.FlatTree == nil {
		return resolvedSymbol{}, false
	}
	path := uriToPath(uri)
	var uses []oracle.ReferenceLocation
	if decl, ok := topLevelDeclarationAt(idx, file, path, sym); ok {
		// The declaration is a use in its own file for visibility purposes.
		uses = append(uses, oracle.ReferenceLocation{FQN: decl.FQN, File: path, OverloadKey: decl.OverloadKey})
	} else {
		rf := newRenameFile(uri, file)
		for _, ref := range idx.TopLevelUsesInFile(path) {
			if oracle.CalleeName(ref.FQN) != unquoteIdent(sym.name) {
				continue
			}
			span := rf.calleeSpan
			if ref.IsCallableRef {
				span = rf.callableRefSpan
			}
			if start, end, err := span(ref, sym.name); err == nil && start == sym.start && end == sym.end {
				uses = append(uses, ref)
			}
		}
	}
	var decls []*oracle.DeclLocation
	for _, use := range uses {
		for _, d := range idx.TopLevelTargets(use) {
			if !slices.ContainsFunc(decls, func(o *oracle.DeclLocation) bool { return sameTopLevel(o, d) }) {
				decls = append(decls, d)
			}
		}
	}
	if len(decls) == 0 {
		return resolvedSymbol{}, false
	}
	return resolvedSymbol{name: sym.name, decls: decls, ambiguous: len(decls) > 1}, true
}

// topLevelDeclarationAt returns the top-level declaration whose name sym is,
// as the oracle recorded it for path.
func topLevelDeclarationAt(idx *oracle.Index, file *scanner.File, path string, sym symbolAtCursor) (*oracle.DeclLocation, bool) {
	pkg := scanner.ParseSourceHeader(file.Content).Package
	var fqn string
	file.FlatWalkAllNodes(0, func(n uint32) {
		if fqn != "" {
			return
		}
		switch file.FlatType(n) {
		case "function_declaration", "property_declaration":
		default:
			return
		}
		ident := declarationNameIdent(file, n)
		if ident == 0 || int(file.FlatStartByte(ident)) != sym.start {
			return
		}
		if p, ok := file.FlatParent(n); !ok || file.FlatType(p) != "source_file" {
			return
		}
		if f, ok := declaredFQN(file, n, ident, pkg); ok {
			fqn = f
		}
	})
	if fqn == "" {
		return nil, false
	}
	for _, d := range idx.FindTopLevel(fqn) {
		if d.File == path && d.NameStart == sym.start && d.NameEnd == sym.end {
			return d, true
		}
	}
	return nil, false
}

// sameTopLevel reports whether a and b record the same declaration, which a
// re-index of its file gives a new pointer.
func sameTopLevel(a, b *oracle.DeclLocation) bool {
	return a.FQN == b.FQN && a.File == b.File && a.OverloadKey == b.OverloadKey && a.NameStart == b.NameStart
}

// topLevelEdits adds, through add, the edits that rename the top-level
// function decl from name: its declaration, every call and callable reference
// that resolves to it, and every import of its FQN. A use written through an
// import alias keeps the alias. It refuses a top-level property, whose reads
// the oracle does not record, a use whose overload is unknown or ambiguous,
// and a file that imports the FQN while it uses another overload, which the
// one import also serves.
func (fs *renameFiles) topLevelEdits(idx *oracle.Index, decl *oracle.DeclLocation, name string, add func(*renameFile, int, int)) error {
	if decl.Kind != "function" {
		return fmt.Errorf("cannot rename %s: krit does not rename top-level properties yet, because the index does not record their reads", name)
	}
	if !slices.ContainsFunc(idx.FindTopLevelBySignature(decl.FQN, decl.OverloadKey), func(d *oracle.DeclLocation) bool { return sameTopLevel(d, decl) }) {
		return fmt.Errorf("cannot rename %s: %w", name, errRenameIndexUpdated)
	}
	if err := fs.topLevelDeclarationEdit(decl, name, add); err != nil {
		return err
	}
	// otherOverload holds the files that use an overload of decl.FQN other
	// than decl, and recorded every file with a recorded use of decl.FQN.
	otherOverload := map[string]bool{}
	recorded := map[string]bool{}
	uses := append(idx.FindReferencesByFQN(decl.FQN), idx.FindCallableReferencesByFQN(decl.FQN)...)
	for _, ref := range uses {
		if ref.IsDeclaration || ref.File == "" {
			continue
		}
		recorded[canonicalPath(ref.File)] = true
		if ref.OverloadKey == "" {
			return fmt.Errorf("cannot rename %q: %s:%d: the index did not record which overload this use resolves to", name, ref.File, ref.Line)
		}
		targets := idx.TopLevelTargets(ref)
		if !slices.ContainsFunc(targets, func(d *oracle.DeclLocation) bool { return sameTopLevel(d, decl) }) {
			otherOverload[canonicalPath(ref.File)] = true
			continue
		}
		if len(targets) > 1 {
			return fmt.Errorf("cannot rename %q: %s:%d: the use matches %d declarations", name, ref.File, ref.Line, len(targets))
		}
		rf, err := fs.get(ref.File)
		if err != nil {
			return fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
		}
		span := rf.calleeSpan
		if ref.IsCallableRef {
			span = rf.callableRefSpan
		}
		start, end, err := span(ref, name)
		if err != nil {
			if rf.writtenThroughAlias(ref, decl.FQN, span) {
				continue
			}
			return fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
		}
		add(rf, start, end)
	}
	return fs.importEdits(idx, decl, name, recorded, otherOverload, add)
}

// topLevelDeclarationEdit adds the edit of decl's name at the span the oracle
// recorded, after checking that a top-level function's name is there.
func (fs *renameFiles) topLevelDeclarationEdit(decl *oracle.DeclLocation, name string, add func(*renameFile, int, int)) error {
	rf, err := fs.get(decl.File)
	if err != nil {
		return fmt.Errorf("cannot rename %q: %s: the declaration: %w", name, decl.File, err)
	}
	start, end := decl.NameStart, decl.NameEnd
	found := false
	rf.file.FlatWalkNodes(0, "function_declaration", func(n uint32) {
		if p, ok := rf.file.FlatParent(n); !ok || rf.file.FlatType(p) != "source_file" {
			return
		}
		if ident := declarationNameIdent(rf.file, n); ident != 0 && int(rf.file.FlatStartByte(ident)) == start && int(rf.file.FlatEndByte(ident)) == end {
			found = unquoteIdent(rf.file.FlatNodeText(ident)) == name
		}
	})
	if !found {
		return fmt.Errorf("cannot rename %q: %s: the declaration: no top-level function %q at the recorded bytes %d-%d", name, decl.File, name, start, end)
	}
	add(rf, start, end)
	return nil
}

// writtenThroughAlias reports whether the use at ref names fqn through one of
// the file's import aliases, such as `l()` after `import a.load as l`.
func (rf *renameFile) writtenThroughAlias(ref oracle.ReferenceLocation, fqn string, span func(oracle.ReferenceLocation, string) (int, int, error)) bool {
	for _, imp := range scanner.ParseSourceHeader(rf.file.Content).Imports {
		if imp.Path != fqn || imp.Alias == "" || imp.Wildcard {
			continue
		}
		if _, _, err := span(ref, imp.Alias); err == nil {
			return true
		}
	}
	return false
}

// renameSources reads the workspace's source files for a top-level rename,
// whose imports and unrecorded uses can sit in files the oracle has no
// records of.
type renameSources struct {
	// list returns every Kotlin and every Java file of the workspace and of
	// the open documents.
	list func() (kotlin, java []string, err error)
	// read returns a file's current text: the open buffer's, or the disk's.
	read func(path string) ([]byte, error)
}

// renameSources returns the server's workspace source files, or nil without
// a workspace root, where a top-level rename cannot find every import.
func (s *Server) renameSources() *renameSources {
	if s.rootURI == "" {
		return nil
	}
	root := uriToPath(s.rootURI)
	return &renameSources{
		list: func() ([]string, []string, error) {
			kotlin, err := scanner.CollectKotlinFiles([]string{root}, nil)
			if err != nil {
				return nil, nil, err
			}
			java, err := scanner.CollectJavaFiles([]string{root}, nil)
			if err != nil {
				return nil, nil, err
			}
			s.docsMu.Lock()
			for uri := range s.docs {
				switch p := uriToPath(uri); {
				case strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".kts"):
					kotlin = append(kotlin, p)
				case strings.HasSuffix(p, ".java"):
					java = append(java, p)
				}
			}
			s.docsMu.Unlock()
			return kotlin, java, nil
		},
		read: func(path string) ([]byte, error) {
			if doc := s.openDocument(path); doc != nil {
				s.docsMu.Lock()
				defer s.docsMu.Unlock()
				return slices.Clone(doc.Content), nil
			}
			return os.ReadFile(path)
		},
	}
}

// canonicalPath returns path with its symlinks resolved, so the workspace
// walk's spelling of a file and the oracle's compare equal.
func canonicalPath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return filepath.Clean(path)
}

// importCandidate is a workspace file that can import or name decl's FQN.
type importCandidate struct {
	path  string
	canon string
}

// importEdits adds the edit of the last segment of every `import <fqn>`,
// aliased or not, in the workspace's Kotlin files and the indexed files. It
// refuses without a workspace file list, a file that also uses an overload
// other than decl, since the renamed import would no longer serve it, a file
// without recorded uses that names decl anyway, whose uses would keep the old
// name, and a Java file that names it, since Java callers are not renamed.
func (fs *renameFiles) importEdits(idx *oracle.Index, decl *oracle.DeclLocation, name string, recorded, otherOverload map[string]bool, add func(*renameFile, int, int)) error {
	if fs.sources == nil {
		return fmt.Errorf("cannot rename %q: the workspace root is unknown, so the files that import it cannot be found", name)
	}
	kotlin, java, err := fs.sources.list()
	if err != nil {
		return fmt.Errorf("cannot rename %q: cannot list the workspace's source files: %w", name, err)
	}
	candidates, err := fs.importCandidates(slices.Concat(kotlin, idx.Files()), idx, decl, name)
	if err != nil {
		return err
	}
	// A private function is visible only in its own file.
	private := decl.Visibility == "private"
	declFile := canonicalPath(decl.File)
	var unrecorded error
	for _, c := range candidates {
		rf, err := fs.get(c.path)
		if err != nil {
			return fmt.Errorf("cannot rename %q: %s: %w", name, c.path, err)
		}
		want := countImports(rf.file.Content, decl.FQN)
		if want > 0 && otherOverload[c.canon] {
			return fmt.Errorf("cannot rename %q: %s imports %s and also uses another overload of it, which the one import serves", name, c.path, decl.FQN)
		}
		if unrecorded == nil && !recorded[c.canon] && (!private || c.canon == declFile) && rf.namesOutsideHeader(importNames(rf.file.Content, decl.FQN)) {
			unrecorded = fmt.Errorf("cannot rename %q: %s uses it but has no oracle records; save and re-index, or rename within the file", name, c.path)
		}
		if want == 0 {
			continue
		}
		spans := rf.importNameSpans(decl.FQN)
		if len(spans) != want {
			return fmt.Errorf("cannot rename %q: %s: found %d of its %d imports of %s", name, c.path, len(spans), want, decl.FQN)
		}
		for _, s := range spans {
			add(rf, s[0], s[1])
		}
	}
	if unrecorded != nil {
		return unrecorded
	}
	if private {
		return nil
	}
	return fs.refuseJavaCallers(java, name, simpleNameOf(decl.FQN))
}

// importCandidates returns the files among paths that import decl's FQN,
// name it in full, or name it from its package or a star import of it, one
// per file however the paths spell it, preferring the oracle's spelling.
func (fs *renameFiles) importCandidates(paths []string, idx *oracle.Index, decl *oracle.DeclLocation, name string) ([]importCandidate, error) {
	indexed := map[string]bool{}
	for _, p := range idx.Files() {
		indexed[filepath.Clean(p)] = true
	}
	for i, p := range paths {
		paths[i] = filepath.Clean(p)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	pkg := ""
	if i := strings.LastIndexByte(decl.FQN, '.'); i >= 0 {
		pkg = decl.FQN[:i]
	}
	// Every import or use of fqn names its last segment, backticked or not.
	needle := []byte(simpleNameOf(decl.FQN))
	var out []importCandidate
	byCanon := map[string]int{}
	for _, path := range paths {
		content, err := fs.sources.read(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("cannot rename %q: %s: cannot read its imports: %w", name, path, err)
		}
		if !bytes.Contains(content, needle) {
			continue
		}
		if countImports(content, decl.FQN) == 0 && !seesPackage(content, pkg) && !bytes.Contains(content, []byte(decl.FQN)) {
			continue
		}
		c := importCandidate{path: path, canon: canonicalPath(path)}
		if i, ok := byCanon[c.canon]; ok {
			if indexed[path] && !indexed[out[i].path] {
				out[i] = c
			}
			continue
		}
		byCanon[c.canon] = len(out)
		out = append(out, c)
	}
	return out, nil
}

// seesPackage reports whether a file declares pkg or star-imports it, so it
// can name pkg's functions without an import.
func seesPackage(content []byte, pkg string) bool {
	h := scanner.ParseSourceHeader(content)
	if h.Package == pkg {
		return true
	}
	return slices.ContainsFunc(h.Imports, func(imp scanner.HeaderImport) bool { return imp.Wildcard && imp.Path == pkg })
}

// importNames returns fqn's simple name and every alias the file imports it as.
func importNames(content []byte, fqn string) []string {
	names := []string{simpleNameOf(fqn)}
	for _, imp := range scanner.ParseSourceHeader(content).Imports {
		if imp.Path == fqn && imp.Alias != "" && !imp.Wildcard {
			names = append(names, imp.Alias)
		}
	}
	return names
}

// namesOutsideHeader reports whether an identifier spelled as one of names
// appears outside the file's package and import headers, other than as the
// name of a declaration.
func (rf *renameFile) namesOutsideHeader(names []string) bool {
	found := false
	rf.file.FlatWalkAllNodes(0, func(n uint32) {
		if found || rf.file.FlatType(n) != "simple_identifier" || !slices.Contains(names, unquoteIdent(rf.file.FlatNodeText(n))) {
			return
		}
		for p, ok := rf.file.FlatParent(n); ok; p, ok = rf.file.FlatParent(p) {
			switch rf.file.FlatType(p) {
			case "import_header", "package_header":
				return
			}
			if declarationNameIdent(rf.file, p) == n {
				return
			}
		}
		found = true
	})
	return found
}

// refuseJavaCallers refuses when a Java file names the function, conservatively
// as any whole word, since the rename does not edit Java callers.
func (fs *renameFiles) refuseJavaCallers(java []string, name, simple string) error {
	word := regexp.MustCompile(`\b` + regexp.QuoteMeta(simple) + `\b`)
	for _, path := range java {
		content, err := fs.sources.read(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("cannot rename %q: %s: cannot read it: %w", name, path, err)
		}
		if word.Match(content) {
			return fmt.Errorf("cannot rename %q: %s may call it from Java, and krit does not rename Java callers", name, path)
		}
	}
	return nil
}

// countImports returns how many explicit imports of fqn the source header holds.
func countImports(content []byte, fqn string) int {
	n := 0
	for _, imp := range scanner.ParseSourceHeader(content).Imports {
		if imp.Path == fqn && !imp.Wildcard && !imp.Static {
			n++
		}
	}
	return n
}

// importNameSpans returns the byte span of the last segment of each explicit
// import of fqn, the name a rename rewrites.
func (rf *renameFile) importNameSpans(fqn string) [][2]int {
	var out [][2]int
	rf.file.FlatWalkNodes(0, "import_header", func(n uint32) {
		if rf.file.FlatHasChildOfType(n, "wildcard_import") {
			return
		}
		path, ok := rf.file.FlatFindChild(n, "identifier")
		if !ok {
			return
		}
		var segs []string
		var last uint32
		rf.file.FlatForEachNamedChild(path, func(c uint32) {
			if rf.file.FlatType(c) == "simple_identifier" {
				segs = append(segs, unquoteIdent(rf.file.FlatNodeText(c)))
				last = c
			}
		})
		if last != 0 && strings.Join(segs, ".") == fqn {
			out = append(out, [2]int{int(rf.file.FlatStartByte(last)), int(rf.file.FlatEndByte(last))})
		}
	})
	return out
}
