package gradlemodel

// visibility.go — which source sets can see a declaration (#2313): the
// inverse of the dependency context CompileContext adds to a source set.

import "path/filepath"

// SourceSetIDsFor lists, as "<project>:<source set>", the source sets that
// compile path, in model order. It does not resolve symlinks.
func (m *Model) SourceSetIDsFor(path string) []string {
	if m == nil || path == "" {
		return nil
	}
	var ids []string
	for i := range m.Projects {
		project := &m.Projects[i]
		for _, set := range project.sourceSetsCompiling(path) {
			ids = append(ids, project.Path+":"+set.Name)
		}
	}
	return ids
}

// sourceSetsCompiling is the source sets of p that compile path. Unlike
// SourceSetsFor it keeps every source set with a root holding path, not only
// the deepest, as a main source set whose root holds another set's root also
// compiles that set's files. Source sets whose SourceFiles list path win over
// roots, as such a list is exact. A file under no root falls back to
// SourceSetsFor.
func (p *Project) sourceSetsCompiling(path string) []*SourceSet {
	path = filepath.Clean(path)
	var listed, rooted []*SourceSet
	for i := range p.SourceSets {
		set := &p.SourceSets[i]
		switch {
		case set.rootDepth(path) < 0:
		case len(set.SourceFiles) > 0:
			listed = append(listed, set)
		default:
			rooted = append(rooted, set)
		}
	}
	switch {
	case listed != nil:
		return listed
	case rooted != nil:
		return rooted
	}
	return p.SourceSetsFor(path)
}

// visibilityState is a source set reached with or without the test-fixtures
// flag that compileSourceSelection carries through its expansion.
type visibilityState struct {
	ref      compileSourceRef
	fixtures bool
}

// SourceSetsSeeing returns the IDs of the source sets whose CompileContext
// includes the source set id, id itself included: its dependents through
// project dependencies, and the test source sets of its project when id is a
// main or testFixtures source set. A testFixtures source set is also seen by
// every source set that depends on its project, as the model records
// implementation(testFixtures(project(":p"))) the same as a plain dependency
// on :p. The result may hold more source sets than really see id, never fewer.
// ok is false when id is not in the model or
// is a source set CompileContext never adds as a dependency (a non-JVM
// platform), so the caller cannot tell who sees it.
func (m *Model) SourceSetsSeeing(id string) (seeing map[string]bool, ok bool) {
	if m == nil {
		return nil, false
	}
	target, found := m.sourceSetRef(id)
	if !found {
		return nil, false
	}
	selection := newCompileSourceSelection(m)
	set := m.Projects[target.projectIndex].SourceSets[target.setIndex]
	var start []visibilityState
	switch {
	case !selection.includable(target):
		if set.Kind == "main" || set.Kind == "testFixtures" {
			return nil, false
		}
		start = []visibilityState{{target, startsWithFixtures(set)}}
	case set.Kind == "main":
		start = []visibilityState{{target, false}, {target, true}}
	default:
		start = []visibilityState{{target, true}}
	}
	requirers := m.projectRequirers()
	seen := map[visibilityState]bool{}
	queue := start
	for _, state := range start {
		seen[state] = true
	}
	seeing = map[string]bool{}
	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]
		project := m.Projects[state.ref.projectIndex]
		current := project.SourceSets[state.ref.setIndex]
		// A scan of a file in this source set starts from it with the flag its kind sets.
		if startsWithFixtures(current) == state.fixtures {
			seeing[project.Path+":"+current.Name] = true
		}
		// includeProject adds a main source set with either flag, a testFixtures one only with it.
		if !selection.includable(state.ref) || current.Kind == "testFixtures" && !state.fixtures {
			continue
		}
		flags := []bool{state.fixtures}
		if current.Kind == "testFixtures" {
			// The model cannot tell a testFixtures dependency from a plain one, so a requirer may see it without the flag.
			flags = []bool{true, false}
		}
		for _, requirer := range requirers[project.Path] {
			for _, fixtures := range flags {
				next := visibilityState{requirer, fixtures}
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
	}
	return seeing, true
}

// projectRequirers maps each project q to the source sets whose expansion
// includes q: q's own non-main source sets and the source sets that depend on q.
func (m *Model) projectRequirers() map[string][]compileSourceRef {
	requirers := map[string][]compileSourceRef{}
	for projectIndex, project := range m.Projects {
		for setIndex, candidate := range project.SourceSets {
			ref := compileSourceRef{projectIndex: projectIndex, setIndex: setIndex}
			if candidate.Kind != "main" {
				requirers[project.Path] = append(requirers[project.Path], ref)
			}
			for _, dependency := range candidate.ProjectDeps {
				requirers[dependency] = append(requirers[dependency], ref)
			}
		}
	}
	return requirers
}

// sourceSetRef finds the source set named "<project>:<source set>".
func (m *Model) sourceSetRef(id string) (compileSourceRef, bool) {
	for projectIndex, project := range m.Projects {
		for setIndex, set := range project.SourceSets {
			if project.Path+":"+set.Name == id {
				return compileSourceRef{projectIndex: projectIndex, setIndex: setIndex}, true
			}
		}
	}
	return compileSourceRef{}, false
}

// includable reports whether includeProject can add ref to another source
// set's context: a JVM or Android main or testFixtures source set.
func (selection *compileSourceSelection) includable(ref compileSourceRef) bool {
	path := selection.model.Projects[ref.projectIndex].Path
	for _, refs := range [][]compileSourceRef{selection.main[path], selection.fixtures[path]} {
		for _, candidate := range refs {
			if candidate.projectIndex == ref.projectIndex && candidate.setIndex == ref.setIndex {
				return true
			}
		}
	}
	return false
}

// startsWithFixtures is the test-fixtures flag match gives a source set.
func startsWithFixtures(set SourceSet) bool {
	return set.Kind == "test" || set.Kind == "androidTest" || set.Kind == "testFixtures"
}
