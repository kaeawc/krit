package typeinfer

import "github.com/kaeawc/krit/internal/scanner"

// TypeResolver resolves types from Kotlin source ASTs.
// It is the main interface rules use to query type information.
type TypeResolver interface {
	// ResolveFlatNode returns the inferred type at a flat-tree index.
	// This is the preferred production API.
	// Returns UnknownType if the type cannot be determined.
	ResolveFlatNode(idx uint32, file *scanner.File) *ResolvedType

	// ResolveByName looks up a variable/property name in the current scope.
	ResolveByNameFlat(name string, idx uint32, file *scanner.File) *ResolvedType

	// ResolveImport returns the FQN for an imported simple name.
	// Returns "" if not imported.
	ResolveImport(simpleName string, file *scanner.File) string

	HasFunction(fqn string) bool

	IsNullableFlat(idx uint32, file *scanner.File) *bool

	// ClassHierarchy returns the known class hierarchy for a type.
	ClassHierarchy(typeName string) *ClassInfo

	// SealedVariants returns known variants of a sealed class/interface.
	SealedVariants(sealedTypeName string) []string

	// EnumEntries returns known entries of an enum class.
	EnumEntries(enumTypeName string) []string

	AnnotationValueFlat(idx uint32, file *scanner.File, annotationName, argName string) string

	// IsExceptionSubtype checks if exceptionA is a known subtype of exceptionB.
	IsExceptionSubtype(a, b string) bool
}

// SealedIntermediateKey is the SealedVariants key under which the sealed subtypes of a sealed
// type are listed. SealedVariants(name) itself omits them.
func SealedIntermediateKey(name string) string { return "sealed-subtypes:" + name }

// ClassInfo holds information about a class resolved from source.
type ClassInfo struct {
	Name       string   // Simple name
	FQN        string   // Fully qualified name
	Kind       string   // "class", "interface", "object", "enum", "sealed class", "sealed interface"
	Supertypes []string // FQNs of direct supertypes
	// DirectSupertypes excludes generic arguments from Kotlin delegation specs.
	// Supertypes retains its existing extraction for other resolver consumers.
	DirectSupertypes []string
	IsSealed         bool
	IsData           bool
	IsInner          bool
	IsAbstract       bool
	IsOpen           bool
	IsNested         bool
	// IsFunInterface marks a Kotlin `fun interface`, which, unlike a plain
	// Kotlin interface with one abstract function, is SAM-convertible.
	IsFunInterface bool
	Members        []MemberInfo
	File           string // Source file path
	Line           int
	NameScopeStart uint32
	NameScopeEnd   uint32
	// Annotations lists the annotations on the declaration, as flatDeclarationAnnotations writes them (#1620).
	Annotations []string
	// MemberAnnotations is the sorted union of the annotations on the class's own members (methods, and the
	// accessors of properties as `get:` / `set:` entries), in the same notation. A Java class records its methods
	// here only: javafacts keeps no parameters or modifiers to build MemberInfo from.
	MemberAnnotations []string
	// StringConstants maps the class's read-only fields initialized with a plain string literal (Kotlin `val`s of
	// the body and of a companion object, Java final fields) to their values (#1618).
	StringConstants map[string]StringConstant
	// Outer is the FQN krit-fir gives the enclosing class or object, so that
	// Outer.Name is this class's krit-fir FQN. It is empty for a top-level
	// class and for a local one, which krit-fir does not name by a container.
	Outer string
}

func (r *defaultResolver) recordClassScope(fqn string, info *ClassInfo) {
	if r.classFQNScopes == nil {
		r.classFQNScopes = make(map[string][]*ClassInfo)
	}
	r.classFQNScopes[fqn] = append(r.classFQNScopes[fqn], info)
}

// MemberInfo holds information about a class member.
type MemberInfo struct {
	Name       string
	Kind       string        // "function", "property"
	Type       *ResolvedType // function: return type; property: declared type
	Visibility string        // "public", "private", "internal", "protected"
	IsOverride bool
	IsAbstract bool
	// Params is the parameter list for function members. Nil for
	// properties or for functions where parameters could not be
	// extracted. The order matches the source declaration. Each
	// ParamInfo records the parameter's simple name and best-effort
	// resolved type — types from same-workspace declarations populate
	// fully; library-typed parameters carry only the simple name with
	// a TypeUnknown ResolvedType until classpath-aware resolution lands.
	Params []ParamInfo
	// TypeParameters is the simple list of generic type parameter names
	// declared on the function (e.g. ["T", "R"] for `fun <T, R> f()`).
	// Populated for function members; nil for properties.
	TypeParameters []string
}

// ParamInfo describes a function parameter as recorded in MemberInfo.
type ParamInfo struct {
	Name       string
	Type       *ResolvedType
	HasDefault bool
	// Vararg marks a `vararg` parameter.
	Vararg bool
	// Annotations lists the simple names of the parameter's annotations
	// (`@CompileTimeConstant x: String` gives ["CompileTimeConstant"]).
	Annotations []string
}

// HasAnnotation reports whether the parameter carries an annotation with the simple name.
func (p ParamInfo) HasAnnotation(name string) bool {
	for _, a := range p.Annotations {
		if a == name {
			return true
		}
	}
	return false
}

// ParamAnnotationIndex answers which source functions have annotated
// parameters, so a per-file rule can resolve calls into other files only
// when the callee's name can matter.
type ParamAnnotationIndex interface {
	// HasFunctionWithAnnotatedParam reports whether any indexed function or
	// member named name has a parameter annotated with the simple name annotation.
	HasFunctionWithAnnotatedParam(annotation, name string) bool
	// FunctionNamesWithAnnotatedParam returns those names, sorted.
	FunctionNamesWithAnnotatedParam(annotation string) []string
	// TopLevelFunctionParams returns the parameter lists of the top-level
	// functions indexed under fqn that a call at offset in path can reach.
	// Only functions with at least one annotated parameter record parameters.
	TopLevelFunctionParams(fqn, path string, offset uint32) [][]ParamInfo
}

// ParamAnnotationsOf returns r, or the source resolver it wraps, as a
// ParamAnnotationIndex; nil when there is none.
func ParamAnnotationsOf(r TypeResolver) ParamAnnotationIndex {
	for r != nil {
		if p, ok := r.(ParamAnnotationIndex); ok {
			return p
		}
		w, ok := r.(interface{ Fallback() TypeResolver })
		if !ok {
			return nil
		}
		r = w.Fallback()
	}
	return nil
}

// TopLevelFunctionIndex answers whether a non-private top-level source
// function, one other files of its package can call without a receiver, has an
// FQN. HasFunction also answers for members, which the resolver records under
// pkg.name too. HasTopLevelFunctionTaking also requires that the function can
// take nargs arguments.
type TopLevelFunctionIndex interface {
	HasTopLevelFunction(fqn string) bool
	HasTopLevelFunctionTaking(fqn string, nargs int) bool
	HasTopLevelExtension(fqn string) bool
}

// TopLevelFunctionSourceIndex names the files that declare the functions
// TopLevelFunctionIndex counts, so a caller can leave out a declaration that a
// call in another module or source set cannot see.
type TopLevelFunctionSourceIndex interface {
	TopLevelFunctionPaths(fqn string, nargs int) []string
	TopLevelExtensionPaths(fqn string) []string
}

// topLevelFunctionSources returns r, or the source resolver it wraps, as a
// TopLevelFunctionSourceIndex, or nil.
func topLevelFunctionSources(r TypeResolver) TopLevelFunctionSourceIndex {
	for cur := r; cur != nil; {
		if t, ok := cur.(TopLevelFunctionSourceIndex); ok {
			return t
		}
		w, ok := cur.(interface{ Fallback() TypeResolver })
		if !ok {
			break
		}
		cur = w.Fallback()
	}
	return nil
}

// TopLevelFunctionPaths returns the files declaring the functions
// HasTopLevelFunctionTaking(r, fqn, nargs) counts. ok is false when r has no
// such index.
func TopLevelFunctionPaths(r TypeResolver, fqn string, nargs int) (paths []string, ok bool) {
	if t := topLevelFunctionSources(r); t != nil {
		return t.TopLevelFunctionPaths(fqn, nargs), true
	}
	return nil, false
}

// TopLevelExtensionPaths returns the files declaring the extensions
// HasTopLevelExtension(r, fqn) counts. ok is false when r has no such index.
func TopLevelExtensionPaths(r TypeResolver, fqn string) (paths []string, ok bool) {
	if t := topLevelFunctionSources(r); t != nil {
		return t.TopLevelExtensionPaths(fqn), true
	}
	return nil, false
}

// HasTopLevelExtension reports whether r, or the source resolver it wraps,
// indexes a non-private top-level extension function fqn. A resolver without
// the index answers false.
func HasTopLevelExtension(r TypeResolver, fqn string) bool {
	for cur := r; cur != nil; {
		if t, ok := cur.(TopLevelFunctionIndex); ok {
			return t.HasTopLevelExtension(fqn)
		}
		w, ok := cur.(interface{ Fallback() TypeResolver })
		if !ok {
			break
		}
		cur = w.Fallback()
	}
	return false
}

// HasTopLevelFunction reports whether r, or the source resolver it wraps,
// indexes a top-level function fqn. A resolver without the index answers
// HasFunction.
func HasTopLevelFunction(r TypeResolver, fqn string) bool {
	return HasTopLevelFunctionTaking(r, fqn, -1)
}

// HasTopLevelFunctionTaking is HasTopLevelFunction for a call passing nargs
// arguments (a trailing lambda included): a function that cannot take that
// many does not count. A negative nargs matches any arity.
func HasTopLevelFunctionTaking(r TypeResolver, fqn string, nargs int) bool {
	for cur := r; cur != nil; {
		if t, ok := cur.(TopLevelFunctionIndex); ok {
			return t.HasTopLevelFunctionTaking(fqn, nargs)
		}
		w, ok := cur.(interface{ Fallback() TypeResolver })
		if !ok {
			break
		}
		cur = w.Fallback()
	}
	return r != nil && r.HasFunction(fqn)
}

// ImportTable maps simple names to FQNs for a single file.
type ImportTable struct {
	Explicit map[string]string // import com.foo.Bar → "Bar" → "com.foo.Bar"
	Wildcard []string          // import com.foo.* → ["com.foo"]
	Aliases  map[string]string // import com.foo.Bar as Baz → "Baz" → "com.foo.Bar"
}

// Resolve returns the FQN for a simple name, checking explicit imports,
// Kotlin stdlib, and primitives.
func (it *ImportTable) Resolve(simpleName string) string {
	// Check explicit imports first
	if fqn, ok := it.Explicit[simpleName]; ok {
		// Map Java types to Kotlin equivalents
		if kotlinFQN := MapJavaToKotlin(fqn); kotlinFQN != "" {
			return kotlinFQN
		}
		return fqn
	}
	// Check aliases
	if fqn, ok := it.Aliases[simpleName]; ok {
		if kotlinFQN := MapJavaToKotlin(fqn); kotlinFQN != "" {
			return kotlinFQN
		}
		return fqn
	}
	// Check primitives
	if fqn, ok := PrimitiveTypes[simpleName]; ok {
		return fqn
	}
	// Check stdlib
	if fqn, ok := KotlinStdlibTypes[simpleName]; ok {
		return fqn
	}
	// Kotlin auto-imports java.lang.* simple names without an explicit
	// import statement. Consult that table last so explicit imports,
	// aliases, primitives, and stdlib mappings still win.
	if fqn, ok := KotlinAutoImports[simpleName]; ok {
		return fqn
	}
	// Check wildcard imports — can't resolve without classpath, but record the package
	// For partial resolution, we know it MIGHT be from one of these packages
	return ""
}

// ScopeTable tracks variable declarations and their types within a scope.
type ScopeTable struct {
	Parent          *ScopeTable
	Children        []*ScopeTable
	Entries         map[string]*ResolvedType // name → type
	EntryStarts     map[string]uint32        // name → first byte where the declaration is visible
	SmartCasts      map[string]bool          // variable names known to be non-null in this scope
	SmartCastStarts map[string]uint32        // name → first byte where the non-null fact applies
	SmartCastTypes  map[string]*ResolvedType // variable names narrowed by is-checks
	// SmartCastTypeStarts maps a name to the first byte where its SmartCastTypes fact applies.
	SmartCastTypeStarts map[string]uint32
	StartByte           uint32 // byte offset where this scope begins
	EndByte             uint32 // byte offset where this scope ends
}

// NewScope creates a child scope. Only Entries is allocated up front; the
// smart-cast and entry-start maps are created on first write because most
// scopes never need them.
func (s *ScopeTable) NewScope() *ScopeTable {
	child := &ScopeTable{
		Parent:  s,
		Entries: make(map[string]*ResolvedType),
	}
	s.Children = append(s.Children, child)
	return child
}

// SetSmartCast marks name as known non-null throughout this scope.
func (s *ScopeTable) SetSmartCast(name string) {
	if s.SmartCasts == nil {
		s.SmartCasts = make(map[string]bool)
	}
	s.SmartCasts[name] = true
}

// SetSmartCastType records that name is narrowed to typ throughout this scope.
func (s *ScopeTable) SetSmartCastType(name string, typ *ResolvedType) {
	if s.SmartCastTypes == nil {
		s.SmartCastTypes = make(map[string]*ResolvedType)
	}
	s.SmartCastTypes[name] = typ
}

// SetSmartCastTypeAfter records that name is narrowed to typ from startByte on, such as after an
// early-exit guard `if (x !is T) return`. Uses of name before the guard keep their declared type. If
// several guards establish the same fact, the earliest point is sufficient.
func (s *ScopeTable) SetSmartCastTypeAfter(name string, typ *ResolvedType, startByte uint32) {
	if s.SmartCastTypes != nil {
		if _, ok := s.SmartCastTypes[name]; ok {
			if start, hasStart := s.SmartCastTypeStarts[name]; !hasStart || start <= startByte {
				return
			}
		}
	}
	s.SetSmartCastType(name, typ)
	if s.SmartCastTypeStarts == nil {
		s.SmartCastTypeStarts = make(map[string]uint32)
	}
	s.SmartCastTypeStarts[name] = startByte
}

// NewScopeForNode creates a child scope with byte range from the given node.
func (s *ScopeTable) NewScopeForNode(node interface {
	StartByte() uint32
	EndByte() uint32
}) *ScopeTable {
	child := s.NewScope()
	child.StartByte = node.StartByte()
	child.EndByte = node.EndByte()
	return child
}

// FindScopeAtOffset finds the most specific (deepest) scope containing the given byte offset.
func (s *ScopeTable) FindScopeAtOffset(offset uint32) *ScopeTable {
	for _, child := range s.Children {
		if child.StartByte <= offset && offset <= child.EndByte {
			if deeper := child.FindScopeAtOffset(offset); deeper != nil {
				return deeper
			}
			return child
		}
	}
	// If no child contains the offset, check if this scope itself does
	if s.StartByte <= offset && offset <= s.EndByte {
		return s
	}
	// Root scope (StartByte==0, EndByte==0) always matches
	if s.StartByte == 0 && s.EndByte == 0 && s.Parent == nil {
		return s
	}
	return nil
}

// Declare adds a variable to the current scope.
func (s *ScopeTable) Declare(name string, typ *ResolvedType) {
	s.Entries[name] = typ
}

// DeclareAt adds a declaration that becomes visible only at startByte.
// Kotlin local properties are not in scope inside their own initializer,
// so references before this offset continue searching enclosing scopes.
func (s *ScopeTable) DeclareAt(name string, typ *ResolvedType, startByte uint32) {
	s.Declare(name, typ)
	if s.EntryStarts == nil {
		s.EntryStarts = make(map[string]uint32)
	}
	s.EntryStarts[name] = startByte
}

// Lookup finds a variable in the current scope or any parent.
// If the variable is smart-cast to non-null in the current scope chain,
// the returned type will have Nullable set to false.
// If the variable has been narrowed by an is-check, the narrowed type is returned.
func (s *ScopeTable) Lookup(name string) *ResolvedType {
	// Check if this scope or a parent has the entry
	typ := s.lookupRaw(name)
	if typ == nil {
		return nil
	}
	// Apply type smart cast: if the name has been narrowed by an is-check in this scope chain
	if narrowed := s.lookupSmartCastType(name); narrowed != nil {
		return narrowed
	}
	// Apply smart cast: if the name is known non-null, return a non-null copy
	if typ.Nullable && s.IsSmartCastNonNull(name) {
		nonNull := *typ
		nonNull.Nullable = false
		if nonNull.Kind == TypeNullable {
			nonNull.Kind = TypeClass
		}
		return &nonNull
	}
	return typ
}

// LookupAt finds a declaration visible at offset and applies only smart-cast
// facts established by that point. This prevents later local declarations and
// post-condition facts from changing the type of an earlier expression.
func (s *ScopeTable) LookupAt(name string, offset uint32) *ResolvedType {
	typ := s.lookupRawAt(name, offset)
	if typ == nil {
		return nil
	}
	if narrowed := s.lookupSmartCastTypeAt(name, offset); narrowed != nil {
		return narrowed
	}
	if typ.Nullable && s.IsSmartCastNonNullAt(name, offset) {
		nonNull := *typ
		nonNull.Nullable = false
		if nonNull.Kind == TypeNullable {
			nonNull.Kind = TypeClass
		}
		return &nonNull
	}
	return typ
}

// lookupSmartCastType checks if a variable has been narrowed by an is-check in this scope chain.
func (s *ScopeTable) lookupSmartCastType(name string) *ResolvedType {
	if s.SmartCastTypes != nil {
		if t, ok := s.SmartCastTypes[name]; ok {
			return t
		}
	}
	if s.Parent != nil {
		return s.Parent.lookupSmartCastType(name)
	}
	return nil
}

// lookupSmartCastTypeAt is lookupSmartCastType restricted to facts established by offset.
func (s *ScopeTable) lookupSmartCastTypeAt(name string, offset uint32) *ResolvedType {
	if s.SmartCastTypes != nil {
		if t, ok := s.SmartCastTypes[name]; ok {
			if start, hasStart := s.SmartCastTypeStarts[name]; !hasStart || offset >= start {
				return t
			}
		}
	}
	if s.Parent != nil {
		return s.Parent.lookupSmartCastTypeAt(name, offset)
	}
	return nil
}

// lookupRaw finds a variable without applying smart casts.
func (s *ScopeTable) lookupRaw(name string) *ResolvedType {
	if typ, ok := s.Entries[name]; ok {
		return typ
	}
	if s.Parent != nil {
		typ := s.Parent.lookupRaw(name)
		if typ != nil && s.shadowsByImplicitReceiver(name) {
			return UnknownType()
		}
		return typ
	}
	return nil
}

func (s *ScopeTable) lookupRawAt(name string, offset uint32) *ResolvedType {
	if typ, ok := s.Entries[name]; ok {
		start, hasStart := s.EntryStarts[name]
		if !hasStart || offset >= start {
			return typ
		}
	}
	if s.Parent != nil {
		typ := s.Parent.lookupRawAt(name, offset)
		if typ != nil && s.shadowsByImplicitReceiver(name) {
			return UnknownType()
		}
		return typ
	}
	return nil
}

// implicitReceiverEntry marks the scope of an extension function or accessor. It cannot collide with a
// Kotlin identifier.
const implicitReceiverEntry = "@receiver"

// shadowsByImplicitReceiver reports whether name, not declared in s itself, may be a member of the
// extension receiver of s, which shadows any enclosing local, parameter or property of that name. Inside
// `val InetSocketAddress.host get() = address`, `address` is the receiver's member, not the enclosing
// class's `address`, so a lookup that would reach such an outer declaration yields an unknown type.
func (s *ScopeTable) shadowsByImplicitReceiver(name string) bool {
	if name == "this" {
		return false
	}
	_, ok := s.Entries[implicitReceiverEntry]
	return ok
}

// IsSmartCastNonNull checks if a name is smart-cast to non-null in this scope or any parent.
func (s *ScopeTable) IsSmartCastNonNull(name string) bool {
	if s.SmartCasts != nil && s.SmartCasts[name] {
		return true
	}
	if s.Parent != nil {
		return s.Parent.IsSmartCastNonNull(name)
	}
	return false
}

// IsSmartCastNonNullAt reports whether a non-null fact has been established
// at offset. Facts without a recorded start apply to the scope's full span.
func (s *ScopeTable) IsSmartCastNonNullAt(name string, offset uint32) bool {
	if s.SmartCasts != nil && s.SmartCasts[name] {
		start, hasStart := s.SmartCastStarts[name]
		if !hasStart || offset >= start {
			return true
		}
	}
	if s.Parent != nil {
		return s.Parent.IsSmartCastNonNullAt(name, offset)
	}
	return false
}

// MarkSmartCastAfter records a non-null fact that applies only after the
// expression that established it. If several checks establish the same fact,
// the earliest point is sufficient.
func (s *ScopeTable) MarkSmartCastAfter(name string, startByte uint32) {
	if s.SmartCasts != nil && s.SmartCasts[name] {
		if _, hasStart := s.SmartCastStarts[name]; !hasStart {
			return
		}
	}
	if s.SmartCasts == nil {
		s.SmartCasts = make(map[string]bool)
	}
	if s.SmartCastStarts == nil {
		s.SmartCastStarts = make(map[string]uint32)
	}
	s.SmartCasts[name] = true
	if current, ok := s.SmartCastStarts[name]; !ok || startByte < current {
		s.SmartCastStarts[name] = startByte
	}
}

// SourceClassFinder is an optional TypeResolver capability that finds the
// source-declared class krit-fir names fqn: a top-level class by its FQN, a
// nested one by its enclosing class's FQN and simple name.
type SourceClassFinder interface {
	SourceClass(fqn string) *ClassInfo
}

// SubtypeFinder is an optional TypeResolver capability that answers whether any indexed source
// class names the given type as a direct supertype.
type SubtypeFinder interface {
	HasKnownSubtypes(typeName string) bool
}
