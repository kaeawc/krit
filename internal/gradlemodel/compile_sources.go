package gradlemodel

import (
	"path/filepath"
	"strings"
)

type compileSourceRef struct {
	projectIndex int
	setIndex     int
	fixtures     bool
}

type compileSourceSelection struct {
	model *Model
	// built holds project paths whose compiled outputs are on the classpath; they
	// are not compiled from source as dependency context.
	built    map[string]bool
	main     map[string][]compileSourceRef
	fixtures map[string][]compileSourceRef
	selected map[compileSourceRef]bool
	queue    []compileSourceRef
	resolved map[string]string
	resolver func(string) (string, error)
}

func (m *Model) CompileSourceDirs(scanPaths []string) []string {
	dirs, _ := m.CompileSourceContext(scanPaths)
	return dirs
}

func (m *Model) CompileSourceContext(scanPaths []string) (dirs []string, fallback bool) {
	return m.CompileSourceContextBuilt(scanPaths, nil)
}

// CompileSourceContextBuilt is CompileSourceContext for a scan that has the compiled
// outputs of the projects in built (see LoadProjectOutputs): a project dependency in
// built is resolved from those outputs instead of being compiled from its sources.
func (m *Model) CompileSourceContextBuilt(scanPaths []string, built map[string]bool) (dirs []string, fallback bool) {
	if m == nil {
		return nil, false
	}
	selection := newCompileSourceSelection(m)
	selection.built = built
	selection.match(scanPaths)
	if len(selection.queue) == 0 {
		return m.SourceDirs(), true
	}
	selection.expand()
	return selection.sourceDirs(), false
}

func newCompileSourceSelection(model *Model) *compileSourceSelection {
	selection := &compileSourceSelection{
		model: model, main: map[string][]compileSourceRef{},
		fixtures: map[string][]compileSourceRef{}, selected: map[compileSourceRef]bool{},
		resolved: map[string]string{}, resolver: resolvedSourcePath,
	}
	for projectIndex, project := range model.Projects {
		for setIndex, set := range project.SourceSets {
			if set.Platform != "" && set.Platform != "jvm" && set.Platform != "android" {
				continue
			}
			ref := compileSourceRef{projectIndex: projectIndex, setIndex: setIndex}
			switch set.Kind {
			case "main":
				selection.main[project.Path] = append(selection.main[project.Path], ref)
			case "testFixtures":
				selection.fixtures[project.Path] = append(selection.fixtures[project.Path], ref)
			}
		}
	}
	return selection
}

func (selection *compileSourceSelection) enqueue(ref compileSourceRef) {
	if !selection.selected[ref] {
		selection.selected[ref] = true
		selection.queue = append(selection.queue, ref)
	}
}

func (selection *compileSourceSelection) match(paths []string) {
	resolvedPaths := make([]string, 0, len(paths))
	for _, path := range paths {
		resolvedPaths = append(resolvedPaths, selection.resolvePath(path))
	}
	for projectIndex, project := range selection.model.Projects {
		for setIndex, set := range project.SourceSets {
			if selection.sourceSetOverlaps(set, resolvedPaths) {
				selection.enqueue(compileSourceRef{projectIndex, setIndex, set.Kind == "test" || set.Kind == "androidTest" || set.Kind == "testFixtures"})
			}
		}
	}
}

func (selection *compileSourceSelection) resolvePath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, ok := selection.resolved[path]; ok {
		return resolved
	}
	resolved, err := selection.resolver(path)
	if err != nil {
		resolved = ""
	}
	selection.resolved[path] = resolved
	return resolved
}

func (selection *compileSourceSelection) sourceSetOverlaps(set SourceSet, paths []string) bool {
	roots := append(append([]string(nil), set.SourceDirs...), set.GeneratedSourceDirs...)
	for _, root := range roots {
		resolvedRoot := selection.resolvePath(root)
		for _, path := range paths {
			if !sourcePathsOverlap(resolvedRoot, path) {
				continue
			}
			// A set that lists its files (a Bazel target, #1775) can share its directory with other
			// targets: a path below the directory selects it only when it is or holds one of its files.
			if len(set.SourceFiles) > 0 && isUnder(path, resolvedRoot) && !selection.holdsListedFile(set, path) {
				continue
			}
			return true
		}
	}
	return false
}

// holdsListedFile reports whether path is one of the set's listed files or a directory holding one.
func (selection *compileSourceSelection) holdsListedFile(set SourceSet, path string) bool {
	for _, file := range set.SourceFiles {
		resolved := selection.resolvePath(file)
		if resolved == path || isUnder(resolved, path) {
			return true
		}
	}
	return false
}

// isUnder reports whether path lies strictly below dir.
func isUnder(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (selection *compileSourceSelection) includeProject(path string, fixtures bool) {
	for _, ref := range selection.main[path] {
		ref.fixtures = fixtures
		selection.enqueue(ref)
	}
	if fixtures {
		for _, ref := range selection.fixtures[path] {
			ref.fixtures = true
			selection.enqueue(ref)
		}
	}
}

func (selection *compileSourceSelection) expand() {
	for queueIndex := 0; queueIndex < len(selection.queue); queueIndex++ {
		ref := selection.queue[queueIndex]
		project := selection.model.Projects[ref.projectIndex]
		set := project.SourceSets[ref.setIndex]
		if set.Kind != "main" {
			selection.includeProject(project.Path, ref.fixtures)
		}
		for _, dependency := range set.ProjectDeps {
			if selection.built[dependency] {
				continue
			}
			selection.includeProject(dependency, ref.fixtures)
		}
	}
}

// CompileContext returns the part of the model a scan of scanPaths compiles: the source sets whose
// roots overlap a scan path, with the dependency context CompileSourceContext adds. A scan that
// matches no source set gets the whole model, as CompileSourceContext falls back to all of it.
func (m *Model) CompileContext(scanPaths []string) *Model {
	if m == nil {
		return nil
	}
	selection := newCompileSourceSelection(m)
	selection.match(scanPaths)
	if len(selection.queue) == 0 {
		return m
	}
	selection.expand()
	return selection.contextModel()
}

// SourceSetsAt returns the part of the model whose source sets have a root overlapping one of
// paths, the source sets CompileContext starts from, without their dependency context. It
// returns nil when no source set matches.
func (m *Model) SourceSetsAt(paths []string) *Model {
	if m == nil {
		return nil
	}
	selection := newCompileSourceSelection(m)
	selection.match(paths)
	if len(selection.queue) == 0 {
		return nil
	}
	return selection.contextModel()
}

// SourceSetIDs lists the model's source sets as "<project>:<source set>", in model order.
func (m *Model) SourceSetIDs() []string {
	if m == nil {
		return nil
	}
	var ids []string
	for _, project := range m.Projects {
		for _, set := range project.SourceSets {
			ids = append(ids, project.Path+":"+set.Name)
		}
	}
	return ids
}

func (selection *compileSourceSelection) sourceDirs() []string {
	return selection.contextModel().SourceDirs()
}

// contextModel is the model restricted to the selected source sets.
func (selection *compileSourceSelection) contextModel() *Model {
	context := &Model{}
	for projectIndex, project := range selection.model.Projects {
		contextProject := project
		contextProject.SourceSets = nil
		for setIndex, set := range project.SourceSets {
			ref := compileSourceRef{projectIndex: projectIndex, setIndex: setIndex}
			fixtureRef := ref
			fixtureRef.fixtures = true
			if selection.selected[ref] || selection.selected[fixtureRef] {
				contextProject.SourceSets = append(contextProject.SourceSets, set)
			}
		}
		context.Projects = append(context.Projects, contextProject)
	}
	return context
}

func resolvedSourcePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

func sourcePathsOverlap(first, second string) bool {
	if first == "" || second == "" {
		return false
	}
	for _, pair := range [][2]string{{first, second}, {second, first}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
