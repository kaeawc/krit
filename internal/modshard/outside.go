package modshard

// outside.go — sources outside every model project as context for Groups runs (#2288). A project of
// an included build is a project dependency the model does not export, so a unit gets neither its
// sources nor, without a published artifact, a jar for it. The merged session compiles every scanned
// file in one compile, those projects' files among them, so its files resolve their declarations.

import (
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
// keep their specs, and so their cache keys. Roots holding more than maxContextFiles files are left
// out, as a dependency's are.
func addOutsideContext(units []Unit, model *gradlemodel.Model, files []string, logf func(string, ...any)) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	roots := outsideRoots(model, files)
	if len(roots) == 0 {
		return
	}
	needs := outsideDependents(model)
	var got []string
	for i := range units {
		if needs[units[i].Spec.ID] {
			got = append(got, units[i].Spec.ID)
		}
	}
	if len(got) == 0 {
		return
	}
	if n := len(sourceFiles(roots)); n > maxContextFiles {
		logf("verbose: module oracle: %d sources outside every model project exceed the context limit; %d units depend on a project the model does not export\n", n, len(got))
		return
	}
	for i := range units {
		if needs[units[i].Spec.ID] {
			addContextRoots(&units[i], roots)
		}
	}
	logf("verbose: module oracle: %d source roots outside every model project as context of %d units that depend on a project the model does not export: %s\n",
		len(roots), len(got), summarizeIDs(got))
}

// addContextRoots appends the roots u does not compile yet to its context and counts their files.
func addContextRoots(u *Unit, roots []string) {
	var added []string
	for _, root := range roots {
		if !slices.Contains(u.Spec.ContextSourceRoots, root) && !slices.Contains(u.Spec.SourceRoots, root) {
			added = append(added, root)
		}
	}
	if len(added) == 0 {
		return
	}
	u.Spec.ContextSourceRoots = append(slices.Clone(u.Spec.ContextSourceRoots), added...)
	u.ContextFiles += len(sourceFiles(added))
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
