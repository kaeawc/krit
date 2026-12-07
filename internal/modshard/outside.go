package modshard

// outside.go — sources outside every model project as context for Groups runs (#2288). A project of
// an included build is a project dependency the model does not export, so a unit gets neither its
// sources nor, without a published artifact, a jar for it. The merged session compiles every scanned
// file in one compile, those projects' files among them, so its files resolve their declarations.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// outsideResidualPrefix starts the ID of a residual unit for files outside every model project.
const outsideResidualPrefix = ":krit-residual:"

// addOutsideContext gives each unit whose source set depends, directly or through its model
// dependencies' main source sets, on a project the model does not export the source roots of the
// files outside every model project as context, as the merged session compiles them. Other units
// keep their specs, and so their cache keys. A unit whose context would then exceed maxContextFiles,
// its dependencies' sources counted, keeps its context and is marked ContextDropped, as a dependency
// over the limit is, so the Groups run does not apply (Input.Groups).
func addOutsideContext(units []Unit, model *gradlemodel.Model, files []string, logf func(string, ...any)) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	roots := outsideRoots(model, files)
	if len(roots) == 0 {
		return
	}
	needs := outsideDependents(model)
	count := rootCounter()
	var got, over []string
	for i := range units {
		if !needs[units[i].Spec.ID] {
			continue
		}
		if !addContextRootsWithin(&units[i], roots, count) {
			units[i].ContextDropped = true
			over = append(over, units[i].Spec.ID)
			continue
		}
		got = append(got, units[i].Spec.ID)
	}
	if len(over) > 0 {
		logf("verbose: module oracle: the sources outside every model project would take %d units that depend on a project the model does not export over the context limit, so groups does not apply: %s\n",
			len(over), summarizeIDs(over))
	}
	if len(got) > 0 {
		logf("verbose: module oracle: %d source roots outside every model project as context of %d units that depend on a project the model does not export: %s\n",
			len(roots), len(got), summarizeIDs(got))
	}
}

// addContextRootsWithin appends the roots u does not compile yet to its context and counts their
// files, unless that takes its context over maxContextFiles; it reports whether u stayed within it.
// count gives a root's file count. A root that holds or lies under one of u's own roots counts only
// the files that are not u's own, as krit-fir leaves those out of its context.
func addContextRootsWithin(u *Unit, roots []string, count func(string) int) bool {
	var added []string
	n := 0
	var own map[string]bool
	for _, root := range roots {
		if slices.Contains(u.Spec.ContextSourceRoots, root) || slices.Contains(u.Spec.SourceRoots, root) {
			continue
		}
		added = append(added, root)
		if !overlapsRoots(root, u.Spec.SourceRoots) {
			n += count(root)
			continue
		}
		if own == nil {
			own = ownFiles(*u)
		}
		for _, f := range sourceFiles([]string{root}) {
			// Without exact files, a unit's own sources are every file under its roots (ownSources).
			if !own[f] && (len(u.Spec.SourceFiles) > 0 || !underRoot(f, u.Spec.SourceRoots)) {
				n++
			}
		}
	}
	if len(added) == 0 {
		return true
	}
	if u.ContextFiles+n > maxContextFiles {
		return false
	}
	u.Spec.ContextSourceRoots = append(slices.Clone(u.Spec.ContextSourceRoots), added...)
	u.ContextFiles += n
	return true
}

// rootCounter returns a function that counts the source files under a root, walking each root once.
func rootCounter() func(string) int {
	counts := map[string]int{}
	return func(root string) int {
		n, ok := counts[root]
		if !ok {
			n = len(sourceFiles([]string{root}))
			counts[root] = n
		}
		return n
	}
}

// contextFileCount is the number of files u compiles as context: those under its context roots that
// are not its own sources, each once. krit-fir leaves a unit's own files out of its context.
func contextFileCount(u Unit) int {
	if len(u.Spec.ContextSourceRoots) == 0 {
		return 0
	}
	own := ownFiles(u)
	n := 0
	for _, f := range slices.Compact(sourceFiles(u.Spec.ContextSourceRoots)) {
		if !own[f] {
			n++
		}
	}
	return n
}

// ownFiles is the set of files u lists as its own sources.
func ownFiles(u Unit) map[string]bool {
	own := map[string]bool{}
	for _, f := range slices.Concat(u.Sources, u.Spec.SourceFiles) {
		own[f] = true
	}
	return own
}

// overlapsRoots reports whether root is one of roots, under one, or holds one.
func overlapsRoots(root string, roots []string) bool {
	for _, r := range roots {
		if underRoot(root, []string{r}) || underRoot(r, []string{root}) {
			return true
		}
	}
	return false
}

// outsideRoots are the sorted source roots (sourceRootOf) of the Kotlin and Java files outside every
// model project. A root that holds a project directory, or lies under another root, is left out, so no
// project's sources and no file are compiled twice.
func outsideRoots(model *gradlemodel.Model, files []string) []string {
	var dirs []string
	for _, p := range model.Projects {
		if p.Dir != "" {
			dirs = append(dirs, filepath.Clean(p.Dir))
		}
	}
	seen := map[string]bool{}
	var roots []string
	for _, f := range files {
		if (!strings.HasSuffix(f, ".kt") && !strings.HasSuffix(f, ".java")) || underRoot(f, dirs) {
			continue
		}
		root := filepath.Clean(sourceRootOf(f))
		if root == filepath.Dir(f) && holdsBuildOutput(root) {
			// A directory of loose sources would compile the generated sources under its build
			// output too; the source roots under it stay roots of their own.
			continue
		}
		if seen[root] || slices.ContainsFunc(dirs, func(d string) bool { return d == root || underRoot(d, []string{root}) }) {
			continue
		}
		seen[root] = true
		roots = append(roots, root)
	}
	slices.Sort(roots)
	return slices.DeleteFunc(roots, func(r string) bool {
		return slices.ContainsFunc(roots, func(o string) bool { return o != r && underRoot(r, []string{o}) })
	})
}

// buildOutputDirs are the directory names of build output a loose sources directory may hold.
var buildOutputDirs = []string{"build", "out"}

// holdsBuildOutput reports whether dir has a build output directory directly under it.
func holdsBuildOutput(dir string) bool {
	for _, name := range buildOutputDirs {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// underRoot reports whether path is one of roots or under one.
func underRoot(path string, roots []string) bool {
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// outsideDependents are the module IDs of the source sets that depend on a project the model does not
// export, directly or through the main source sets of the model projects they depend on (a test source
// set also through its own project's).
func outsideDependents(model *gradlemodel.Model) map[string]bool {
	byPath := make(map[string]*gradlemodel.Project, len(model.Projects))
	for i := range model.Projects {
		byPath[model.Projects[i].Path] = &model.Projects[i]
	}
	memo := map[string]bool{}
	var reaches func(deps []string, visiting map[string]bool) bool
	// mainReaches reports whether a main source set of the project at path reaches an outside project.
	mainReaches := func(path string, visiting map[string]bool) bool {
		if done, ok := memo[path]; ok {
			return done
		}
		if visiting[path] {
			return false
		}
		visiting[path] = true
		found := false
		for _, set := range byPath[path].SourceSets {
			if set.Kind == "main" && reaches(set.ProjectDeps, visiting) {
				found = true
				break
			}
		}
		delete(visiting, path)
		memo[path] = found
		return found
	}
	reaches = func(deps []string, visiting map[string]bool) bool {
		for _, dep := range deps {
			if byPath[dep] == nil || mainReaches(dep, visiting) {
				return true
			}
		}
		return false
	}
	out := map[string]bool{}
	for _, p := range model.Projects {
		for _, set := range p.SourceSets {
			deps := set.ProjectDeps
			if set.Kind != "main" {
				// A test source set sees its project's main source set too.
				deps = append(slices.Clone(deps), p.Path)
			}
			if reaches(deps, map[string]bool{}) {
				out[firchecks.ModuleID(p.Path, set.Name)] = true
			}
		}
	}
	return out
}
