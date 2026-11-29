package pipeline

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/module"
)

// syntheticModuleGraph builds n modules where each depends on the next three through implementation and api edges,
// a deep chain whose transitive closure is nearly the whole graph for the first modules.
func syntheticModuleGraph(root string, n int) *module.Graph {
	graph := module.NewModuleGraph(root)
	for i := 0; i < n; i++ {
		path := fmt.Sprintf(":m%04d", i)
		m := &module.Module{Path: path, Dir: filepath.Join(root, fmt.Sprintf("m%04d", i))}
		for d := 1; d <= 3 && i+d < n; d++ {
			config := "implementation"
			if d == 1 {
				config = "api"
			}
			m.Dependencies = append(m.Dependencies, module.Dependency{ModulePath: fmt.Sprintf(":m%04d", i+d), Configuration: config})
		}
		graph.Modules[path] = m
	}
	return graph
}

// BenchmarkResourceModulesResolver measures building the resolver and its fingerprint for a 2000-module build, and
// one lookup, the work every Android scan with RemoteViewLayout active does (#2100 review).
func BenchmarkResourceModulesResolver(b *testing.B) {
	root := filepath.Join(b.TempDir(), "build")
	graph := syntheticModuleGraph(root, 2000)
	file := filepath.Join(root, "m0000", "src", "main", "java", "A.kt")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resolve, _ := resourceModulesResolver(root, graph)
		if mod, deps, _ := resolve(file); mod != ":m0000" || len(deps) != 1999 {
			b.Fatalf("resolve = %s with %d deps", mod, len(deps))
		}
	}
}
