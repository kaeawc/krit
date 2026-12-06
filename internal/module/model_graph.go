package module

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// modelFile is the part of a krit model file (internal/gradlemodel) that names
// the build's Bazel targets, their files and the targets they depend on.
type modelFile struct {
	Projects []modelProject `json:"projects"`
}

type modelProject struct {
	Path string `json:"path"`
	Dir  string `json:"dir"`
	// BuildFile is the target's BUILD file (krit_aspect and
	// krit_project_report write it).
	BuildFile  string           `json:"buildFile"`
	SourceSets []modelSourceSet `json:"sourceSets"`
}

type modelSourceSet struct {
	Kind        string   `json:"kind"`
	SourceFiles []string `json:"sourceFiles"`
	ProjectDeps []string `json:"projectDeps"`
	// Exports are the deps the target re-exports: a target that depends on
	// it compiles against them too (Bazel's `exports`).
	Exports []string `json:"exports"`
}

// LoadBazelModuleGraph builds the module graph of the Bazel targets in the
// krit model file that krit_project_report writes and passes with
// --module-graph-model (#1694), since its action sees no BUILD files. Each
// main-repository target is one module, as each is one Kotlin compilation
// unit: its path is the label ("//app:lib"), its source roots are the target's
// own files, and its edges are its projectDeps plus whatever those targets
// export, transitively. A target with no sources, such as an exports-only
// facade, stays a node so the edges through it hold. Relative paths in the
// model are relative to the working directory, the Bazel execroot. Labels of
// other repositories ("@maven//:dep") and Gradle paths are skipped. Returns
// nil and no error when the model names no Bazel target.
func LoadBazelModuleGraph(modelPath string) (*Graph, error) {
	data, err := os.ReadFile(modelPath)
	if err != nil {
		return nil, fmt.Errorf("module graph model: %w", err)
	}
	var file modelFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("module graph model %s: %w", modelPath, err)
	}
	root, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("module graph model: %w", err)
	}
	b := modelGraphBuilder{
		graph:   NewModuleGraph(root),
		direct:  map[string][]modelEdge{},
		exports: map[string][]string{},
		mainSrc: map[string]map[string]bool{},
	}
	b.graph.BuildSystem = BuildSystemBazel
	b.graph.files = map[string][]string{}
	b.graph.depsFromModel = true
	projects := slices.Clone(file.Projects)
	slices.SortStableFunc(projects, func(x, y modelProject) int { return strings.Compare(x.Path, y.Path) })
	for _, project := range projects {
		b.addProject(project)
	}
	if len(b.graph.Modules) == 0 {
		return nil, nil
	}
	b.orderFileOwners()
	for _, label := range slices.Sorted(maps.Keys(b.direct)) {
		b.link(label)
	}
	for path := range b.graph.Consumers {
		slices.Sort(b.graph.Consumers[path])
	}
	return b.graph, nil
}

// modelEdge is a target's dep as the model lists it.
type modelEdge struct {
	label string
	test  bool
}

type modelGraphBuilder struct {
	graph   *Graph
	direct  map[string][]modelEdge // label -> its projectDeps
	exports map[string][]string    // label -> the targets it exports
	// mainSrc maps a file to the targets that list it in a main source set.
	mainSrc map[string]map[string]bool
}

// addProject adds a main-repository target's module, files, deps and exports.
func (b *modelGraphBuilder) addProject(project modelProject) {
	label := project.Path
	if !isMainRepoLabel(label) {
		return
	}
	m := b.graph.Modules[label]
	if m == nil {
		dir, err := filepath.Abs(cmp.Or(project.Dir, "."))
		if err != nil {
			return
		}
		m = &Module{Path: label, Dir: dir, BuildFile: bazelBuildFile(dir, project.BuildFile)}
		b.graph.Modules[label] = m
	}
	for _, set := range project.SourceSets {
		for _, src := range set.SourceFiles {
			abs, err := filepath.Abs(src)
			if err != nil {
				continue
			}
			m.SourceRoots = append(m.SourceRoots, abs)
			if set.Kind != "test" {
				if b.mainSrc[abs] == nil {
					b.mainSrc[abs] = map[string]bool{}
				}
				b.mainSrc[abs][label] = true
			}
			// Each target that compiles the file is recorded, so its
			// declarations count the target's uses (FileUsers) and its
			// references count in the target's index (BuildPerModuleIndex).
			if !slices.Contains(b.graph.files[abs], label) {
				b.graph.files[abs] = append(b.graph.files[abs], label)
			}
		}
		for _, dep := range mainRepoLabels(set.ProjectDeps, label) {
			b.direct[label] = append(b.direct[label], modelEdge{dep, set.Kind == "test"})
		}
		b.exports[label] = append(b.exports[label], mainRepoLabels(set.Exports, label)...)
	}
}

// orderFileOwners puts the owner of each file first: the first target by
// label that lists it in a main source set, else the first test target by
// label. A library's declarations are then reported in the library, not in a
// test that also compiles them.
func (b *modelGraphBuilder) orderFileOwners() {
	for abs, mods := range b.graph.files {
		main := b.mainSrc[abs]
		slices.SortStableFunc(mods, func(x, y string) int { return boolCompare(!main[x], !main[y]) })
	}
}

// link gives label's module an edge to each dep and to what the dep
// exports, transitively.
func (b *modelGraphBuilder) link(label string) {
	m := b.graph.Modules[label]
	seen := map[modelEdge]bool{}
	for _, d := range b.direct[label] {
		for _, target := range exportClosure(d.label, b.exports) {
			e := modelEdge{target, d.test}
			if target == label || seen[e] {
				continue
			}
			seen[e] = true
			m.Dependencies = append(m.Dependencies, Dependency{ModulePath: target, Configuration: "deps", Test: d.test})
		}
	}
	// A main edge makes the test edge to the same target redundant.
	m.Dependencies = slices.DeleteFunc(m.Dependencies, func(dep Dependency) bool {
		return dep.Test && seen[modelEdge{dep.ModulePath, false}]
	})
	slices.SortFunc(m.Dependencies, func(x, y Dependency) int {
		if c := strings.Compare(x.ModulePath, y.ModulePath); c != 0 {
			return c
		}
		return boolCompare(x.Test, y.Test)
	})
	for _, dep := range m.Dependencies {
		b.graph.Consumers[dep.ModulePath] = append(b.graph.Consumers[dep.ModulePath], label)
	}
}

// bazelBuildFile is the absolute path of a target's BUILD file: the model's,
// else BUILD.bazel or BUILD in its package directory, else BUILD.bazel there.
// An action sees no BUILD files, so only the model's is certain.
func bazelBuildFile(dir, fromModel string) string {
	if fromModel != "" {
		if abs, err := filepath.Abs(fromModel); err == nil {
			return abs
		}
	}
	for _, name := range []string{"BUILD.bazel", "BUILD"} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return filepath.Join(dir, "BUILD.bazel")
}

// mainRepoLabels is the main-repository labels of labels other than self.
func mainRepoLabels(labels []string, self string) []string {
	var out []string
	for _, l := range labels {
		if isMainRepoLabel(l) && l != self {
			out = append(out, l)
		}
	}
	return out
}

// exportClosure is label and every target it exports, transitively, in
// first-seen order.
func exportClosure(label string, exports map[string][]string) []string {
	out := []string{label}
	seen := map[string]bool{label: true}
	for i := 0; i < len(out); i++ {
		for _, exp := range exports[out[i]] {
			if !seen[exp] {
				seen[exp] = true
				out = append(out, exp)
			}
		}
	}
	return out
}

// isMainRepoLabel reports whether label is a main-repository Bazel label
// ("//app/src:lib", "//:lib").
func isMainRepoLabel(label string) bool {
	return strings.HasPrefix(label, "//")
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}
