package rules

// SerializableUsage generalizes slack-lints 0.11.1's SerializableDetector (slack-lint-checks/src/main/java/slack/lint/
// SerializableDetector.kt). The detector only walks supertypes of classes in `slack` packages, so outside Slack's own
// sources it reports nothing; krit reports any project class or object that names `java.io.Serializable` (or
// `java.io.Externalizable`) as a supertype without also being an `android.os.Parcelable`, optionally limited to
// configured package prefixes. It keeps the Lint issue ID so Lint suppressions and lint.xml entries apply.
//
// A finding needs proof on both counts. The written supertype must resolve to java.io's interface: through an
// explicit import or alias, its full name, or a `java.io.*` import that no same-package class shadows. Every other
// supertype must be shown not to be Parcelable: a `java.`, `javax.` or `kotlin.` type, or a source class whose own
// supertypes all pass the same test. Anything else, a library class or a name the resolver cannot place, makes the
// rule abstain. Only the declaration that names the interface is reported: its subclasses are Serializable by
// inheritance, as exceptions are through Throwable. Interfaces, enums and annotation types are never reported.

import (
	"bytes"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

const (
	slackSerializableUsage = "SerializableUsage"

	serializableUsageMessage = "Don't use Serializable: it's brittle, relies on reflection and doesn't work well with " +
		"Kotlin. Implement Parcelable or use a safer serialization mechanism."

	fqnJavaSerializable   = "java.io.Serializable"
	fqnJavaExternalizable = "java.io.Externalizable"
	fqnAndroidParcelable  = "android.os.Parcelable"

	slotSerializableTypeNames = "serializableUsageTypeNames"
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

// serializableUsagePackageMatches reports whether pkg is one of prefixes or nested in one; no prefixes match all.
func serializableUsagePackageMatches(prefixes []string, pkg string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, prefix := range prefixes {
		prefix = strings.TrimSuffix(strings.TrimSpace(prefix), ".")
		if prefix != "" && (pkg == prefix || strings.HasPrefix(pkg, prefix+".")) {
			return true
		}
	}
	return false
}

func (r *SerializableUsageRule) check(ctx *api.Context) {
	file, idx := ctx.File, ctx.Idx
	if serializableDeclarationIsExempt(file, idx) {
		return
	}
	if !serializableUsagePackageMatches(r.Packages, moshiFilePackage(file)) {
		return
	}
	names := false
	for _, super := range serializableWrittenSupertypes(file, idx) {
		if super == "" {
			// A supertype krit cannot name (a function type is the only one) is not a Parcelable.
			continue
		}
		fqn := serializableResolveInFile(ctx.Resolver, file, super)
		switch {
		case fqn == fqnJavaSerializable || fqn == fqnJavaExternalizable:
			names = true
		case !serializableProvenNotParcelable(ctx.Resolver, fqn, map[string]bool{}):
			return
		}
	}
	if !names || flatHasAnnotationNamed(file, idx, "Parcelize") {
		return
	}
	for _, kind := range []string{"type_identifier", "identifier"} {
		if name, ok := file.FlatFindChild(idx, kind); ok {
			ctx.EmitAtNode(name, serializableUsageMessage)
			return
		}
	}
}

// serializableDeclarationIsExempt reports a Kotlin interface, enum or annotation class. Java dispatches only
// class and record declarations.
func serializableDeclarationIsExempt(file *scanner.File, idx uint32) bool {
	if file.Language == scanner.LangJava {
		return false
	}
	if file.FlatHasChildOfType(idx, "interface") || file.FlatHasChildOfType(idx, "enum") {
		return true
	}
	return file.FlatHasModifier(idx, "enum") || file.FlatHasModifier(idx, "annotation")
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
			case "super_interfaces":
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
	text = strings.Join(strings.Fields(text), "")
	// Kotlin's nullable or annotated forms do not occur in supertype lists; a stray `?` stays and resolves to nothing.
	return text
}

// serializableResolveInFile resolves a supertype written in file to an FQN, or returns "" when krit cannot prove
// what it names. In both languages a type declared in the file (a nested one included) or an explicit import wins,
// then a class of the file's own package, then a wildcard import, then the default imports.
func serializableResolveInFile(resolver typeinfer.TypeResolver, file *scanner.File, text string) string {
	head, rest, qualified := strings.Cut(text, ".")
	if head == "" {
		return ""
	}
	if decl, declared := serializableFileTypeNames(file)[head]; declared {
		if qualified || decl == 0 {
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

// serializableFileTypeNames maps each type name the file declares, at any depth, to its declaration; a Kotlin
// typealias maps to 0.
func serializableFileTypeNames(file *scanner.File) map[string]uint32 {
	return filefacts.FileFact(fileFactsCache(), file, slotSerializableTypeNames, func() map[string]uint32 {
		out := map[string]uint32{}
		file.FlatWalkAllNodes(0, func(n uint32) {
			switch file.FlatType(n) {
			case "class_declaration", "object_declaration", "interface_declaration", "enum_declaration",
				"record_declaration", "annotation_type_declaration":
				for _, kind := range []string{"type_identifier", "identifier"} {
					if id, ok := file.FlatFindChild(n, kind); ok {
						out[file.FlatNodeText(id)] = n
						break
					}
				}
			case "type_alias":
				if id, ok := file.FlatFindChild(n, "type_identifier"); ok {
					out[file.FlatNodeText(id)] = 0
				}
			}
		})
		return out
	})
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
	if nested {
		if head[0] >= 'a' && head[0] <= 'z' {
			return super
		}
		return ""
	}
	if pkg := slackClassPackage(info); pkg != "" {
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
