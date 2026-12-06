package module

import (
	"path/filepath"
	"slices"
	"strings"
)

// Module represents a single Gradle module in a multi-module project.
type Module struct {
	Path         string       // Gradle path, e.g. ":app", ":core:util"
	Dir          string       // absolute filesystem directory
	Dependencies []Dependency // module-to-module deps
	IsPublished  bool         // has maven-publish plugin
	SourceRoots  []string     // source directories
	// BuildPath is the path prefix of the Gradle build that owns the
	// module: empty for the root build, ":samples:app" style for a
	// separate build nested under a root without a settings file.
	BuildPath string
	// BuildFile is the absolute path of the file that declares the module,
	// where module-level findings are reported. Only a Bazel graph sets it
	// (LoadBazelModuleGraph); Gradle rules look for build.gradle(.kts).
	BuildFile string
}

// Dependency represents a module-to-module dependency.
type Dependency struct {
	ModulePath    string // Gradle path of depended-on module
	Configuration string // "api", "implementation", "compileOnly", etc.
	// Test is set for a test configuration (testImplementation,
	// androidTestImplementation, testFixturesApi) or a dependency declared
	// in a test source set's block (commonTest.dependencies { ... }).
	Test bool
}

// BuildSystemBazel marks a Graph built from Bazel BUILD files.
const BuildSystemBazel = "bazel"

// Graph holds all discovered modules and their relationships.
type Graph struct {
	Modules   map[string]*Module  // path -> module
	Consumers map[string][]string // module path -> list of modules that depend on it
	RootDir   string
	// BuildSystem is "" for Gradle and BuildSystemBazel for a graph of
	// Bazel packages, whose module paths are labels ("//app/src/main").
	BuildSystem string
	// layoutOnly skips SourceRoots during discovery (DiscoverModuleLayout).
	layoutOnly bool
	// files maps an absolute source file to the modules that compile it,
	// owner first, when modules own files rather than directories: Bazel
	// targets of one package share a directory (LoadBazelModuleGraph).
	// FileToModule uses only it.
	files map[string][]string
	// depsFromModel is set when the edges come from a model, so no build
	// file is parsed for them (ParseDependencies).
	depsFromModel bool
	// depsParsed is set once ParseAllDependencies has run, so a second call
	// does not add every Consumers entry again.
	depsParsed bool
}

// RootBucket is the module path of the files no module owns
// (GroupFilesByModule).
const RootBucket = "root"

// ListsFiles reports whether modules own the files they list rather than
// directories, as the Bazel targets of a --module-graph-model do. Under such
// a graph a file in RootBucket is one no target compiles.
func (g *Graph) ListsFiles() bool { return g.files != nil }

// FileUsers is the modules other than its owner that can use the
// declarations in filePath: the owner's consumers, plus each other module
// that compiles the file and that module's consumers. A module that compiles
// only the owner's other files is no user. Sorted.
func (g *Graph) FileUsers(filePath string) []string {
	mods := g.FileModules(filePath)
	if len(mods) == 0 {
		return nil
	}
	owner := mods[0]
	if len(mods) == 1 {
		return g.Consumers[owner]
	}
	users := slices.Clone(g.Consumers[owner])
	for _, co := range mods[1:] {
		users = append(users, co)
		users = append(users, g.Consumers[co]...)
	}
	users = slices.DeleteFunc(users, func(u string) bool { return u == owner })
	slices.Sort(users)
	return slices.Compact(users)
}

// FileModules is every module that compiles filePath, its owner
// (FileToModule) first. A file of a directory-owned module has at most that
// one; a file several Bazel targets compile has each of them.
func (g *Graph) FileModules(filePath string) []string {
	if g.files == nil {
		if mod := g.FileToModule(filePath); mod != "" {
			return []string{mod}
		}
		return nil
	}
	abs, err := filepath.Abs(filepath.Clean(filePath))
	if err != nil {
		return nil
	}
	return g.files[abs]
}

// NewModuleGraph creates an empty Graph rooted at the given directory.
func NewModuleGraph(rootDir string) *Graph {
	return &Graph{
		Modules:   make(map[string]*Module),
		Consumers: make(map[string][]string),
		RootDir:   rootDir,
	}
}

// resolveModulePath maps a project path referenced from a build file to a
// module in the graph. It tries the path inside the referencing build
// first (buildPath prefix), then the path as written, then the one module
// whose last segment matches a single-segment path — filesystem-discovered
// modules carry their directory path while a custom settings DSL may have
// registered them under the bare name. Unresolved paths are returned as
// written.
func (g *Graph) resolveModulePath(path, buildPath string) string {
	if g == nil {
		return path
	}
	if buildPath != "" {
		if _, ok := g.Modules[buildPath+path]; ok {
			return buildPath + path
		}
	}
	if _, ok := g.Modules[path]; ok {
		return path
	}
	if strings.Count(path, ":") != 1 {
		return path
	}
	match := ""
	for p, m := range g.Modules {
		if m.BuildPath == buildPath && strings.HasSuffix(p, path) {
			if match != "" {
				return path
			}
			match = p
		}
	}
	if match == "" {
		return path
	}
	return match
}

// resolveAccessorPath maps a type-safe project accessor ("featureNotes",
// "core.dataStore") to the one module of the build whose path segments
// spell it with dashes, underscores or camel case (":feature_notes",
// ":core:dataStore"). It returns "" when path, the accessor's dashed form,
// already names a module, or when no module or more than one matches.
func (g *Graph) resolveAccessorPath(accessor, path, buildPath string) string {
	if g == nil {
		return ""
	}
	if _, ok := g.Modules[buildPath+path]; ok {
		return ""
	}
	if _, ok := g.Modules[path]; ok {
		return ""
	}
	want := strings.Split(strings.ToLower(accessor), ".")
	match := ""
	for p, m := range g.Modules {
		if m.BuildPath != buildPath || !accessorSegmentsMatch(strings.TrimPrefix(p, buildPath), want) {
			continue
		}
		if match != "" {
			return ""
		}
		match = p
	}
	return match
}

// accessorSegmentsMatch reports whether a module path's segments, with
// dashes and underscores dropped and case folded, equal the accessor's.
func accessorSegmentsMatch(path string, want []string) bool {
	segments := strings.Split(strings.TrimPrefix(path, ":"), ":")
	if len(segments) != len(want) {
		return false
	}
	for i, segment := range segments {
		if strings.ToLower(accessorSpellingReplacer.Replace(segment)) != want[i] {
			return false
		}
	}
	return true
}

var accessorSpellingReplacer = strings.NewReplacer("-", "", "_", "")

// FileToModule maps a file path, absolute or relative to the working
// directory, to the Gradle path of the module that contains it. Returns an
// empty string if no module matches.
func (g *Graph) FileToModule(filePath string) string {
	clean := filepath.Clean(filePath)
	if g.files != nil {
		// A file no target lists is in no module.
		if mods := g.FileModules(clean); len(mods) > 0 {
			return mods[0]
		}
		return ""
	}
	if !filepath.IsAbs(clean) {
		// Discovery spells module directories absolute, while a scan of "."
		// through the daemon hands over paths relative to the caller's
		// directory, which the daemon has entered (#1968). A graph built
		// with relative directories still matches as spelled.
		if abs, err := filepath.Abs(clean); err == nil {
			if m := g.moduleContaining(abs); m != "" {
				return m
			}
		}
	}
	return g.moduleContaining(clean)
}

// moduleContaining returns the module whose directory most closely contains
// clean, compared as spelled. Modules that share a directory (sibling builds
// that include the same one) resolve to the smallest path, not to whichever
// the map yields first.
func (g *Graph) moduleContaining(clean string) string {
	bestMatch := ""
	bestLen := 0
	for _, m := range g.Modules {
		dir := filepath.Clean(m.Dir)
		// The file is the module directory or under it.
		if !strings.HasPrefix(clean, dir) ||
			(len(clean) != len(dir) && clean[len(dir)] != filepath.Separator) {
			continue
		}
		if len(dir) > bestLen || (len(dir) == bestLen && m.Path < bestMatch) {
			bestLen = len(dir)
			bestMatch = m.Path
		}
	}
	return bestMatch
}
