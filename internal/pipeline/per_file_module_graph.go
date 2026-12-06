package pipeline

import (
	"context"
	"os"

	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// readsPerFileModuleGraph reports whether an active per-file rule reads api.Context.ResourceModulesFor
// (rules.PerFileModuleGraphRuleIDs). Only then does the per-file dispatch get the module graph, and only then do the
// per-file keys fold it in (#2229).
func readsPerFileModuleGraph(active []*api.Rule) bool {
	for _, id := range rules.PerFileModuleGraphRuleIDs() {
		if anyRuleNamed(active, id) {
			return true
		}
	}
	return false
}

// setPerFileModuleGraph hands the per-file dispatcher the module and the modules it depends on for each file, from
// the graph the index phase discovered and parsed. It does nothing unless a rule reads it.
func setPerFileModuleGraph(d *rules.Dispatcher, active []*api.Rule, graph *module.Graph) {
	if d == nil || graph == nil || len(graph.Modules) == 0 || !readsPerFileModuleGraph(active) {
		return
	}
	resolve, _ := resourceModulesResolver(graph.RootDir, graph)
	d.SetResourceModulesResolver(resolve)
}

// parsePerFileModuleGraph parses the dependencies of the graph the index phase discovered when a per-file rule
// reads them. Parsing is done once per graph (module.ParseAllDependencies), so the module-aware phases reuse it.
func parsePerFileModuleGraph(in IndexInput, graph *module.Graph) {
	if graph == nil || len(graph.Modules) == 0 || !readsPerFileModuleGraph(in.ActiveRules) {
		return
	}
	if err := module.ParseAllDependencies(graph); err != nil {
		in.warnf("warning: some module dependencies could not be read: %v\n", err)
	}
}

// moduleScanRoot is the folder module discovery starts from for a scan of paths, as the index phase picks it.
func moduleScanRoot(paths []string) string {
	if len(paths) > 0 {
		return paths[0]
	}
	return "."
}

// perFileModuleGraphMemo shares perFileModuleGraphFingerprint between the rule hashes of one run.
var perFileModuleGraphMemo runScoped[string]

// perFileModuleGraphFingerprint is the fingerprint of what setPerFileModuleGraph answers for the module graph of a
// scan rooted at scanRoot (or read from modelPath): each module's directory, relative to the build root, and its
// direct dependency edges, plus the model file's content digest for a model graph. It is computed once per run.
func perFileModuleGraphFingerprint(scanRoot, modelPath string) string {
	return perFileModuleGraphMemo.get(scanRoot+"\x00"+modelPath, func() string {
		var (
			graph *module.Graph
			err   error
		)
		if modelPath != "" {
			graph, err = module.LoadBazelModuleGraph(modelPath)
		} else {
			graph, err = module.DiscoverModuleLayout(context.Background(), scanRoot)
		}
		if err != nil || graph == nil || len(graph.Modules) == 0 {
			return "none"
		}
		_ = module.ParseAllDependencies(graph)
		_, fingerprint := resourceModulesResolver(graph.RootDir, graph)
		if modelPath != "" {
			// A model lists the files of each target, which decide the module of a file as much as the edges do.
			data, err := os.ReadFile(modelPath)
			if err != nil {
				return "none"
			}
			fingerprint += "|model=" + hashutil.HashHex(data)
		}
		return fingerprint
	})
}

// withPerFileModuleGraph folds the module graph into a rule hash when an active per-file rule reads it, so the
// per-file cache, the findings bundle and the cross-file findings cache miss once a build file changes a module or a
// dependency edge. Without such a rule the hash is unchanged.
func withPerFileModuleGraph(ruleHash string, active []*api.Rule, scanPaths []string, modelPath string) string {
	if !readsPerFileModuleGraph(active) {
		return ruleHash
	}
	return hashutil.HashHex([]byte(ruleHash + "|filemodules=" + perFileModuleGraphFingerprint(moduleScanRoot(scanPaths), modelPath)))[:16]
}
