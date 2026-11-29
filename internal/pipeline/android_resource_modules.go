package pipeline

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/rules"
)

// withResourceModules hands the dispatcher, when a rule reads it, which Gradle module owns a file and which modules
// that module's resources come from, and folds the answers into the cache key so cached findings follow a change to
// the module list or the dependency edges.
func (in AndroidInput) withResourceModules() AndroidInput {
	if in.Dispatcher == nil || in.Project == nil {
		return in
	}
	active := false
	for _, id := range rules.ResourceModuleRuleIDs() {
		active = active || anyRuleNamed(in.ActiveRules, id)
	}
	if !active {
		return in
	}
	resolve, fingerprint := in.moduleGraphs.projectResourceModules(in.Project.GradlePaths)
	in.Dispatcher.SetResourceModulesResolver(resolve)
	if in.RuleHash != "" {
		in.RuleHash += "|resmod=" + fingerprint
	}
	return in
}

// projectResourceModules builds the module graph of the scanned Gradle build and returns a resolver from a path to
// its module and that module's transitive local dependencies (as rtlDependencyConfig counts them: not test, kapt,
// ksp, annotation processors or lint checks), with a fingerprint of everything the answers depend on. Module
// directories enter the fingerprint relative to the build root, so it is the same for a checkout at another path.
// Without a Gradle build the resolver answers ok false.
func projectResourceModules(gradlePaths []string) (func(string) (string, map[string]bool, bool), string) {
	return (*moduleGraphMemo)(nil).projectResourceModules(gradlePaths)
}

// projectResourceModules is projectResourceModules reading the module graph through the memo.
func (m *moduleGraphMemo) projectResourceModules(gradlePaths []string) (func(string) (string, map[string]bool, bool), string) {
	none := func(string) (string, map[string]bool, bool) { return "", nil, false }
	if len(gradlePaths) == 0 {
		return none, "none"
	}
	root := findGradleRoot(filepath.Dir(gradlePaths[0]))
	if root == "" {
		return none, "none"
	}
	graph := m.parsedModuleGraph(root, gradlePaths)
	if len(graph.Modules) == 0 {
		return none, "none"
	}
	return resourceModulesResolver(root, graph)
}

// resourceModulesResolver answers projectResourceModules for a parsed module graph rooted at root. The fingerprint
// lists each module's direct filtered edges, which decide what it reaches, so it costs O(edges); a module's closure
// is computed on its first lookup and kept, since the dispatcher asks from several workers about few modules.
func resourceModulesResolver(root string, graph *module.Graph) (func(string) (string, map[string]bool, bool), string) {
	edges := resourceModuleEdges(graph)
	names := make([]string, 0, len(graph.Modules))
	for name := range graph.Modules {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		rel, err := filepath.Rel(root, graph.Modules[name].Dir)
		if err != nil {
			rel = graph.Modules[name].Dir
		}
		lines = append(lines, name+"|"+filepath.ToSlash(rel)+"|"+strings.Join(edges[name], ","))
	}
	var mu sync.Mutex
	closures := map[string]map[string]bool{}
	reached := func(mod string) map[string]bool {
		mu.Lock()
		defer mu.Unlock()
		if deps, ok := closures[mod]; ok {
			return deps
		}
		deps := resourceModuleClosure(edges, mod)
		closures[mod] = deps
		return deps
	}
	resolve := func(path string) (string, map[string]bool, bool) {
		mod := graph.FileToModule(path)
		if mod == "" {
			return "", nil, true
		}
		return mod, reached(mod), true
	}
	return resolve, finishRtlFingerprint(lines)
}

// resourceModuleEdges returns, per module, its direct dependencies on modules of the graph that put their resources
// into its own (not test, kapt, ksp, annotation processors or lint checks), sorted and without repeats.
func resourceModuleEdges(graph *module.Graph) map[string][]string {
	out := make(map[string][]string, len(graph.Modules))
	for name, m := range graph.Modules {
		seen := map[string]bool{}
		var deps []string
		for _, dep := range m.Dependencies {
			if _, ok := graph.Modules[dep.ModulePath]; ok && dep.ModulePath != name && !seen[dep.ModulePath] &&
				!dep.Test && rtlDependencyConfig(dep.Configuration) {
				seen[dep.ModulePath] = true
				deps = append(deps, dep.ModulePath)
			}
		}
		sort.Strings(deps)
		out[name] = deps
	}
	return out
}

// resourceModuleClosure returns the modules start reaches through edges, transitively, itself excluded.
func resourceModuleClosure(edges map[string][]string, start string) map[string]bool {
	seen := map[string]bool{}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range edges[cur] {
			if dep != start && !seen[dep] {
				seen[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return seen
}

// moduleGraphMemo holds the module graph of one Android phase run, so the resolvers that need it build and parse it
// once. A nil memo builds it on every call.
type moduleGraphMemo struct {
	key   string
	graph *module.Graph
}

// parsedModuleGraph returns rtlModuleGraph(root, gradlePaths) with its dependency edges parsed. The resolvers only
// read the graph.
func (m *moduleGraphMemo) parsedModuleGraph(root string, gradlePaths []string) *module.Graph {
	key := root + "\x00" + strings.Join(gradlePaths, "\x00")
	if m != nil && m.graph != nil && m.key == key {
		return m.graph
	}
	graph := rtlModuleGraph(root, gradlePaths)
	if len(graph.Modules) > 0 {
		_ = module.ParseAllDependencies(graph)
	}
	if m != nil {
		m.key, m.graph = key, graph
	}
	return graph
}
