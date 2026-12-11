package javafacts

import (
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/strutil"
)

type SourceIndex struct {
	Files          map[string]*JavaFileFacts
	ClassesByFQN   map[string]JavaClassFact
	ClassesByName  map[string][]JavaClassFact
	PackageClasses map[string]map[string]JavaClassFact
}

type JavaFileFacts struct {
	File            string
	Content         string
	Package         string
	Imports         map[string]string
	StaticImports   map[string]string
	WildcardImports []string
	// Classes holds the file's type declarations by simple name; a nested
	// class and another type's nested class of the same name share an entry.
	Classes map[string]JavaClassFact
	// Declared lists every type declaration in source order, so two nested
	// classes of the same simple name stay apart. Its entries carry no
	// methods or fields.
	Declared []JavaClassFact
	// codeMentions is a newline-joined haystack of qualified identifier
	// node texts (scoped_identifier, scoped_type_identifier) collected
	// directly from the Java AST. It excludes comments and string
	// literals so that ImportsOrMentions does not match an FQN that
	// only appears in a doc comment or a string constant.
	codeMentions string
}

type JavaClassFact struct {
	Name    string
	FQN     string
	Package string
	// Kind is the declaration keyword: "class", "interface", "enum",
	// "record" or "annotation".
	Kind string
	// Final, Abstract and Sealed mirror the declaration's modifiers.
	Final    bool
	Abstract bool
	Sealed   bool
	// Nested reports a member type of another type, and Outer that type's
	// FQN; Inner, a nested class that is not static, declared in a class,
	// enum or record.
	Nested bool
	Outer  string
	Inner  bool
	// Supertypes lists the extends and implements clauses' types as written,
	// without type arguments; type-parameter bounds and permits are not
	// supertypes.
	Supertypes  []string
	Annotations []string
	Methods     map[string][]JavaMethodFact
	Fields      map[string]JavaFieldFact
}

type JavaMethodFact struct {
	Name        string
	ReturnType  string
	Annotations []string
	Static      bool
}

type JavaFieldFact struct {
	Name        string
	Type        string
	Annotations []string
	Static      bool
	// Final is set for a field declared final, and for an interface field, which is implicitly final.
	Final bool
	// StringValue is the initializer's value when HasStringValue: a one-line string literal without escapes (#1618).
	StringValue    string
	HasStringValue bool
	// Suppress lists the string arguments of @SuppressWarnings and @SuppressLint on the field and its enclosing
	// classes.
	Suppress []string
}

var (
	sourceFactsCache sync.Map // *scanner.File -> *JavaFileFacts
	sourceIndexCache sync.Map // string -> *SourceIndex

	javaPackageRe = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z_$][A-Za-z0-9_$.]*)\s*;`)
	javaImportRe  = regexp.MustCompile(`(?m)^\s*import\s+(static\s+)?([A-Za-z_$][A-Za-z0-9_$.*]*)\s*;`)
	javaAnnoRe    = regexp.MustCompile(`@([A-Za-z_$][A-Za-z0-9_$.]*)`)
)

func SourceFactsForFile(file *scanner.File) *JavaFileFacts {
	if file == nil || file.Language != scanner.LangJava {
		return nil
	}
	if cached, ok := sourceFactsCache.Load(file); ok {
		return cached.(*JavaFileFacts)
	}
	facts := buildSourceFactsForFile(file)
	sourceFactsCache.Store(file, facts)
	return facts
}

func SourceIndexForFiles(files []*scanner.File) *SourceIndex {
	key := sourceIndexKey(files)
	if key != "" {
		if cached, ok := sourceIndexCache.Load(key); ok {
			return cached.(*SourceIndex)
		}
	}
	idx := &SourceIndex{
		Files:          make(map[string]*JavaFileFacts),
		ClassesByFQN:   make(map[string]JavaClassFact),
		ClassesByName:  make(map[string][]JavaClassFact),
		PackageClasses: make(map[string]map[string]JavaClassFact),
	}
	for _, file := range files {
		facts := SourceFactsForFile(file)
		if facts == nil {
			continue
		}
		idx.Files[file.Path] = facts
		for _, classFact := range facts.Classes {
			idx.ClassesByFQN[classFact.FQN] = classFact
			idx.ClassesByName[classFact.Name] = append(idx.ClassesByName[classFact.Name], classFact)
			if idx.PackageClasses[classFact.Package] == nil {
				idx.PackageClasses[classFact.Package] = make(map[string]JavaClassFact)
			}
			idx.PackageClasses[classFact.Package][classFact.Name] = classFact
		}
	}
	if key != "" {
		sourceIndexCache.Store(key, idx)
	}
	return idx
}

func (f *JavaFileFacts) ResolveType(name string, project *SourceIndex) string {
	name = normalizeJavaTypeName(name)
	if name == "" {
		return ""
	}
	if strings.Contains(name, ".") {
		return name
	}
	if classFact, ok := f.Classes[name]; ok {
		return classFact.FQN
	}
	if project != nil {
		if classFact, ok := project.PackageClasses[f.Package][name]; ok {
			return classFact.FQN
		}
	}
	if imported := f.Imports[name]; imported != "" {
		return imported
	}
	for _, pkg := range f.WildcardImports {
		if project != nil {
			if classFact, ok := project.PackageClasses[pkg][name]; ok {
				return classFact.FQN
			}
		}
		if known := knownJavaType(pkg, name); known != "" {
			return known
		}
	}
	if known := knownJavaSimpleType(name); known != "" {
		return known
	}
	if f.Package != "" {
		return f.Package + "." + name
	}
	return name
}

func (f *JavaFileFacts) ImportsOrMentions(fqn string) bool {
	if f == nil || fqn == "" {
		return false
	}
	simple := simpleJavaName(fqn)
	for _, imported := range f.Imports {
		if imported == fqn {
			return true
		}
	}
	for _, imported := range f.StaticImports {
		if imported == fqn || strings.HasPrefix(imported, fqn+".") {
			return true
		}
	}
	pkg := packagePart(fqn)
	for _, wildcard := range f.WildcardImports {
		if wildcard == pkg && knownJavaType(wildcard, simple) == fqn {
			return true
		}
	}
	return strings.Contains(f.codeMentions, fqn)
}

func buildSourceFactsForFile(file *scanner.File) *JavaFileFacts {
	content := string(file.Content)
	facts := &JavaFileFacts{
		File:          file.Path,
		Content:       content,
		Package:       javaPackageFromContent(content),
		Imports:       make(map[string]string),
		StaticImports: make(map[string]string),
		Classes:       make(map[string]JavaClassFact),
	}
	for _, match := range javaImportRe.FindAllStringSubmatch(content, -1) {
		target := strings.TrimSpace(match[2])
		if strings.HasSuffix(target, ".*") {
			pkg := strings.TrimSuffix(target, ".*")
			if match[1] != "" {
				facts.StaticImports["*:"+pkg] = pkg
			} else {
				facts.WildcardImports = append(facts.WildcardImports, pkg)
			}
			continue
		}
		simple := simpleJavaName(target)
		if match[1] != "" {
			facts.StaticImports[simple] = target
		} else {
			facts.Imports[simple] = target
		}
	}
	if file.FlatTree == nil {
		return facts
	}
	file.FlatWalkAllNodes(0, func(node uint32) {
		switch file.FlatType(node) {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			addClassFact(file, facts, node)
		}
	})
	file.FlatWalkAllNodes(0, func(node uint32) {
		switch file.FlatType(node) {
		case "method_declaration":
			addMethodFact(file, facts, node)
		case "field_declaration", "constant_declaration":
			// constant_declaration is an interface's field.
			addFieldFacts(file, facts, node)
		}
	})
	facts.codeMentions = collectJavaCodeMentions(file)
	return facts
}

// collectJavaCodeMentions returns a newline-joined haystack of every
// qualified-identifier-bearing AST node in file. Comments and string /
// character literals are separate AST nodes, so they are excluded by
// construction. This is the lexical-aware fallback for ImportsOrMentions:
// an FQN counts as "mentioned" only when it appears in a real code
// reference (a scoped_identifier or annotation target), not when it
// merely appears as a substring inside a doc comment or string constant.
func collectJavaCodeMentions(file *scanner.File) string {
	if file == nil || file.FlatTree == nil {
		return ""
	}
	var b strings.Builder
	file.FlatWalkAllNodes(0, func(node uint32) {
		switch file.FlatType(node) {
		case "scoped_identifier", "scoped_type_identifier", "scoped_absolute_identifier", "package_declaration":
			b.WriteString(file.FlatNodeText(node))
			b.WriteByte('\n')
		}
	})
	return b.String()
}

func addClassFact(file *scanner.File, facts *JavaFileFacts, node uint32) {
	name := file.FlatChildTextOrEmpty(node, "identifier")
	if name == "" {
		return
	}
	owner := javaOwnerName(file, facts.Package, node)
	fqn := name
	if owner != "" {
		fqn = owner + "." + name
	} else if facts.Package != "" {
		fqn = facts.Package + "." + name
	}
	classFact := JavaClassFact{
		Name:        name,
		FQN:         fqn,
		Package:     facts.Package,
		Kind:        javaDeclarationKinds[file.FlatType(node)],
		Final:       file.FlatHasModifier(node, "final"),
		Abstract:    file.FlatHasModifier(node, "abstract"),
		Sealed:      file.FlatHasModifier(node, "sealed"),
		Nested:      owner != "",
		Outer:       owner,
		Supertypes:  javaDeclarationSupertypes(file, node),
		Annotations: javaAnnotations(javaDeclarationHeader(file.FlatNodeText(node))),
		Methods:     make(map[string][]JavaMethodFact),
		Fields:      make(map[string]JavaFieldFact),
	}
	classFact.Inner = classFact.Nested && classFact.Kind == "class" && !file.FlatHasModifier(node, "static") && javaEnclosedByClass(file, node)
	facts.Classes[name] = classFact
	facts.Declared = append(facts.Declared, classFact)
}

// javaEnclosedByClass reports whether a type declaration's innermost enclosing type is a class, enum or record. A
// member type of an interface or annotation is implicitly static.
func javaEnclosedByClass(file *scanner.File, node uint32) bool {
	for parent, ok := file.FlatParent(node); ok; parent, ok = file.FlatParent(parent) {
		switch file.FlatType(parent) {
		case "class_declaration", "enum_declaration", "record_declaration":
			return true
		case "interface_declaration", "annotation_type_declaration":
			return false
		}
	}
	return false
}

// javaDeclarationSupertypes returns a type declaration's supertypes from its superclass, super_interfaces and
// extends_interfaces clauses, as written and without type arguments.
func javaDeclarationSupertypes(file *scanner.File, node uint32) []string {
	var out []string
	for child := file.FlatFirstChild(node); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "superclass", "super_interfaces", "extends_interfaces":
			file.FlatWalkAllNodes(child, func(n uint32) {
				if p, ok := file.FlatParent(n); !ok || (p != child && file.FlatType(p) != "type_list") {
					return
				}
				if name := javaTypeName(file, n); name != "" {
					out = append(out, name)
				}
			})
		}
	}
	return strutil.UniqueTrimmed(out)
}

// javaTypeName returns a type node's name without type arguments or annotations: `Foo` for `Foo<T>`, `a.b.Foo` for a
// qualified type; "" for a node that is not a type.
func javaTypeName(file *scanner.File, n uint32) string {
	switch file.FlatType(n) {
	case "type_identifier":
		return file.FlatNodeText(n)
	case "scoped_type_identifier":
		var parts []string
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			if name := javaTypeName(file, c); name != "" {
				parts = append(parts, name)
			}
		}
		return strings.Join(parts, ".")
	case "generic_type":
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			if name := javaTypeName(file, c); name != "" {
				return name
			}
		}
	case "annotated_type":
		var last string
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			if name := javaTypeName(file, c); name != "" {
				last = name
			}
		}
		return last
	}
	return ""
}

var javaDeclarationKinds = map[string]string{
	"class_declaration":           "class",
	"interface_declaration":       "interface",
	"enum_declaration":            "enum",
	"record_declaration":          "record",
	"annotation_type_declaration": "annotation",
}

func addMethodFact(file *scanner.File, facts *JavaFileFacts, node uint32) {
	ownerName, ok := enclosingJavaClassName(file, node)
	if !ok {
		return
	}
	classFact, ok := facts.Classes[ownerName]
	if !ok {
		return
	}
	name := file.FlatChildTextOrEmpty(node, "identifier")
	if name == "" {
		return
	}
	method := JavaMethodFact{
		Name:        name,
		ReturnType:  javaMethodReturnType(file.FlatNodeText(node), name),
		Annotations: javaAnnotations(javaDeclarationHeader(file.FlatNodeText(node))),
		Static:      file.FlatHasModifier(node, "static"),
	}
	classFact.Methods[name] = append(classFact.Methods[name], method)
	facts.Classes[ownerName] = classFact
}

func addFieldFacts(file *scanner.File, facts *JavaFileFacts, node uint32) {
	ownerName, ok := enclosingJavaClassName(file, node)
	if !ok {
		return
	}
	classFact, ok := facts.Classes[ownerName]
	if !ok {
		return
	}
	text := file.FlatNodeText(node)
	annotations := javaAnnotations(text)
	static := file.FlatHasModifier(node, "static")
	final := file.FlatHasModifier(node, "final") || javaFieldInInterface(file, node)
	var suppress []string
	if final {
		suppress = javaSuppressions(file, node)
	}
	file.FlatWalkNodes(node, "variable_declarator", func(child uint32) {
		name := file.FlatChildTextOrEmpty(child, "identifier")
		if name == "" {
			return
		}
		typ := javaFieldType(text, name)
		field := JavaFieldFact{Name: name, Type: typ, Annotations: annotations, Static: static, Final: final}
		if final {
			field.StringValue, field.HasStringValue = javaDeclaratorStringValue(file, child)
			if field.HasStringValue {
				field.Suppress = suppress
			}
		}
		classFact.Fields[name] = field
	})
	facts.Classes[ownerName] = classFact
}

func javaPackageFromContent(content string) string {
	match := javaPackageRe.FindStringSubmatch(content)
	if len(match) == 0 {
		return ""
	}
	return match[1]
}

func javaOwnerName(file *scanner.File, pkg string, node uint32) string {
	var names []string
	for parent, ok := file.FlatParent(node); ok; parent, ok = file.FlatParent(parent) {
		switch file.FlatType(parent) {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			if name := file.FlatChildTextOrEmpty(parent, "identifier"); name != "" {
				names = append(names, name)
			}
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	owner := strings.Join(names, ".")
	if owner != "" && pkg != "" {
		return pkg + "." + owner
	}
	if owner != "" {
		return owner
	}
	return ""
}

func enclosingJavaClassName(file *scanner.File, node uint32) (string, bool) {
	for parent, ok := file.FlatParent(node); ok; parent, ok = file.FlatParent(parent) {
		switch file.FlatType(parent) {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			name := file.FlatChildTextOrEmpty(parent, "identifier")
			return name, name != ""
		}
	}
	return "", false
}

func javaAnnotations(text string) []string {
	var out []string
	for _, match := range javaAnnoRe.FindAllStringSubmatch(text, -1) {
		out = append(out, match[1])
	}
	return strutil.UniqueTrimmed(out)
}

func javaMethodReturnType(text, name string) string {
	header := javaDeclarationHeader(text)
	idx := strings.Index(header, name+"(")
	if idx < 0 {
		return ""
	}
	before := strings.TrimSpace(header[:idx])
	fields := strings.Fields(before)
	for i := len(fields) - 1; i >= 0; i-- {
		field := fields[i]
		if strings.HasPrefix(field, "@") || javaModifierWords[field] {
			continue
		}
		return normalizeJavaTypeName(field)
	}
	return ""
}

func javaFieldType(text, name string) string {
	header := strings.TrimSpace(strings.SplitN(text, "=", 2)[0])
	header = strings.TrimSuffix(header, ";")
	if idx := strings.Index(header, name); idx >= 0 {
		header = strings.TrimSpace(header[:idx])
	}
	fields := strings.Fields(header)
	for i := len(fields) - 1; i >= 0; i-- {
		field := fields[i]
		if strings.HasPrefix(field, "@") || javaModifierWords[field] {
			continue
		}
		return normalizeJavaTypeName(field)
	}
	return ""
}

func javaDeclarationHeader(text string) string {
	if idx := strings.Index(text, "{"); idx >= 0 {
		text = text[:idx]
	}
	if idx := strings.Index(text, ";"); idx >= 0 {
		text = text[:idx]
	}
	return strings.TrimSpace(text)
}

func normalizeJavaTypeName(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, ";,")
	value = strings.TrimPrefix(value, "new ")
	if idx := strings.Index(value, "<"); idx >= 0 {
		value = value[:idx]
	}
	value = strings.TrimSuffix(value, "[]")
	return strings.TrimSpace(value)
}

func simpleJavaName(fqn string) string {
	if idx := strings.LastIndex(fqn, "."); idx >= 0 {
		return fqn[idx+1:]
	}
	return fqn
}

func packagePart(fqn string) string {
	if idx := strings.LastIndex(fqn, "."); idx >= 0 {
		return fqn[:idx]
	}
	return ""
}

func sourceIndexKey(files []*scanner.File) string {
	var parts []string
	for _, file := range files {
		if file != nil && file.Language == scanner.LangJava {
			hash := fnv.New64a()
			_, _ = hash.Write(file.Content)
			parts = append(parts, file.Path, strconv.Itoa(len(file.Content)), strconv.FormatUint(hash.Sum64(), 16))
		}
	}
	return strings.Join(parts, "\x00")
}

func knownJavaSimpleType(name string) string {
	switch name {
	case "String", "Object", "Runnable", "Thread", "Exception", "RuntimeException", "Integer", "Long", "Boolean", "Void", "System", "Runtime":
		return "java.lang." + name
	case "List", "Map", "Set", "Collection", "ArrayList", "HashMap", "HashSet", "Collections":
		return "java.util." + name
	case "WebView", "WebSettings", "JavascriptInterface":
		return "android.webkit." + name
	case "SharedPreferences":
		return "android.content.SharedPreferences"
	case "FragmentManager", "FragmentTransaction":
		return "androidx.fragment.app." + name
	case "FileInputStream", "BufferedInputStream", "InputStream":
		return "java.io." + name
	}
	return ""
}

func knownJavaType(pkg, name string) string {
	known := knownJavaSimpleType(name)
	if known != "" && packagePart(known) == pkg {
		return known
	}
	return ""
}

var javaModifierWords = map[string]bool{
	"public": true, "private": true, "protected": true, "static": true, "final": true,
	"abstract": true, "synchronized": true, "native": true, "strictfp": true,
	"transient": true, "volatile": true, "default": true,
}

// javaFieldInInterface reports whether the field is declared directly in an interface or annotation type, whose
// fields are implicitly static and final.
func javaFieldInInterface(file *scanner.File, field uint32) bool {
	body, ok := file.FlatParent(field)
	if !ok {
		return false
	}
	owner, ok := file.FlatParent(body)
	if !ok {
		return false
	}
	t := file.FlatType(owner)
	return t == "interface_declaration" || t == "annotation_type_declaration"
}

// javaDeclaratorStringValue returns the value of a declarator's initializer when it is a one-line string literal
// without escapes.
func javaDeclaratorStringValue(file *scanner.File, declarator uint32) (string, bool) {
	afterEquals := false
	for child := file.FlatFirstChild(declarator); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "=" {
			afterEquals = true
			continue
		}
		if !afterEquals || !file.FlatIsNamed(child) {
			continue
		}
		if file.FlatType(child) != "string_literal" {
			return "", false
		}
		text := file.FlatNodeText(child)
		if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' || strings.HasPrefix(text, `"""`) {
			return "", false
		}
		body := text[1 : len(text)-1]
		if strings.ContainsAny(body, "\\\"\n") {
			return "", false
		}
		return body, true
	}
	return "", false
}

// javaSuppressions returns the string arguments of the suppression annotations on node and its enclosing
// declarations.
func javaSuppressions(file *scanner.File, node uint32) []string {
	var out []string
	for cur, ok := node, true; ok && cur != 0; cur, ok = file.FlatParent(cur) {
		mods, found := file.FlatFindChild(cur, "modifiers")
		if !found {
			continue
		}
		for ann := file.FlatFirstChild(mods); ann != 0; ann = file.FlatNextSib(ann) {
			if file.FlatType(ann) != "annotation" {
				continue
			}
			name := file.FlatChildTextOrEmpty(ann, "identifier")
			if name == "" {
				name = file.FlatChildTextOrEmpty(ann, "scoped_identifier")
			}
			if name = name[strings.LastIndexByte(name, '.')+1:]; name != "SuppressWarnings" && name != "SuppressLint" {
				continue
			}
			file.FlatWalkNodes(ann, "string_literal", func(lit uint32) {
				out = append(out, strings.Trim(file.FlatNodeText(lit), `"`))
			})
		}
	}
	return out
}
