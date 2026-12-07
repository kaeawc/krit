package gradlemodel

import (
	"path/filepath"
	"strings"
)

// ClasspathArtifact is what a classpath entry's path says about the artifact it holds. A class directory (a project
// output) and an unreadable path give the zero value.
type ClasspathArtifact struct {
	// Coordinates are the `group:name` keys the path proves: one for Gradle's module cache
	// (files-2.1/<group>/<name>/<version>/<hash>/<file>), and one per trailing run of group directories for a Maven
	// repository layout (<group dirs>/<name>/<version>/<name>-<version>.jar), whose repository root the path does not
	// mark. The extra keys of the second form name groups no real artifact has.
	Coordinates []string
	// Name is the artifact name when the path shows it but does not prove its group: an AAR Gradle extracted
	// (transforms/<hash>/transformed/<name>-<version>/jars/classes.jar, or a <name>-<version>-api.jar there), and the
	// Maven repository layout, whose group is a guess.
	Name string
	// Stem is the file name without its extension when the path has no known layout, such as a local jar.
	Stem string
}

// Derived reports whether the path proves the artifact's coordinates.
func (a ClasspathArtifact) Derived() bool { return len(a.Coordinates) > 0 }

// ArtifactOf reads the artifact a classpath entry holds from its path.
func ArtifactOf(entry string) ClasspathArtifact {
	parts := strings.Split(strings.Trim(filepath.ToSlash(entry), "/"), "/")
	file := parts[len(parts)-1]
	ext := strings.ToLower(filepath.Ext(file))
	if ext != ".jar" && ext != ".aar" && ext != ".zip" {
		return ClasspathArtifact{}
	}
	for i, part := range parts {
		// files-2.1/<group>/<name>/<version>/<hash>/<file>
		if part == "files-2.1" && len(parts) == i+6 {
			return ClasspathArtifact{Coordinates: []string{parts[i+1] + ":" + parts[i+2]}}
		}
	}
	for i := len(parts) - 2; i > 0; i-- {
		if parts[i] == "transformed" && underTransforms(parts[:i]) {
			name := parts[i+1]
			if i+1 == len(parts)-1 {
				name = strings.TrimSuffix(name, filepath.Ext(name))
			}
			return ClasspathArtifact{Name: artifactName(strings.TrimPrefix(name, "jetified-"))}
		}
	}
	stem := strings.TrimSuffix(file, filepath.Ext(file))
	if n := len(parts); n >= 4 {
		name, version := parts[n-3], parts[n-2]
		if startsWithDigit(version) && strings.HasPrefix(stem, name+"-"+version) {
			var coords []string
			group := ""
			for j := n - 4; j >= 0; j-- {
				if group == "" {
					group = parts[j]
				} else {
					group = parts[j] + "." + group
				}
				coords = append(coords, group+":"+name)
			}
			if len(coords) > 0 {
				return ClasspathArtifact{Coordinates: coords, Name: name}
			}
		}
	}
	return ClasspathArtifact{Stem: stem}
}

// underTransforms reports whether a directory of Gradle's artifact transform cache (transforms, transforms-3, ...,
// or a project's build/.transforms for inputs outside the module cache) is among parts.
func underTransforms(parts []string) bool {
	for _, part := range parts {
		if part == "transforms" || part == ".transforms" || strings.HasPrefix(part, "transforms-") {
			return true
		}
	}
	return false
}

// artifactName is the artifact name of a `<name>-<version>` file or directory name: the text before the first dash
// that a digit follows.
func artifactName(s string) string {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '-' && startsWithDigit(s[i+1:]) {
			return s[:i]
		}
	}
	return s
}

func startsWithDigit(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

// platformSuffixes end the names of the per-platform artifacts a Kotlin Multiplatform library publishes. Gradle
// resolves a dependency on the library to one of them, so a classpath holds navigation-runtime-android where the
// build script declares navigation-runtime.
var platformSuffixes = []string{"-android", "-jvm", "-desktop", "-jvmstubs", "-linuxx64stubs"}

// PlatformArtifactBase returns the library name of a Kotlin Multiplatform platform artifact name, and other names
// unchanged.
func PlatformArtifactBase(name string) string {
	for _, suffix := range platformSuffixes {
		if base, ok := strings.CutSuffix(name, suffix); ok && base != "" {
			return base
		}
	}
	return name
}

// SourceSetsFor returns the project's source sets that compile path: those whose SourceFiles list it, or, for a
// source set with no SourceFiles, whose deepest source root holding it is the deepest of any source set's. Android
// variants share src/main, so a file there gets every variant's main source set. A file under no source root, such
// as a resource or a manifest under src/<name>/, gets the main source sets with a source root under src/<name>/.
// The model holds one Android variant, so a file of another variant, flavor or build type gets none.
func (p *Project) SourceSetsFor(path string) []*SourceSet {
	if p == nil || path == "" {
		return nil
	}
	path = filepath.Clean(path)
	var out []*SourceSet
	best := -1
	for i := range p.SourceSets {
		set := &p.SourceSets[i]
		depth := set.rootDepth(path)
		switch {
		case depth < 0 || depth < best:
		case depth > best:
			best, out = depth, []*SourceSet{set}
		default:
			out = append(out, set)
		}
	}
	if out != nil {
		return out
	}
	rel, err := filepath.Rel(filepath.Clean(p.Dir), path)
	if err != nil {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 3 || parts[0] != "src" {
		return nil
	}
	sourceDir := filepath.Join(filepath.Clean(p.Dir), "src", parts[1])
	for i := range p.SourceSets {
		if set := &p.SourceSets[i]; set.Kind == "main" && set.hasRootUnder(sourceDir) {
			out = append(out, set)
		}
	}
	return out
}

// hasRootUnder reports whether one of the set's source roots is dir or under it.
func (s *SourceSet) hasRootUnder(dir string) bool {
	for _, dirs := range [][]string{s.SourceDirs, s.GeneratedSourceDirs} {
		for _, root := range dirs {
			if root != "" && within(filepath.Clean(root), dir) {
				return true
			}
		}
	}
	return false
}

// rootDepth is the length of the deepest source root of the set holding path, the path's own length when SourceFiles
// lists it, or -1.
func (s *SourceSet) rootDepth(path string) int {
	depth := -1
	if len(s.SourceFiles) > 0 {
		for _, file := range s.SourceFiles {
			if filepath.Clean(file) == path {
				return len(path)
			}
		}
		return depth
	}
	for _, dirs := range [][]string{s.SourceDirs, s.GeneratedSourceDirs} {
		for _, dir := range dirs {
			if dir = filepath.Clean(dir); dir != "" && within(path, dir) && len(dir) > depth {
				depth = len(dir)
			}
		}
	}
	return depth
}

// within reports whether path is dir or under it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// Project returns the project with the Gradle path, or nil.
func (m *Model) Project(path string) *Project {
	if m == nil {
		return nil
	}
	for i := range m.Projects {
		if m.Projects[i].Path == path {
			return &m.Projects[i]
		}
	}
	return nil
}
