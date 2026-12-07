package lsp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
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
			if s.OracleRefresh != nil {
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
// oracle read its input.
func (s *Server) changedSinceIndexed(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.ModTime().UnixNano() > s.oracleIndexedAt.Load()
}

// calleeCandidate is the callee identifier of a call expression, with the
// call's byte span.
type calleeCandidate struct {
	ident              uint32
	callStart, callEnd int
}

// renameFile is a file a workspace rename edits, with its calls indexed by the
// byte offsets where the call expression and its callee start.
type renameFile struct {
	uri        string
	file       *scanner.File
	calls      map[int][]calleeCandidate
	callees    map[int][]calleeCandidate
	lineStarts []int
}

func newRenameFile(uri string, file *scanner.File) *renameFile {
	rf := &renameFile{uri: uri, file: file, calls: map[int][]calleeCandidate{}, callees: map[int][]calleeCandidate{}, lineStarts: []int{0}}
	file.FlatWalkAllNodes(0, func(idx uint32) {
		ident := calleeIdentifier(file, idx)
		if ident == 0 {
			return
		}
		start := int(file.FlatStartByte(idx))
		c := calleeCandidate{ident: ident, callStart: start, callEnd: int(file.FlatEndByte(idx))}
		rf.calls[start] = append(rf.calls[start], c)
		rf.callees[int(file.FlatStartByte(ident))] = append(rf.callees[int(file.FlatStartByte(ident))], c)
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
	for _, c := range rf.calls[offset] {
		if rf.file.FlatNodeText(c.ident) == name && matches(c.callStart, c.callEnd) {
			add(c)
		}
	}
	if len(named) == 0 {
		// The oracle may key a call at its callee, as for a call FIR records alone.
		for _, c := range rf.callees[offset] {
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
			return 0, 0, fmt.Errorf("no %d-byte call to %q starts there", span, name)
		}
		return 0, 0, fmt.Errorf("no call to %q starts there", name)
	default:
		return 0, 0, fmt.Errorf("%d calls to %q start there", len(named), name)
	}
}

// workspaceRename builds the per-file edit groups for a workspace rename of
// the resolved declarations, editing each call's callee identifier. It
// returns nil when there is no reference to edit so the handler can drop to
// the textual fallback, and an error naming file:line when a reference cannot
// be mapped to the old name in the file's current text, so no edit is
// written blind.
func workspaceRename(idx *oracle.Index, candidates []*oracle.DeclLocation, name, newName string, load renameFileLoader) (map[string][]TextEdit, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	files := map[string]*renameFile{}
	seen := map[string]map[[2]int]bool{}
	changes := map[string][]TextEdit{}
	for _, decl := range candidates {
		if decl == nil {
			continue
		}
		for _, ref := range idx.FindReferencesByFQN(decl.FQN) {
			if ref.File == "" || ref.Line == 0 {
				continue
			}
			rf, ok := files[ref.File]
			if !ok {
				uri, file, err := load(ref.File)
				if err != nil {
					return nil, fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
				}
				if file == nil || file.FlatTree == nil {
					return nil, fmt.Errorf("cannot rename %q: %s:%d: the file does not parse", name, ref.File, ref.Line)
				}
				rf = newRenameFile(uri, file)
				files[ref.File] = rf
				seen[ref.File] = map[[2]int]bool{}
			}
			start, end, err := rf.calleeSpan(ref, name)
			if err != nil {
				return nil, fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
			}
			if seen[ref.File][[2]int{start, end}] {
				continue
			}
			seen[ref.File][[2]int{start, end}] = true
			changes[rf.uri] = append(changes[rf.uri], TextEdit{
				Range:   Range{Start: rf.position(start), End: rf.position(end)},
				NewText: newName,
			})
		}
	}
	if len(changes) == 0 {
		return nil, nil
	}
	for path, rf := range files {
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

// verifyEdits checks that every edit range covers exactly name in the file's
// current text.
func (rf *renameFile) verifyEdits(edits []TextEdit, name string) error {
	content := rf.file.Content
	for _, e := range edits {
		start := rf.offset(int(e.Range.Start.Line), int(e.Range.Start.Character))
		end := rf.offset(int(e.Range.End.Line), int(e.Range.End.Character))
		if start < 0 || start > end || string(content[start:end]) != name {
			return fmt.Errorf("%d: the edit range does not cover %q", e.Range.Start.Line+1, name)
		}
	}
	return nil
}
