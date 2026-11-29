package rules

// SerializableUsage generalizes slack-lints 0.11.1's SerializableDetector (slack-lint-checks/src/main/java/slack/lint/
// SerializableDetector.kt). The detector only walks supertypes of classes in `slack` packages, so outside Slack's own
// sources it reports nothing; krit reports any project class, interface, object or companion object that names
// `java.io.Serializable` (or `java.io.Externalizable`) as a supertype without also being an `android.os.Parcelable`,
// optionally limited to configured package prefixes. It keeps the Lint issue ID so Lint suppressions apply.
//
// A finding needs proof on both counts. The written supertype must resolve to java.io's interface: through an
// explicit import or alias, its full name, or a `java.io.*` import that no same-package class shadows. Every other
// supertype must be shown not to be Parcelable: a `java.`, `javax.` or `kotlin.` type, or a source class whose own
// supertypes all pass the same test. Anything else, a library class or a name the resolver cannot place, makes the
// rule abstain. Only the declaration that names the interface is reported: its subclasses and implementations are
// Serializable by inheritance, as exceptions are through Throwable. Enums (always Serializable in Java) and annotation
// types are never reported, and neither are anonymous objects and classes.

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

const (
	slackSerializableUsage = "SerializableUsage"

	slotSerializableInherits = "serializableUsageInherits:"

	serializableUsageMessage = "Don't use Serializable: it's brittle, relies on reflection and doesn't work well with " +
		"Kotlin. Implement Parcelable or use a safer serialization mechanism."

	fqnJavaSerializable   = "java.io.Serializable"
	fqnJavaExternalizable = "java.io.Externalizable"
	fqnAndroidParcelable  = "android.os.Parcelable"
)

// SerializableUsageRule reports project classes that implement java.io.Serializable but not android.os.Parcelable.
type SerializableUsageRule struct {
	FlatDispatchBase
	BaseRule
	// Packages limits the rule to files whose package is one of these or nested in one. Empty means every package.
	Packages []string
}

// Confidence reports a high base confidence: the Serializable supertype is resolved through the file's imports, and
// the rule abstains unless every other supertype is proven not to be Parcelable.
func (r *SerializableUsageRule) Confidence() float64 { return api.ConfidenceHigh }

// serializableFileGate skips files that cannot name either interface.
func serializableFileGate(file *scanner.File) bool {
	return bytes.Contains(file.Content, []byte("Serializable")) || bytes.Contains(file.Content, []byte("Externalizable"))
}

// serializableUsagePackageMatches reports whether pkg is one of prefixes or nested in one. Blank entries are ignored,
// and a list without any other entry matches every package.
func serializableUsagePackageMatches(prefixes []string, pkg string) bool {
	filtered := false
	for _, prefix := range prefixes {
		prefix = strings.TrimSuffix(strings.TrimSpace(prefix), ".")
		if prefix == "" {
			continue
		}
		filtered = true
		if pkg == prefix || strings.HasPrefix(pkg, prefix+".") {
			return true
		}
	}
	return !filtered
}

func (r *SerializableUsageRule) check(ctx *api.Context) {
	file, idx := ctx.File, ctx.Idx
	if serializableDeclarationIsExempt(file, idx) {
		return
	}
	resolver := serializableIndexingResolver(ctx.Resolver, file)
	if !serializableUsagePackageMatches(r.Packages, moshiFilePackage(file)) {
		return
	}
	names := false
	for _, super := range serializableWrittenSupertypes(file, idx) {
		if super == "" {
			// A supertype krit cannot name (a function type is the only one) is not a Parcelable.
			continue
		}
		fqn := serializableResolveInFile(resolver, file, idx, super)
		switch {
		case fqn == fqnJavaSerializable || fqn == fqnJavaExternalizable:
			names = true
		case !serializableProvenNotParcelable(resolver, fqn, map[string]bool{}):
			return
		}
	}
	if !names {
		return
	}
	// An unnamed companion object is reported at its `companion` keyword.
	for _, kind := range []string{"type_identifier", "identifier", "companion"} {
		if name, ok := file.FlatFindChild(idx, kind); ok {
			ctx.EmitAtNode(name, serializableUsageMessage)
			return
		}
	}
}

// serializableIndexingResolver returns resolver when it indexed file's sources, else nil. The pipeline builds no
// source index for a project without Kotlin files, so there a source class is indistinguishable from a library one;
// the rule then proves only what it can without the resolver (#2065 review).
func serializableIndexingResolver(resolver typeinfer.TypeResolver, file *scanner.File) typeinfer.TypeResolver {
	r := resolver
	if c, ok := r.(interface{ Fallback() typeinfer.TypeResolver }); ok {
		r = c.Fallback()
	}
	if infos, ok := r.(interface {
		FileTypeInfoOf(path string) *typeinfer.FileTypeInfo
	}); ok && infos.FileTypeInfoOf(file.Path) == nil {
		return nil
	}
	return resolver
}

// serializableDeclarationIsExempt reports a Kotlin enum or annotation class. Java enums and annotation types have
// node types the rule does not dispatch.
func serializableDeclarationIsExempt(file *scanner.File, idx uint32) bool {
	if file.Language == scanner.LangJava {
		return false
	}
	return file.FlatHasChildOfType(idx, "enum") || file.FlatHasModifier(idx, "enum") || file.FlatHasModifier(idx, "annotation")
}

// serializableWrittenSupertypes returns a declaration's supertypes as written, without type arguments. An entry is
// "" for a Kotlin function type.
func serializableWrittenSupertypes(file *scanner.File, idx uint32) []string {
	var out []string
	if file.Language == scanner.LangJava {
		for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
			switch file.FlatType(child) {
			case "superclass":
				for t := file.FlatFirstChild(child); t != 0; t = file.FlatNextSib(t) {
					if file.FlatType(t) != "extends" {
						out = append(out, serializableTypeText(file, t))
					}
				}
			case "super_interfaces", "extends_interfaces":
				if list, ok := file.FlatFindChild(child, "type_list"); ok {
					for t := file.FlatFirstChild(list); t != 0; t = file.FlatNextSib(t) {
						if file.FlatType(t) != "," {
							out = append(out, serializableTypeText(file, t))
						}
					}
				}
			}
		}
		return out
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "delegation_specifier" {
			continue
		}
		spec := child
		for _, wrapper := range []string{"constructor_invocation", "explicit_delegation"} {
			if inner, ok := file.FlatFindChild(child, wrapper); ok {
				spec = inner
			}
		}
		if userType, ok := file.FlatFindChild(spec, "user_type"); ok {
			out = append(out, serializableTypeText(file, userType))
		} else if _, fn := file.FlatFindChild(spec, "function_type"); fn {
			out = append(out, "")
		} else {
			// An unrecognized shape: a name that resolves to nothing makes the rule abstain.
			out = append(out, "?")
		}
	}
	return out
}

// serializableTypeText returns a type's dotted name without type arguments or whitespace.
func serializableTypeText(file *scanner.File, node uint32) string {
	text := file.FlatNodeText(node)
	if i := strings.IndexByte(text, '<'); i >= 0 {
		text = text[:i]
	}
	return strings.Join(strings.Fields(text), "")
}

// serializableResolveInFile resolves a supertype written in file on the declaration decl to an FQN, or returns ""
// when krit cannot prove what it names. In both languages a type declared in scope at decl or an explicit import
// wins, then a class of the file's own package, then a wildcard import, then the default imports.
func serializableResolveInFile(resolver typeinfer.TypeResolver, file *scanner.File, decl uint32, text string) string {
	head, rest, qualified := strings.Cut(text, ".")
	if head == "" {
		return ""
	}
	if local, declared := serializableTypeInScope(resolver, file, decl, head); declared {
		if qualified || local == 0 {
			// A nested name under a same-file class, or a typealias: krit does not follow either.
			return ""
		}
		return serializableSameFileClassFQN(resolver, file, head)
	}
	if full, ok := lintImportsOf(file).bySimple[head]; ok {
		if qualified {
			return full + "." + rest
		}
		return full
	}
	if qualified {
		if head[0] >= 'a' && head[0] <= 'z' {
			return text
		}
		// `Outer.Inner` under a class krit has not placed.
		return ""
	}
	pkg := moshiFilePackage(file)
	if fqn := serializableSourceClassFQN(resolver, serializableJoin(pkg, text)); fqn != "" {
		return fqn
	}
	for _, star := range lintImportsOf(file).stars {
		if fqn := serializableSourceClassFQN(resolver, star+"."+text); fqn != "" {
			return fqn
		}
		if star == "java.io" && (text == "Serializable" || text == "Externalizable") ||
			star == "android.os" && text == "Parcelable" {
			if resolver == nil {
				// Without the resolver a same-package class of that name in another file cannot be ruled out.
				return ""
			}
			return star + "." + text
		}
	}
	return serializableDefaultImport(file.Language, text)
}

func serializableJoin(pkg, name string) string {
	if pkg == "" {
		return name
	}
	return pkg + "." + name
}

// serializableTypeInScope returns the type named name that a simple name written on decl's supertype list can see
// in the file: a declaration among the direct children of decl, of an enclosing class body or block, or of the
// file, or a nested type an enclosing class inherits from its supertypes, which in both languages wins over the
// file's imports. It returns 0 with true for a Kotlin typealias, an inherited nested type, and an enclosing class
// whose supertypes krit cannot place, so the name resolves to nothing. A type nested in an unrelated class is not
// in scope, and neither are the nested types decl itself inherits: its own supertype list cannot see them.
func serializableTypeInScope(resolver typeinfer.TypeResolver, file *scanner.File, decl uint32, name string) (uint32, bool) {
	// decl's own members are conservatively treated as visible too, so its body is searched first.
	for _, bodyType := range []string{"class_body", "interface_body"} {
		if body, ok := file.FlatFindChild(decl, bodyType); ok {
			if n, found := serializableChildDeclaresType(file, body, name); found {
				return n, true
			}
		}
	}
	for scope, ok := file.FlatParent(decl); ok; scope, ok = file.FlatParent(scope) {
		if n, found := serializableChildDeclaresType(file, scope, name); found {
			return n, true
		}
		if serializableIsClassLike(file, scope) {
			if found, unknown := serializableInheritsNestedType(resolver, file, scope, name, map[string]bool{}); found || unknown {
				return 0, true
			}
		}
		if scope == 0 {
			break
		}
	}
	return 0, false
}

// serializableIsClassLike reports a declaration whose supertypes' nested types are in scope in its body.
func serializableIsClassLike(file *scanner.File, n uint32) bool {
	switch file.FlatType(n) {
	case "class_declaration", "object_declaration", "companion_object", "object_literal", "interface_declaration",
		"record_declaration", "enum_declaration":
		return true
	case "object_creation_expression":
		// A Java anonymous class.
		_, ok := file.FlatFindChild(n, "class_body")
		return ok
	}
	return false
}

// serializableClassLikeSupertypes returns cls's supertypes as written; a Java anonymous class's is its created type.
func serializableClassLikeSupertypes(file *scanner.File, cls uint32) []string {
	if file.FlatType(cls) != "object_creation_expression" {
		return serializableWrittenSupertypes(file, cls)
	}
	for child := file.FlatFirstChild(cls); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "type_identifier", "scoped_type_identifier", "generic_type":
			return []string{serializableTypeText(file, child)}
		}
	}
	return []string{"?"}
}

// serializableInheritsNestedType reports whether the class-like declaration cls inherits a nested type called name
// from a supertype: one declared in the file, followed through its body and supertypes, or a source class the
// resolver indexes, followed through its recorded supertypes. unknown is true when a supertype cannot be placed,
// or when one is a project class and there is no resolver to look inside it. A library supertype is taken to declare
// no such type.
func serializableInheritsNestedType(resolver typeinfer.TypeResolver, file *scanner.File, cls uint32, name string, seen map[string]bool) (found, unknown bool) {
	// Each enclosing class re-asks this while its nested declarations resolve their own supertypes; the answer
	// depends only on the class and the name, so it is computed once per file.
	memo := filefacts.NodeFact(fileFactsCache(), file, cls, slotSerializableInherits+name, func() [2]bool {
		found, unknown := serializableInheritsNestedTypeUncached(resolver, file, cls, name, seen)
		return [2]bool{found, unknown}
	})
	return memo[0], memo[1]
}

func serializableInheritsNestedTypeUncached(resolver typeinfer.TypeResolver, file *scanner.File, cls uint32, name string, seen map[string]bool) (found, unknown bool) {
	for _, super := range serializableClassLikeSupertypes(file, cls) {
		if super == "" {
			continue
		}
		head, _, qualified := strings.Cut(super, ".")
		if !qualified && head != "" {
			if local, declared := serializableTypeInScope(resolver, file, cls, head); declared {
				if local == 0 {
					return false, true
				}
				key := "\x00" + file.Path + "\x00" + strconv.FormatUint(uint64(local), 10)
				if seen[key] {
					continue
				}
				seen[key] = true
				for _, bodyType := range []string{"class_body", "interface_body", "enum_class_body", "enum_body"} {
					if body, ok := file.FlatFindChild(local, bodyType); ok {
						if _, declares := serializableChildDeclaresType(file, body, name); declares {
							return true, false
						}
					}
				}
				if found, unknown := serializableInheritsNestedType(resolver, file, local, name, seen); found || unknown {
					return found, unknown
				}
				continue
			}
		}
		fqn := serializableResolveInFile(resolver, file, cls, super)
		if fqn == "" && !qualified && serializableNoSourceClassNamed(resolver, file, head) {
			// Not declared in scope, imported, or a source class of the package or a wildcard-imported package: a
			// library class, such as Fragment through `import androidx.fragment.app.*`, taken to declare no
			// nested type of the name.
			continue
		}
		if found, unknown := serializableFQNDeclaresNestedType(resolver, fqn, name, seen); found || unknown {
			return found, unknown
		}
	}
	return false, false
}

// serializableNoSourceClassNamed reports whether the resolver indexes no source class called name in the file's
// package or a wildcard-imported package. Without a resolver nothing is known, so it reports false.
func serializableNoSourceClassNamed(resolver typeinfer.TypeResolver, file *scanner.File, name string) bool {
	if resolver == nil || name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	if serializableSourceClassFQN(resolver, serializableJoin(moshiFilePackage(file), name)) != "" {
		return false
	}
	for _, star := range lintImportsOf(file).stars {
		if serializableSourceClassFQN(resolver, star+"."+name) != "" {
			return false
		}
	}
	return true
}

// serializableFQNDeclaresNestedType reports whether the type fqn, or a supertype of it, declares a nested type called
// name, as serializableInheritsNestedType does for a supertype resolved to an FQN.
func serializableFQNDeclaresNestedType(resolver typeinfer.TypeResolver, fqn, name string, seen map[string]bool) (found, unknown bool) {
	switch {
	case fqn == "":
		return false, true
	case seen[fqn] || strings.HasPrefix(fqn, "java.") || strings.HasPrefix(fqn, "javax.") || strings.HasPrefix(fqn, "kotlin."):
		return false, false
	}
	seen[fqn] = true
	if resolver == nil {
		// A project class's nested types cannot be ruled out without the resolver.
		return false, true
	}
	info := resolver.ClassHierarchy(fqn)
	if info == nil || info.FQN != fqn || info.File == "" {
		return false, false
	}
	if finder, ok := resolver.(typeinfer.SourceClassFinder); !ok {
		return false, true
	} else if finder.SourceClass(fqn+"."+name) != nil {
		return true, false
	}
	for _, super := range slackRecordedSupertypes(info) {
		if found, unknown := serializableFQNDeclaresNestedType(resolver, serializableAncestorFQN(resolver, info, super), name, seen); found || unknown {
			return found, unknown
		}
	}
	return false, false
}

// serializableChildDeclaresType looks for a type called name among scope's direct children.
func serializableChildDeclaresType(file *scanner.File, scope uint32, name string) (uint32, bool) {
	for child := file.FlatFirstChild(scope); child != 0; child = file.FlatNextSib(child) {
		if n, found := serializableDeclaredType(file, child, name); found {
			return n, true
		}
	}
	return 0, false
}

// serializableDeclaredType reports whether n declares a type called name; a typealias is returned as 0.
func serializableDeclaredType(file *scanner.File, n uint32, name string) (uint32, bool) {
	switch file.FlatType(n) {
	case "class_declaration", "object_declaration", "interface_declaration", "enum_declaration",
		"record_declaration", "annotation_type_declaration":
		for _, kind := range []string{"type_identifier", "identifier"} {
			if id, ok := file.FlatFindChild(n, kind); ok {
				return n, file.FlatNodeTextEquals(id, name)
			}
		}
	case "type_alias":
		if id, ok := file.FlatFindChild(n, "type_identifier"); ok && file.FlatNodeTextEquals(id, name) {
			return 0, true
		}
	}
	return 0, false
}

// serializableSameFileClassFQN returns the resolver's FQN for a class declared in file, or "".
func serializableSameFileClassFQN(resolver typeinfer.TypeResolver, file *scanner.File, name string) string {
	if resolver == nil {
		return ""
	}
	for _, key := range []string{serializableJoin(moshiFilePackage(file), name), name} {
		if info := resolver.ClassHierarchy(key); info != nil && info.File == file.Path && info.FQN != "" {
			return info.FQN
		}
	}
	return ""
}

// serializableSourceClassFQN returns fqn when the resolver indexes a source class of exactly that name.
func serializableSourceClassFQN(resolver typeinfer.TypeResolver, fqn string) string {
	if resolver == nil {
		return ""
	}
	if info := resolver.ClassHierarchy(fqn); info != nil && info.FQN == fqn && info.File != "" {
		return fqn
	}
	return ""
}

// serializableKotlinDefaults are the default-imported Kotlin types a class can extend or implement.
var serializableKotlinDefaults = map[string]string{
	"Any": "kotlin.Any", "Comparable": "kotlin.Comparable", "CharSequence": "kotlin.CharSequence",
	"Number": "kotlin.Number", "Throwable": "kotlin.Throwable", "Exception": "kotlin.Exception",
	"RuntimeException": "kotlin.RuntimeException", "Error": "kotlin.Error", "Iterable": "kotlin.collections.Iterable",
	"Collection": "kotlin.collections.Collection", "List": "kotlin.collections.List", "Set": "kotlin.collections.Set",
	"Map": "kotlin.collections.Map", "Iterator": "kotlin.collections.Iterator", "Cloneable": "kotlin.Cloneable",
	"IllegalStateException": "kotlin.IllegalStateException", "IllegalArgumentException": "kotlin.IllegalArgumentException",
	"UnsupportedOperationException": "kotlin.UnsupportedOperationException",
	// kotlin.collections typealiases of the java.util classes, and its abstract bases.
	"ArrayList": "kotlin.collections.ArrayList", "HashMap": "kotlin.collections.HashMap",
	"LinkedHashMap": "kotlin.collections.LinkedHashMap", "HashSet": "kotlin.collections.HashSet",
	"LinkedHashSet": "kotlin.collections.LinkedHashSet", "AbstractList": "kotlin.collections.AbstractList",
	"AbstractMutableList": "kotlin.collections.AbstractMutableList", "AbstractMap": "kotlin.collections.AbstractMap",
	"AbstractMutableMap": "kotlin.collections.AbstractMutableMap", "AbstractSet": "kotlin.collections.AbstractSet",
	"AbstractMutableSet": "kotlin.collections.AbstractMutableSet", "AbstractCollection": "kotlin.collections.AbstractCollection",
	"AbstractMutableCollection": "kotlin.collections.AbstractMutableCollection",
}

// serializableDefaultImport resolves a simple name through the language's default imports (java.lang for Java;
// kotlin.*, kotlin.collections.* and java.lang.* for Kotlin), or returns "".
func serializableDefaultImport(lang scanner.Language, name string) string {
	if lang != scanner.LangJava {
		if fqn, ok := serializableKotlinDefaults[name]; ok {
			return fqn
		}
	}
	if fqn, ok := typeinfer.KotlinAutoImports[name]; ok && strings.HasPrefix(fqn, "java.lang.") {
		return fqn
	}
	switch name {
	case "Object", "Comparable", "Cloneable", "Runnable", "Iterable", "AutoCloseable", "CharSequence", "Number":
		return "java.lang." + name
	}
	return ""
}

// serializableProvenNotParcelable reports whether the type fqn is proven not to be android.os.Parcelable: a JDK or
// Kotlin standard type, or a source class whose supertypes, resolved through its own file, all are.
func serializableProvenNotParcelable(resolver typeinfer.TypeResolver, fqn string, seen map[string]bool) bool {
	switch {
	case fqn == "" || fqn == fqnAndroidParcelable:
		return false
	case strings.HasPrefix(fqn, "java.") || strings.HasPrefix(fqn, "javax.") || strings.HasPrefix(fqn, "kotlin."):
		return true
	}
	if seen[fqn] {
		return true
	}
	seen[fqn] = true
	if resolver == nil {
		return false
	}
	info := resolver.ClassHierarchy(fqn)
	if info == nil || info.FQN != fqn || info.File == "" {
		return false
	}
	for _, super := range slackRecordedSupertypes(info) {
		if !serializableProvenNotParcelable(resolver, serializableAncestorFQN(resolver, info, super), seen) {
			return false
		}
	}
	return true
}

// serializableAncestorFQN resolves a supertype a source class records, as written in its file, like
// slackSupertypeFQN but without the fallback to any source class of that simple name: an unproven name is "".
func serializableAncestorFQN(resolver typeinfer.TypeResolver, info *typeinfer.ClassInfo, super string) string {
	if i := strings.IndexByte(super, '<'); i >= 0 {
		super = super[:i]
	}
	super = strings.TrimSpace(super)
	head, rest, nested := strings.Cut(super, ".")
	if head == "" {
		return ""
	}
	java := strings.HasSuffix(info.File, ".java")
	var fqn string
	if java {
		fqn = slackJavaFileImports(info.File)[head]
	} else {
		fqn = resolver.ResolveImport(head, &scanner.File{Path: info.File, Language: scanner.LangKotlin})
	}
	if strings.Contains(fqn, ".") {
		if nested {
			return fqn + "." + rest
		}
		return fqn
	}
	pkg := slackClassPackage(info)
	if nested {
		if head[0] >= 'a' && head[0] <= 'z' {
			return super
		}
		// `Outer.Inner` under an unimported class of the declaring file's package.
		if pkg != "" {
			if outer := serializableSourceClassFQN(resolver, pkg+"."+head); outer != "" {
				return outer + "." + rest
			}
		}
		return ""
	}
	if pkg != "" {
		if same := serializableSourceClassFQN(resolver, pkg+"."+super); same != "" {
			return same
		}
	}
	lang := scanner.LangKotlin
	if java {
		lang = scanner.LangJava
	}
	return serializableDefaultImport(lang, super)
}
