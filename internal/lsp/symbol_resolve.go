package lsp

import (
	"strings"
	"unicode/utf16"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sourceheader"
)

// kotlinDefaultImports are the packages every Kotlin/JVM file imports implicitly.
var kotlinDefaultImports = []string{
	"kotlin",
	"kotlin.annotation",
	"kotlin.collections",
	"kotlin.comparisons",
	"kotlin.io",
	"kotlin.ranges",
	"kotlin.sequences",
	"kotlin.text",
	"kotlin.jvm",
	"java.lang",
}

// symbolAtCursor is the identifier under the cursor and its byte span.
type symbolAtCursor struct {
	name       string
	start, end int
}

// resolvedSymbol is the outcome of resolving an identifier against the oracle
// index. When ambiguous is true, decls holds every remaining candidate and no
// single one may be presented as the answer.
type resolvedSymbol struct {
	name      string
	decls     []*oracle.DeclLocation
	ambiguous bool
	// bySimpleName is set when decls are the simple-name candidates, matched
	// by name alone rather than by Kotlin name lookup.
	bySimpleName bool
}

// symbolAtPosition returns the identifier under pos, or false when there is none.
func symbolAtPosition(file *scanner.File, pos Position) (symbolAtCursor, bool) {
	if file == nil {
		return symbolAtCursor{}, false
	}
	offset := filePositionToByteOffset(file, pos)
	if node := flatIdentifierNodeAtOffset(file, offset); node != 0 {
		return symbolAtCursor{
			name:  file.FlatNodeText(node),
			start: int(file.FlatStartByte(node)),
			end:   int(file.FlatEndByte(node)),
		}, true
	}
	name := identifierAtFlatColumn(file, pos)
	if name == "" {
		return symbolAtCursor{}, false
	}
	content := file.Content
	start := offset
	if start > len(content) {
		start = len(content)
	}
	for start > 0 && isIdentifierChar(content[start-1]) {
		start--
	}
	return symbolAtCursor{name: name, start: start, end: start + len(name)}, true
}

// resolveSymbolAtPosition resolves the identifier under pos to declarations,
// following Kotlin name lookup instead of matching on the simple name alone.
// It returns false when no identifier sits under pos or nothing matches.
func resolveSymbolAtPosition(idx *oracle.Index, file *scanner.File, uri string, pos Position) (resolvedSymbol, bool) {
	sym, ok := symbolAtPosition(file, pos)
	if !ok {
		return resolvedSymbol{}, false
	}
	res := resolveSymbol(idx, file, uriToPath(uri), sym)
	return res, len(res.decls) > 0
}

// resolveSymbol tries, in order: the oracle's call target at the position, an
// explicit qualified name, declarations in the same file, explicit imports
// (including aliases), the file's package, star imports and Kotlin's default
// imports. Without a match it falls back to the simple-name candidates, which
// are a resolution only when exactly one exists.
func resolveSymbol(idx *oracle.Index, file *scanner.File, path string, sym symbolAtCursor) resolvedSymbol {
	out := resolvedSymbol{name: sym.name}
	if idx == nil || file == nil {
		return out
	}
	if fqn, ok := oracleTargetAt(idx, file, path, sym); ok {
		// A constructor call names its class, so it resolves to the class.
		fqn = strings.TrimSuffix(fqn, oracle.ConstructorSuffix)
		if decl, ok := idx.FindDeclarationByFQN(fqn); ok {
			out.decls = []*oracle.DeclLocation{decl}
			return out
		}
	}

	qualifier, memberAccess := qualifierBefore(file.Content, sym.start)
	dotted := sym.name
	if qualifier != "" {
		dotted = qualifier + "." + sym.name
	}
	pkg, explicit, stars := fileImports(file)
	candidates := idx.FindDeclarationBySimpleName(sym.name)

	var tiers [][]string
	if qualifier != "" {
		tiers = append(tiers, []string{dotted})
	}
	if !memberAccess {
		if decls := sameFileDecls(candidates, path, dotted); len(decls) > 0 {
			return finish(out, decls)
		}
		head, rest, _ := strings.Cut(dotted, ".")
		if target, ok := explicit[head]; ok {
			tiers = append(tiers, []string{joinFQN(target, rest)})
		}
		tiers = append(tiers, []string{joinFQN(pkg, dotted)})
		tiers = append(tiers, prefixAll(stars, dotted))
		tiers = append(tiers, prefixAll(kotlinDefaultImports, dotted))
	}
	for _, tier := range tiers {
		if decls := lookupFQNs(idx, tier); len(decls) > 0 {
			return finish(out, decls)
		}
	}

	if qualifier != "" {
		if narrowed := withFQNSuffix(candidates, "."+dotted); len(narrowed) > 0 {
			candidates = narrowed
		}
	}
	out.bySimpleName = true
	return finish(out, nonNilDecls(candidates))
}

// unindexedCallTarget resolves a call the oracle typed to a declaration the
// index has no record of, such as a top-level function, to a declaration
// without a file, so a rename can look for the declaration itself.
func unindexedCallTarget(idx *oracle.Index, file *scanner.File, uri string, pos Position) (resolvedSymbol, bool) {
	sym, ok := symbolAtPosition(file, pos)
	if !ok {
		return resolvedSymbol{}, false
	}
	fqn, ok := oracleTargetAt(idx, file, uriToPath(uri), sym)
	if !ok || fqn == "" || simpleNameOf(fqn) != sym.name {
		return resolvedSymbol{}, false
	}
	return resolvedSymbol{name: sym.name, decls: []*oracle.DeclLocation{{FQN: fqn, Kind: "function"}}}, true
}

func finish(out resolvedSymbol, decls []*oracle.DeclLocation) resolvedSymbol {
	out.decls = decls
	out.ambiguous = len(decls) > 1
	return out
}

// oracleTargetAt returns the FQN the oracle resolved for the call whose callee
// is sym. FIR keys a call by the start of the whole expression, which for
// `repo.load()` is the receiver, so the lookup spans from the start of sym's
// receiver chain and keeps only calls whose callee name is sym. A receiver or
// qualifier (`repo` in `repo.load()`) is never a callee.
func oracleTargetAt(idx *oracle.Index, file *scanner.File, path string, sym symbolAtCursor) (string, bool) {
	content := file.Content
	if sym.start > len(content) || sym.end > len(content) || isReceiver(content, sym.end) {
		return "", false
	}
	line := strings.Count(string(content[:sym.start]), "\n")
	lineStart := lineStartOffset(content, line)
	from := receiverChainStart(content, sym.start, lineStart)
	startCol := utf16Column(content, lineStart, from)
	endCol := utf16Column(content, lineStart, sym.end)
	return idx.CallTargetAt(path, line+1, startCol, endCol, sym.name)
}

// isReceiver reports whether the identifier ending at end is followed by `.`
// or `?.`, which makes it the receiver or qualifier of what follows.
func isReceiver(content []byte, end int) bool {
	i := end
	for i < len(content) && (content[i] == ' ' || content[i] == '\t' || content[i] == '\r' || content[i] == '\n') {
		i++
	}
	if i < len(content) && content[i] == '?' {
		i++
	}
	return i < len(content) && content[i] == '.'
}

// receiverChainStart returns the start of the identifier chain (`a.b?.c`)
// that ends just before start, without crossing lineStart.
func receiverChainStart(content []byte, start, lineStart int) int {
	i := start
	for i > lineStart && content[i-1] == '.' {
		dot := i - 1
		if dot > lineStart && content[dot-1] == '?' {
			dot--
		}
		k := dot
		for k > lineStart && isIdentifierChar(content[k-1]) {
			k--
		}
		if k == dot {
			break
		}
		i = k
	}
	return i
}

// utf16Column returns the 1-based UTF-16 column of offset on the line that
// starts at lineStart, the unit FIR uses for oracle positions.
func utf16Column(content []byte, lineStart, offset int) int {
	col := 1
	for _, r := range string(content[lineStart:offset]) {
		col += utf16.RuneLen(r)
	}
	return col
}

// qualifierBefore returns the dotted identifier chain directly before start
// (`a.b` for `a.b.C`). memberAccess is true when start follows a `.` whose
// receiver is not a plain identifier chain, such as a call result.
func qualifierBefore(content []byte, start int) (qualifier string, memberAccess bool) {
	var segs []string
	i := start
	for i > 0 && content[i-1] == '.' {
		dot := i - 1
		if dot > 0 && content[dot-1] == '?' {
			return "", true
		}
		k := dot
		for k > 0 && isIdentifierChar(content[k-1]) {
			k--
		}
		if k == dot {
			return "", true
		}
		segs = append([]string{string(content[k:dot])}, segs...)
		i = k
	}
	return strings.Join(segs, "."), false
}

// fileImports returns the file's package, its explicit imports keyed by the
// name they bring into scope (the alias when present), and its star imports.
func fileImports(file *scanner.File) (pkg string, explicit map[string]string, stars []string) {
	explicit = map[string]string{}
	if file == nil || file.FlatTree == nil {
		return "", explicit, nil
	}
	file.FlatWalkAllNodes(0, func(idx uint32) {
		switch file.FlatType(idx) {
		case "package_header":
			if pkg == "" {
				pkg = sourceheader.FirstHeaderLine(file.FlatNodeText(idx), "package")
			}
		case "import_header":
			text := sourceheader.FirstHeaderLine(file.FlatNodeText(idx), "import")
			if text == "" {
				return
			}
			if target, alias, ok := strings.Cut(text, " as "); ok {
				target, alias = strings.TrimSpace(target), strings.TrimSpace(alias)
				if target != "" && alias != "" {
					explicit[alias] = target
				}
				return
			}
			if star, ok := strings.CutSuffix(text, ".*"); ok {
				stars = append(stars, star)
				return
			}
			explicit[simpleNameOf(text)] = text
		}
	})
	return pkg, explicit, stars
}

func sameFileDecls(candidates []*oracle.DeclLocation, path, dotted string) []*oracle.DeclLocation {
	var out []*oracle.DeclLocation
	for _, d := range candidates {
		if d == nil || d.File != path {
			continue
		}
		if d.FQN == dotted || strings.HasSuffix(d.FQN, "."+dotted) {
			out = append(out, d)
		}
	}
	return out
}

func withFQNSuffix(candidates []*oracle.DeclLocation, suffix string) []*oracle.DeclLocation {
	var out []*oracle.DeclLocation
	for _, d := range candidates {
		if d != nil && strings.HasSuffix(d.FQN, suffix) {
			out = append(out, d)
		}
	}
	return out
}

func nonNilDecls(candidates []*oracle.DeclLocation) []*oracle.DeclLocation {
	out := make([]*oracle.DeclLocation, 0, len(candidates))
	for _, d := range candidates {
		if d != nil {
			out = append(out, d)
		}
	}
	return out
}

func lookupFQNs(idx *oracle.Index, fqns []string) []*oracle.DeclLocation {
	var out []*oracle.DeclLocation
	seen := map[string]bool{}
	for _, fqn := range fqns {
		if fqn == "" || seen[fqn] {
			continue
		}
		seen[fqn] = true
		if d, ok := idx.FindDeclarationByFQN(fqn); ok && d != nil {
			out = append(out, d)
		}
	}
	return out
}

func prefixAll(prefixes []string, dotted string) []string {
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, joinFQN(p, dotted))
	}
	return out
}

func joinFQN(prefix, rest string) string {
	switch {
	case prefix == "":
		return rest
	case rest == "":
		return prefix
	default:
		return prefix + "." + rest
	}
}

func simpleNameOf(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}
