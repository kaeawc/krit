package lsp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
)

// renameFileLoader returns the parsed current text of the file at uri.
type renameFileLoader func(uri string) (*scanner.File, error)

// loadRenameFile returns the open buffer for uri when there is one, and the
// file on disk otherwise.
func (s *Server) loadRenameFile(uri string) (*scanner.File, error) {
	if file, ok := s.getDocumentFlatFile(uri); ok {
		return file, nil
	}
	s.docsMu.Lock()
	_, open := s.docs[uri]
	s.docsMu.Unlock()
	if open {
		return nil, errors.New("the open buffer does not parse")
	}
	path := uriToPath(uri)
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return s.workspace.ParseFile(context.Background(), path, content)
}

// calleeCandidate is the callee identifier of a call expression, with the
// call's byte span.
type calleeCandidate struct {
	ident              uint32
	callStart, callEnd int
}

// renameFile is a file a workspace rename edits, with its calls indexed by the
// byte offset where the call expression starts.
type renameFile struct {
	file  *scanner.File
	calls map[int][]calleeCandidate
}

func newRenameFile(file *scanner.File) *renameFile {
	rf := &renameFile{file: file, calls: map[int][]calleeCandidate{}}
	file.FlatWalkAllNodes(0, func(idx uint32) {
		ident := calleeIdentifier(file, idx)
		if ident == 0 {
			return
		}
		start := int(file.FlatStartByte(idx))
		rf.calls[start] = append(rf.calls[start], calleeCandidate{ident: ident, callStart: start, callEnd: int(file.FlatEndByte(idx))})
	})
	return rf
}

// calleeIdentifier returns the identifier naming the function a call node
// calls: `load` in `load()`, `repo.load()`, `repo?.load()` and `a load b`.
// It returns 0 for any other node.
func calleeIdentifier(file *scanner.File, idx uint32) uint32 {
	switch file.FlatType(idx) {
	case "call_expression":
		if file.FlatNamedChildCount(idx) == 0 {
			return 0
		}
		callee := file.FlatNamedChild(idx, 0)
		switch file.FlatType(callee) {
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

// calleeSpan returns the byte span of the identifier named name that a call
// reference recorded at ref calls. FIR keys a call by the start of the whole
// call expression, which for `repo.load()` is the receiver, so the span is
// found from the call expression that starts there, never from the column alone.
func (rf *renameFile) calleeSpan(ref oracle.ReferenceLocation, name string) (start, end int, err error) {
	content := rf.file.Content
	line := ref.Line - 1
	col := ref.Column - 1
	if line < 0 || col < 0 || (line > 0 && lineStartOffset(content, line) >= len(content)) {
		return 0, 0, errors.New("the position is past the end of the file")
	}
	offset := PositionToByteOffset(content, Position{Line: uint32(line), Character: uint32(col)})

	var named []calleeCandidate
	for _, c := range rf.calls[offset] {
		if rf.file.FlatNodeText(c.ident) == name {
			named = append(named, c)
		}
	}
	if span := ref.EndByte - ref.StartByte; span > 0 && len(named) > 1 {
		var sized []calleeCandidate
		for _, c := range named {
			if c.callEnd-c.callStart == span {
				sized = append(sized, c)
			}
		}
		if len(sized) > 0 {
			named = sized
		}
	}
	switch len(named) {
	case 1:
		return int(rf.file.FlatStartByte(named[0].ident)), int(rf.file.FlatEndByte(named[0].ident)), nil
	case 0:
		// The oracle may key a call at its callee, as for a call FIR records alone.
		if node := flatIdentifierNodeAtOffset(rf.file, offset); node != 0 &&
			int(rf.file.FlatStartByte(node)) == offset && rf.file.FlatNodeText(node) == name {
			return offset, int(rf.file.FlatEndByte(node)), nil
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
			uri := pathToURI(ref.File)
			rf, ok := files[uri]
			if !ok {
				file, err := load(uri)
				if err != nil {
					return nil, fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
				}
				if file == nil || file.FlatTree == nil {
					return nil, fmt.Errorf("cannot rename %q: %s:%d: the file does not parse", name, ref.File, ref.Line)
				}
				rf = newRenameFile(file)
				files[uri] = rf
				seen[uri] = map[[2]int]bool{}
			}
			start, end, err := rf.calleeSpan(ref, name)
			if err != nil {
				return nil, fmt.Errorf("cannot rename %q: %s:%d: %w", name, ref.File, ref.Line, err)
			}
			if seen[uri][[2]int{start, end}] {
				continue
			}
			seen[uri][[2]int{start, end}] = true
			content := string(rf.file.Content)
			changes[uri] = append(changes[uri], TextEdit{
				Range: Range{
					Start: byteOffsetToPosition(content, start),
					End:   byteOffsetToPosition(content, end),
				},
				NewText: newName,
			})
		}
	}
	if len(changes) == 0 {
		return nil, nil
	}
	for uri, edits := range changes {
		if err := verifyRenameEdits(files[uri].file, edits, name); err != nil {
			return nil, fmt.Errorf("cannot rename %q: %s:%w", name, uriToPath(uri), err)
		}
		sort.Slice(edits, func(i, j int) bool {
			a, b := edits[i].Range.Start, edits[j].Range.Start
			return a.Line < b.Line || a.Line == b.Line && a.Character < b.Character
		})
	}
	return changes, nil
}

// verifyRenameEdits checks that every edit range covers exactly name in the
// file's current text.
func verifyRenameEdits(file *scanner.File, edits []TextEdit, name string) error {
	for _, e := range edits {
		start := PositionToByteOffset(file.Content, e.Range.Start)
		end := PositionToByteOffset(file.Content, e.Range.End)
		if start > end || end > len(file.Content) || string(file.Content[start:end]) != name {
			return fmt.Errorf("%d: the edit range does not cover %q", e.Range.Start.Line+1, name)
		}
	}
	return nil
}
