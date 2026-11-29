package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Ports of SharedTransitionScopeDetector and LookaheadAnimationVisualDebuggingDetector from
// androidx.compose.animation:animation-android 1.13.0, and ArcAnimationSpecTypeDetector from
// androidx.compose.animation:animation-core-android 1.13.0.

const (
	axlLookaheadDebugMessage = "LookaheadAnimationVisualDebugging and CustomizedLookaheadAnimationVisualDebugging " +
		"are disallowed in production code."
	axlArcMessage = "Arc animation is intended for 2D values such as Offset, IntOffset or DpOffset.\n" +
		"Otherwise, the animation might not be what you expect."
)

// UnusedSharedTransitionModifierParameterRule ports UnusedSharedTransitionModifierParameter: the content lambda of
// SharedTransitionScope ignores the Modifier it is given.
type UnusedSharedTransitionModifierParameterRule struct {
	FlatDispatchBase
	BaseRule
}

// ConstantContentStateKeyInItemsCall ports ConstantContentStateKeyInItemsCall: a shared element in a LazyList
// `items` block keyed by a constant, so every item shares one key.
type ConstantContentStateKeyInItemsCallRule struct {
	FlatDispatchBase
	BaseRule
}

// DisallowLookaheadAnimationVisualDebugRule ports DisallowLookaheadAnimationVisualDebug: the lookahead animation
// debugging wrappers left in production code.
type DisallowLookaheadAnimationVisualDebugRule struct {
	FlatDispatchBase
	BaseRule
}

// ArcAnimationSpecTypeIssueRule ports ArcAnimationSpecTypeIssue: an ArcAnimationSpec for a value that is not a 2D
// offset.
type ArcAnimationSpecTypeIssueRule struct {
	FlatDispatchBase
	BaseRule
}

func (r *UnusedSharedTransitionModifierParameterRule) fileMentions() []string {
	return []string{axlAnimationPackage}
}
func (r *ConstantContentStateKeyInItemsCallRule) fileMentions() []string {
	return []string{"rememberSharedContentState"}
}
func (r *DisallowLookaheadAnimationVisualDebugRule) fileMentions() []string {
	return []string{"LookaheadAnimationVisualDebugging"}
}
func (r *ArcAnimationSpecTypeIssueRule) fileMentions() []string { return []string{"ArcAnimationSpec"} }

// Confidence is medium: the composable in between is proven by its name and an androidx.compose import or a
// same-file @Composable declaration, where Lint resolves it.
func (r *ConstantContentStateKeyInItemsCallRule) Confidence() float64 { return api.ConfidenceMedium }

func (r *UnusedSharedTransitionModifierParameterRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnusedSharedTransitionModifierParameter", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: append([]string{
			"Lint's quick fix, which moves the Modifier onto the single top-level layout composable, is not ported.",
		}, axlTargetStateLimitations...)}
}

func (r *ConstantContentStateKeyInItemsCallRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ConstantContentStateKeyInItemsCall", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: []string{
			"The key must fold to a constant from literals, + concatenation and same-file constants: unqualified ones, " +
				"and `Object.CONST` or `Class.CONST` of a same-file object or companion. Constants declared in other files " +
				"are not folded, so a key built from one is not reported.",
			"The call between sharedElement/sharedBounds and items must be a same-file @Composable function or an " +
				"upper-case function imported from androidx.compose.",
		}}
}

func (r *DisallowLookaheadAnimationVisualDebugRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "DisallowLookaheadAnimationVisualDebug", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: []string{
			"Lint's quick fix, which unwraps the content lambda, is not ported.",
		}}
}

func (r *ArcAnimationSpecTypeIssueRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ArcAnimationSpecTypeIssue", RuleSet: "compose", DefaultActive: true,
		KnownLimitations: []string{
			"As in Lint, only an explicit type argument is checked; `ArcAnimationSpec()` with an inferred type is not.",
			"A type argument that is a type alias declared in another file (`typealias Pos = Offset`) is not resolved, so " +
				"it is reported where Lint, which sees the aliased type, is not.",
		}}
}

// check mirrors SharedTransitionScopeDetector's unused-Modifier check on the content lambda of
// SharedTransitionScope { }.
func (r *UnusedSharedTransitionModifierParameterRule) check(ctx *api.Context) {
	file, lambda := ctx.File, ctx.Idx
	// content is SharedTransitionScope's only parameter, so Lint's getArgumentForParameter(0) also matches it
	// positionally: SharedTransitionScope({ modifier -> }).
	arg, ok := acrLambdaArgumentOf(file, lambda)
	if !ok || (!arg.Trailing && arg.Label != "content" && arg.Index != 0) ||
		!axlAnimationCallTargets(file, arg.Call, "SharedTransitionScope") {
		return
	}
	for _, p := range axlUnreferencedLambdaParams(file, lambda) {
		ctx.EmitAtNode(p.Node, "Supplied Modifier parameter should be used on the top most Composable. "+
			"Otherwise, consider using `SharedTransitionLayout`.")
	}
}

// check mirrors SharedTransitionScopeDetector's constant-key check: rememberSharedContentState(constant) whose
// enclosing calls are sharedElement/sharedBounds, then a composable, then a LazyList items/itemsIndexed.
func (r *ConstantContentStateKeyInItemsCallRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if acrIsInnerCallOfTrailingLambda(file, node) {
		return
	}
	name, _, _ := acrCallCallee(file, node)
	if name != "rememberSharedContentState" || len(acrFunctionDecls(file, name)) > 0 ||
		!acuiImportsPackage(file, axlAnimationPackage) {
		return
	}
	call, ok := lintCallAt(file, node)
	if !ok || !axlIsConstant(file, call.Arg(0, "key")) {
		return
	}
	shared := axlEnclosingCallUAST(file, node)
	sharedName, _, _ := acrCallCallee(file, shared)
	if shared == 0 || (sharedName != "sharedElement" && sharedName != "sharedBounds") ||
		len(acrFunctionDecls(file, sharedName)) > 0 {
		return
	}
	composable := axlEnclosingCallUAST(file, shared)
	if composable == 0 || !axlCallIsComposable(file, composable) {
		return
	}
	items := axlEnclosingCallUAST(file, composable)
	if items == 0 || !axlIsLazyItemsCall(file, items) {
		return
	}
	ctx.EmitAtNode(node, "Each Composable within a LazyList `items` call should have unique content state keys. "+
		"Make sure to either associate a unique key related to the item's data, or simply append the item's index "+
		"to the key.")
}

// axlEnclosingCallUAST returns the nearest call whose arguments or lambda contain node, as UAST's
// getParentOfType<UCallExpression> sees it: a call that only has node in its receiver chain is not a parent.
// `Box(args) { }` parses as an outer call wrapping the inner `Box(args)`; UAST sees one call, so a node in the
// inner call's arguments has the outer call as its parent.
func axlEnclosingCallUAST(file *scanner.File, node uint32) uint32 {
	child := node
	for p, ok := file.FlatParent(node); ok; p, ok = file.FlatParent(p) {
		if file.FlatType(p) == "call_expression" && file.FlatType(child) == "call_suffix" {
			if acrIsInnerCallOfTrailingLambda(file, p) {
				outer, _ := file.FlatParent(p)
				return outer
			}
			return p
		}
		child = p
	}
	return 0
}

// axlIsConstant mirrors UExpression.evaluate() != null for a key: a literal, or a string or integer folded from
// literals, `+` and constants: unqualified ones the file declares, and same-file `Object.CONST` / `Class.CONST`
// (an object's or a companion's `const val`).
func axlIsConstant(file *scanner.File, expr uint32) bool {
	return axlIsConstantDepth(file, expr, 0)
}

func axlIsConstantDepth(file *scanner.File, expr uint32, depth int) bool {
	expr = acrUnwrapParens(file, expr)
	if expr == 0 || depth > 6 {
		return false
	}
	// evaluate() follows one local variable to its initializer, but not a local that initializer names.
	if axlChainsLocals(file, expr) {
		return false
	}
	switch file.FlatType(expr) {
	case "boolean_literal", "character_literal", "real_literal", "null":
		return true
	case "navigation_expression":
		if init := axlSameFileQualifiedConst(file, expr); init != 0 {
			return axlIsConstantDepth(file, init, depth+1)
		}
	case "simple_identifier":
		// A val is folded through its initializer, which the evaluators below cannot do when it reads a same-file
		// qualified constant (`val key = Keys.K`).
		if init := lintInitializerOf(file, expr, file.FlatNodeText(expr), false); init != 0 && !axlFollowsVar(file, expr, 0) &&
			axlIsConstantDepth(file, init, depth+1) {
			return true
		}
	}
	// evaluate() follows a `val` but not a `var`, even one never reassigned (which lintEvalStringStrict accepts),
	// nor a `val` whose initializer reads one.
	if !axlFollowsVar(file, expr, 0) {
		if _, ok := lintEvalStringStrict(file, expr); ok {
			return true
		}
		if _, ok := lintEvalInt(file, expr, nil); ok {
			return true
		}
	}
	// `Keys.A + "x"`: the evaluators above do not see same-file qualified constants, so fold each operand.
	if file.FlatType(expr) == "additive_expression" {
		for child := file.FlatFirstChild(expr); child != 0; child = file.FlatNextSib(child) {
			if !file.FlatIsNamed(child) {
				if file.FlatNodeText(child) != "+" {
					return false
				}
				continue
			}
			if !axlIsConstantDepth(file, child, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}

// axlFollowsVar reports whether a name in expr (not a selector) does not resolve to a same-file `val`, directly or
// through the initializers of the vals it names: a `var`, a parameter or anything else evaluate() does not fold.
func axlFollowsVar(file *scanner.File, expr uint32, depth int) bool {
	if depth > 6 {
		return true
	}
	follows := false
	axlWalkNames(file, expr, func(id uint32) {
		if follows {
			return
		}
		if p, ok := file.FlatParent(id); ok && file.FlatType(p) == "navigation_expression" && file.FlatFirstChild(p) == id {
			if init := axlSameFileQualifiedConst(file, p); init != 0 {
				follows = axlFollowsVar(file, init, depth+1) // `Keys.K`: the constant, not a variable named Keys
				return
			}
		}
		init := lintInitializerOf(file, id, file.FlatNodeText(id), false)
		follows = init == 0 || axlFollowsVar(file, init, depth+1)
	})
	return follows
}

// axlWalkNames calls fn for each identifier in expr that names a value: not the selector of a navigation.
func axlWalkNames(file *scanner.File, expr uint32, fn func(id uint32)) {
	file.FlatWalkNodes(expr, "simple_identifier", func(id uint32) {
		if p, ok := file.FlatParent(id); ok && file.FlatType(p) == "navigation_suffix" {
			return
		}
		fn(id)
	})
}

// axlChainsLocals reports whether expr names a local variable whose initializer names another local variable
// (`val a = K; val b = a; key(b)`): Lint's evaluate() follows the first local to its initializer, but not the
// second, so the key is not a constant to it.
func axlChainsLocals(file *scanner.File, expr uint32) bool {
	chains := false
	axlWalkNames(file, expr, func(id uint32) {
		if chains {
			return
		}
		init := axlLocalInitializer(file, id)
		if init == 0 {
			return
		}
		axlWalkNames(file, init, func(inner uint32) {
			if axlLocalInitializer(file, inner) != 0 {
				chains = true
			}
		})
	})
	return chains
}

// axlLocalInitializer returns the initializer of the local variable (declared in a function or lambda body, not a
// top-level or member property) that id names, or 0.
func axlLocalInitializer(file *scanner.File, id uint32) uint32 {
	init := lintInitializerOf(file, id, file.FlatNodeText(id), true)
	if init == 0 {
		return 0
	}
	decl := init
	for decl != 0 && file.FlatType(decl) != "property_declaration" {
		decl, _ = file.FlatParent(decl)
	}
	if decl == 0 {
		return 0
	}
	if block := lintDeclarationBlock(file, decl); block == 0 || file.FlatType(block) == "class_body" {
		return 0
	}
	return init
}

// axlNameDeclaredAt reports whether a same-file declaration named name is visible at use, whatever its initializer
// and whether or not it is reassigned: a parameter or lambda or loop variable, a local declared earlier in an
// enclosing block, a member of an enclosing class, a primary-constructor parameter in scope, or a top-level property.
func axlNameDeclaredAt(file *scanner.File, use uint32, name string) bool {
	if lintNameBinderAt(file, use, name) != 0 || axlConstructorParameterAt(file, use, name) {
		return true
	}
	for _, d := range lintDeclarationsNamed(file)[name] {
		block := lintDeclarationBlock(file, d.decl)
		switch {
		case block == 0:
			return true
		case !flatNodeContains(file, block, use):
		case file.FlatType(block) == "class_body", file.FlatStartByte(d.decl) < file.FlatStartByte(use):
			return true
		}
	}
	return false
}

// axlConstructorParameterAt reports whether an enclosing class's primary constructor declares a parameter named
// name that is visible at use: a `val`/`var` property anywhere in the class body, a plain parameter only in a
// property initializer or an init block of that class (#2112 review).
func axlConstructorParameterAt(file *scanner.File, use uint32, name string) bool {
	member, inAccessor := uint32(0), false
	for child, p := use, uint32(0); ; child = p {
		var ok bool
		if p, ok = file.FlatParent(child); !ok {
			return false
		}
		switch file.FlatType(p) {
		case "getter", "setter":
			inAccessor = true
		case "class_body":
			member = child
			owner, _ := file.FlatParent(p)
			ctor, ok := file.FlatFindChild(owner, "primary_constructor")
			if !ok {
				break
			}
			initializer := !inAccessor && (file.FlatType(member) == "property_declaration" || file.FlatType(member) == "anonymous_initializer")
			for param := file.FlatFirstChild(ctor); param != 0; param = file.FlatNextSib(param) {
				if file.FlatType(param) == "class_parameter" && file.FlatChildTextOrEmpty(param, "simple_identifier") == name &&
					(initializer || file.FlatHasChildOfType(param, "binding_pattern_kind")) {
					return true
				}
			}
			inAccessor = false
		}
	}
}

// axlSameFileQualifiedConst returns the initializer of the `const val` that `Owner.NAME` names, when Owner is a
// top-level object of this file or a top-level class whose companion object declares it, or 0.
func axlSameFileQualifiedConst(file *scanner.File, nav uint32) uint32 {
	owner := file.FlatFirstChild(nav)
	suffix := flatLastNamedChild(file, nav)
	if owner == 0 || file.FlatType(owner) != "simple_identifier" || suffix == 0 || file.FlatType(suffix) != "navigation_suffix" {
		return 0
	}
	name := file.FlatChildTextOrEmpty(suffix, "simple_identifier")
	ownerName := file.FlatNodeText(owner)
	if name == "" || axlNameDeclaredAt(file, nav, ownerName) {
		return 0 // a parameter, local or property named like the class
	}
	for decl := file.FlatFirstChild(0); decl != 0; decl = file.FlatNextSib(decl) {
		var body uint32
		switch file.FlatType(decl) {
		case "object_declaration":
			if acrDeclarationName(file, decl) == ownerName {
				body, _ = file.FlatFindChild(decl, "class_body")
			}
		case "class_declaration":
			if acrDeclarationName(file, decl) != ownerName {
				continue
			}
			if classBody, ok := file.FlatFindChild(decl, "class_body"); ok {
				for child := file.FlatFirstChild(classBody); child != 0; child = file.FlatNextSib(child) {
					if file.FlatType(child) == "companion_object" {
						body, _ = file.FlatFindChild(child, "class_body")
					}
				}
			}
		}
		if body == 0 {
			continue
		}
		for prop := file.FlatFirstChild(body); prop != 0; prop = file.FlatNextSib(prop) {
			if file.FlatType(prop) == "property_declaration" && acrPropertyName(file, prop) == name &&
				file.FlatHasModifier(prop, "const") {
				return lintInitializerAfterEquals(file, prop)
			}
		}
		return 0
	}
	return 0
}

// axlCallIsComposable proves that a call targets a @Composable function: a same-file @Composable declaration, or
// an upper-case function (the Compose naming convention for emitters) imported from androidx.compose.
func axlCallIsComposable(file *scanner.File, call uint32) bool {
	name, _, hasReceiver := acrCallCallee(file, call)
	if name == "" {
		return false
	}
	if decls := acrFunctionDecls(file, name); len(decls) > 0 {
		for _, d := range decls {
			if !acrFunctionIsComposable(file, d) {
				return false
			}
		}
		return true
	}
	if hasReceiver || !acrFirstRuneIsUpper(name) {
		return false
	}
	facts := fileFactsCache().Imports(file)
	if target, ok := facts.Aliases[name]; ok {
		return strings.HasPrefix(target, "androidx.compose.")
	}
	if acrFileDeclaresTopLevel(file, name) {
		return false // a same-file class (a `Card` constructor) beats a star import
	}
	for w := range facts.Wildcards {
		if strings.HasPrefix(w, "androidx.compose.") {
			return true
		}
	}
	return false
}

// axlIsLazyItemsCall reports whether call is items/itemsIndexed from an androidx foundation lazy package
// (Compose foundation, TV or Wear): imported by name, or the member of a LazyListScope receiver when the file
// imports such a package.
func axlIsLazyItemsCall(file *scanner.File, call uint32) bool {
	name, _, _ := acrCallCallee(file, call)
	if (name != "items" && name != "itemsIndexed") || len(acrFunctionDecls(file, name)) > 0 {
		return false
	}
	facts := fileFactsCache().Imports(file)
	isLazyPackage := func(fqn string) bool {
		return strings.HasPrefix(fqn, "androidx.") && strings.Contains(fqn, "foundation")
	}
	if target, ok := facts.Aliases[name]; ok {
		return isLazyPackage(target)
	}
	for fqn := range facts.FQNs {
		if isLazyPackage(fqn) && strings.Contains(fqn, ".lazy.") {
			return true
		}
	}
	for w := range facts.Wildcards {
		if isLazyPackage(w) && strings.Contains(w, "lazy") {
			return true
		}
	}
	return false
}

// check mirrors LookaheadAnimationVisualDebuggingDetector: a call of LookaheadAnimationVisualDebugging or
// CustomizedLookaheadAnimationVisualDebugging from androidx.compose.animation, at the whole call.
func (r *DisallowLookaheadAnimationVisualDebugRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if scanner.IsTestFile(projectPath(ctx, file.Path)) || acrIsInnerCallOfTrailingLambda(file, node) {
		return
	}
	if !axlAnimationCallTargets(file, node, "LookaheadAnimationVisualDebugging") &&
		!axlAnimationCallTargets(file, node, "CustomizedLookaheadAnimationVisualDebugging") {
		return
	}
	ctx.EmitAtNode(node, axlLookaheadDebugMessage)
}

// axlArcPreferredTypes are the 2D offset types ArcAnimationSpec is meant for.
var axlArcPreferredTypes = map[string]bool{
	"androidx.compose.ui.geometry.Offset": true, "androidx.compose.ui.unit.IntOffset": true,
	"androidx.compose.ui.unit.DpOffset": true,
}

// check mirrors ArcAnimationSpecTypeDetector for Kotlin (Java cannot call the constructor, which takes an inline
// class): an androidx.compose.animation.core.ArcAnimationSpec constructor with
// an explicit type argument that is not Offset, IntOffset or DpOffset, at the constructor name.
func (r *ArcAnimationSpecTypeIssueRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if scanner.IsTestFile(projectPath(ctx, file.Path)) || acrIsInnerCallOfTrailingLambda(file, node) {
		return
	}
	if !axlCallResolvesToClass(file, node, axlAnimationCorePackage, "ArcAnimationSpec") {
		return
	}
	typeArg := recyclerCallTypeArgument(file, node)
	_, nameNode, _ := acrCallCallee(file, node)
	if typeArg == "" || strings.Contains(typeArg, ",") || axlArcPreferredTypes[axlQualifyType(file, typeArg)] {
		return
	}
	ctx.EmitAtNode(nameNode, axlArcMessage)
}

// axlCallResolvesToClass reports whether a Kotlin call's callee names pkg.name, directly, fully qualified, or
// through an import alias.
func axlCallResolvesToClass(file *scanner.File, call uint32, pkg, name string) bool {
	if acrCallTargets(file, call, pkg, name) {
		return true
	}
	callee := acrCalleeExpression(file, call)
	return file.FlatType(callee) == "simple_identifier" &&
		acrSimpleNameRefersTo(file, file.FlatNodeText(callee), pkg, name) && !acrFileDeclaresTopLevel(file, name)
}

// axlQualifyType returns the fully qualified name of a type argument: as written when qualified, otherwise through
// the file's explicit imports (Lint's canonicalText), or the simple name when nothing imports it. canonicalText
// expands type aliases, so a same-file `typealias Pos = Offset` qualifies as Offset (an explicit import still wins
// over a same-file declaration, as in Kotlin).
func axlQualifyType(file *scanner.File, typ string) string {
	imports := fileFactsCache().Imports(file).Aliases
	typ = strings.TrimSuffix(strings.Join(strings.Fields(typ), ""), "?")
	for depth := 0; depth < 8 && !strings.Contains(typ, "."); depth++ {
		if _, imported := imports[typ]; imported {
			break
		}
		target := lintSameFileTypeAlias(file, typ)
		if target == "" {
			break
		}
		typ = strings.Join(strings.Fields(target), "")
	}
	if strings.Contains(typ, ".") {
		return typ
	}
	if target, ok := imports[typ]; ok {
		return target
	}
	for fqn := range axlArcPreferredTypes {
		pkg, simple := fqn[:strings.LastIndex(fqn, ".")], fqn[strings.LastIndex(fqn, ".")+1:]
		if simple == typ && acrNameResolvesTo(file, pkg, simple) {
			return fqn
		}
	}
	return typ
}
