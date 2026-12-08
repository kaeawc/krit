package lsp

// source_set_scope.go — limits definition, hover, references and rename that resolved a symbol
// by its simple name to the source sets of the build model that can see each
// candidate declaration (#2313). A declaration the oracle resolved by FQN is
// exact already and is not filtered.

import (
	"path/filepath"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
)

// resolveVisibleSymbol is resolveSymbolAtPosition with simple-name
// candidates narrowed to those the document's source set can see.
func (s *Server) resolveVisibleSymbol(idx *oracle.Index, file *scanner.File, uri string, pos Position) (resolvedSymbol, bool) {
	res, ok := resolveSymbolAtPosition(idx, file, uri, pos)
	if !ok {
		return res, false
	}
	path := uriToPath(uri)
	return s.sourceSetScope(path).narrow(res, path), true
}

// sourceSetScope answers, for one request, whether a file can see a
// declaration. A nil scope sees everything.
type sourceSetScope struct {
	model   *gradlemodel.Model
	setsFor map[string][]string
	seeing  map[string]map[string]bool
	unknown map[string]bool
}

// sourceSetScope returns the scope of the build model of the file at path, or
// nil when the file has no readable model.
func (s *Server) sourceSetScope(path string) *sourceSetScope {
	if s.fir == nil || s.fir.models == nil || path == "" {
		return nil
	}
	model := s.fir.models.modelAt(path)
	if model == nil {
		return nil
	}
	return &sourceSetScope{model: model, setsFor: map[string][]string{}, seeing: map[string]map[string]bool{}, unknown: map[string]bool{}}
}

// sees reports whether a file in file's source sets can see the declaration
// in declFile. It is true when either file is in no source set or the model
// cannot tell who sees the declaration's source set.
func (sc *sourceSetScope) sees(file, declFile string) bool {
	if sc == nil || file == "" || declFile == "" {
		return true
	}
	declSets, fileSets := sc.sourceSets(declFile), sc.sourceSets(file)
	if len(declSets) == 0 || len(fileSets) == 0 {
		return true
	}
	for _, declSet := range declSets {
		seeing, ok := sc.seeingOf(declSet)
		if !ok {
			return true
		}
		for _, fileSet := range fileSets {
			if seeing[fileSet] {
				return true
			}
		}
	}
	return false
}

func (sc *sourceSetScope) sourceSets(path string) []string {
	if sets, ok := sc.setsFor[path]; ok {
		return sets
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	sets := sc.model.SourceSetIDsFor(abs)
	sc.setsFor[path] = sets
	return sets
}

func (sc *sourceSetScope) seeingOf(id string) (map[string]bool, bool) {
	if sc.unknown[id] {
		return nil, false
	}
	if seeing, ok := sc.seeing[id]; ok {
		return seeing, true
	}
	seeing, ok := sc.model.SourceSetsSeeing(id)
	if !ok {
		sc.unknown[id] = true
		return nil, false
	}
	sc.seeing[id] = seeing
	return seeing, true
}

// narrow keeps the simple-name candidates of res that the file at path can
// see. It leaves res unchanged when the oracle resolved it by name lookup or
// when no candidate is visible, as a model that misses a source set should
// not hide the only match.
func (sc *sourceSetScope) narrow(res resolvedSymbol, path string) resolvedSymbol {
	if sc == nil || !res.bySimpleName {
		return res
	}
	var visible []*oracle.DeclLocation
	for _, decl := range res.decls {
		if sc.sees(path, decl.File) {
			visible = append(visible, decl)
		}
	}
	if len(visible) == 0 || len(visible) == len(res.decls) {
		return res
	}
	return finish(res, visible)
}

// referenceFilter keeps the references of res's declarations in files that
// can see them, or returns nil, which keeps every reference, when res is not a
// simple-name resolution.
func (sc *sourceSetScope) referenceFilter(res resolvedSymbol) referenceFilter {
	if sc == nil || !res.bySimpleName {
		return nil
	}
	return func(decl *oracle.DeclLocation, ref oracle.ReferenceLocation) bool {
		return sc.sees(ref.File, decl.File)
	}
}

// referenceFilter reports whether a reference of decl is kept. A nil filter
// keeps every reference.
type referenceFilter func(decl *oracle.DeclLocation, ref oracle.ReferenceLocation) bool

func (keep referenceFilter) keeps(decl *oracle.DeclLocation, ref oracle.ReferenceLocation) bool {
	return keep == nil || keep(decl, ref)
}
