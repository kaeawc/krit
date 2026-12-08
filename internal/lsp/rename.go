package lsp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
)

// renameFileLoader returns the URI and parsed current text of the file at
// path. The URI is the open buffer's when there is one, so edits are keyed
// the way the client names the document.
type renameFileLoader func(path string) (uri string, file *scanner.File, err error)

// errRenameBufferStale refuses a rename through an open buffer whose edits the
// oracle has not seen yet; the next refresh clears it.
var errRenameBufferStale = errors.New("the open buffer has edits the index has not seen yet; wait a moment and retry")

// errRenameBufferUnsaved refuses a rename through an open buffer that differs
// from the file the oracle read, when no refresh is pending to index it.
var errRenameBufferUnsaved = errors.New("the open buffer differs from the file the index read; save it, and rename works again once the editor reports the change")

// errRenameDiskStale refuses a rename through a file changed on disk after
// indexing; a watched-file event for it, or a server restart, clears it.
var errRenameDiskStale = errors.New("the file changed on disk since it was indexed; rename works again once the editor reports the change, or after restarting the language server")

// openDocument returns the open document for path, matching URIs by decoded
// path so that percent-encoded client URIs are found.
func (s *Server) openDocument(path string) *Document {
	s.docsMu.Lock()
	defer s.docsMu.Unlock()
	if doc, ok := s.docs[pathToURI(path)]; ok {
		return doc
	}
	win := windowsPathSemantics(path)
	want := canonicalDocPath(path, win)
	for uri, doc := range s.docs {
		if canonicalDocPath(uri, win) == want {
			return doc
		}
	}
	return nil
}

// loadRenameFile returns the open buffer for path when there is one, and the
// file on disk otherwise. It refuses a file the oracle may not have seen in
// its current state, since its recorded positions could name other calls.
func (s *Server) loadRenameFile(path string) (string, *scanner.File, error) {
	if doc := s.openDocument(path); doc != nil {
		s.docsMu.Lock()
		uri, content, stale, refreshed := doc.URI, doc.Content, doc.oracleStale, doc.oracleRefreshed
		s.docsMu.Unlock()
		if stale {
			if s.oracleRefresh() != nil {
				return uri, nil, errRenameBufferStale
			}
			// No hook will index the edits, so the records still come from disk.
			refreshed = false
		}
		if !refreshed {
			// The oracle indexed the file on disk.
			if s.changedSinceIndexed(path) {
				return uri, nil, errRenameDiskStale
			}
			disk, err := os.ReadFile(path)
			if err != nil {
				return uri, nil, fmt.Errorf("cannot check the open buffer against the file the index read: %w", err)
			}
			if !bytes.Equal(disk, content) {
				return uri, nil, errRenameBufferUnsaved
			}
		}
		file, ok := s.getDocumentFlatFile(uri)
		if ok && !bytes.Equal(file.Content, content) {
			// A parse of an older version can still be cached on the document.
			var err error
			file, err = s.workspace.ParseFile(context.Background(), path, content)
			ok = err == nil
		}
		if !ok {
			return uri, nil, errors.New("the open buffer does not parse")
		}
		return uri, file, nil
	}
	uri := pathToURI(path)
	if s.changedSinceIndexed(path) {
		return uri, nil, errRenameDiskStale
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return uri, nil, err
	}
	file, err := s.workspace.ParseFile(context.Background(), path, content)
	return uri, file, err
}

// changedSinceIndexed reports whether the file at path was modified after the
// oracle read its input, for the whole index or for a re-index of the file.
func (s *Server) changedSinceIndexed(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	readAt := s.oracleIndexedAt.Load()
	s.sourceMu.Lock()
	if at, ok := s.fileIndexedAt[reindexKey(path)]; ok && at.UnixNano() > readAt {
		readAt = at.UnixNano()
	}
	s.sourceMu.Unlock()
	return info.ModTime().UnixNano() > readAt
}

// calleeCandidate is the callee identifier of a call expression, with the
// call's byte span.
type calleeCandidate struct {
	ident              uint32
	callStart, callEnd int
}

// renameFile is a file a workspace rename edits, with its calls and callable
// references indexed by the byte offsets where the expression and its name
// start.
type renameFile struct {
	uri        string
	file       *scanner.File
	calls      map[int][]calleeCandidate
	callees    map[int][]calleeCandidate
	refs       map[int][]calleeCandidate
	refNames   map[int][]calleeCandidate
	lineStarts []int
}

func newRenameFile(uri string, file *scanner.File) *renameFile {
	rf := &renameFile{
		uri: uri, file: file,
		calls: map[int][]calleeCandidate{}, callees: map[int][]calleeCandidate{},
		refs: map[int][]calleeCandidate{}, refNames: map[int][]calleeCandidate{},
		lineStarts: []int{0},
	}
	file.FlatWalkAllNodes(0, func(idx uint32) {
		byStart, byName := rf.calls, rf.callees
		ident := calleeIdentifier(file, idx)
		if ident == 0 {
			if ident = callableRefIdentifier(file, idx); ident == 0 {
				return
			}
			byStart, byName = rf.refs, rf.refNames
		}
		start := int(file.FlatStartByte(idx))
		c := calleeCandidate{ident: ident, callStart: start, callEnd: int(file.FlatEndByte(idx))}
		byStart[start] = append(byStart[start], c)
		byName[int(file.FlatStartByte(ident))] = append(byName[int(file.FlatStartByte(ident))], c)
	})
	for i, b := range file.Content {
		if b == '\n' {
			rf.lineStarts = append(rf.lineStarts, i+1)
		}
	}
	return rf
}

// lineEnd returns the byte offset where line ends, before any CR LF.
func (rf *renameFile) lineEnd(line int) int {
	end := len(rf.file.Content)
	if line+1 < len(rf.lineStarts) {
		end = rf.lineStarts[line+1] - 1
	}
	if end > rf.lineStarts[line] && rf.file.Content[end-1] == '\r' {
		end--
	}
	return end
}

// offset returns the byte offset of a 0-based line and UTF-16 column, or -1
// when the line does not exist or is shorter than the column.
func (rf *renameFile) offset(line, col int) int {
	if line < 0 || line >= len(rf.lineStarts) || col < 0 {
		return -1
	}
	content := rf.file.Content
	off, end := rf.lineStarts[line], rf.lineEnd(line)
	for units := 0; units < col; {
		if off >= end {
			return -1
		}
		r, size := utf8.DecodeRune(content[off:end])
		units++
		if r > 0xffff {
			units++
		}
		if units > col {
			// The column falls between the two halves of a surrogate pair.
			return -1
		}
		off += size
	}
	return off
}

// position returns the LSP position of a byte offset.
func (rf *renameFile) position(offset int) Position {
	line := sort.Search(len(rf.lineStarts), func(i int) bool { return rf.lineStarts[i] > offset }) - 1
	col := 0
	content := rf.file.Content
	for off := rf.lineStarts[line]; off < offset; {
		r, size := utf8.DecodeRune(content[off:])
		col++
		if r > 0xffff {
			col++
		}
		off += size
	}
	return Position{Line: uint32(line), Character: uint32(col)}
}

// calleeIdentifier returns the identifier naming the function a call node
// calls: `load` in `load()`, `repo.load()`, `repo?.load()`, `a load b` and
// `load(1) { 2 }`. It returns 0 for any other node.
func calleeIdentifier(file *scanner.File, idx uint32) uint32 {
	switch file.FlatType(idx) {
	case "call_expression":
		if file.FlatNamedChildCount(idx) == 0 {
			return 0
		}
		callee := file.FlatNamedChild(idx, 0)
		switch file.FlatType(callee) {
		case "call_expression":
			// `load(1) { 2 }` parses as the call `load(1)` followed by a lambda.
			if isTrailingLambdaSuffix(file, idx) {
				return calleeIdentifier(file, callee)
			}
		case "simple_identifier":
			return callee
		case "navigation_expression":
			n := file.FlatNamedChildCount(callee)
			if n == 0 {
				return 0
			}
			suffix := file.FlatNamedChild(callee, n-1)
			if file.FlatType(suffix) != "navigation_suffix" {
				return 0
			}
			if ident, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
				return ident
			}
		}
	case "infix_expression":
		if file.FlatNamedChildCount(idx) == 3 {
			if op := file.FlatNamedChild(idx, 1); file.FlatType(op) == "simple_identifier" {
				return op
			}
		}
	}
	return 0
}

// callableRefIdentifier returns the identifier a callable reference names:
// `load` in `::load`, `Int::load` and `1::load`. It returns 0 for any other
// node, and for `::class`.
func callableRefIdentifier(file *scanner.File, idx uint32) uint32 {
	switch file.FlatType(idx) {
	case "callable_reference":
		if ident, ok := file.FlatFindChild(idx, "simple_identifier"); ok {
			return ident
		}
	case "navigation_expression":
		// A bound reference `1::load` is a navigation whose suffix starts with `::`.
		n := file.FlatNamedChildCount(idx)
		if n == 0 {
			return 0
		}
		suffix := file.FlatNamedChild(idx, n-1)
		if file.FlatType(suffix) != "navigation_suffix" || !file.FlatHasChildOfType(suffix, "::") {
			return 0
		}
		if ident, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
			return ident
		}
	}
	return 0
}

// isTrailingLambdaSuffix reports whether the call node's suffix holds only a
// trailing lambda, so the node extends the call before it rather than calling
// its result.
func isTrailingLambdaSuffix(file *scanner.File, idx uint32) bool {
	n := file.FlatNamedChildCount(idx)
	if n != 2 {
		return false
	}
	suffix := file.FlatNamedChild(idx, 1)
	if file.FlatType(suffix) != "call_suffix" || file.FlatNamedChildCount(suffix) != 1 {
		return false
	}
	return file.FlatType(file.FlatNamedChild(suffix, 0)) == "annotated_lambda"
}

// calleeSpan returns the byte span of the identifier named name that a call
// reference recorded at ref calls. FIR keys a call by the start of the whole
// call expression, which for `repo.load()` is the receiver, so the span is
// found from the call expression that starts there, never from the column
// alone. A recorded byte span must match the call exactly.
func (rf *renameFile) calleeSpan(ref oracle.ReferenceLocation, name string) (start, end int, err error) {
	return rf.useSpan(rf.calls, rf.callees, ref, name, "call")
}

// callableRefSpan returns the byte span of the identifier named name that a
// callable reference recorded at ref names, found the way calleeSpan finds a
// callee.
func (rf *renameFile) callableRefSpan(ref oracle.ReferenceLocation, name string) (start, end int, err error) {
	return rf.useSpan(rf.refs, rf.refNames, ref, name, "callable reference")
}

// useSpan is calleeSpan over the uses in byStart and byName, which kind names.
func (rf *renameFile) useSpan(byStart, byName map[int][]calleeCandidate, ref oracle.ReferenceLocation, name, kind string) (start, end int, err error) {
	offset := rf.offset(ref.Line-1, ref.Column-1)
	if offset < 0 {
		return 0, 0, errors.New("the position is past the end of the line or file")
	}
	span := ref.EndByte - ref.StartByte
	// A recorded span must match the call's start and end bytes, not only its length.
	matches := func(start, end int) bool { return span <= 0 || start == ref.StartByte && end == ref.EndByte }
	var named []calleeCandidate
	add := func(c calleeCandidate) {
		// `load(1) { 2 }` and its inner `load(1)` share one callee.
		if !slices.ContainsFunc(named, func(n calleeCandidate) bool { return n.ident == c.ident }) {
			named = append(named, c)
		}
	}
	for _, c := range byStart[offset] {
		if rf.file.FlatNodeText(c.ident) == name && matches(c.callStart, c.callEnd) {
			add(c)
		}
	}
	if len(named) == 0 {
		// The oracle may key a call at its callee, as for a call FIR records alone.
		for _, c := range byName[offset] {
			if rf.file.FlatNodeText(c.ident) == name && matches(offset, c.callEnd) {
				add(c)
			}
		}
	}
	switch len(named) {
	case 1:
		return int(rf.file.FlatStartByte(named[0].ident)), int(rf.file.FlatEndByte(named[0].ident)), nil
	case 0:
		if span > 0 {
			return 0, 0, fmt.Errorf("no %d-byte %s to %q starts there", span, kind, name)
		}
		return 0, 0, fmt.Errorf("no %s to %q starts there", kind, name)
	default:
		return 0, 0, fmt.Errorf("%d %ss to %q start there", len(named), kind, name)
	}
}

// refuseRename returns an error when a rename of the candidates would be
// incomplete: the index dropped a file that used one, or one is in an override
// family.
func refuseRename(idx *oracle.Index, fs *renameFiles, candidates []*oracle.DeclLocation, name string) error {
	if dropped := droppedFiles(idx, candidates); len(dropped) > 0 {
		return fmt.Errorf("cannot rename %q: the index removed the records of %s after it changed, so its uses are unknown; rename works again once the file is saved and indexed again, or after the next full index, for example after restarting the language server", name, strings.Join(dropped, ", "))
	}
	return refuseOverrideFamily(fs, candidates, name)
}

// refuseOverrideFamily returns an error when a candidate has no indexed
// declaration, so its declaration and other uses cannot be found, or is in an
// override family, whose other members a rename would leave unchanged.
func refuseOverrideFamily(fs *renameFiles, candidates []*oracle.DeclLocation, name string) error {
	for _, decl := range candidates {
		if decl == nil {
			continue
		}
		if decl.File == "" {
			return fmt.Errorf("cannot rename %s: its declaration is not indexed; krit renames top-level functions only within the current file", name)
		}
		if decl.OverloadKey != "" {
			// A top-level function cannot be open, and topLevelEdits checks the rest.
			if rf, err := fs.get(decl.File); err == nil && rf.isExpectOrActual(decl, name) {
				return fmt.Errorf("cannot rename %s: it is an expect or actual declaration, and krit does not rename the other declarations of the pair yet", name)
			}
			continue
		}
		if strings.EqualFold(filepath.Ext(decl.File), ".java") {
			return fmt.Errorf("cannot rename %s: it is declared in Java (%s), and krit renames only Kotlin declarations", name, decl.File)
		}
		rf, err := fs.get(decl.File)
		if err != nil {
			continue
		}
		if rf.inOverrideFamily(decl, name) {
			return fmt.Errorf("cannot rename %s: it is part of an override family (open, abstract, interface or override member); krit does not rename overrides yet", name)
		}
		if rf.isExpectOrActual(decl, name) {
			return fmt.Errorf("cannot rename %s: it is an expect or actual declaration, and krit does not rename the other declarations of the pair yet", name)
		}
	}
	return nil
}

// renameFiles loads and indexes each file a workspace rename or reference
// search reads, once per request.
type renameFiles struct {
	load  renameFileLoader
	files map[string]*renameFile
	errs  map[string]error
	// uris maps each loaded path to the URI the loader named it by.
	uris map[string]string
	// sources lists the workspace's Kotlin files, for a top-level rename's
	// imports; nil when the server has none.
	sources *renameSources
}

func newRenameFiles(load renameFileLoader) *renameFiles {
	return &renameFiles{load: load, files: map[string]*renameFile{}, errs: map[string]error{}, uris: map[string]string{}}
}

// get returns the indexed current text of path, or the error that stopped it
// loading.
func (fs *renameFiles) get(path string) (*renameFile, error) {
	if rf, ok := fs.files[path]; ok {
		return rf, nil
	}
	if err, ok := fs.errs[path]; ok {
		return nil, err
	}
	uri, file, err := fs.load(path)
	if uri != "" {
		fs.uris[path] = uri
	}
	if err == nil && (file == nil || file.FlatTree == nil) {
		err = errors.New("the file does not parse")
	}
	if err != nil {
		fs.errs[path] = err
		return nil, err
	}
	rf := newRenameFile(uri, file)
	fs.files[path] = rf
	return rf, nil
}

// referenceSpan returns the file and byte span of the identifier named name
// that a recorded call to decl uses, or that decl itself declares when ref is
// its declaration record.
func (fs *renameFiles) referenceSpan(decl *oracle.DeclLocation, ref oracle.ReferenceLocation, name string) (*renameFile, int, int, error) {
	rf, err := fs.get(ref.File)
	if err != nil {
		return nil, 0, 0, err
	}
	var start, end int
	switch {
	case ref.IsDeclaration:
		start, end, err = rf.declarationSpan(decl, name)
	case ref.IsCallableRef:
		start, end, err = rf.callableRefSpan(ref, name)
	default:
		start, end, err = rf.calleeSpan(ref, name)
	}
	return rf, start, end, err
}

// declarationNameIdent returns the identifier naming the declaration node idx,
// or 0 when idx is not a declaration with a name in the source.
func declarationNameIdent(file *scanner.File, idx uint32) uint32 {
	switch file.FlatType(idx) {
	case "class_declaration", "object_declaration", "companion_object":
		if ident, ok := file.FlatFindChild(idx, "type_identifier"); ok {
			return ident
		}
	case "function_declaration", "class_parameter":
		if ident, ok := file.FlatFindChild(idx, "simple_identifier"); ok {
			return ident
		}
	case "property_declaration":
		if v, ok := file.FlatFindChild(idx, "variable_declaration"); ok {
			if ident, ok := file.FlatFindChild(v, "simple_identifier"); ok {
				return ident
			}
		}
	}
	return 0
}

// unquoteIdent returns an identifier without its surrounding backticks.
func unquoteIdent(s string) string {
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

// declaredFQN returns the FQN of the declaration node idx named ident in a
// file of package pkg. It returns false for a local declaration, which no
// other file can name.
func declaredFQN(file *scanner.File, idx, ident uint32, pkg string) (string, bool) {
	parts := []string{unquoteIdent(file.FlatNodeText(ident))}
	if file.FlatType(idx) == "class_parameter" && !file.FlatHasChildOfType(idx, "binding_pattern_kind") {
		// Only a `val` or `var` constructor parameter declares a property.
		return "", false
	}
	for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "class_declaration", "object_declaration":
			owner := declarationNameIdent(file, p)
			if owner == 0 {
				return "", false
			}
			parts = append(parts, unquoteIdent(file.FlatNodeText(owner)))
		case "companion_object":
			owner := "Companion"
			if ident := declarationNameIdent(file, p); ident != 0 {
				owner = unquoteIdent(file.FlatNodeText(ident))
			}
			parts = append(parts, owner)
		case "class_body", "enum_class_body", "primary_constructor", "class_parameters", "source_file":
		default:
			return "", false
		}
		if p == 0 {
			break
		}
	}
	if pkg != "" {
		parts = append(parts, pkg)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "."), true
}

// declarationSpan returns the byte span of the name in the one declaration of
// decl in the file's current text. It refuses when the file declares decl
// more than once, as for overloads, which the index cannot tell apart.
func (rf *renameFile) declarationSpan(decl *oracle.DeclLocation, name string) (start, end int, err error) {
	found, err := rf.findDeclarations(decl, name)
	if err != nil {
		return 0, 0, err
	}
	switch len(found) {
	case 1:
		return int(rf.file.FlatStartByte(found[0].ident)), int(rf.file.FlatEndByte(found[0].ident)), nil
	case 0:
		return 0, 0, fmt.Errorf("no declaration of %s in the file", decl.FQN)
	default:
		return 0, 0, fmt.Errorf("%d declarations of %s, which the index cannot tell apart", len(found), decl.FQN)
	}
}

// declNode is a declaration node and the identifier that names it.
type declNode struct{ node, ident uint32 }

// findDeclarations returns the declarations of decl in the file's current text.
func (rf *renameFile) findDeclarations(decl *oracle.DeclLocation, name string) ([]declNode, error) {
	if declared := simpleNameOf(decl.FQN); declared != name {
		return nil, fmt.Errorf("%s is declared as %q", decl.FQN, declared)
	}
	lineStart, lineEnd := -1, -1
	if decl.Line > 0 {
		if decl.Line > len(rf.lineStarts) {
			return nil, fmt.Errorf("the declaration of %s is past the end of the file", decl.FQN)
		}
		lineStart, lineEnd = rf.lineStarts[decl.Line-1], rf.lineEnd(decl.Line-1)
	}
	pkg := scanner.ParseSourceHeader(rf.file.Content).Package
	var found []declNode
	rf.file.FlatWalkAllNodes(0, func(idx uint32) {
		ident := declarationNameIdent(rf.file, idx)
		if ident == 0 || unquoteIdent(rf.file.FlatNodeText(ident)) != name {
			return
		}
		if lineStart >= 0 && (int(rf.file.FlatStartByte(idx)) > lineEnd || int(rf.file.FlatEndByte(idx)) < lineStart) {
			return
		}
		if fqn, ok := declaredFQN(rf.file, idx, ident, pkg); ok && fqn == decl.FQN {
			found = append(found, declNode{idx, ident})
		}
	})
	return found, nil
}

// inOverrideFamily reports whether decl is a member that can be overridden or
// is an override: it is marked override, open or abstract, or an interface
// declares it. It returns false when the file does not declare decl.
func (rf *renameFile) inOverrideFamily(decl *oracle.DeclLocation, name string) bool {
	found, err := rf.findDeclarations(decl, name)
	if err != nil {
		return false
	}
	for _, d := range found {
		switch rf.file.FlatType(d.node) {
		case "function_declaration", "property_declaration", "class_parameter":
		default:
			continue
		}
		for _, m := range []string{"override", "open", "abstract"} {
			if rf.file.FlatHasModifier(d.node, m) {
				return true
			}
		}
		for p, ok := rf.file.FlatParent(d.node); ok; p, ok = rf.file.FlatParent(p) {
			if rf.file.FlatType(p) == "object_declaration" || rf.file.FlatType(p) == "companion_object" {
				break
			}
			if rf.file.FlatType(p) == "class_declaration" {
				if rf.file.FlatHasChildOfType(p, "interface") {
					return true
				}
				break
			}
		}
	}
	return false
}

// isExpectOrActual reports whether decl, or a class around it, is marked expect
// or actual, so a rename would leave the other declarations of the pair.
func (rf *renameFile) isExpectOrActual(decl *oracle.DeclLocation, name string) bool {
	found, err := rf.findDeclarations(decl, name)
	if err != nil {
		return false
	}
	for _, d := range found {
		for n, ok := d.node, true; ok; n, ok = rf.file.FlatParent(n) {
			if rf.file.FlatHasModifier(n, "expect") || rf.file.FlatHasModifier(n, "actual") {
				return true
			}
		}
	}
	return false
}

// droppedFiles returns the files whose index records were removed after they
// changed while they still used one of the candidates.
func droppedFiles(idx *oracle.Index, candidates []*oracle.DeclLocation) []string {
	var out []string
	for _, decl := range candidates {
		if decl != nil {
			out = append(out, idx.DroppedFiles(decl.FQN)...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// errRenameIndexUpdated refuses a rename whose index changed while every
// attempt read it, so the references it used may be out of date.
var errRenameIndexUpdated = errors.New("the index was updated while the rename read it; retry")

// workspaceRename builds the per-file edit groups for a workspace rename of
// the resolved declarations, editing each call's callee identifier and, once
// any call is edited, the name in each source declaration. It returns nil
// when there is no call to edit so the handler can drop to the textual
// fallback, and an error naming the file when a reference or declaration
// cannot be mapped to the old name in the file's current text, or when the
// index removed the records of a file that used the symbol, so no edit is
// written blind and no use is skipped. The edits come from one generation of
// idx: an attempt during which idx changed is retried once, then refused.
func workspaceRename(idx *oracle.Index, candidates []*oracle.DeclLocation, name, newName string, load renameFileLoader, sources *renameSources) (map[string][]TextEdit, error) {
	for attempt := 0; attempt < 2; attempt++ {
		gen := idx.Generation()
		changes, err := workspaceRenameOnce(idx, candidates, name, newName, load, sources)
		if idx.Generation() == gen {
			return changes, err
		}
	}
	return nil, fmt.Errorf("cannot rename %q: %w", name, errRenameIndexUpdated)
}

// workspaceRenameOnce is one attempt of workspaceRename, without the check
// that idx did not change meanwhile.
func workspaceRenameOnce(idx *oracle.Index, candidates []*oracle.DeclLocation, name, newName string, load renameFileLoader, sources *renameSources) (map[string][]TextEdit, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	fs := newRenameFiles(load)
	fs.sources = sources
	if err := refuseRename(idx, fs, candidates, name); err != nil {
		return nil, err
	}
	seen := map[string]map[[2]int]bool{}
	changes := map[string][]TextEdit{}
	add := func(rf *renameFile, start, end int) {
		if seen[rf.uri] == nil {
			seen[rf.uri] = map[[2]int]bool{}
		}
		if seen[rf.uri][[2]int{start, end}] {
			return
		}
		seen[rf.uri][[2]int{start, end}] = true
		changes[rf.uri] = append(changes[rf.uri], TextEdit{
			Range:   Range{Start: rf.position(start), End: rf.position(end)},
			NewText: rf.replacement(start, newName),
		})
	}
	var decls []*oracle.DeclLocation
	for _, decl := range candidates {
		if decl == nil {
			continue
		}
		if decl.OverloadKey != "" {
			if err := fs.topLevelEdits(idx, decl, name, add); err != nil {
				return nil, err
			}
			continue
		}
		if err := fs.callEdits(idx, decl, name, add); err != nil {
			return nil, err
		}
		decls = append(decls, decl)
	}
	if len(changes) == 0 {
		return nil, nil
	}
	for _, decl := range decls {
		rf, start, end, err := fs.declarationEdit(decl, name)
		if err != nil {
			return nil, err
		}
		add(rf, start, end)
	}
	for path, rf := range fs.files {
		edits := changes[rf.uri]
		if err := rf.verifyEdits(edits, name); err != nil {
			return nil, fmt.Errorf("cannot rename %q: %s:%w", name, path, err)
		}
		sort.Slice(edits, func(i, j int) bool {
			a, b := edits[i].Range.Start, edits[j].Range.Start
			return a.Line < b.Line || a.Line == b.Line && a.Character < b.Character
		})
	}
	return changes, nil
}

// callEdits adds, through add, the edit of the callee in every recorded call of decl.
func (fs *renameFiles) callEdits(idx *oracle.Index, decl *oracle.DeclLocation, name string, add func(*renameFile, int, int)) error {
	for _, ref := range idx.FindReferencesByFQN(decl.FQN) {
		if ref.File == "" || ref.IsDeclaration || ref.Line == 0 {
			continue
		}
		rf, start, end, err := fs.referenceSpan(decl, ref, name)
		if err != nil {
			return fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
		}
		add(rf, start, end)
	}
	return nil
}

// declarationEdit returns the file and span of the name in decl's declaration.
func (fs *renameFiles) declarationEdit(decl *oracle.DeclLocation, name string) (*renameFile, int, int, error) {
	rf, start, end, err := fs.referenceSpan(decl, oracle.ReferenceLocation{FQN: decl.FQN, File: decl.File, IsDeclaration: true}, name)
	if err != nil {
		err = fmt.Errorf("cannot rename %q: %s: the declaration: %w", name, decl.File, err)
	}
	return rf, start, end, err
}

// replacement returns newName, backticked when the identifier at start is.
func (rf *renameFile) replacement(start int, newName string) string {
	if start < len(rf.file.Content) && rf.file.Content[start] == '`' && !strings.HasPrefix(newName, "`") {
		return "`" + newName + "`"
	}
	return newName
}

// verifyEdits checks that every edit range covers exactly name in the file's
// current text.
func (rf *renameFile) verifyEdits(edits []TextEdit, name string) error {
	content := rf.file.Content
	for _, e := range edits {
		start := rf.offset(int(e.Range.Start.Line), int(e.Range.Start.Character))
		end := rf.offset(int(e.Range.End.Line), int(e.Range.End.Character))
		if start < 0 || start > end || unquoteIdent(string(content[start:end])) != name {
			return fmt.Errorf("%d: the edit range does not cover %q", e.Range.Start.Line+1, name)
		}
	}
	return nil
}
