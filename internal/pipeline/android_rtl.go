package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// withRtlMains hands the dispatcher the resolver for the main projects whose manifest and SDK levels decide
// the RTL rules, and folds what it read into the cache key so findings are recomputed when it changes.
func (in AndroidInput) withRtlMains() AndroidInput {
	gated := false
	for _, id := range rules.RtlGatedRuleIDs() {
		gated = gated || anyRuleNamed(in.ActiveRules, id)
	}
	if !gated || in.Project == nil {
		return in
	}
	resolve, fingerprint := in.moduleGraphs.projectRtlMains(in.Project.ManifestPaths, in.Project.GradlePaths)
	in.Dispatcher.SetRtlMainsResolver(resolve)
	if in.RuleHash != "" {
		in.RuleHash += "|rtl=" + fingerprint
	}
	return in
}

// moduleDirOfManifest returns the Gradle module directory holding a manifest
// under src/<sourceSet>/.
func moduleDirOfManifest(path string) string {
	dir := filepath.Dir(path)
	if i := strings.LastIndex(dir, string(filepath.Separator)+"src"+string(filepath.Separator)); i >= 0 {
		return dir[:i]
	}
	if filepath.Base(dir) == "src" {
		return filepath.Dir(dir)
	}
	return dir
}

// findGradleRoot walks up from dir to the directory holding settings.gradle(.kts).
func findGradleRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				return d
			}
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// moduleGraphFromBuildScripts treats each directory with a build script under
// root as a module whose Gradle path mirrors its relative directory.
func moduleGraphFromBuildScripts(root string, gradlePaths []string) *module.Graph {
	graph := module.NewModuleGraph(root)
	for _, path := range gradlePaths {
		dir := filepath.Dir(path)
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		modPath := ":" + strings.ReplaceAll(filepath.ToSlash(rel), "/", ":")
		graph.Modules[modPath] = &module.Module{Path: modPath, Dir: dir}
	}
	return graph
}

// rtlApp is an app (a module whose main manifest has an <application>) Lint would run the RTL checks from.
type rtlApp struct {
	moduleDir string
	main      api.RtlMainProject
}

// isMainSourceSetManifest reports whether a manifest is the module's main one rather than a debug, test or flavor copy.
func isMainSourceSetManifest(path string) bool {
	sep := string(filepath.Separator)
	dir := filepath.Dir(path)
	i := strings.LastIndex(dir, sep+"src"+sep)
	if i < 0 {
		return true
	}
	return dir[i+len(sep+"src"+sep):] == "main"
}

// rtlApps reads the app manifests: those of main source sets that declare an <application>.
func rtlApps(manifestPaths []string) []rtlApp {
	var apps []rtlApp
	for _, path := range manifestPaths {
		if !isMainSourceSetManifest(path) {
			continue
		}
		parsed, err := android.ParseManifest(path)
		if err != nil {
			continue
		}
		m := android.ConvertManifest(parsed, path)
		if !m.HasApplication && m.AppLine == 0 {
			continue
		}
		levels := android.ResolveSDKLevels(path)
		apps = append(apps, rtlApp{
			moduleDir: moduleDirOfManifest(path),
			main: api.RtlMainProject{
				HasApplication: true,
				RtlOff:         m.SupportsRtl != nil && !*m.SupportsRtl,
				MinSdk:         levels.MinSdk,
				TargetSdk:      levels.TargetSdk,
			},
		})
	}
	return apps
}

// moduleDirOfFile returns the Gradle module directory holding a resource or manifest file.
func moduleDirOfFile(path string) string {
	sep := string(filepath.Separator)
	dir := filepath.Dir(path)
	if i := strings.LastIndex(dir, sep+"src"+sep); i >= 0 {
		return dir[:i]
	}
	if filepath.Base(dir) == "src" {
		return filepath.Dir(dir)
	}
	if filepath.Base(filepath.Dir(dir)) == "res" {
		return filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	}
	return dir
}

// rtlDependencyConfig reports whether a dependency configuration puts a module into an app's merged resources.
func rtlDependencyConfig(config string) bool {
	lower := strings.ToLower(config)
	for _, skip := range []string{"test", "kapt", "ksp", "annotationprocessor", "lintchecks"} {
		if strings.Contains(lower, skip) {
			return false
		}
	}
	return true
}

// projectRtlMains answers, per resource or manifest file, which app main projects decide the RTL rules for the
// file's module, the way Lint judges a library's findings by the apps that include it: the module itself when it
// has an <application>, and every app that depends on it transitively. The bool is false when the project cannot
// say (no app manifest was scanned). Without a Gradle graph a module's own app counts, and a module that is not
// an app is judged by every app in the scan. The fingerprint changes with everything the answers depend on.
func projectRtlMains(manifestPaths, gradlePaths []string) (func(string) ([]api.RtlMainProject, bool), string) {
	return (*moduleGraphMemo)(nil).projectRtlMains(manifestPaths, gradlePaths)
}

// projectRtlMains is projectRtlMains reading the module graph through the memo.
func (m *moduleGraphMemo) projectRtlMains(manifestPaths, gradlePaths []string) (func(string) ([]api.RtlMainProject, bool), string) {
	apps := rtlApps(manifestPaths)
	if len(apps) == 0 {
		return func(string) ([]api.RtlMainProject, bool) { return nil, false }, "none"
	}
	all := make([]api.RtlMainProject, 0, len(apps))
	byDir := map[string]api.RtlMainProject{}
	for _, app := range apps {
		all = append(all, app.main)
		byDir[app.moduleDir] = app.main
	}
	lines := make([]string, 0, len(apps))
	for _, app := range apps {
		lines = append(lines, fmt.Sprintf("%s|%v", app.moduleDir, app.main))
	}
	fallbackMains := func(path string) []api.RtlMainProject {
		if own, ok := byDir[moduleDirOfFile(path)]; ok {
			return []api.RtlMainProject{own}
		}
		return all
	}
	fallback := func(path string) ([]api.RtlMainProject, bool) { return fallbackMains(path), true }

	root := findGradleRoot(moduleDirOfManifest(manifestPaths[0]))
	if root == "" {
		return fallback, finishRtlFingerprint(lines)
	}
	graph := m.parsedModuleGraph(root, gradlePaths)
	if len(graph.Modules) == 0 {
		return fallback, finishRtlFingerprint(lines)
	}

	mains := rtlMainsByModule(graph, apps)
	names := make([]string, 0, len(graph.Modules))
	for name := range graph.Modules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		levels := android.ResolveSDKLevels(filepath.Join(graph.Modules[name].Dir, "x"))
		lines = append(lines, fmt.Sprintf("%s|%v|%v", name, mains[name], levels))
	}
	resolve := func(path string) ([]api.RtlMainProject, bool) {
		mod := graph.FileToModule(path)
		if mod == "" {
			return fallbackMains(path), true
		}
		return mains[mod], true
	}
	return resolve, finishRtlFingerprint(lines)
}

// rtlModuleGraph discovers the Gradle modules under root, adding modules found
// only in the scanned build scripts.
func rtlModuleGraph(root string, gradlePaths []string) *module.Graph {
	graph, err := module.DiscoverModules(context.Background(), root)
	if err != nil || graph == nil {
		graph = module.NewModuleGraph(root)
	}
	// Settings that include modules through a plugin list few or none, so add
	// the modules found from the scanned build scripts.
	for path, m := range moduleGraphFromBuildScripts(root, gradlePaths).Modules {
		if _, ok := graph.Modules[path]; !ok {
			graph.Modules[path] = m
		}
	}
	return graph
}

// rtlMainsByModule lists, per module, the apps that include it, the module's own app first.
func rtlMainsByModule(graph *module.Graph, apps []rtlApp) map[string][]api.RtlMainProject {
	mains := map[string][]api.RtlMainProject{}
	for _, app := range apps {
		appModule := graph.FileToModule(app.moduleDir + string(filepath.Separator) + "x")
		if appModule == "" {
			continue
		}
		seen := map[string]bool{appModule: true}
		queue := []string{appModule}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			mains[cur] = append(mains[cur], app.main)
			for _, dep := range graph.Modules[cur].Dependencies {
				if _, ok := graph.Modules[dep.ModulePath]; ok && !seen[dep.ModulePath] && rtlDependencyConfig(dep.Configuration) {
					seen[dep.ModulePath] = true
					queue = append(queue, dep.ModulePath)
				}
			}
		}
	}
	return mains
}

func finishRtlFingerprint(lines []string) string {
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8])
}
