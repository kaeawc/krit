package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/lazyre"
	"github.com/kaeawc/krit/internal/scanner"
)

const preferenceActivityFQN = "android.preference.PreferenceActivity"

var (
	sourcePackageRe = lazyre.New(`(?m)^\s*package\s+([\w.]+)`)
	sourceImportRe  = lazyre.New(`(?m)^\s*import\s+(?:static\s+)?([\w.]+?)(\.\*)?(?:\s+as\s+(\w+))?\s*;?\s*$`)
	// sourceImportTailRe is sourceImportRe after its `^\s*` prefix, anchored at an `import` keyword.
	sourceImportTailRe = lazyre.New(`(?m)\Aimport\s+(?:static\s+)?([\w.]+?)(\.\*)?(?:\s+as\s+(\w+))?\s*;?\s*$`)
)

// findSourceImports returns the submatches sourceImportRe.FindAllStringSubmatch(content, -1)
// would, except that element 0 starts at the `import` keyword rather than at the line start.
func findSourceImports(content string) [][]string {
	return findImportMatches(content, sourceImportTailRe)
}

// findImportMatches returns the submatches FindAllStringSubmatch(content, -1) would for a
// `(?m)^\s*import...` pattern whose remainder after `^\s*` is tail, anchored with `\A`, except
// that element 0 starts at the `import` keyword rather than at the line start.
//
// Such a regex starts with `^\s*`, so Go's matcher tries it at every byte of the file; on a
// large project that was most of the cost of the import scans. Every match begins with
// whitespace from a line start up to an `import` keyword, so it is enough to find each
// keyword with strings.Index, check that only whitespace separates it from a line start at
// or after the previous match's end, and run the remainder of the pattern anchored there.
func findImportMatches(content string, tail *lazyre.Regexp) [][]string {
	var out [][]string
	prevEnd, cursor := 0, 0
	for cursor < len(content) {
		i := strings.Index(content[cursor:], "import")
		if i < 0 {
			break
		}
		pos := cursor + i
		cursor = pos + 1
		if !reWhitespaceFromLineStart(content, pos, prevEnd) {
			continue
		}
		loc := tail.FindStringSubmatchIndex(content[pos:])
		if loc == nil {
			continue
		}
		m := make([]string, len(loc)/2)
		for g := range m {
			if loc[2*g] >= 0 {
				m[g] = content[pos+loc[2*g] : pos+loc[2*g+1]]
			}
		}
		out = append(out, m)
		prevEnd = pos + loc[1]
		cursor = prevEnd
	}
	return out
}

// reWhitespaceFromLineStart reports whether `(?m)^\s*` can match content[start:pos] for some
// start >= lower: only RE2 whitespace ([\t\n\f\r ]) between a line start and pos.
func reWhitespaceFromLineStart(content string, pos, lower int) bool {
	for k := pos - 1; k >= lower; k-- {
		switch content[k] {
		case '\n':
			return true
		case '\t', '\f', '\r', ' ':
		default:
			return false
		}
	}
	return lower == 0 || content[lower-1] == '\n'
}

// preferenceClassDecl is one source class with its direct supertype names as written.
type preferenceClassDecl struct {
	fqn    string
	supers []string
	file   *preferenceFileScope
}

// preferenceFileScope holds the name-resolution context of one source file.
type preferenceFileScope struct {
	pkg       string
	imports   map[string]string // simple or alias name -> FQN
	wildcards []string          // packages imported with `.*`
}

// ComputeActivityPreferenceFacts maps each source-declared class FQN to whether its
// superclass chain contains android.preference.PreferenceActivity. It keeps nothing once it
// returns, so callers outside an analysis run (MCP) do not leave their parsed files resident.
func ComputeActivityPreferenceFacts(files []*scanner.File) map[string]bool {
	return activityPreferenceFacts(lintSourceClassesIn(nil, files))
}

// ComputeActivityPreferenceFactsForRun is ComputeActivityPreferenceFacts for the pipeline: it
// reads the per-file class facts the manifest-source rules share through the run's file-facts
// cache, so each file's imports are parsed once per run.
func ComputeActivityPreferenceFactsForRun(files []*scanner.File) map[string]bool {
	return activityPreferenceFacts(lintSourceClasses(files))
}

// activityPreferenceFacts reads every declaration, not the one idx.classes kept for each FQN. A class declared in
// two source sets extends PreferenceActivity when any declaration does (some build variant is then exposed), and
// the facts do not depend on file order.
func activityPreferenceFacts(idx *lintSourceIndex) map[string]bool {
	decls := make(map[string][]*preferenceClassDecl, len(idx.classes))
	for _, fc := range idx.files {
		for _, c := range fc.classes {
			decls[c.decl.fqn] = append(decls[c.decl.fqn], c.decl)
		}
	}
	facts := make(map[string]bool, len(decls))
	for fqn, ds := range decls {
		reaches := false
		for _, d := range ds {
			if preferenceChainReaches(d, idx.byFQN, decls, map[*preferenceClassDecl]bool{}) {
				reaches = true
				break
			}
		}
		facts[fqn] = reaches
	}
	return facts
}

func newPreferenceFileScope(content string) *preferenceFileScope {
	scope := &preferenceFileScope{imports: map[string]string{}}
	if m := sourcePackageRe.FindStringSubmatch(content); m != nil {
		scope.pkg = m[1]
	}
	for _, m := range findSourceImports(content) {
		switch {
		case m[2] != "":
			scope.wildcards = append(scope.wildcards, m[1])
		case m[3] != "":
			scope.imports[m[3]] = m[1]
		default:
			scope.imports[m[1][strings.LastIndex(m[1], ".")+1:]] = m[1]
		}
	}
	return scope
}

func preferenceClassFQN(file *scanner.File, idx uint32, name, pkg string) string {
	parts := []string{name}
	for parent, ok := file.FlatParent(idx); ok; parent, ok = file.FlatParent(parent) {
		if file.FlatType(parent) == "class_declaration" {
			if outer := extractIdentifierFlat(file, parent); outer != "" {
				parts = append([]string{outer}, parts...)
			}
		}
	}
	if pkg != "" {
		parts = append([]string{pkg}, parts...)
	}
	return strings.Join(parts, ".")
}

// preferenceDirectSupers returns the superclass and interface names written in the class header.
func preferenceDirectSupers(file *scanner.File, idx uint32) []string {
	var supers []string
	for _, ref := range androidDirectSupertypesFlat(file, idx) {
		supers = append(supers, ref.name)
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "superclass" {
			continue
		}
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(file.FlatNodeText(child)), "extends"))
		if cut := strings.Index(text, "<"); cut >= 0 {
			text = text[:cut]
		}
		if text = strings.ReplaceAll(strings.TrimSpace(text), " ", ""); text != "" {
			supers = append(supers, text)
		}
	}
	return supers
}

func preferenceChainReaches(d *preferenceClassDecl, byFQN map[string]*preferenceClassDecl, decls map[string][]*preferenceClassDecl, seen map[*preferenceClassDecl]bool) bool {
	if seen[d] {
		return false
	}
	seen[d] = true
	for _, super := range d.supers {
		fqn := resolvePreferenceSuper(d, super, byFQN)
		if fqn == preferenceActivityFQN {
			return true
		}
		for _, next := range decls[fqn] {
			if preferenceChainReaches(next, byFQN, decls, seen) {
				return true
			}
		}
	}
	return false
}

// resolvePreferenceSuper turns a written supertype name into an FQN using imports,
// the declaring package, and source-declared classes.
func resolvePreferenceSuper(d *preferenceClassDecl, name string, byFQN map[string]*preferenceClassDecl) string {
	if strings.Contains(name, ".") {
		first := name[:strings.Index(name, ".")]
		if imported, ok := d.file.imports[first]; ok {
			return imported + name[len(first):]
		}
		return name
	}
	if imported, ok := d.file.imports[name]; ok {
		return imported
	}
	if outer := d.fqn[:strings.LastIndex(d.fqn, ".")+1]; byFQN[outer+name] != nil {
		return outer + name
	}
	if byFQN[d.file.pkg+"."+name] != nil {
		return d.file.pkg + "." + name
	}
	for _, wildcard := range d.file.wildcards {
		if candidate := wildcard + "." + name; candidate == preferenceActivityFQN || byFQN[candidate] != nil {
			return candidate
		}
	}
	return name
}
