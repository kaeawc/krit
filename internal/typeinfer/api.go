package typeinfer

import (
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/scanner"
)

// ExtensionFuncInfo describes an extension function from source.
type ExtensionFuncInfo struct {
	ReceiverType string        // Simple name of the receiver type (e.g., "String")
	Name         string        // Function name
	ReturnType   *ResolvedType // Return type; nil when not declared
	Path         string        // Declaring file
	FileLocal    bool          // Only the declaring file can call it
	ScopeStart   uint32        // Byte range a FileLocal extension is visible in;
	ScopeEnd     uint32        // ScopeEnd is 0 when the whole file can call it
}

// defaultResolver is the concrete implementation of TypeResolver.
// It is built via IndexFilesParallel() which populates all maps,
// then used read-only during parallel rule execution. No locking needed
// because indexing completes before any reads begin.
type defaultResolver struct {
	// fileInfos keeps each merged file's FileTypeInfo (FileTypeInfoOf).
	fileInfos map[string]*FileTypeInfo
	// javaClasses holds, per Java file, the copies of its classes the
	// resolver serves, whose supertypes resolveJavaSupertypes resolves.
	javaClasses map[string][]*ClassInfo
	// Per-file import tables
	imports map[string]*ImportTable // file path -> import table
	// Per-file scope tables (top-level declarations)
	scopes map[string]*ScopeTable // file path -> root scope
	// Class info by simple name and FQN
	classes        map[string]*ClassInfo   // simple name -> info
	classFQN       map[string]*ClassInfo   // FQN -> info
	classFQNScopes map[string][]*ClassInfo // FQN -> declarations with distinct visibility scopes
	// Sealed class variants
	sealedVariants map[string][]string // sealed type name -> variant names
	// Enum entries
	enumEntries map[string][]string // enum type name -> entry names
	// Type aliases by simple name and FQN.
	typeAliases map[string]*ResolvedType
	// Top-level and class-level function return types
	functions map[string]*ResolvedType // function name -> return type
	// Every source declaration per function key, so lookups can skip
	// declarations private to another file and refuse ambiguous names.
	functionDecls map[string][]functionDeclRef
	// fileFunctionDecls holds each merged file's declarations, so re-indexing
	// a file replaces its entries in functionDecls instead of adding to them.
	fileFunctionDecls map[string]map[string][]FunctionDecl
	// fileExtensions holds each merged file's extensions; extensions is rebuilt from it.
	fileExtensions map[string][]*ExtensionFuncInfo
	// functionSummaries caches lookupFunction answers; built after each merge.
	functionSummaries map[string]functionSummary
	// Extension functions from source
	extensions []*ExtensionFuncInfo
	// suspendFuncs holds names declared `suspend` in any indexed source file.
	suspendFuncs map[string]bool
	// paramAnnotatedFuncs maps an annotation simple name to the names of
	// indexed functions and members with a parameter carrying it.
	paramAnnotatedFuncs map[string]map[string]bool
	// javaTopLevelNames lazily memoizes the set of top-level type
	// names declared in a Java file, keyed by file path. Populated on
	// first ResolveImport that needs it. Java files are not indexed by
	// IndexFilesParallel (their tree-sitter root differs), so this
	// avoids a per-call AST walk for the implicit-java.lang shadow check.
	javaTopLevelNames sync.Map // map[string]map[string]struct{}

	// binSymbols is an optional classpath-aware reader consulted in
	// ClassHierarchy when source-side maps miss. nil = no fallback,
	// the resolver behaves exactly as before (KnownClassHierarchy /
	// KnownInterfaces stubs only). Wired by SetBinSymbolReader.
	binSymbols binarySymbolReader

	// residentCache is an optional in-memory FileTypeInfo cache the
	// caller (daemon's WorkspaceState) wires in via SetResidentCache.
	// extractFilesParallelCached checks it before the on-disk cache,
	// turning 18k disk-cache hits into 18k map lookups on warm runs.
	// nil = no resident cache, the existing disk-cache path runs.
	residentCache ResidentFileTypeInfoCache
}

// ResidentFileTypeInfoCache is the optional in-memory cache the
// daemon hands the parallel indexer. Lookups are path-keyed and
// trust the caller (the daemon's watcher) to invalidate entries on
// file changes — same correctness contract as the existing
// ResidentFileCache for parsed trees. nil-receiver implementations
// must accept all methods safely (the resolver passes the interface
// through unchanged).
type ResidentFileTypeInfoCache interface {
	// LookupFileTypeInfo returns a previously-cached *FileTypeInfo for
	// the given path, or (nil, false) on miss. The cached pointer is
	// returned by identity; callers must not mutate it.
	LookupFileTypeInfo(path string) (*FileTypeInfo, bool)
	// StoreFileTypeInfo records info as the resident entry for path.
	// Idempotent: subsequent stores under the same (path, content
	// hash) keep the original pointer.
	StoreFileTypeInfo(path string, info *FileTypeInfo)
}

// binarySymbolReader is the local interface shape typeinfer consumes
// from the binsymbols package. Defined here so typeinfer doesn't import
// binsymbols and create a cycle if a future caller needs to embed
// resolver state in a binsymbols-aware producer.
type binarySymbolReader interface {
	LookupClass(fqn string) *binarySymbolClass
}

// binarySymbolClass is the local mirror of binsymbols.Class. The
// SetBinSymbolReader entry point converts at the boundary so the
// typeinfer package doesn't import binsymbols.
type binarySymbolClass struct {
	Name       string
	FQN        string
	Kind       string
	Supertypes []string
	IsAbstract bool
	IsSealed   bool
}

// SetBinSymbolReader wires a classpath-aware binary symbol reader.
// Pass nil to clear. The reader is consulted in ClassHierarchy after
// source-side maps and before the hardcoded KnownClassHierarchy /
// KnownInterfaces tables, so it can resolve refs that the workspace
// imports from JARs/AARs.
//
// lookup must be safe for concurrent use; ClassHierarchy is called
// from rule dispatch which fans out across files in parallel.
func (r *defaultResolver) SetBinSymbolReader(lookup func(fqn string) *binarySymbolClass) {
	if lookup == nil {
		r.binSymbols = nil
		return
	}
	r.binSymbols = binarySymbolReaderFunc(lookup)
}

// SetResidentCache wires the daemon's in-memory FileTypeInfo cache.
// Pass nil to disable resident caching for this resolver instance.
func (r *defaultResolver) SetResidentCache(cache ResidentFileTypeInfoCache) {
	r.residentCache = cache
}

type binarySymbolReaderFunc func(fqn string) *binarySymbolClass

func (f binarySymbolReaderFunc) LookupClass(fqn string) *binarySymbolClass { return f(fqn) }

// NewResolver creates a new resolver backed by source-level analysis.
func NewResolver() *defaultResolver { //nolint:revive // tests access unexported fields directly
	return &defaultResolver{
		imports:        make(map[string]*ImportTable),
		scopes:         make(map[string]*ScopeTable),
		classes:        make(map[string]*ClassInfo),
		classFQN:       make(map[string]*ClassInfo),
		classFQNScopes: make(map[string][]*ClassInfo),
		sealedVariants: make(map[string][]string),
		enumEntries:    make(map[string][]string),
		typeAliases:    make(map[string]*ResolvedType),
		functions:      make(map[string]*ResolvedType),
	}
}

// ---------------------------------------------------------------------------
// TypeResolver interface implementation
// ---------------------------------------------------------------------------

func (r *defaultResolver) ResolveFlatNode(idx uint32, file *scanner.File) *ResolvedType {
	if file == nil || idx == 0 {
		return UnknownType()
	}

	it := r.imports[file.Path]

	switch file.FlatType(idx) {
	case "string_literal", "line_string_literal", "multi_line_string_literal":
		return r.makeResolvedType("String", it, false)
	case "integer_literal":
		return r.makeResolvedType("Int", it, false)
	case "long_literal":
		return r.makeResolvedType("Long", it, false)
	case "real_literal":
		text := file.FlatNodeText(idx)
		if strings.HasSuffix(strings.ToLower(text), "f") {
			return r.makeResolvedType("Float", it, false)
		}
		return r.makeResolvedType("Double", it, false)
	case "boolean_literal":
		return r.makeResolvedType("Boolean", it, false)
	case "character_literal":
		return r.makeResolvedType("Char", it, false)
	case "null_literal":
		t := UnknownType()
		t.Nullable = true
		return t
	case "simple_identifier":
		name := file.FlatNodeText(idx)
		if resolved := r.resolveFlatName(name, file.FlatStartByte(idx), file); resolved != nil {
			return resolved
		}
		return UnknownType()
	case "this_expression":
		if resolved := r.resolveFlatName("this", file.FlatStartByte(idx), file); resolved != nil {
			return resolved
		}
		return UnknownType()
	case "property_declaration":
		if typ := r.resolvePropertyTypeFlat(idx, file, it); typ != nil {
			return typ
		}
		return UnknownType()
	case "call_expression":
		return r.inferCallExpressionTypeFlat(idx, file, it)
	case "navigation_expression":
		return r.inferNavigationExpressionTypeFlat(idx, file, it)
	case "user_type", "nullable_type", "type_identifier":
		return r.resolveTypeNodeFlat(idx, file, it)
	}

	return r.inferExpressionTypeFlat(idx, file, it)
}

func (r *defaultResolver) ResolveByNameFlat(name string, idx uint32, file *scanner.File) *ResolvedType {
	if file == nil {
		return nil
	}
	return r.resolveByNameAtOffset(name, file.FlatStartByte(idx), file)
}

func (r *defaultResolver) resolveByNameAtOffset(name string, offset uint32, file *scanner.File) *ResolvedType {
	if file == nil {
		return nil
	}

	rootScope := r.scopes[file.Path]
	it := r.imports[file.Path]

	if rootScope != nil {
		if scope := rootScope.FindScopeAtOffset(offset); scope != nil {
			if t := scope.LookupAt(name, offset); t != nil {
				return t
			}
		}
		if t := rootScope.LookupAt(name, offset); t != nil {
			return t
		}
	}

	if it != nil {
		if fqn := it.Resolve(name); fqn != "" {
			if info, ok := r.classFQN[fqn]; ok {
				return &ResolvedType{Name: info.Name, FQN: info.FQN, Kind: TypeClass, Resolved: true}
			}
			return r.makeResolvedType(name, it, false)
		}
	}

	if info, ok := r.classes[name]; ok {
		return &ResolvedType{Name: info.Name, FQN: info.FQN, Kind: TypeClass, Resolved: true}
	}

	return nil
}

func (r *defaultResolver) ResolveImport(simpleName string, file *scanner.File) string {
	// A class/interface/object declared in the same file shadows any
	// implicit java.lang.* auto-import for that simple name. Check the
	// indexed classes first so a local `class Runtime` lookalike does
	// not get resolved to `java.lang.Runtime`.
	if file != nil {
		if info, ok := r.classes[simpleName]; ok && info != nil && info.File == file.Path {
			if info.FQN != "" {
				return info.FQN
			}
			return info.Name
		}
	}
	if it := r.imports[file.Path]; it != nil {
		return it.Resolve(simpleName)
	}
	// Files without an import table still get the fallback auto-import lookup so
	// rules that only need java.lang.* type names can resolve them.
	if fqn, ok := KotlinAutoImports[simpleName]; ok {
		// A same-file class/interface declaration of simpleName
		// shadows the implicit java.lang.* import. The Java indexer
		// does not populate r.classes today, so look directly at the
		// file's tree-sitter declarations.
		if file != nil && file.Language == scanner.LangJava && r.javaFileDeclaresTypeName(file, simpleName) {
			return ""
		}
		return fqn
	}
	return ""
}

// javaFileDeclaresTypeName reports whether a Java file declares a
// top-level class, interface, enum, or record with the given simple
// name. Used to reject implicit java.lang.* auto-imports when the
// same-file declaration shadows the JDK type. The set of declared
// names is memoized per-file via javaTopLevelNames.
func (r *defaultResolver) javaFileDeclaresTypeName(file *scanner.File, simpleName string) bool {
	if file == nil || file.FlatTree == nil || simpleName == "" {
		return false
	}
	if cached, ok := r.javaTopLevelNames.Load(file.Path); ok {
		_, found := cached.(map[string]struct{})[simpleName]
		return found
	}
	names := make(map[string]struct{})
	for child := file.FlatFirstChild(0); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration":
			for sub := file.FlatFirstChild(child); sub != 0; sub = file.FlatNextSib(sub) {
				if file.FlatType(sub) == "identifier" {
					names[file.FlatNodeText(sub)] = struct{}{}
					break
				}
			}
		}
	}
	r.javaTopLevelNames.Store(file.Path, names)
	_, found := names[simpleName]
	return found
}

func (r *defaultResolver) IsNullableFlat(idx uint32, file *scanner.File) *bool {
	if file == nil || idx == 0 {
		return nil
	}
	resolved := r.ResolveFlatNode(idx, file)
	if resolved.Kind == TypeUnknown {
		return nil
	}
	if file.FlatType(idx) == "simple_identifier" {
		if rootScope := r.scopes[file.Path]; rootScope != nil {
			offset := file.FlatStartByte(idx)
			if scope := rootScope.FindScopeAtOffset(offset); scope != nil && scope.IsSmartCastNonNullAt(file.FlatNodeText(idx), offset) {
				nonNull := false
				return &nonNull
			}
		}
	}
	result := resolved.IsNullable()
	return &result
}

func IsTopLevelBindingFlat(resolver TypeResolver, idx uint32, file *scanner.File) bool {
	binding, ok := resolver.(interface {
		IsTopLevelBindingFlat(uint32, *scanner.File) bool
	})
	return ok && binding.IsTopLevelBindingFlat(idx, file)
}

func (r *defaultResolver) IsTopLevelBindingFlat(idx uint32, file *scanner.File) bool {
	if file.FlatType(idx) != "simple_identifier" {
		return false
	}
	root := r.scopes[file.Path]
	if root == nil {
		return false
	}
	offset := file.FlatStartByte(idx)
	name := file.FlatNodeText(idx)
	for scope := root.FindScopeAtOffset(offset); scope != nil; scope = scope.Parent {
		if scope.Entries[name] != nil && offset >= scope.EntryStarts[name] {
			return scope.Parent == nil
		}
		if scope.shadowsByImplicitReceiver(name) {
			return false
		}
	}
	return false
}

func (r *defaultResolver) resolveFlatName(name string, offset uint32, file *scanner.File) *ResolvedType {
	rootScope := r.scopes[file.Path]
	it := r.imports[file.Path]

	if rootScope != nil {
		if scope := rootScope.FindScopeAtOffset(offset); scope != nil {
			if t := scope.LookupAt(name, offset); t != nil {
				return t
			}
		}
		if t := rootScope.LookupAt(name, offset); t != nil {
			return t
		}
	}

	if it != nil {
		fqn := it.Resolve(name)
		if fqn != "" {
			if info, ok := r.classFQN[fqn]; ok {
				return &ResolvedType{Name: info.Name, FQN: info.FQN, Kind: TypeClass, Resolved: true}
			}
			return r.makeResolvedType(name, it, false)
		}
	}

	if info, ok := r.classes[name]; ok {
		return &ResolvedType{Name: info.Name, FQN: info.FQN, Kind: TypeClass, Resolved: true}
	}
	return nil
}

func (r *defaultResolver) resolveTypeNodeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	if file == nil || idx == 0 {
		return UnknownType()
	}
	if file.FlatType(idx) == "nullable_type" {
		innerIdx := flatFirstResolvableTypeChild(file, idx)
		inner := UnknownType()
		if innerIdx != 0 {
			inner = r.resolveTypeNodeFlat(innerIdx, file, it)
		}
		inner.Nullable = true
		inner.Kind = TypeNullable
		return inner
	}

	simpleName, hasTypeArgs := resolvedTypeSimpleNameFlat(file, idx)
	if simpleName == "" {
		simpleName = strings.TrimSpace(file.FlatNodeText(idx))
		if cut := strings.Index(simpleName, "<"); cut >= 0 {
			simpleName = simpleName[:cut]
		}
	}

	if alias := r.resolveTypeAlias(simpleName, file, it); alias != nil {
		result := *alias
		if hasTypeArgs {
			r.attachFlatTypeArgs(&result, idx, file, it)
		}
		return &result
	}

	if fqn, ok := PrimitiveTypes[simpleName]; ok {
		result := &ResolvedType{Name: simpleName, FQN: fqn, Kind: TypePrimitive, Resolved: true}
		r.markWrittenProjectType(result, writtenSimpleTypeNameFlat(file, idx), file, file.FlatStartByte(idx))
		if hasTypeArgs {
			r.attachFlatTypeArgs(result, idx, file, it)
		}
		return result
	}

	result := r.makeResolvedType(simpleName, it, false)
	r.markWrittenProjectType(result, writtenSimpleTypeNameFlat(file, idx), file, file.FlatStartByte(idx))
	if hasTypeArgs {
		r.attachFlatTypeArgs(result, idx, file, it)
	}
	return result
}

func (r *defaultResolver) resolveTypeAlias(simpleName string, file *scanner.File, it *ImportTable) *ResolvedType {
	if r == nil || simpleName == "" {
		return nil
	}
	if strings.Contains(simpleName, ".") {
		return r.typeAliases[simpleName]
	}
	pkg := extractPackageFlat(file)
	localName := simpleName
	if pkg != "" {
		localName = pkg + "." + simpleName
	}
	if r.classFQN[localName] != nil {
		return nil
	}
	if it != nil {
		if fqn, ok := it.Explicit[simpleName]; ok {
			return r.typeAliases[fqn]
		}
		if fqn, ok := it.Aliases[simpleName]; ok {
			return r.typeAliases[fqn]
		}
	}
	if alias := r.typeAliases[localName]; alias != nil {
		return alias
	}
	var candidate *ResolvedType
	if it != nil {
		matches := 0
		seen := make(map[string]bool)
		for _, wildcardPkg := range it.Wildcard {
			fqn := wildcardPkg + "." + simpleName
			if seen[fqn] {
				continue
			}
			seen[fqn] = true
			if alias := r.typeAliases[fqn]; alias != nil {
				candidate = alias
				matches++
			} else if r.classFQN[fqn] != nil {
				matches++
			}
		}
		if matches != 1 {
			return nil
		}
	}
	return candidate
}

func (r *defaultResolver) attachFlatTypeArgs(result *ResolvedType, idx uint32, file *scanner.File, it *ImportTable) {
	typeArgs := flatFindNamedChildOfType(file, idx, "type_arguments")
	if typeArgs == 0 {
		return
	}
	for i := 0; i < file.FlatNamedChildCount(typeArgs); i++ {
		proj := file.FlatNamedChild(typeArgs, i)
		if proj == 0 || file.FlatType(proj) != "type_projection" {
			continue
		}
		inner := flatFirstResolvableTypeChild(file, proj)
		if inner == 0 {
			continue
		}
		t := r.resolveTypeNodeFlat(inner, file, it)
		if t != nil {
			result.TypeArgs = append(result.TypeArgs, *t)
		}
	}
}

func (r *defaultResolver) resolvePropertyTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	if typeNode := flatExplicitTypeNode(file, idx); typeNode != 0 {
		return r.resolveTypeNodeFlat(typeNode, file, it)
	}
	if delegate := flatFindNamedChildOfType(file, idx, "property_delegate"); delegate != 0 {
		return r.inferDelegateTypeFlat(delegate, file, it)
	}
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		if child == 0 {
			continue
		}
		switch file.FlatType(child) {
		case "expression", "call_expression", "navigation_expression", "integer_literal", "string_literal", "boolean_literal",
			"long_literal", "real_literal", "null_literal", "parenthesized_expression", "additive_expression",
			"multiplicative_expression", "comparison_expression", "equality_expression", "conjunction_expression",
			"disjunction_expression", "prefix_expression", "range_expression", "jump_expression", "this_expression",
			"simple_identifier", "if_expression", "when_expression", "as_expression":
			return r.ResolveFlatNode(child, file)
		}
	}
	return UnknownType()
}

func (r *defaultResolver) inferExpressionTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	if file == nil || idx == 0 {
		return UnknownType()
	}
	if t := r.inferLiteralTypeFlat(idx, file, it); t != nil {
		return t
	}
	return r.inferCompositeExprTypeFlat(idx, file, it)
}

func (r *defaultResolver) inferLiteralTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	switch file.FlatType(idx) {
	case "string_literal", "line_string_literal", "multi_line_string_literal":
		return r.makeResolvedType("String", it, false)
	case "integer_literal":
		return r.makeResolvedType("Int", it, false)
	case "long_literal":
		return r.makeResolvedType("Long", it, false)
	case "real_literal":
		return r.inferRealLiteralTypeFlat(idx, file, it)
	case "boolean_literal":
		return r.makeResolvedType("Boolean", it, false)
	case "character_literal":
		return r.makeResolvedType("Char", it, false)
	case "null_literal":
		t := UnknownType()
		t.Nullable = true
		return t
	}
	return nil
}

func (r *defaultResolver) inferCompositeExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	switch file.FlatType(idx) {
	case "call_expression":
		return r.inferCallExpressionTypeFlat(idx, file, it)
	case "this_expression":
		return r.inferThisExprTypeFlat(idx, file)
	case "simple_identifier":
		return r.inferSimpleIdentTypeFlat(idx, file)
	case "navigation_expression":
		return r.inferNavigationExpressionTypeFlat(idx, file, it)
	case "parenthesized_expression":
		return r.inferParenExprTypeFlat(idx, file, it)
	case "additive_expression":
		return r.inferAdditiveExprTypeFlat(idx, file, it)
	case "multiplicative_expression":
		return r.inferMultiplicativeExprTypeFlat(idx, file, it)
	case "comparison_expression", "equality_expression", "conjunction_expression", "disjunction_expression":
		return r.makeResolvedType("Boolean", it, false)
	case "prefix_expression":
		return r.inferPrefixExprTypeFlat(idx, file, it)
	case "range_expression":
		return r.makeResolvedType("IntRange", it, false)
	case "jump_expression":
		return r.makeResolvedType("Nothing", it, false)
	case "control_structure_body", "function_body", "statements", "expression_statement":
		return r.inferLastExpressionTypeFlat(idx, file, it)
	case "if_expression":
		return r.inferIfExpressionTypeFlat(idx, file, it)
	case "as_expression":
		return r.inferAsExprTypeFlat(idx, file, it)
	}
	return UnknownType()
}

func (r *defaultResolver) inferRealLiteralTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	text := file.FlatNodeText(idx)
	if strings.HasSuffix(strings.ToLower(text), "f") {
		return r.makeResolvedType("Float", it, false)
	}
	return r.makeResolvedType("Double", it, false)
}

func (r *defaultResolver) inferThisExprTypeFlat(idx uint32, file *scanner.File) *ResolvedType {
	if typ := r.resolveFlatName("this", file.FlatStartByte(idx), file); typ != nil {
		return typ
	}
	return UnknownType()
}

func (r *defaultResolver) inferSimpleIdentTypeFlat(idx uint32, file *scanner.File) *ResolvedType {
	if typ := r.resolveFlatName(file.FlatNodeText(idx), file.FlatStartByte(idx), file); typ != nil {
		return typ
	}
	return UnknownType()
}

func (r *defaultResolver) inferParenExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		switch file.FlatType(child) {
		case "(", ")":
			continue
		default:
			return r.inferExpressionTypeFlat(child, file, it)
		}
	}
	return UnknownType()
}

func (r *defaultResolver) inferAdditiveExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	left := r.inferExpressionTypeFlat(file.FlatChild(idx, 0), file, it)
	if left != nil && left.Name == "String" {
		return r.makeResolvedType("String", it, false)
	}
	if left != nil && (left.Kind == TypePrimitive || left.Name == "Int" || left.Name == "Long" || left.Name == "Double" || left.Name == "Float") {
		return left
	}
	return UnknownType()
}

func (r *defaultResolver) inferMultiplicativeExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	left := r.inferExpressionTypeFlat(file.FlatChild(idx, 0), file, it)
	if left != nil && left.Kind == TypePrimitive {
		return left
	}
	return UnknownType()
}

func (r *defaultResolver) inferPrefixExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	if file.FlatChildCount(idx) > 0 {
		first := file.FlatChild(idx, 0)
		text := file.FlatNodeText(first)
		if text == "!" {
			return r.makeResolvedType("Boolean", it, false)
		}
		if text == "-" && file.FlatChildCount(idx) > 1 {
			return r.inferExpressionTypeFlat(file.FlatChild(idx, 1), file, it)
		}
	}
	return UnknownType()
}

func (r *defaultResolver) inferAsExprTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	foundAs := false
	isSafe := false
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		childType := file.FlatType(child)
		if childType == "as" {
			foundAs = true
			continue
		}
		if childType == "as?" {
			foundAs = true
			isSafe = true
			continue
		}
		if foundAs && (childType == "user_type" || childType == "nullable_type" || childType == "type_identifier") {
			typ := r.resolveTypeNodeFlat(child, file, it)
			if isSafe {
				typ.Nullable = true
				typ.Kind = TypeNullable
			}
			return typ
		}
	}
	return UnknownType()
}

func (r *defaultResolver) inferLastExpressionTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	var last uint32
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		if child == 0 {
			continue
		}
		if !file.FlatIsNamed(child) && !flatTypeCanBeExpressionTerminal(file.FlatType(child)) {
			continue
		}
		last = child
	}
	if last == 0 {
		if strings.TrimSpace(file.FlatNodeText(idx)) == "null" {
			typ := UnknownType()
			typ.Nullable = true
			return typ
		}
		return UnknownType()
	}
	return r.inferExpressionTypeFlat(last, file, it)
}

func flatTypeCanBeExpressionTerminal(nodeType string) bool {
	switch nodeType {
	case "null_literal", "string_literal", "line_string_literal", "multi_line_string_literal",
		"integer_literal", "long_literal", "real_literal", "boolean_literal", "character_literal":
		return true
	default:
		return false
	}
}

func (r *defaultResolver) inferIfExpressionTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	var merged *ResolvedType
	sawNullable := false
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		if file.FlatType(child) != "control_structure_body" {
			continue
		}
		typ := r.inferExpressionTypeFlat(child, file, it)
		if typ == nil {
			continue
		}
		if typ.IsNullable() {
			sawNullable = true
		}
		if typ.Kind != TypeUnknown && merged == nil {
			copyVal := *typ
			merged = &copyVal
		}
	}
	if merged == nil {
		if sawNullable {
			typ := UnknownType()
			typ.Nullable = true
			return typ
		}
		return UnknownType()
	}
	if sawNullable {
		merged.Nullable = true
	}
	return merged
}

var collectionFactories = map[string]string{
	"listOf": "List", "mutableListOf": "MutableList", "arrayListOf": "ArrayList",
	"setOf": "Set", "mutableSetOf": "MutableSet", "hashSetOf": "HashSet",
	"linkedSetOf": "LinkedHashSet",
	"mapOf":       "Map", "mutableMapOf": "MutableMap", "hashMapOf": "HashMap",
	"linkedMapOf": "LinkedHashMap",
	"sequenceOf":  "Sequence",
	"emptyList":   "List", "emptySet": "Set", "emptyMap": "Map",
	"arrayOf":    "Array",
	"intArrayOf": "IntArray", "longArrayOf": "LongArray",
	"byteArrayOf": "ByteArray", "charArrayOf": "CharArray",
	"booleanArrayOf": "BooleanArray", "floatArrayOf": "FloatArray",
	"doubleArrayOf": "DoubleArray", "shortArrayOf": "ShortArray",
}

// factoryTypeArgArity maps the collectionFactories whose type arguments follow from their vararg
// arguments to the number of type arguments: `listOf(a)` is a List<A>, `mapOf(k to v)` a Map<K, V>.
var factoryTypeArgArity = map[string]int{
	"listOf": 1, "mutableListOf": 1, "arrayListOf": 1,
	"setOf": 1, "mutableSetOf": 1, "hashSetOf": 1, "linkedSetOf": 1,
	"sequenceOf": 1, "arrayOf": 1,
	"mapOf": 2, "mutableMapOf": 2, "hashMapOf": 2, "linkedMapOf": 2,
}

// inferFactoryTypeArgsFlat infers the type arguments of `listOf(a, b)` or `mapOf(k to v)` from the call's
// arguments: for each position, the one type all arguments share, nullable when any of them is. It
// returns nil when there are no arguments or any of them is unknown, a spread, not a `k to v` pair for a
// map, or of a different type than the others, since Kotlin then infers a common supertype.
func (r *defaultResolver) inferFactoryTypeArgsFlat(call uint32, arity int, file *scanner.File, it *ImportTable) []ResolvedType {
	suffix := flatFindNamedChildOfType(file, call, "call_suffix")
	if suffix == 0 {
		return nil
	}
	args := flatFindNamedChildOfType(file, suffix, "value_arguments")
	if args == 0 || file.FlatNamedChildCount(args) == 0 {
		return nil
	}
	typeArgs := make([]*ResolvedType, arity)
	for i := 0; i < file.FlatNamedChildCount(args); i++ {
		operands := flatFactoryArgOperands(file, file.FlatNamedChild(args, i), arity)
		if operands == nil {
			return nil
		}
		for pos, operand := range operands {
			typ := r.inferExpressionTypeFlat(operand, file, it)
			if typ == nil || typ.Kind == TypeUnknown || !typ.Resolved || typ.FQN == "" {
				return nil
			}
			if typeArgs[pos] == nil {
				copyVal := *typ
				typeArgs[pos] = &copyVal
				continue
			}
			if typeArgs[pos].FQN != typ.FQN {
				return nil
			}
			if typ.IsNullable() {
				typeArgs[pos].Nullable = true
			}
		}
	}
	out := make([]ResolvedType, arity)
	for i, typ := range typeArgs {
		out[i] = *typ
	}
	return out
}

// flatFactoryArgOperands returns the expressions a collection factory argument contributes, one per type
// argument: the element, or the key and value of a `k to v` pair. It returns nil for a spread, a named
// argument, or a map argument that is not a `to` pair.
func flatFactoryArgOperands(file *scanner.File, arg uint32, arity int) []uint32 {
	if file.FlatType(arg) != "value_argument" || file.FlatNamedChildCount(arg) != 1 {
		return nil
	}
	if strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(arg)), "*") {
		return nil
	}
	expr := file.FlatNamedChild(arg, 0)
	if arity == 1 {
		return []uint32{expr}
	}
	if arity != 2 || file.FlatType(expr) != "infix_expression" || file.FlatNamedChildCount(expr) != 3 ||
		file.FlatNodeText(file.FlatNamedChild(expr, 1)) != "to" {
		return nil
	}
	return []uint32{file.FlatNamedChild(expr, 0), file.FlatNamedChild(expr, 2)}
}

func (r *defaultResolver) inferCallExpressionTypeFlat(idx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	firstChild := file.FlatChild(idx, 0)
	funcName := flatLastIdentifierText(file, firstChild)

	if resultType, ok := collectionFactories[funcName]; ok {
		result := r.makeResolvedType(resultType, it, false)
		r.attachFlatCallTypeArgs(result, idx, file, it)
		if arity := factoryTypeArgArity[funcName]; arity > 0 && len(result.TypeArgs) == 0 {
			result.TypeArgs = r.inferFactoryTypeArgsFlat(idx, arity, file, it)
		}
		return result
	}
	if funcName != "" && funcName[0] >= 'A' && funcName[0] <= 'Z' {
		result := r.makeResolvedType(funcName, it, false)
		if file.FlatType(firstChild) == "simple_identifier" {
			r.markWrittenProjectType(result, funcName, file, file.FlatStartByte(idx))
		}
		return result
	}
	switch funcName {
	case "lazy":
		return r.makeResolvedType("Lazy", it, false)
	case "to":
		return r.makeResolvedType("Pair", it, false)
	}

	if file.FlatType(firstChild) == "navigation_expression" && funcName != "" {
		// Resolve the receiver once: every check below reads it, and
		// resolving it again per check doubles the work at each level of a
		// call chain.
		receiverIdx := flatNavigationReceiver(file, firstChild)
		receiverType := r.ResolveFlatNode(receiverIdx, file)
		if t := r.inferCallOnNavigationExprFlat(receiverIdx, receiverType, firstChild, funcName, file); t != nil {
			return t
		}
		// The receiver is a type the project does not declare (a library
		// class such as java.util.Calendar): the call is that type's member,
		// so a project function that only shares the name says nothing
		// about it. A project extension of that name may still apply
		// through a supertype or generic receiver lookupExtension does not
		// match, so those keep the name lookup.
		if !r.hasExtensionNamed(funcName) &&
			r.isNonProjectType(receiverType) {
			return UnknownType()
		}
	}

	return r.inferCallByFuncNameFlat(funcName, file, file.FlatStartByte(idx))
}

// inferCallOnNavigationExprFlat types a call on an explicit receiver whose
// node is receiverIdx and whose type the caller resolved as receiverType.
func (r *defaultResolver) inferCallOnNavigationExprFlat(receiverIdx uint32, receiverType *ResolvedType, navIdx uint32, funcName string, file *scanner.File) *ResolvedType {
	if funcName == "apply" || funcName == "also" {
		if receiverType != nil && receiverType.Kind != TypeUnknown {
			return receiverType
		}
	}
	if receiverType != nil && receiverType.Kind != TypeUnknown {
		if m := r.lookupReceiverStdlibMethod(receiverType, funcName); m != nil {
			return r.applyStdlibReturnType(m, receiverType)
		}
		if retType, ok := r.lookupExtension(receiverType.Name, funcName, file, file.FlatStartByte(navIdx)); ok {
			return knownOrUnknown(retType)
		}
	}
	if receiverIdx != 0 && file.FlatType(receiverIdx) == "simple_identifier" {
		key := file.FlatNodeText(receiverIdx) + "." + funcName
		if retType, ok := r.lookupFunction(key, file, file.FlatStartByte(navIdx)); ok {
			return knownOrUnknown(retType)
		}
	}
	return nil
}

// hasExtensionNamed reports whether the project declares an extension
// function with the given name, on any receiver.
func (r *defaultResolver) hasExtensionNamed(name string) bool {
	for _, ext := range r.extensions {
		if ext.Name == name {
			return true
		}
	}
	return false
}

// isNonProjectType reports whether t is a known type that no source file
// declares. An unknown type, or a source class, is not: its members are
// indexed by name.
func (r *defaultResolver) isNonProjectType(t *ResolvedType) bool {
	if t == nil || t.Kind == TypeUnknown || t.Name == "" {
		return false
	}
	if t.FQN != "" && t.FQN != t.Name {
		_, declared := r.classFQN[t.FQN]
		return !declared
	}
	_, declared := r.classes[t.Name]
	return !declared
}

func (r *defaultResolver) inferCallByFuncNameFlat(funcName string, file *scanner.File, offset uint32) *ResolvedType {
	if funcName != "" {
		if m := LookupStdlibMethod("_", funcName); m != nil {
			return &ResolvedType{Name: m.ReturnType.Name, FQN: m.ReturnType.FQN, Kind: m.ReturnType.Kind, Nullable: m.Nullable, Resolved: m.ReturnType.Resolved}
		}
		if retType, ok := r.lookupFunction(funcName, file, offset); ok {
			return knownOrUnknown(retType)
		}
	}
	return UnknownType()
}

func (r *defaultResolver) attachFlatCallTypeArgs(result *ResolvedType, idx uint32, file *scanner.File, it *ImportTable) {
	typeArgs := flatFindNamedChildOfType(file, idx, "type_arguments")
	if typeArgs == 0 {
		if callSuffix := flatFindNamedChildOfType(file, idx, "call_suffix"); callSuffix != 0 {
			typeArgs = flatFindNamedChildOfType(file, callSuffix, "type_arguments")
		}
	}
	if typeArgs == 0 {
		return
	}
	for i := 0; i < file.FlatNamedChildCount(typeArgs); i++ {
		proj := file.FlatNamedChild(typeArgs, i)
		if proj == 0 || file.FlatType(proj) != "type_projection" {
			continue
		}
		inner := flatFirstResolvableTypeChild(file, proj)
		if inner == 0 {
			continue
		}
		t := r.resolveTypeNodeFlat(inner, file, it)
		if t != nil {
			result.TypeArgs = append(result.TypeArgs, *t)
		}
	}
}

func (r *defaultResolver) inferNavigationExpressionTypeFlat(idx uint32, file *scanner.File, _ *ImportTable) *ResolvedType {
	text := strings.TrimSpace(file.FlatNodeText(idx))
	if info, ok := r.classFQN[text]; ok {
		return &ResolvedType{Name: info.Name, FQN: info.FQN, Kind: TypeClass, Resolved: true}
	}

	memberName := flatLastIdentifierText(file, idx)
	receiverIdx := flatNavigationReceiver(file, idx)
	if memberName != "" && receiverIdx != 0 {
		// Resolved once and reused below: resolving the receiver again per
		// check doubles the work at each level of a member chain.
		receiverType := r.ResolveFlatNode(receiverIdx, file)
		if memberName == "apply" || memberName == "also" {
			if receiverType != nil && receiverType.Kind != TypeUnknown {
				return receiverType
			}
		}
		if receiverType != nil && receiverType.Kind != TypeUnknown {
			if m := r.lookupReceiverStdlibMethod(receiverType, memberName); m != nil {
				return r.applyStdlibReturnType(m, receiverType)
			}
			if retType, ok := r.lookupExtension(receiverType.Name, memberName, file, file.FlatStartByte(idx)); ok {
				return knownOrUnknown(retType)
			}
		}
		if file.FlatType(receiverIdx) == "simple_identifier" {
			key := file.FlatNodeText(receiverIdx) + "." + memberName
			if retType, ok := r.lookupFunction(key, file, file.FlatStartByte(idx)); ok {
				return knownOrUnknown(retType)
			}
		}
		return receiverType
	}
	return UnknownType()
}

func flatFindNamedChildOfType(file *scanner.File, idx uint32, childType string) uint32 {
	for i := 0; i < file.FlatNamedChildCount(idx); i++ {
		child := file.FlatNamedChild(idx, i)
		if child != 0 && file.FlatType(child) == childType {
			return child
		}
	}
	return 0
}

func flatFirstResolvableTypeChild(file *scanner.File, idx uint32) uint32 {
	for i := 0; i < file.FlatNamedChildCount(idx); i++ {
		child := file.FlatNamedChild(idx, i)
		switch file.FlatType(child) {
		case "user_type", "type_identifier", "nullable_type":
			return child
		}
	}
	return 0
}

func writtenSimpleTypeNameFlat(file *scanner.File, idx uint32) string {
	if file.FlatType(idx) != "user_type" {
		return ""
	}
	var name string
	for index := 0; index < file.FlatNamedChildCount(idx); index++ {
		child := file.FlatNamedChild(idx, index)
		switch file.FlatType(child) {
		case "type_identifier", "simple_identifier":
			if name != "" {
				return ""
			}
			name = file.FlatNodeText(child)
		case "type_arguments":
		default:
			return ""
		}
	}
	return name
}

func resolvedTypeSimpleNameFlat(file *scanner.File, idx uint32) (name string, hasTypeArgs bool) {
	switch file.FlatType(idx) {
	case "type_identifier", "simple_identifier":
		return file.FlatNodeText(idx), false
	case "user_type":
		for i := 0; i < file.FlatNamedChildCount(idx); i++ {
			child := file.FlatNamedChild(idx, i)
			switch file.FlatType(child) {
			case "type_arguments":
				hasTypeArgs = true
			case "type_identifier", "simple_identifier":
				if name == "" {
					name = file.FlatNodeText(child)
				}
			}
		}
	}
	return name, hasTypeArgs
}

func flatExplicitTypeNode(file *scanner.File, idx uint32) uint32 {
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		if child == 0 {
			continue
		}
		t := file.FlatType(child)
		if t == "user_type" || t == "nullable_type" || t == "type_identifier" {
			return child
		}
		if t == "variable_declaration" {
			if inner := flatExplicitTypeNode(file, child); inner != 0 {
				return inner
			}
		}
	}
	return 0
}

func flatTypeAliasName(file *scanner.File, idx uint32) string {
	if file == nil || idx == 0 {
		return ""
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "=" {
			return ""
		}
		if file.FlatType(child) == "simple_identifier" || file.FlatType(child) == "type_identifier" {
			return file.FlatNodeText(child)
		}
	}
	return ""
}

func flatTypeAliasTargetType(file *scanner.File, idx uint32) uint32 {
	if file == nil || idx == 0 {
		return 0
	}
	seenEquals := false
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "=" {
			seenEquals = true
			continue
		}
		if !seenEquals || !file.FlatIsNamed(child) {
			continue
		}
		switch file.FlatType(child) {
		case "user_type", "nullable_type", "type_identifier", "function_type", "parenthesized_type":
			return child
		}
		if inner := flatFirstResolvableTypeChild(file, child); inner != 0 {
			return inner
		}
	}
	return 0
}

func flatNavigationReceiver(file *scanner.File, idx uint32) uint32 {
	if file == nil || idx == 0 {
		return 0
	}
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		switch file.FlatType(child) {
		case ".", "?.", "?:", "navigation_suffix", "simple_identifier", "type_identifier":
			if i == 0 && file.FlatType(child) != "." && file.FlatType(child) != "?." && file.FlatType(child) != "?:" {
				return child
			}
			continue
		default:
			if i == 0 {
				return child
			}
		}
	}
	return file.FlatChild(idx, 0)
}

func flatLastIdentifierText(file *scanner.File, idx uint32) string {
	if file == nil || idx == 0 {
		return ""
	}
	if t := file.FlatType(idx); t == "simple_identifier" || t == "type_identifier" {
		return file.FlatNodeText(idx)
	}
	var last string
	file.FlatWalkAllNodes(idx, func(candidate uint32) {
		switch file.FlatType(candidate) {
		case "simple_identifier", "type_identifier":
			last = file.FlatNodeText(candidate)
		}
	})
	return last
}

func (r *defaultResolver) ClassHierarchy(typeName string) *ClassInfo {
	if info, ok := r.classFQN[typeName]; ok {
		return info
	}
	if info, ok := r.classes[typeName]; ok {
		return info
	}
	// Classpath-aware fallback. Consulted after source-side maps so any
	// workspace-declared type wins over a same-FQN library entry, and
	// before hardcoded tables so binary readers can refine the small
	// stdlib stubs.
	if r.binSymbols != nil {
		if c := r.binSymbols.LookupClass(typeName); c != nil {
			return &ClassInfo{
				Name:       coalesceString(c.Name, simpleNameOf(c.FQN)),
				FQN:        coalesceString(c.FQN, typeName),
				Kind:       c.Kind,
				Supertypes: c.Supertypes,
				IsSealed:   c.IsSealed,
				IsAbstract: c.IsAbstract,
			}
		}
	}
	// Fall back to known framework hierarchy (by FQN)
	if supertypes, ok := KnownClassHierarchy[typeName]; ok {
		return &ClassInfo{Name: simpleNameOf(typeName), FQN: typeName, Supertypes: supertypes}
	}
	// Try simple name lookup against known hierarchy
	for fqn, supertypes := range KnownClassHierarchy {
		if simpleNameOf(fqn) == typeName {
			return &ClassInfo{Name: typeName, FQN: fqn, Supertypes: supertypes}
		}
	}
	// Try known interfaces
	for ifaceFQN := range KnownInterfaces {
		if simpleNameOf(ifaceFQN) == typeName {
			return &ClassInfo{Name: typeName, FQN: ifaceFQN, Kind: "interface"}
		}
	}
	return nil
}

// SourceClass returns the source-declared class krit-fir names fqn, or nil.
// The source index keys a nested class by package and simple name, so a
// nested class is found under each package prefix of its enclosing class and
// taken only when its Outer is that class.
func (r *defaultResolver) SourceClass(fqn string) *ClassInfo {
	if info := r.classFQN[fqn]; info != nil && !info.IsNested {
		return info
	}
	if info := lastClassWhere(r.classFQNScopes[fqn], func(c *ClassInfo) bool { return !c.IsNested }); info != nil {
		return info
	}
	dot := strings.LastIndexByte(fqn, '.')
	if dot <= 0 {
		return nil
	}
	outer, simple := fqn[:dot], fqn[dot+1:]
	isNestedInOuter := func(c *ClassInfo) bool { return c.Outer == outer }
	var buf [128]byte
	for pkg := outer; ; {
		key := buf[:0]
		if pkg != "" {
			key = append(append(key, pkg...), '.')
		}
		key = append(key, simple...)
		// Indexing by string(key) does not allocate.
		if info := r.classFQN[string(key)]; info != nil && info.Outer == outer {
			return info
		}
		if info := lastClassWhere(r.classFQNScopes[string(key)], isNestedInOuter); info != nil {
			return info
		}
		if pkg == "" {
			return nil
		}
		if i := strings.LastIndexByte(pkg, '.'); i >= 0 {
			pkg = pkg[:i]
		} else {
			pkg = ""
		}
	}
}

func lastClassWhere(classes []*ClassInfo, match func(*ClassInfo) bool) *ClassInfo {
	for i := len(classes) - 1; i >= 0; i-- {
		if match(classes[i]) {
			return classes[i]
		}
	}
	return nil
}

// HasKnownSubtypes reports whether an indexed source class lists typeName (simple or FQN) as a direct supertype.
func (r *defaultResolver) HasKnownSubtypes(typeName string) bool {
	return anyClassExtends(r.classFQN, typeName)
}

func anyClassExtends(classes map[string]*ClassInfo, typeName string) bool {
	simple := simpleNameOf(typeName)
	for _, info := range classes {
		if info == nil {
			continue
		}
		for _, st := range info.Supertypes {
			if st == typeName || simpleNameOf(st) == simple {
				return true
			}
		}
	}
	return false
}

func coalesceString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (r *defaultResolver) SealedVariants(sealedTypeName string) []string {
	return r.sealedVariants[sealedTypeName]
}

func (r *defaultResolver) EnumEntries(enumTypeName string) []string {
	return r.enumEntries[enumTypeName]
}

func (r *defaultResolver) IsExceptionSubtype(a, b string) bool {
	return IsSubtypeOfException(a, b)
}

func (r *defaultResolver) AnnotationValueFlat(idx uint32, file *scanner.File, annotationName, argName string) string {
	if file == nil || idx == 0 {
		return ""
	}

	current := idx
	for {
		switch file.FlatType(current) {
		case "class_declaration", "function_declaration", "property_declaration":
			if mods, ok := file.FlatFindChild(current, "modifiers"); ok {
				if val := r.findAnnotationValueFlat(mods, file, annotationName, argName); val != "" {
					return val
				}
			}
		}
		parent, ok := file.FlatParent(current)
		if !ok {
			break
		}
		current = parent
	}
	return ""
}

func (r *defaultResolver) findAnnotationValueFlat(modifiers uint32, file *scanner.File, annotationName, argName string) string {
	for i := 0; i < file.FlatChildCount(modifiers); i++ {
		child := file.FlatChild(modifiers, i)
		if child == 0 || file.FlatType(child) != "annotation" {
			continue
		}
		text := file.FlatNodeText(child)
		if !strings.Contains(text, annotationName) {
			continue
		}

		if argsNode, ok := file.FlatFindChild(child, "value_arguments"); ok {
			for j := 0; j < file.FlatChildCount(argsNode); j++ {
				arg := file.FlatChild(argsNode, j)
				if file.FlatType(arg) != "value_argument" {
					continue
				}
				argText := strings.TrimSpace(file.FlatNodeText(arg))
				if strings.Contains(argText, "=") {
					parts := strings.SplitN(argText, "=", 2)
					name := strings.TrimSpace(parts[0])
					value := strings.TrimSpace(parts[1])
					if name == argName {
						return cleanAnnotationValue(value)
					}
				} else if argName == "value" || argName == "" {
					return cleanAnnotationValue(argText)
				}
			}
			continue
		}

		if start := strings.Index(text, "("); start >= 0 {
			if end := strings.LastIndex(text, ")"); end > start {
				arg := strings.TrimSpace(text[start+1 : end])
				if eqIdx := strings.Index(arg, "="); eqIdx >= 0 {
					name := strings.TrimSpace(arg[:eqIdx])
					val := strings.TrimSpace(arg[eqIdx+1:])
					if name == argName || (argName == "value" && name == "") {
						return cleanAnnotationValue(val)
					}
				} else if argName == "value" || argName == "" {
					return cleanAnnotationValue(arg)
				}
			}
		}
	}
	return ""
}

// cleanAnnotationValue strips quotes and whitespace from annotation values.
func cleanAnnotationValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"") && len(value) >= 2 {
		value = value[1 : len(value)-1]
	}
	return value
}
