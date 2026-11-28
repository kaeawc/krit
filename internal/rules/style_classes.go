package rules

import (
	"regexp"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// AbstractClassCanBeConcreteClassRule detects abstract classes with no abstract members.
// With type inference: also checks inherited abstract members via ClassHierarchy
// to avoid false positives when abstract members come from a supertype.
type AbstractClassCanBeConcreteClassRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence — classifying
// abstractness requires knowing all concrete method bodies;
// resolver-assisted but falls back to structural heuristic. Classified per
// roadmap/17.
func (r *AbstractClassCanBeConcreteClassRule) Confidence() float64 { return api.ConfidenceMedium }

// AbstractClassCanBeInterfaceRule detects abstract classes with no state.
type AbstractClassCanBeInterfaceRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *AbstractClassCanBeInterfaceRule) Confidence() float64 { return api.ConfidenceMedium }

func abstractClassCanBeInterfaceClassDeclaresState(file *scanner.File, idx uint32) bool {
	if file == nil || idx == 0 || file.FlatType(idx) != "class_declaration" {
		return false
	}
	if ctor, ok := file.FlatFindChild(idx, "primary_constructor"); ok {
		paramsText := file.FlatNodeText(ctor)
		if strings.Contains(paramsText, "val ") || strings.Contains(paramsText, "var ") {
			return true
		}
	}
	body, _ := file.FlatFindChild(idx, "class_body")
	if body == 0 {
		return false
	}
	hasState := false
	file.FlatWalkNodes(body, "property_declaration", func(propNode uint32) {
		if abstractClassCanBeInterfacePropertyCarriesState(file, idx, propNode) {
			hasState = true
		}
	})
	return hasState
}

func abstractClassCanBeInterfacePropertyCarriesState(file *scanner.File, classIdx uint32, propNode uint32) bool {
	if file == nil || classIdx == 0 || propNode == 0 || file.FlatType(propNode) != "property_declaration" {
		return false
	}
	if enclosing, ok := flatEnclosingAncestor(file, propNode, "class_declaration"); ok && enclosing != classIdx {
		return false
	}
	propText := file.FlatNodeText(propNode)
	return strings.Contains(propText, "=") || file.FlatHasModifier(propNode, "abstract")
}

var abstractClassCanBeInterfaceKnownStatefulSupertypes = map[string]bool{
	"ViewModel":        true,
	"AndroidViewModel": true,
}

func abstractClassCanBeInterfaceSupertypeCarriesState(file *scanner.File, idx uint32) bool {
	if file == nil || idx == 0 || file.FlatType(idx) != "class_declaration" {
		return false
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "class_body" {
			break
		}
		if abstractClassCanBeInterfaceHeaderHasStatefulSupertype(file, idx, child) {
			return true
		}
	}
	return false
}

func abstractClassCanBeInterfaceHeaderHasStatefulSupertype(file *scanner.File, classIdx uint32, headerNode uint32) bool {
	found := false
	abstractClassCanBeInterfaceWalkDelegationSpecifiers(file, headerNode, func(spec uint32) bool {
		if abstractClassCanBeInterfaceDelegationSpecCarriesState(file, classIdx, spec) {
			found = true
			return false
		}
		return true
	})
	return found
}

func abstractClassCanBeInterfaceWalkDelegationSpecifiers(file *scanner.File, idx uint32, visit func(uint32) bool) {
	if file == nil || idx == 0 || visit == nil {
		return
	}
	if file.FlatType(idx) == "delegation_specifier" {
		visit(idx)
		return
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "class_body" {
			return
		}
		keepGoing := true
		if file.FlatType(child) == "delegation_specifier" {
			keepGoing = visit(child)
		} else {
			abstractClassCanBeInterfaceWalkDelegationSpecifiers(file, child, visit)
		}
		if !keepGoing {
			return
		}
	}
}

func abstractClassCanBeInterfaceDelegationSpecCarriesState(file *scanner.File, classIdx uint32, spec uint32) bool {
	if file.FlatHasChildOfType(spec, "constructor_invocation") {
		return true
	}
	if strings.Contains(file.FlatNodeText(spec), "(") {
		return true
	}
	supertypeName := extractSupertypeNameFlat(file, spec)
	if supertypeName == "" {
		return false
	}
	if abstractClassCanBeInterfaceKnownStatefulSupertypes[supertypeName] {
		return true
	}
	var supertypeHasState bool
	file.FlatWalkNodes(0, "class_declaration", func(classNode uint32) {
		if supertypeHasState || classNode == classIdx {
			return
		}
		if extractIdentifierFlat(file, classNode) == supertypeName &&
			abstractClassCanBeInterfaceClassDeclaresState(file, classNode) {
			supertypeHasState = true
		}
	})
	return supertypeHasState
}

func abstractClassCanBeInterfaceHasConcreteMember(file *scanner.File, idx uint32) bool {
	if file == nil || idx == 0 || file.FlatType(idx) != "class_declaration" {
		return false
	}
	body, _ := file.FlatFindChild(idx, "class_body")
	if body == 0 {
		return false
	}
	found := false
	file.FlatWalkNodes(body, "function_declaration", func(fn uint32) {
		if found {
			return
		}
		if nested, ok := flatEnclosingAncestor(file, fn, "class_declaration"); ok && nested != idx {
			return
		}
		if file.FlatHasModifier(fn, "abstract") {
			return
		}
		if functionBody, ok := file.FlatFindChild(fn, "function_body"); ok && functionBody != 0 {
			found = true
		}
	})
	return found
}

func abstractClassCanBeInterfaceHasFrameworkClassAnnotation(file *scanner.File, idx uint32) bool {
	for _, name := range []string{"Module", "AssistedFactory"} {
		if hasAnnotationFlat(file, idx, name) || flatHasAnnotationNamed(file, idx, name) {
			return true
		}
	}
	return false
}

// abstractClassIsInjectionOrTestFixture reports abstract classes that frameworks require to stay classes:
// Dagger modules and factories, and test base classes.
func abstractClassIsInjectionOrTestFixture(ctx *api.Context, file *scanner.File, idx uint32) bool {
	if abstractClassCanBeInterfaceHasFrameworkClassAnnotation(file, idx) {
		return true
	}
	if isProjectTestFile(ctx, file.Path) {
		return true
	}
	if flatHasAnnotationNamed(file, idx, "RunWith") {
		return true
	}
	body, _ := file.FlatFindChild(idx, "class_body")
	if body == 0 {
		return false
	}
	found := false
	for _, kind := range []string{"function_declaration", "property_declaration"} {
		file.FlatWalkNodes(body, kind, func(member uint32) {
			if found {
				return
			}
			if nested, ok := flatEnclosingAncestor(file, member, "class_declaration"); ok && nested != idx {
				return
			}
			for _, name := range []string{"Rule", "ClassRule", "Test", "Before", "After", "BeforeClass", "AfterClass"} {
				if flatHasAnnotationNamed(file, member, name) {
					found = true
					return
				}
			}
		})
	}
	return found
}

// abstractClassHasClassOnlyConstruct reports members an interface cannot declare: constructors, init blocks, delegates, lateinit and non-public members.
func abstractClassHasClassOnlyConstruct(file *scanner.File, idx uint32) bool {
	if ctor, ok := file.FlatFindChild(idx, "primary_constructor"); ok && file.FlatHasChildOfType(ctor, "class_parameter") {
		return true
	}
	body, _ := file.FlatFindChild(idx, "class_body")
	if body == 0 {
		return false
	}
	found := false
	for child := file.FlatFirstChild(body); child != 0 && !found; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "secondary_constructor", "anonymous_initializer":
			found = true
		case "property_declaration", "function_declaration":
			found = file.FlatHasChildOfType(child, "property_delegate") ||
				file.FlatHasModifier(child, "lateinit") ||
				file.FlatHasModifier(child, "protected") ||
				file.FlatHasModifier(child, "private") ||
				file.FlatHasModifier(child, "internal")
		}
	}
	return found
}

func abstractClassCanBeInterfaceHasDaggerBindMethods(file *scanner.File, idx uint32) bool {
	if file == nil || idx == 0 {
		return false
	}
	body, _ := file.FlatFindChild(idx, "class_body")
	if body == 0 {
		return false
	}
	found := false
	file.FlatWalkNodes(body, "function_declaration", func(fn uint32) {
		if found {
			return
		}
		if nested, ok := flatEnclosingAncestor(file, fn, "class_declaration"); ok && nested != idx {
			return
		}
		if hasAnnotationFlat(file, fn, "Binds") || flatHasAnnotationNamed(file, fn, "Binds") {
			found = true
		}
	})
	return found
}

// DataClassShouldBeImmutableRule detects var properties in data classes.
// With type inference: also flags val properties whose types are mutable collections
// (MutableList, MutableMap, MutableSet) since they undermine data class immutability.
type DataClassShouldBeImmutableRule struct {
	FlatDispatchBase
	BaseRule
	// ReportMutableCollections also reports a val whose type is a mutable collection. krit extension; detekt
	// only reports var properties, so detekt's defaults set this to false.
	ReportMutableCollections bool
}

// Confidence reports a tier-2 (medium) base confidence — detecting
// mutable properties in data classes needs type-aware var detection;
// fallback uses keyword matching. Classified per roadmap/17.
func (r *DataClassShouldBeImmutableRule) Confidence() float64 { return api.ConfidenceMedium }

// mutableCollectionTypes lists types that are mutable collections.
var mutableCollectionTypes = map[string]bool{
	"MutableList": true, "MutableSet": true, "MutableMap": true,
	"MutableCollection": true, "MutableIterable": true,
}

func dataClassBindingKeyword(file *scanner.File, idx uint32, keyword string) uint32 {
	if file == nil || idx == 0 || keyword == "" {
		return 0
	}
	bpk, _ := file.FlatFindChild(idx, "binding_pattern_kind")
	if bpk == 0 {
		return 0
	}
	for child := file.FlatFirstChild(bpk); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == keyword {
			return child
		}
	}
	return 0
}

func dataClassPropertyBelongsToClass(file *scanner.File, prop uint32, classDecl uint32) bool {
	if file == nil || prop == 0 || classDecl == 0 {
		return false
	}
	for parent, ok := file.FlatParent(prop); ok; parent, ok = file.FlatParent(parent) {
		switch file.FlatType(parent) {
		case "function_declaration", "class_declaration", "object_declaration", "interface_declaration":
			return parent == classDecl
		}
	}
	return false
}

// DataClassContainsFunctionsRule detects data classes with function members.
type DataClassContainsFunctionsRule struct {
	FlatDispatchBase
	BaseRule
	ConversionFunctionPrefix []string
	AllowOperators           bool
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *DataClassContainsFunctionsRule) Confidence() float64 { return api.ConfidenceMedium }

// dataClassOffendingFunctionsFlat lists the direct member functions of a data class body that are
// neither overrides, nor conversion functions (name starts with a configured prefix), nor allowed operators.
func dataClassOffendingFunctionsFlat(file *scanner.File, body uint32, prefixes []string, allowOperators bool) []uint32 {
	if body == 0 {
		return nil
	}
	var out []uint32
	// Only direct members count; companion, nested-class and local functions do not.
	forEachDirectClassMemberFlat(file, body, func(fn uint32) {
		if file.FlatType(fn) != "function_declaration" || file.FlatHasModifier(fn, "override") {
			return
		}
		name := extractIdentifierFlat(file, fn)
		if name == "" {
			return
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(name, prefix) {
				return
			}
		}
		if allowOperators && file.FlatHasModifier(fn, "operator") {
			return
		}
		out = append(out, fn)
	})
	return out
}

// ProtectedMemberInFinalClassRule detects protected members in final classes.
// With type inference: verifies via ClassHierarchy that no subclass exists,
// confirming the class is truly final even if it appears in a different module.
type ProtectedMemberInFinalClassRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence — flags protected
// members on non-open classes; class-openness detection depends on declared
// modifiers plus resolver for inherited finality. Classified per
// roadmap/17.
func (r *ProtectedMemberInFinalClassRule) Confidence() float64 { return api.ConfidenceMedium }

func forEachDirectClassMemberFlat(file *scanner.File, body uint32, fn func(uint32)) {
	if file == nil || body == 0 {
		return
	}
	for i := 0; i < file.FlatNamedChildCount(body); i++ {
		child := file.FlatNamedChild(body, i)
		if child == 0 {
			continue
		}
		if file.FlatType(child) == "class_member_declarations" {
			for j := 0; j < file.FlatNamedChildCount(child); j++ {
				member := file.FlatNamedChild(child, j)
				if member != 0 {
					fn(member)
				}
			}
			continue
		}
		fn(child)
	}
}

// NestedClassesVisibilityRule reports nested classes/objects/interfaces that use an explicit
// public modifier inside an internal parent class. The public keyword is misleading because
// the nested class still has internal visibility.
type NestedClassesVisibilityRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *NestedClassesVisibilityRule) Confidence() float64 { return api.ConfidenceMedium }

// UtilityClassWithPublicConstructorRule detects utility classes with public constructors.
type UtilityClassWithPublicConstructorRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *UtilityClassWithPublicConstructorRule) Confidence() float64 { return api.ConfidenceMedium }

// OptionalAbstractKeywordRule detects abstract keyword on interface members.
type OptionalAbstractKeywordRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *OptionalAbstractKeywordRule) Confidence() float64 { return api.ConfidenceMedium }

// ClassOrderingRule checks that class members are in the conventional order.
type ClassOrderingRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Style/classes rule. Detection relies on modifier and declaration
// structure plus (optional) resolver-backed inheritance checks; the
// fallback path is heuristic. Classified per roadmap/17.
func (r *ClassOrderingRule) Confidence() float64 { return api.ConfidenceMedium }

// ObjectLiteralToLambdaRule detects object literals that could be lambdas.
// With type inference: uses ClassHierarchy to detect SAM interfaces from
// dependencies and other project files beyond the hardcoded allowlist.
type ObjectLiteralToLambdaRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. SAM
// conversion eligibility depends on whether the supertype is a
// single-abstract-method interface, which needs either a class
// hierarchy from the resolver or a hardcoded allow-list — both
// paths miss project-defined SAM interfaces. The rule also can't
// easily detect when the object literal captures state or has
// side-effect init blocks that prevent conversion.
func (r *ObjectLiteralToLambdaRule) Confidence() float64 { return api.ConfidenceMedium }

// extractSupertypeName gets the simple type name from a delegation_specifier node,
// handling dotted names (e.g., "Foo.Bar") and generics (e.g., "Callable<Int>").
// For dotted names like "MenuItem.OnActionExpandListener", returns the last segment.
func extractSupertypeNameFlat(file *scanner.File, specNode uint32) string {
	ut, _ := file.FlatFindChild(specNode, "user_type")
	if ut == 0 {
		return ""
	}
	var lastIdent string
	for i := 0; i < file.FlatChildCount(ut); i++ {
		child := file.FlatChild(ut, i)
		if file.FlatType(child) == "type_identifier" {
			lastIdent = file.FlatNodeText(child)
		}
	}
	return lastIdent
}

// knownSAMInterfaces is a set of well-known Java SAM interfaces and Kotlin fun
// interfaces from common libraries that support SAM conversion.
var knownSAMInterfaces = map[string]bool{
	// Java standard library
	"Runnable":          true,
	"Callable":          true,
	"Comparator":        true,
	"Predicate":         true,
	"Function":          true,
	"Supplier":          true,
	"Consumer":          true,
	"BiFunction":        true,
	"BiConsumer":        true,
	"BiPredicate":       true,
	"UnaryOperator":     true,
	"BinaryOperator":    true,
	"FileFilter":        true,
	"FilenameFilter":    true,
	"InvocationHandler": true,
	"ThreadFactory":     true,
	"PrivilegedAction":  true,
	"Executor":          true,
	// Java AWT/Swing
	"ActionListener": true,
	// Kotlin coroutines
	"ChildHandle": true,
	// Compose runtime — DisposableEffectResult is a regular Kotlin interface, NOT fun interface
	// Android
	"OnClickListener":     true,
	"OnLongClickListener": true,
	"OnTouchListener":     true,
	"OnScrollListener":    true,
}

// isSAMConvertible checks whether the given supertype name is a SAM-convertible interface.
// It checks (1) known Java SAM interfaces, (2) "fun interface" in the same file,
// and (3) oracle ClassHierarchy for interfaces with exactly one abstract method.
func isSAMConvertible(name string, file *scanner.File, resolver typeinfer.TypeResolver) bool {
	// A Kotlin interface declared in this file shadows library names and is only SAM-convertible as `fun interface`.
	if declared, isFun := fileDeclaresKotlinInterface(file, name); declared {
		return isFun
	}
	// Check known SAM interfaces (Java SAM + common Kotlin fun interfaces)
	if knownSAMInterfaces[name] {
		return true
	}

	// With type inference: check oracle for project-defined and dependency interfaces
	// that have exactly one abstract function member (SAM interfaces).
	// SAM conversion only works on Java interfaces or Kotlin "fun interface" —
	// regular Kotlin interfaces with a single abstract method are NOT SAM convertible.
	if resolver != nil {
		info := resolver.ClassHierarchy(name)
		if info != nil && info.Kind == "interface" {
			abstractFunCount := 0
			for _, m := range info.Members {
				if m.IsAbstract && m.Kind == "function" {
					abstractFunCount++
				}
			}
			if abstractFunCount == 1 {
				// A Kotlin `fun interface`, wherever it is declared (#2033).
				if info.IsFunInterface {
					return true
				}
				// Check if this is a Kotlin "fun interface" or a Java interface.
				// Java source files always support SAM. Kotlin interfaces only
				// support SAM if declared with "fun interface".
				if info.File != "" {
					if strings.HasSuffix(info.File, ".kt") || strings.HasSuffix(info.File, ".kts") {
						return false // Kotlin source without "fun" — not SAM convertible
					}
					return true // Java source — SAM convertible
				}
				// No file info — check if we're in a Kotlin project
				// by conservatively assuming non-SAM unless proven otherwise
				return false
			}
		}
	}

	return false
}

// objectBodyContainsBareThis walks the AST looking for unlabeled 'this' expressions.
// It does NOT descend into nested object_literal nodes (they have their own 'this').
func objectBodyContainsBareThisFlat(file *scanner.File, node uint32) bool {
	if file.FlatType(node) == "this_expression" {
		hasLabel := false
		for i := 0; i < file.FlatChildCount(node); i++ {
			if file.FlatType(file.FlatChild(node, i)) == "type_identifier" {
				hasLabel = true
				break
			}
		}
		return !hasLabel
	}
	if file.FlatType(node) == "object_literal" {
		return false
	}
	for i := 0; i < file.FlatChildCount(node); i++ {
		if objectBodyContainsBareThisFlat(file, file.FlatChild(node, i)) {
			return true
		}
	}
	return false
}

// SerialVersionUIDInSerializableClassRule detects missing serialVersionUID.
// Like detekt, it only looks at the declared supertype list for `Serializable`.
type SerialVersionUIDInSerializableClassRule struct {
	FlatDispatchBase
	BaseRule
}

// Confidence reports a tier-2 (medium) base confidence. Classified per roadmap/17.
func (r *SerialVersionUIDInSerializableClassRule) Confidence() float64 { return api.ConfidenceMedium }

func flatDirectChildrenOfType(file *scanner.File, idx uint32, nodeType string) []uint32 {
	var out []uint32
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		if file.FlatType(child) == nodeType {
			out = append(out, child)
		}
	}
	return out
}

// protectedMemberHasFixedVisibility reports members whose visibility is dictated by an override or a framework annotation.
func protectedMemberHasFixedVisibility(file *scanner.File, member uint32) bool {
	return file.FlatHasModifier(member, "override") ||
		flatHasAnnotationNamed(file, member, "Implementation") ||
		flatHasAnnotationNamed(file, member, "Override") ||
		flatHasAnnotationNamed(file, member, "JvmStatic")
}

// fileDeclaresKotlinInterface reports whether the file declares `interface name`, and whether it is a `fun interface`.
func fileDeclaresKotlinInterface(file *scanner.File, name string) (declared, isFun bool) {
	isFun, declared = kotlinInterfaceDeclsIn(file)[name]
	return declared, isFun
}

// kotlinInterfaceDeclRe matches an `interface Name` or `fun interface Name`
// declaration, capturing the optional `fun` and the name.
var kotlinInterfaceDeclRe = regexp.MustCompile("(?m)(\\bfun\\s+)?\\binterface\\s+(`[^`]+`|[\\p{L}_][\\p{L}\\p{N}_]*)")

// kotlinInterfaceDeclsIn maps each interface name the file's text declares to
// whether any of its declarations is a `fun interface`. It scans the file
// once and is memoized per file: ObjectLiteralToLambda asks for every object
// literal, and compiling a pattern and scanning the file per literal made
// the rule quadratic in a file's literal count (#1900).
func kotlinInterfaceDeclsIn(file *scanner.File) map[string]bool {
	return filefacts.FileFact(fileFactsCache(), file, slotKotlinInterfaceDecls, func() map[string]bool {
		decls := map[string]bool{}
		for _, m := range kotlinInterfaceDeclRe.FindAllSubmatch(file.Content, -1) {
			name := string(m[2])
			decls[name] = decls[name] || len(m[1]) > 0
		}
		return decls
	})
}

// abstractClassHasSubtypes reports an abstract class that some class in the project extends; it is a
// deliberate non-instantiable base, so the "make concrete" and "make interface" advice does not apply.
func abstractClassHasSubtypes(resolver typeinfer.TypeResolver, file *scanner.File, idx uint32) bool {
	finder, ok := resolver.(typeinfer.SubtypeFinder)
	if !ok {
		return false
	}
	return finder.HasKnownSubtypes(extractIdentifierFlat(file, idx))
}

// abstractClassInheritsAbstractMember walks the supertype chain and reports an abstract member that no
// nearer class implements. The second result is false when a supertype is unknown to the resolver.
func abstractClassInheritsAbstractMember(resolver typeinfer.TypeResolver, supertypes []string, implemented, visited map[string]bool) (found, allResolved bool) {
	allResolved = true
	for _, st := range supertypes {
		if visited[st] {
			continue
		}
		visited[st] = true
		stInfo := resolver.ClassHierarchy(st[strings.LastIndex(st, ".")+1:])
		if stInfo == nil {
			stInfo = resolver.ClassHierarchy(st)
		}
		if stInfo == nil {
			return false, false
		}
		for _, m := range stInfo.Members {
			if m.IsAbstract && !implemented[m.Name] {
				return true, true
			}
			if !m.IsAbstract {
				implemented[m.Name] = true
			}
		}
		parentFound, parentResolved := abstractClassInheritsAbstractMember(resolver, stInfo.Supertypes, implemented, visited)
		if parentFound {
			return true, true
		}
		allResolved = allResolved && parentResolved
	}
	return false, allResolved
}
