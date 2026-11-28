package rules

import (
	"strconv"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/scanner"
)

// unusedVariableReferenceTypes are the node types a reference to a local can
// take, in the order unusedVariableUsage tries them.
var unusedVariableReferenceTypes = []string{"simple_identifier", "type_identifier", "interpolated_identifier", "line_str_ref", "multi_line_str_ref"}

// unusedVariableScopeIndex holds, for one lookup scope, every node the
// per-declaration checks look at, grouped by the name it refers to or
// declares. Each list keeps the order of the scope walk it replaces, so the
// first decisive node is the same one. Without it every declaration walked
// its whole scope several times: O(declarations × scope size), 72 s on a
// 28k-line block (#2030).
type unusedVariableScopeIndex struct {
	// refs[i][name] lists the unusedVariableReferenceTypes[i] nodes whose
	// reference name is name, in walk order.
	refs []map[string][]uint32
	// decls lists the declaration candidates (property_declaration,
	// variable_declaration, parameter) by declared name, in walk order.
	decls map[string][]uint32
	// softKeyword lists the start bytes of soft-keyword calls and accessor
	// tokens that mention name (softKeywordCallMentions).
	softKeyword map[string][]uint32
	// misLexed lists the start bytes of tests that lex `!name` as a negated
	// is/in check (unusedVariableMisLexedNegationUses).
	misLexed map[string][]uint32
}

func unusedVariableScopeIndexFor(file *scanner.File, scope uint32) *unusedVariableScopeIndex {
	return filefacts.FileFact(fileFactsCache(), file, slotUnusedVariableScopeIndex+":"+strconv.FormatUint(uint64(scope), 10), func() *unusedVariableScopeIndex {
		return buildUnusedVariableScopeIndex(file, scope)
	})
}

func buildUnusedVariableScopeIndex(file *scanner.File, scope uint32) *unusedVariableScopeIndex {
	idx := &unusedVariableScopeIndex{
		refs:        make([]map[string][]uint32, len(unusedVariableReferenceTypes)),
		decls:       map[string][]uint32{},
		softKeyword: map[string][]uint32{},
		misLexed:    map[string][]uint32{},
	}
	for i, nodeType := range unusedVariableReferenceTypes {
		byName := map[string][]uint32{}
		file.FlatWalkNodes(scope, nodeType, func(candidate uint32) {
			if name := unusedVariableReferenceName(file, candidate); name != "" {
				byName[name] = append(byName[name], candidate)
			}
		})
		idx.refs[i] = byName
	}
	file.FlatWalkAllNodes(scope, func(candidate uint32) {
		if name := unusedVariableDeclaredName(file, candidate); name != "" {
			idx.decls[name] = append(idx.decls[name], candidate)
		}
	})
	file.FlatWalkNodes(scope, "property_declaration", func(prop uint32) {
		callee, args, ok := softKeywordCallParts(file, prop)
		if !ok {
			return
		}
		start := file.FlatStartByte(prop)
		idx.softKeyword[callee] = append(idx.softKeyword[callee], start)
		for _, arg := range args {
			if name := unusedVariableIdentifierName(file, arg); name != "" {
				idx.softKeyword[name] = append(idx.softKeyword[name], start)
			}
		}
	})
	for _, accessor := range []string{"setter", "getter"} {
		file.FlatWalkNodes(scope, accessor, func(n uint32) {
			text := file.FlatNodeText(n)
			idx.softKeyword[text] = append(idx.softKeyword[text], file.FlatStartByte(n))
		})
	}
	for _, testType := range []string{"type_test", "range_test", "check_expression"} {
		file.FlatWalkNodes(scope, testType, func(test uint32) {
			if misLexed, ok := misLexedNegatedIdentifierFlat(file, test); ok {
				idx.misLexed[misLexed] = append(idx.misLexed[misLexed], file.FlatStartByte(test))
			}
		})
	}
	return idx
}

// unusedVariableDeclaredName is the name unusedVariableDeclarationNameNode
// matches for candidate, or "" when candidate declares no single name.
func unusedVariableDeclaredName(file *scanner.File, candidate uint32) string {
	var ident uint32
	switch file.FlatType(candidate) {
	case "property_declaration":
		if _, ok := file.FlatFindChild(candidate, "multi_variable_declaration"); ok {
			return ""
		}
		varDecl, _ := file.FlatFindChild(candidate, "variable_declaration")
		if varDecl == 0 {
			return ""
		}
		ident, _ = file.FlatFindChild(varDecl, "simple_identifier")
	case "variable_declaration", "parameter":
		ident, _ = file.FlatFindChild(candidate, "simple_identifier")
	default:
		return ""
	}
	if ident == 0 {
		return ""
	}
	return unusedVariableIdentifierName(file, ident)
}

// anyAtOrAfter reports whether starts holds a start byte >= from.
func anyAtOrAfter(starts []uint32, from uint32) bool {
	for _, s := range starts {
		if s >= from {
			return true
		}
	}
	return false
}
