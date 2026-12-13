package playsdkindex

import (
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/versioncatalog"
)

// DeclarationKind says where a matched dependency was declared.
type DeclarationKind string

const (
	DeclaredInCatalog     DeclarationKind = "version-catalog"
	DeclaredInBuildScript DeclarationKind = "build-script"
)

// Match is a declared dependency the index flags: its version carries labels,
// or the whole library is deprecated.
type Match struct {
	Path     string          `json:"path"`
	Line     int             `json:"line"`
	Kind     DeclarationKind `json:"kind"`
	Group    string          `json:"group"`
	Artifact string          `json:"artifact"`
	Version  string          `json:"version"`
	// Labels are the flags on this exact version; empty when only the
	// library is deprecated.
	Labels Labels `json:"labels"`
	// Latest is set when the index marks this version the newest one.
	Latest      bool         `json:"latest,omitempty"`
	Deprecation *Deprecation `json:"deprecation,omitempty"`
	SdkName     string       `json:"sdkName,omitempty"`
	IndexURL    string       `json:"indexUrl,omitempty"`
}

// Lookup returns the index entry for one resolved coordinate, with ok false
// when the index has nothing to say about it.
func (x *Index) Lookup(group, artifact, version string) (Match, bool) {
	lib, ok := x.Library(group, artifact)
	if !ok {
		return Match{}, false
	}
	m := Match{Group: group, Artifact: artifact, Version: version, Deprecation: lib.Deprecation, SdkName: lib.SdkName, IndexURL: lib.IndexURL}
	if ver, ok := lib.Versions[version]; ok {
		m.Labels = ver.Labels
		m.Latest = ver.Latest
	}
	if m.Labels.Empty() && m.Deprecation == nil {
		return Match{}, false
	}
	return m, true
}

// MatchCatalog checks every library of a Gradle version catalog
// (libs.versions.toml) whose version resolves to a literal, reporting each
// match on the library's declaring line. A library whose version comes from
// [versions] by version.ref is reported on the library entry, which names
// the artifact; the shared version line names none.
func MatchCatalog(x *Index, path string, src []byte) ([]Match, error) {
	catalog, err := versioncatalog.Parse(src)
	if err != nil {
		return nil, err
	}
	var out []Match
	for _, lib := range catalog.Libraries {
		version := lib.Resolved
		if lib.Group == "" || lib.Name == "" || !concreteVersion(version) {
			continue
		}
		m, ok := x.Lookup(lib.Group, lib.Name, version)
		if !ok {
			continue
		}
		m.Path, m.Line, m.Kind = path, lib.Pos.Line, DeclaredInCatalog
		out = append(out, m)
	}
	sortMatches(out)
	return out, nil
}

// MatchBuildScript checks the external dependencies a Gradle build script
// (Groovy or Kotlin DSL) declares with a literal version, reporting each
// match on the declaring line. Commented-out declarations are skipped.
// Catalog references (libs.foo) are covered by MatchCatalog on the catalog.
func MatchBuildScript(x *Index, path, content string) []Match {
	cfg, err := android.ParseBuildGradleContent(content)
	if err != nil || cfg == nil {
		return nil
	}
	lines := strings.Split(android.StripGradleComments(content), "\n")
	seen := make(map[string]bool)
	var out []Match
	for _, dep := range cfg.Dependencies {
		if !concreteVersion(dep.Version) {
			continue
		}
		key := dep.Group + ":" + dep.Name + ":" + dep.Version
		if seen[key] {
			continue
		}
		seen[key] = true
		m, ok := x.Lookup(dep.Group, dep.Name, dep.Version)
		if !ok {
			continue
		}
		for _, line := range declaringLines(lines, dep) {
			hit := m
			hit.Path, hit.Line, hit.Kind = path, line, DeclaredInBuildScript
			out = append(out, hit)
		}
	}
	sortMatches(out)
	return out
}

// declaringLines returns the 1-based lines that declare dep, in string
// notation ("g:n:v") or map notation (group: 'g', name: 'n', version: 'v').
func declaringLines(lines []string, dep android.Dependency) []int {
	coord := dep.Group + ":" + dep.Name + ":" + dep.Version
	var out []int
	for i, line := range lines {
		if containsCoord(line, coord) || mapNotation(line, dep) {
			out = append(out, i+1)
		}
	}
	return out
}

// containsCoord reports whether line holds coord as a whole coordinate: the
// next character ends it (a quote, or the @ or : of a type or classifier),
// so 1.2.3 does not match inside 1.2.30.
func containsCoord(line, coord string) bool {
	for start := 0; ; {
		i := strings.Index(line[start:], coord)
		if i < 0 {
			return false
		}
		i += start
		before := i == 0 || line[i-1] == '"' || line[i-1] == '\''
		end := i + len(coord)
		after := end == len(line) || strings.ContainsRune("\"'@:", rune(line[end]))
		if before && after {
			return true
		}
		start = i + 1
	}
}

func mapNotation(line string, dep android.Dependency) bool {
	return strings.Contains(line, "group") && strings.Contains(line, "version") &&
		quoted(line, dep.Group) && quoted(line, dep.Name) && quoted(line, dep.Version)
}

func quoted(line, s string) bool {
	return strings.Contains(line, `"`+s+`"`) || strings.Contains(line, `'`+s+`'`)
}

// concreteVersion reports whether v names one version: not empty, dynamic
// (1.+), a placeholder ($v, ${v}), or a range ([1.0,2.0)).
func concreteVersion(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' {
		return false
	}
	return !strings.ContainsAny(v, "+$[]{}(), ")
}

func sortMatches(ms []Match) {
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].Line != ms[j].Line {
			return ms[i].Line < ms[j].Line
		}
		return ms[i].Group+":"+ms[i].Artifact < ms[j].Group+":"+ms[j].Artifact
	})
}
