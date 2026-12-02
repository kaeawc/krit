package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// Ports of ComposableLifecycleCurrentStateDetector (lifecycle-runtime-compose), ViewModelConstructorInComposableDetector
// (lifecycle-viewmodel-compose), TestLifecycleOwnerInCoroutineDetector (lifecycle-runtime-testing) and
// RepeatOnLifecycleDetector (lifecycle-runtime) from androidx.lifecycle 2.11.1.

const axlLifecyclePackage = "androidx.lifecycle"

// LifecycleCurrentStateInCompositionRule ports LifecycleCurrentStateInComposition: Lifecycle.currentState read in
// composition, which does not observe changes.
type LifecycleCurrentStateInCompositionRule struct {
	FlatDispatchBase
	BaseRule
}

// ViewModelConstructorInComposableRule ports ViewModelConstructorInComposable: a ViewModel constructed directly in
// composition instead of through viewModel().
type ViewModelConstructorInComposableRule struct {
	FlatDispatchBase
	BaseRule
}

// TestLifecycleOwnerInCoroutineRule ports TestLifecycleOwnerInCoroutine: setting currentState inside runTest, whose
// blocking setter hangs inside a coroutine.
type TestLifecycleOwnerInCoroutineRule struct {
	FlatDispatchBase
	BaseRule
}

// RepeatOnLifecycleWrongUsageRule ports RepeatOnLifecycleWrongUsage: repeatOnLifecycle reached from onStart or
// onResume of a Fragment or Activity, which starts a new repeating block every time.
type RepeatOnLifecycleWrongUsageRule struct {
	FlatDispatchBase
	BaseRule
}

func (r *LifecycleCurrentStateInCompositionRule) fileMentions() []string {
	return []string{"currentState"}
}
func (r *ViewModelConstructorInComposableRule) fileMentions() []string {
	return []string{"androidx.compose", "ViewModel"}
}
func (r *TestLifecycleOwnerInCoroutineRule) fileMentions() []string {
	return []string{"kotlinx.coroutines.test", "currentState"}
}
func (r *RepeatOnLifecycleWrongUsageRule) fileMentions() []string {
	return []string{"repeatOnLifecycle"}
}

// Confidence is medium: the receiver and composition proofs are source-level.
func (r *LifecycleCurrentStateInCompositionRule) Confidence() float64 { return api.ConfidenceMedium }

// Confidence is medium: the ViewModel hierarchy and composition proofs are source-level.
func (r *ViewModelConstructorInComposableRule) Confidence() float64 { return api.ConfidenceMedium }

func (r *LifecycleCurrentStateInCompositionRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "LifecycleCurrentStateInComposition", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: append([]string{
			"The receiver must be `<owner>.lifecycle` or a value declared or initialized as a Lifecycle or " +
				"LifecycleRegistry. Lint's quick fix (currentStateAsState().value plus an import) is not ported.",
		}, acrCompositionLimitations...)}
}

func (r *ViewModelConstructorInComposableRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ViewModelConstructorInComposable", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: append([]string{
			"ViewModel ancestry is followed through same-file classes and the classes the type resolver indexes; a " +
				"class whose chain passes through a library class krit does not know is not reported.",
		}, acrCompositionLimitations...)}
}

func (r *TestLifecycleOwnerInCoroutineRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "TestLifecycleOwnerInCoroutine", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Follows the detector source and its tests: the Lint CLI 9.4 reported nothing for this ID against the " +
				"released lifecycle-runtime-testing 2.11.1 and kotlinx-coroutines-test 1.10.2 classes.",
			"As in the detector, the last assignment in the runTest body decides: `x.currentState = " +
				"Lifecycle.State.X` reports, and a later assignment of another constant clears it.",
			"An owner declared in the file as `TestLifecycleOwner(..., coroutineDispatcher = UnconfinedTestDispatcher(...) " +
				"| Dispatchers.Unconfined)` is not reported: its setter runs inline and cannot hang.",
		}}
}

func (r *RepeatOnLifecycleWrongUsageRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "RepeatOnLifecycleWrongUsage", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Calls are followed into functions declared in the same file; Lint also follows them into other files.",
			"The Fragment or Activity ancestry is followed through same-file classes and the classes the type " +
				"resolver indexes; a base class that passes through a library class krit does not know is not followed.",
		}}
}

// check mirrors ComposableLifecycleCurrentStateDetector: `<lifecycle>.currentState` within composition, at the
// currentState name.
func (r *LifecycleCurrentStateInCompositionRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	suffix := flatLastNamedChild(file, node)
	if suffix == 0 || file.FlatType(suffix) != "navigation_suffix" {
		return
	}
	name, _ := file.FlatFindChild(suffix, "simple_identifier")
	if name == 0 || !file.FlatNodeTextEquals(name, "currentState") {
		return
	}
	if p, ok := file.FlatParent(node); ok && file.FlatType(p) == "directly_assignable_expression" {
		return
	}
	if !axlExprIsLifecycle(file, file.FlatFirstChild(node), 0) || !acrInComposition(file, node) {
		return
	}
	ctx.EmitAtNode(name, "Lifecycle.currentState should not be called within composition")
}

// axlExprIsLifecycle proves an expression is an androidx.lifecycle.Lifecycle: a `.lifecycle` property read (every
// LifecycleOwner's), or a value declared or initialized as a Lifecycle or LifecycleRegistry.
func axlExprIsLifecycle(file *scanner.File, expr uint32, depth int) bool {
	expr = acrUnwrapParens(file, expr)
	if expr == 0 || depth > 4 {
		return false
	}
	switch file.FlatType(expr) {
	case "navigation_expression":
		if suffix := flatLastNamedChild(file, expr); suffix != 0 && file.FlatType(suffix) == "navigation_suffix" &&
			file.FlatNodeTextEquals(file.FlatNamedChild(suffix, 0), "lifecycle") {
			return axlLifecyclePropertyIsLifecycle(file, file.FlatFirstChild(expr))
		}
		fallthrough
	case "simple_identifier":
		decl := acrExprDeclaration(file, expr)
		if decl == 0 {
			return false
		}
		if t := acrDeclaredType(file, decl); t != 0 {
			return acrTypeIs(file, t, axlLifecyclePackage, "Lifecycle", "LifecycleRegistry")
		}
		return axlExprIsLifecycle(file, acrInitializer(file, decl), depth+1)
	case "call_expression":
		return acrCallTargets(file, expr, axlLifecyclePackage, "LifecycleRegistry")
	}
	return false
}

// axlLifecycleOwnerTypes are the library LifecycleOwner types whose `lifecycle` is a Lifecycle.
var axlLifecycleOwnerTypes = map[string][]string{
	axlLifecyclePackage:          {"LifecycleOwner", "LifecycleService", "ProcessLifecycleOwner"},
	"androidx.activity":          {"ComponentActivity"},
	"androidx.core.app":          {"ComponentActivity"},
	"androidx.fragment.app":      {"Fragment", "FragmentActivity", "DialogFragment"},
	"androidx.appcompat.app":     {"AppCompatActivity"},
	"androidx.lifecycle.testing": {"TestLifecycleOwner"},
	"androidx.navigation":        {"NavBackStackEntry"},
}

// axlLifecyclePropertyIsLifecycle reports whether `<owner>.lifecycle` is a Lifecycle: the owner's same-file type
// declares a `lifecycle` property typed or initialized as one (or none, while extending a known owner), or the owner
// is a known LifecycleOwner. An owner whose declaration or type is not in the file falls back to the property name,
// which LifecycleOwner defines.
func axlLifecyclePropertyIsLifecycle(file *scanner.File, owner uint32) bool {
	owner = acrUnwrapParens(file, owner)
	if owner == 0 {
		return false
	}
	if nav := strings.Join(strings.Fields(file.FlatNodeText(owner)), ""); strings.HasSuffix(nav, "LocalLifecycleOwner.current") {
		return true
	}
	var typeNode uint32
	switch file.FlatType(owner) {
	case "simple_identifier", "navigation_expression":
		decl := acrExprDeclaration(file, owner)
		if decl == 0 {
			return true
		}
		if typeNode = acrDeclaredType(file, decl); typeNode == 0 {
			init := acrInitializer(file, decl)
			if init == 0 || file.FlatType(init) != "call_expression" {
				return true
			}
			name, _, hasReceiver := acrCallCallee(file, init)
			if hasReceiver {
				return true
			}
			if class := lintSameFileClass(file, name); class != 0 {
				return axlClassLifecycleMember(file, class)
			}
			return true
		}
	default:
		return true
	}
	for pkg, names := range axlLifecycleOwnerTypes {
		if acrTypeIs(file, typeNode, pkg, names...) {
			return true
		}
	}
	if class := acrSameFileClass(file, typeNode); class != 0 {
		return axlClassLifecycleMember(file, class)
	}
	return true
}

// axlClassLifecycleMember reports whether a same-file class's `lifecycle` member is a Lifecycle: a property typed
// or initialized as one, or, with no such member, a class extending a known LifecycleOwner.
func axlClassLifecycleMember(file *scanner.File, class uint32) bool {
	if member := acrClassMember(file, class, "lifecycle"); member != 0 {
		if t := acrDeclaredType(file, member); t != 0 {
			return acrTypeIs(file, t, axlLifecyclePackage, "Lifecycle", "LifecycleRegistry")
		}
		return axlExprIsLifecycle(file, acrInitializer(file, member), 1)
	}
	for pkg, names := range axlLifecycleOwnerTypes {
		if acrClassSupertypeIs(file, class, 0, pkg, names...) {
			return true
		}
	}
	return false
}

// check mirrors ViewModelConstructorInComposableDetector: a constructor call of a ViewModel subclass within
// composition, at the class name.
func (r *ViewModelConstructorInComposableRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if acrIsInnerCallOfTrailingLambda(file, node) {
		return
	}
	callee := acrCalleeExpression(file, node)
	var nameNode uint32
	var name string
	switch file.FlatType(callee) {
	case "simple_identifier":
		nameNode, name = callee, file.FlatNodeText(callee)
	case "navigation_expression":
		nameNode = flatLastIdentifierNode(file, callee)
		name = strings.Join(strings.Fields(file.FlatNodeText(callee)), "")
	default:
		return
	}
	simple := name[strings.LastIndex(name, ".")+1:]
	if !acrFirstRuneIsUpper(simple) || len(acrFunctionDecls(file, simple)) > 0 ||
		strings.HasPrefix(name, "androidx.compose.") ||
		strings.HasPrefix(fileFactsCache().Imports(file).Aliases[simple], "androidx.compose.") {
		// Composables such as Text and Box are imported from androidx.compose; skip them before the hierarchy walk.
		return
	}
	if name == "ViewModel" || name == "AndroidViewModel" || !axlClassReachesViewModel(ctx, name, simple) {
		return
	}
	if !acrInComposition(file, node) {
		return
	}
	ctx.EmitAtNode(nameNode, "Constructing a view model in a composable")
}

// axlClassReachesViewModel reports whether the class a constructor call names extends androidx.lifecycle.ViewModel:
// a same-file class whose supertype chain reaches ViewModel or AndroidViewModel, or a class the resolver indexes
// (another project file, or a library class it knows) that does. The per-file cache re-analyzes the file when a
// declaration it resolves through changes (#1778, #1781).
func axlClassReachesViewModel(ctx *api.Context, name, simple string) bool {
	if name == simple {
		if local := lintSameFileClass(ctx.File, simple); local != 0 {
			return axlExtends(ctx, local, axlViewModelFQNs, 0)
		}
	}
	return axlSourceClassReaches(ctx.Resolver, axlTypeFQN(ctx, name, simple), axlViewModelFQNs, map[string]bool{})
}

// axlViewModelFQNs are the library ViewModel classes.
var axlViewModelFQNs = map[string]bool{
	axlLifecyclePackage + ".ViewModel": true, axlLifecyclePackage + ".AndroidViewModel": true,
}

// axlLifecycleHostFQNs are the Fragment and ComponentActivity classes RepeatOnLifecycleDetector applies to (the
// classes and their library subclasses).
var axlLifecycleHostFQNs = map[string]bool{
	"androidx.fragment.app.Fragment": true, "androidx.fragment.app.DialogFragment": true,
	"androidx.appcompat.app.AppCompatDialogFragment":                    true,
	"com.google.android.material.bottomsheet.BottomSheetDialogFragment": true,
	"androidx.preference.PreferenceFragmentCompat":                      true, "androidx.core.app.ComponentActivity": true,
	"androidx.activity.ComponentActivity": true, "androidx.fragment.app.FragmentActivity": true,
	"androidx.appcompat.app.AppCompatActivity": true,
}

// axlExtends reports whether a class reaches one of targets through its written supertypes: a same-file class that
// does, or a supertype resolved to its FQN (qualified, an explicit import with aliases, a class of the file's
// package, a star import) that is a target or a class the resolver indexes that reaches one. Only FQNs match, so a
// lookalike the file imports from another package (com.mycorp.mvvm.ViewModel) counts only if it really extends a
// target.
func axlExtends(ctx *api.Context, cls uint32, targets map[string]bool, depth int) bool {
	if depth > 6 {
		return false
	}
	file := ctx.File
	for _, ref := range lintDirectSupertypeRefs(file, cls) {
		if !ref.qualified {
			if local := lintSameFileClass(file, ref.simple); local != 0 && local != cls {
				if axlExtends(ctx, local, targets, depth+1) {
					return true
				}
				continue
			}
		}
		if axlSourceClassReaches(ctx.Resolver, axlTypeFQN(ctx, ref.name, ref.simple), targets, map[string]bool{}) {
			return true
		}
	}
	return false
}

// axlTypeFQN resolves a type name written in the file to an FQN in Kotlin's order: a qualified name as written, an
// explicit import (aliases included), a class of the file's package the resolver indexes, a star import that names a
// target or an indexed class; "" when none does.
func axlTypeFQN(ctx *api.Context, name, simple string) string {
	if name != simple {
		return name
	}
	facts := fileFactsCache().Imports(ctx.File)
	if target, ok := facts.Aliases[simple]; ok {
		return target
	}
	if pkg := filePackageName(ctx.File); ctx.Resolver != nil {
		if info := ctx.Resolver.ClassHierarchy(composeLintsJoin(pkg, simple)); info != nil && info.FQN == composeLintsJoin(pkg, simple) {
			return info.FQN
		}
	}
	for w := range facts.Wildcards {
		candidate := strings.TrimSuffix(w, ".*") + "." + simple
		if axlViewModelFQNs[candidate] || axlLifecycleHostFQNs[candidate] {
			return candidate
		}
		if ctx.Resolver != nil {
			if info := ctx.Resolver.ClassHierarchy(candidate); info != nil && info.FQN == candidate {
				return candidate
			}
		}
	}
	return ""
}

// axlSourceClassReaches reports whether the class fqn is one of targets or, through classes the resolver indexes
// under exactly that FQN, a subtype of one; each recorded supertype is resolved through its declaring file's imports
// (slackSupertypeFQN). A class the resolver does not know ends the walk.
func axlSourceClassReaches(resolver typeinfer.TypeResolver, fqn string, targets map[string]bool, seen map[string]bool) bool {
	if targets[fqn] {
		return true
	}
	if resolver == nil || fqn == "" || seen[fqn] || len(seen) > 16 {
		return false
	}
	seen[fqn] = true
	info := resolver.ClassHierarchy(fqn)
	if info == nil || info.FQN != fqn {
		return false
	}
	for _, super := range slackRecordedSupertypes(info) {
		if axlSourceClassReaches(resolver, slackSupertypeFQN(resolver, info, super), targets, seen) {
			return true
		}
	}
	return false
}

// axlLifecycleStates are the Lifecycle.State constants.
var axlLifecycleStates = map[string]bool{
	"INITIALIZED": true, "DESTROYED": true, "CREATED": true, "STARTED": true, "RESUMED": true,
}

// check mirrors TestLifecycleOwnerInCoroutineDetector on a kotlinx.coroutines.test runTest call: when the last
// assignment of a constant in the testBody lambda sets currentState to a Lifecycle.State, the call is reported at
// its name.
func (r *TestLifecycleOwnerInCoroutineRule) check(ctx *api.Context) {
	file, lambda := ctx.File, ctx.Idx
	call, ok := axlContentLambda(file, lambda, "testBody", true)
	if !ok || !acrCallTargets(file, call, "kotlinx.coroutines.test", "runTest") {
		return
	}
	sets := false
	file.FlatWalkNodes(lambda, "assignment", func(a uint32) {
		target := file.FlatFirstChild(a)
		value := flatLastNamedChild(file, a)
		// The detector only updates its verdict when the left side resolves to a field or method (not a local) and
		// the right side to a field.
		if target == 0 || value == 0 || axlAssignsLocal(file, target) || !axlFieldLike(file, value) {
			return
		}
		sets = axlRightmostName(file, target) == "currentState" && axlLifecycleStates[axlRightmostName(file, value)] &&
			!axlOwnerDispatchesInline(file, target)
	})
	if !sets {
		return
	}
	_, nameNode, _ := acrCallCallee(file, call)
	ctx.EmitAtNode(nameNode, "Incorrect use of currentState property inside of Coroutine, please use the "+
		"suspending setCurrentState() function.")
}

// axlOwnerDispatchesInline reports whether the assignment target's receiver is declared in this file as
// `TestLifecycleOwner(..., coroutineDispatcher = UnconfinedTestDispatcher(...) | Dispatchers.Unconfined)`. The
// currentState setter's runBlocking then runs inline on the caller and cannot hang.
func axlOwnerDispatchesInline(file *scanner.File, target uint32) bool {
	last := flatLastNamedChild(file, target)
	if last == 0 || file.FlatType(last) != "navigation_suffix" {
		return false
	}
	decl := acrAssignableReceiverDeclaration(file, target, last)
	if decl == 0 || file.FlatType(decl) != "property_declaration" {
		return false
	}
	init := ktxPropertyInitializer(file, decl)
	if init == 0 || !acrCallTargets(file, init, "androidx.lifecycle.testing", "TestLifecycleOwner") {
		return false
	}
	suffix, ok := file.FlatFindChild(init, "call_suffix")
	if !ok {
		return false
	}
	args, ok := file.FlatFindChild(suffix, "value_arguments")
	if !ok {
		return false
	}
	position := 0
	for arg := file.FlatFirstChild(args); arg != 0; arg = file.FlatNextSib(arg) {
		if file.FlatType(arg) != "value_argument" {
			continue
		}
		label := flatValueArgumentLabel(file, arg)
		if label == "coroutineDispatcher" || (label == "" && position == 1) {
			return axlIsUnconfinedDispatcher(file, flatValueArgumentExpression(file, arg))
		}
		position++
	}
	return false
}

// axlIsUnconfinedDispatcher reports whether expr is `UnconfinedTestDispatcher(...)` or `Dispatchers.Unconfined`.
func axlIsUnconfinedDispatcher(file *scanner.File, expr uint32) bool {
	if expr == 0 {
		return false
	}
	if acrCallTargets(file, expr, "kotlinx.coroutines.test", "UnconfinedTestDispatcher") {
		return true
	}
	switch strings.Join(strings.Fields(file.FlatNodeText(expr)), "") {
	case "Dispatchers.Unconfined":
		return acrNameResolvesTo(file, "kotlinx.coroutines", "Dispatchers")
	case "kotlinx.coroutines.Dispatchers.Unconfined":
		return true
	}
	return false
}

// axlAssignsLocal reports whether an assignment target is a bare name declared as a local or parameter.
func axlAssignsLocal(file *scanner.File, target uint32) bool {
	first := file.FlatFirstChild(target)
	if first == 0 || file.FlatType(first) != "simple_identifier" || file.FlatNextSib(first) != 0 {
		return false
	}
	decl := acrValueDeclaration(file, first, file.FlatNodeText(first))
	return decl != 0 && (file.FlatType(decl) != "property_declaration" || acrIsLocalDeclaration(file, decl))
}

// axlFieldLike reports whether an expression can resolve to a field: a qualified name (`Lifecycle.State.STARTED`),
// or a simple name that is not a local or parameter.
func axlFieldLike(file *scanner.File, expr uint32) bool {
	if !axlNameLike(file, expr) {
		return false
	}
	if file.FlatType(expr) != "simple_identifier" {
		return true
	}
	decl := acrValueDeclaration(file, expr, file.FlatNodeText(expr))
	return decl == 0 || (file.FlatType(decl) == "property_declaration" && !acrIsLocalDeclaration(file, decl))
}

// axlNameLike reports whether expr is a simple or qualified name (`X`, `a.b.X`), the shape that can resolve to a
// field.
func axlNameLike(file *scanner.File, expr uint32) bool {
	switch file.FlatType(expr) {
	case "simple_identifier":
		return true
	case "navigation_expression":
		for child := file.FlatFirstChild(expr); child != 0; child = file.FlatNextSib(child) {
			switch file.FlatType(child) {
			case "simple_identifier", "navigation_suffix":
			case "navigation_expression":
				if !axlNameLike(file, child) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	return false
}

// axlRightmostName returns the last identifier of a name, assignable or navigation expression.
func axlRightmostName(file *scanner.File, expr uint32) string {
	var last string
	file.FlatWalkAllNodes(expr, func(n uint32) {
		if file.FlatType(n) == "simple_identifier" {
			last = file.FlatNodeText(n)
		}
	})
	return last
}

// check mirrors RepeatOnLifecycleDetector on a Kotlin class extending Fragment or androidx.core ComponentActivity:
// repeatOnLifecycle calls reached from onStart or onResume, following calls into same-file functions once per
// class.
func (r *RepeatOnLifecycleWrongUsageRule) check(ctx *api.Context) {
	file, cls := ctx.File, ctx.Idx
	if isProjectTestFile(ctx, file.Path) || !axlClassIsLifecycleHost(ctx, cls) {
		return
	}
	body, ok := file.FlatFindChild(cls, "class_body")
	if !ok {
		return
	}
	className := acrDeclarationName(file, cls)
	visited := map[uint32]bool{}
	for fn := file.FlatFirstChild(body); fn != 0; fn = file.FlatNextSib(fn) {
		if file.FlatType(fn) != "function_declaration" {
			continue
		}
		method := acrDeclarationName(file, fn)
		if method != "onStart" && method != "onResume" {
			continue
		}
		msg := "Wrong usage of repeatOnLifecycle from " + className + "." + method + "."
		axlVisitRepeatCalls(ctx, cls, fn, msg, visited, 0)
	}
}

// axlVisitRepeatCalls walks the calls of fn's body in source order: repeatOnLifecycle from androidx.lifecycle is
// reported, and an unqualified (or `this.`) call of a same-file function (a member of cls or a top-level function)
// not visited yet is followed into its body.
func axlVisitRepeatCalls(ctx *api.Context, cls, fn uint32, msg string, visited map[uint32]bool, depth int) {
	file := ctx.File
	body, ok := file.FlatFindChild(fn, "function_body")
	if !ok || depth > 8 {
		return
	}
	file.FlatWalkNodes(body, "call_expression", func(call uint32) {
		if acrIsInnerCallOfTrailingLambda(file, call) {
			return
		}
		name, _, _ := acrCallCallee(file, call)
		if name == "repeatOnLifecycle" {
			if len(acrFunctionDecls(file, name)) == 0 && acrNameResolvesTo(file, axlLifecyclePackage, name) {
				ctx.EmitAtNode(call, msg)
			}
			return
		}
		if _, _, hasReceiver := acrCallCallee(file, call); hasReceiver && !axlReceiverIsThis(file, call) {
			return
		}
		target := axlSameFileCallee(file, cls, name)
		if target == 0 || visited[target] {
			return
		}
		visited[target] = true
		axlVisitRepeatCalls(ctx, cls, target, msg, visited, depth+1)
	})
}

// axlReceiverIsThis reports whether a call's explicit receiver is an unlabeled `this` (a `super` call reaches the
// library method, not a same-file one).
func axlReceiverIsThis(file *scanner.File, call uint32) bool {
	receiver := file.FlatFirstChild(acrCalleeExpression(file, call))
	return receiver != 0 && file.FlatType(receiver) == "this_expression" && file.FlatNodeTextEquals(receiver, "this")
}

// axlSameFileCallee returns the single function named name that a call can reach in the file: a member of cls, or
// else a top-level function.
func axlSameFileCallee(file *scanner.File, cls uint32, name string) uint32 {
	if name == "" {
		return 0
	}
	if body, ok := file.FlatFindChild(cls, "class_body"); ok {
		for fn := file.FlatFirstChild(body); fn != 0; fn = file.FlatNextSib(fn) {
			if file.FlatType(fn) == "function_declaration" && acrDeclarationName(file, fn) == name {
				return fn
			}
		}
	}
	return acrSingleTopLevelFunction(file, name)
}

// axlClassIsLifecycleHost reports whether a class extends androidx.fragment.app.Fragment or
// androidx.core.app.ComponentActivity (which androidx.activity.ComponentActivity, FragmentActivity and
// AppCompatActivity extend), through same-file classes or classes the resolver indexes (see axlClassReachesViewModel).
func axlClassIsLifecycleHost(ctx *api.Context, cls uint32) bool {
	return ctx.File.FlatType(cls) == "class_declaration" && axlExtends(ctx, cls, axlLifecycleHostFQNs, 0)
}
