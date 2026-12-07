package lsp

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

// maxWorkspaceSymbolResults caps the entries one workspace/symbol request returns.
const maxWorkspaceSymbolResults = 200

// workspaceSymbolIndexWait bounds how long a request waits for a building index.
const workspaceSymbolIndexWait = 300 * time.Millisecond

// handleWorkspaceSymbol answers workspace/symbol from the workspace index.
// It returns an empty list when the index is not ready within a short wait.
func (s *Server) handleWorkspaceSymbol(req *Request) {
	var params WorkspaceSymbolParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.log.Warn("workspace/symbol params error", "err", err)
		s.sendResponse(req.ID, []SymbolInformation{}, nil)
		return
	}
	idx := s.waitForOracleIndex(workspaceSymbolIndexWait)
	if idx == nil {
		s.sendResponse(req.ID, []SymbolInformation{}, nil)
		return
	}
	s.sendResponse(req.ID, workspaceSymbols(idx, params.Query, maxWorkspaceSymbolResults), nil)
}

type workspaceSymbolMatch struct {
	decl   *oracle.DeclLocation
	name   string
	prefix bool
}

// workspaceSymbols returns up to limit source declarations whose simple name
// matches query as a case-insensitive subsequence, prefix matches first.
func workspaceSymbols(idx *oracle.Index, query string, limit int) []SymbolInformation {
	q := strings.ToLower(query)
	var matches []workspaceSymbolMatch
	containers := map[string]string{}
	idx.ForEachDeclaration(func(d *oracle.DeclLocation) bool {
		if d == nil || d.File == "" {
			return true
		}
		if _, ok := workspaceSymbolKind(d.Kind, false); !ok {
			return true
		}
		name := simpleDeclName(d.FQN)
		if name == "" {
			return true
		}
		lower := strings.ToLower(name)
		if !isSubsequence(q, lower) {
			return true
		}
		matches = append(matches, workspaceSymbolMatch{decl: d, name: name, prefix: strings.HasPrefix(lower, q)})
		if container := containerFQN(d.FQN); container != "" {
			containers[container] = ""
		}
		return true
	})
	for fqn := range containers {
		if c, ok := idx.FindDeclarationByFQN(fqn); ok {
			containers[fqn] = c.Kind
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.prefix != b.prefix {
			return a.prefix
		}
		if len(a.name) != len(b.name) {
			return len(a.name) < len(b.name)
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.decl.FQN < b.decl.FQN
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]SymbolInformation, 0, len(matches))
	for _, m := range matches {
		container := containerFQN(m.decl.FQN)
		kind, _ := workspaceSymbolKind(m.decl.Kind, containers[container] != "")
		out = append(out, SymbolInformation{
			Name:          m.name,
			Kind:          kind,
			Location:      declLocation(m.decl),
			ContainerName: container,
		})
	}
	return out
}

// workspaceSymbolKind maps an index declaration kind to an LSP SymbolKind.
// It reports false for kinds that are not user-facing symbols, such as constructors.
func workspaceSymbolKind(kind string, member bool) (int, bool) {
	switch kind {
	case "class", "object", "record", "annotation", "sealed class":
		return SymbolKindClass, true
	case "interface", "sealed interface":
		return SymbolKindInterface, true
	case "enum", "enum class":
		return SymbolKindEnum, true
	case "function", "method":
		if member {
			return SymbolKindMethod, true
		}
		return SymbolKindFunction, true
	case "property":
		return SymbolKindProperty, true
	case "field":
		return SymbolKindField, true
	default:
		return 0, false
	}
}

func simpleDeclName(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

// containerFQN returns the package or enclosing class of fqn, or "" at top level.
func containerFQN(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[:i]
	}
	return ""
}

// isSubsequence reports whether every rune of sub appears in s in order.
func isSubsequence(sub, s string) bool {
	if sub == "" {
		return true
	}
	rs := []rune(sub)
	i := 0
	for _, r := range s {
		if r == rs[i] {
			i++
			if i == len(rs) {
				return true
			}
		}
	}
	return false
}
