package pipeline

import (
	"path/filepath"
	"sort"
	"strings"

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
	deps := resourceModuleDeps(graph)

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
		reached := make([]string, 0, len(deps[name]))
		for dep := range deps[name] {
			reached = append(reached, dep)
		}
		sort.Strings(reached)
		lines = append(lines, name+"|"+filepath.ToSlash(rel)+"|"+strings.Join(reached, ","))
	}
	resolve := func(path string) (string, map[string]bool, bool) {
		mod := graph.FileToModule(path)
		return mod, deps[mod], true
	}
	return resolve, finishRtlFingerprint(lines)
}

// resourceModuleDeps returns, per module, the modules it reaches through local dependencies that put their
// resources into its own, transitively, itself excluded.
func resourceModuleDeps(graph *module.Graph) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(graph.Modules))
	for start := range graph.Modules {
		seen := map[string]bool{}
		queue := []string{start}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dep := range graph.Modules[cur].Dependencies {
				if _, ok := graph.Modules[dep.ModulePath]; ok && dep.ModulePath != start && !seen[dep.ModulePath] &&
					!dep.Test && rtlDependencyConfig(dep.Configuration) {
					seen[dep.ModulePath] = true
					queue = append(queue, dep.ModulePath)
				}
			}
		}
		out[start] = seen
	}
	return out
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
