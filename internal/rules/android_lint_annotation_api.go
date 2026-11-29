package rules

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Ports of Android Lint 32.4.1's RequiresFeatureDetector (RequiresFeature) and WindowExtensionsDetector
// (RequiresWindowSdk). Lint reads the annotations from the libraries on the classpath: androidx.webkit ships
// @RequiresFeature in its external annotations and androidx.window keeps @RequiresWindowSdkExtension in its classes.
// lint_annotation_tables_gen.go holds both, so the rules need the dependency, as Lint does.

// RequiresFeatureRule mirrors Lint's RequiresFeature: a call of an API annotated @RequiresFeature outside a check of
// the feature with the annotation's enforcement method.
type RequiresFeatureRule struct {
	AndroidRule
}

// RequiresWindowSdkRule mirrors Lint's RequiresWindowSdk: an API annotated @RequiresWindowSdkExtension used where no
// WindowSdkExtensions.extensionVersion check or enclosing annotation proves its level.
type RequiresWindowSdkRule struct {
	AndroidRule
}

// Confidence reports a medium-high base confidence: the receiver type and the guards are read from source.
func (r *RequiresFeatureRule) Confidence() float64 { return api.ConfidenceMediumHigh }

// Confidence reports a medium-high base confidence: the receiver type and the guards are read from source.
func (r *RequiresWindowSdkRule) Confidence() float64 { return api.ConfidenceMediumHigh }

func (r *RequiresFeatureRule) fileMentionsAny() []string {
	return []string{"androidx.webkit", "RequiresFeature"}
}

func (r *RequiresWindowSdkRule) fileMentions() []string { return []string{"androidx.window"} }

var (
	lintWebkitCoordinates = []librarymodel.Coordinate{{Group: "androidx.webkit", Name: "webkit"}}
	lintWindowCoordinates = []librarymodel.Coordinate{{Group: "androidx.window", Name: "window"}}
)

const (
	requiresFeatureFQN     = "androidx.annotation.RequiresFeature"
	requiresWindowSdkFQN   = "androidx.window.RequiresWindowSdkExtension"
	windowSdkExtensionsFQN = "androidx.window.WindowSdkExtensions"
	webViewFeatureFQN      = "androidx.webkit.WebViewFeature"
	packageManagerFQN      = "android.content.pm.PackageManager"
)

// annotationAPINodeTypes are the uses of a library member: calls, Kotlin property reads and callable references.
var annotationAPINodeTypes = []string{"call_expression", "method_invocation", "object_creation_expression",
	"navigation_expression", "callable_reference"}

// ---------------------------------------------------------------------------
// API uses
// ---------------------------------------------------------------------------

// lintAPIUse is one use of a library member, seen through one shape.
type lintAPIUse struct {
	Node uint32
	// Name is the Java member name: the getter (`getX`, `isX`) for a Kotlin property read, the class's simple name for
	// a constructor.
	Names []string
	// Args is the argument count, or -1 for a callable reference.
	Args         int
	ReceiverNode uint32
	ReceiverText string
	// Call is the call's view, for a call or constructor.
	Call      lintCall
	IsCall    bool
	Property  bool
	Reference bool
	Ctor      bool
	// CtorType is the constructed class as written.
	CtorType string
}

// lintAPIUseAt describes the member use at idx: a call, a constructor call, a Kotlin property read (not a call's
// callee, nor the target of an assignment) or a callable reference.
func lintAPIUseAt(file *scanner.File, idx uint32) (lintAPIUse, bool) {
	u := lintAPIUse{Node: idx}
	switch file.FlatType(idx) {
	case "call_expression", "method_invocation", "object_creation_expression":
		call, ok := lintCallAt(file, idx)
		if !ok {
			return u, false
		}
		u.Call, u.IsCall = call, true
		u.Args = len(call.Args)
		if file.FlatType(idx) == "call_expression" {
			u.Args += webViewTrailingLambdas(file, idx)
			// `f(x) { }` parses as a call of the call `f(x)`; the inner call is the use.
			if inner := file.FlatFirstChild(idx); file.FlatType(inner) == "call_expression" {
				return u, false
			}
		}
		u.ReceiverNode, u.ReceiverText = call.ReceiverNode, call.ReceiverText
		switch {
		case file.FlatType(idx) == "object_creation_expression":
			u.Ctor, u.CtorType = true, call.TypeText
			u.Names = []string{call.Name}
		case file.Language == scanner.LangKotlin && call.Name != "" && call.Name[0] >= 'A' && call.Name[0] <= 'Z':
			u.Ctor, u.CtorType = true, call.TypeText
			u.Names = []string{call.Name}
		default:
			u.Names = []string{call.Name}
		}
		return u, true
	case "navigation_expression":
		if p, ok := file.FlatParent(idx); ok {
			switch file.FlatType(p) {
			case "call_expression":
				if file.FlatFirstChild(p) == idx {
					return u, false
				}
			case "directly_assignable_expression":
				return u, false
			}
		}
		suffix, ok := file.FlatFindChild(idx, "navigation_suffix")
		if !ok {
			return u, false
		}
		id, ok := file.FlatFindChild(suffix, "simple_identifier")
		if !ok {
			return u, false
		}
		name := file.FlatNodeText(id)
		u.Property = true
		u.Args = 0
		u.ReceiverNode = file.FlatFirstChild(idx)
		u.ReceiverText = strings.TrimSpace(file.FlatNodeText(u.ReceiverNode))
		upper := strings.ToUpper(name[:1]) + name[1:]
		u.Names = []string{"get" + upper}
		if strings.HasPrefix(name, "is") && len(name) > 2 && name[2] >= 'A' && name[2] <= 'Z' {
			u.Names = append(u.Names, name)
		}
		return u, true
	case "callable_reference":
		var recv uint32
		var name string
		for c := file.FlatFirstChild(idx); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "type_identifier", "user_type":
				if name == "" {
					recv = c
				}
			case "simple_identifier":
				name = file.FlatNodeText(c)
			}
		}
		if name == "" || recv == 0 {
			return u, false
		}
		u.Reference, u.Args = true, -1
		u.ReceiverNode, u.ReceiverText = recv, strings.TrimSpace(file.FlatNodeText(recv))
		// `tracker::supportedPostures` references a Kotlin property through its getter.
		u.Names = []string{name, "get" + strings.ToUpper(name[:1]) + name[1:]}
		return u, true
	}
	return u, false
}

// lintAPIReceiverIs reports whether the use's receiver is the class cls: its name for a static member, otherwise an
// instance proven by a resolved call target, the receiver's declared type, a constructor call or a `getInstance` /
// `getOrCreate` factory of the class.
func lintAPIReceiverIs(ctx *api.Context, u lintAPIUse, cls string, static bool) bool {
	file := ctx.File
	if u.Ctor {
		return lintTypeRefMatches(file, u.CtorType, cls)
	}
	if u.ReceiverNode == 0 {
		return false
	}
	text := strings.TrimSuffix(strings.TrimSpace(u.ReceiverText), "!!")
	if static {
		return lintTypeRefMatches(file, text, cls)
	}
	if u.Reference {
		// `tracker::f` names an instance; `Tracker::f` the class, whose instance the reference takes.
		if lintTypeRefMatches(file, text, cls) {
			return true
		}
		return lintIdentOnly(text) && lintTypeRefMatches(file, lintDeclaredTypeText(file, u.Node, text), cls)
	}
	if lintTypeRefMatches(file, text, cls) && !lintIdentOnly(text) {
		// A qualified class name is a static access, not an instance.
		return false
	}
	if recv := trimSkipParens(file, u.ReceiverNode); file.FlatType(recv) == "call_expression" || file.FlatType(recv) == "method_invocation" {
		if inner, ok := lintCallAt(file, recv); ok && (inner.Name == "getInstance" || inner.Name == "getOrCreate") &&
			lintTypeRefMatches(file, strings.TrimSpace(inner.ReceiverText), cls) {
			return true
		}
		if lintBuilderChainOf(ctx, recv, cls, 0) {
			return true
		}
	}
	if u.IsCall {
		return lintReceiverIsType(ctx, u.Call, cls)
	}
	call := lintCall{File: file, Idx: u.Node, ReceiverNode: u.ReceiverNode, ReceiverText: u.ReceiverText}
	return lintTypeRefMatches(file, lintReceiverTypeText(file, call), cls)
}

// lintBuilderChainOf reports a builder setter call, `B().setX(1)`, on an instance of the Builder class cls: the
// setter returns the builder.
func lintBuilderChainOf(ctx *api.Context, call uint32, cls string, depth int) bool {
	if depth > 8 || !strings.HasSuffix(cls, "Builder") {
		return false
	}
	u, ok := lintAPIUseAt(ctx.File, call)
	if !ok || u.Ctor || !strings.HasPrefix(u.Names[0], "set") {
		return false
	}
	return lintAPIReceiverIs(ctx, u, cls, false)
}

// lintAPIUseNameNode is where a use is reported: the member name of a Kotlin property read, otherwise the whole
// expression.
func lintAPIUseNameNode(file *scanner.File, u lintAPIUse) uint32 {
	if u.Property {
		if suffix, ok := file.FlatFindChild(u.Node, "navigation_suffix"); ok {
			if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
				return id
			}
		}
	}
	return u.Node
}

// ---------------------------------------------------------------------------
// RequiresFeature
// ---------------------------------------------------------------------------

// featureAPI is an API that needs a feature check: a library entry or a same-file declaration.
type featureAPI struct {
	Feature, Enforcement string
}

func (r *RequiresFeatureRule) check(ctx *api.Context) {
	file := ctx.File
	u, ok := lintAPIUseAt(file, ctx.Idx)
	if !ok || u.Reference {
		return
	}
	api, method, ok := requiresFeatureTarget(ctx, u)
	if !ok {
		return
	}
	checker := newFeatureChecker(api.Feature, api.Enforcement)
	if checker.within(file, ctx.Idx, nil, 0) || checker.precededByCheck(file, ctx.Idx) {
		return
	}
	ctx.Emit(lintFindingAtNode(ctx, ctx.Idx, "", fmt.Sprintf(
		"`%s` should only be called if the feature `%s` is present; to check call `%s`", method, api.Feature, api.Enforcement)))
}

// requiresFeatureTarget returns the @RequiresFeature API the use calls and its method name.
func requiresFeatureTarget(ctx *api.Context, u lintAPIUse) (featureAPI, string, bool) {
	file := ctx.File
	if decl, ok := requiresFeatureSameFile(file, u); ok {
		return decl, u.Names[0], true
	}
	if !librarymodel.EnsureFacts(ctx.LibraryFacts).Profile.HasAnyDependency(lintWebkitCoordinates...) {
		return featureAPI{}, "", false
	}
	for _, name := range u.Names {
		key := name
		if u.Ctor {
			key = "<init>"
		}
		for _, e := range lintRequiresFeatureAPIs[key] {
			if e.Params == u.Args && lintAPIReceiverIs(ctx, u, e.Class, e.Static) {
				return featureAPI{e.Feature, e.Enforcement}, name, true
			}
		}
		if u.Ctor {
			continue
		}
		// An annotated class annotates each of its methods.
		for _, e := range lintRequiresFeatureAPIs["*"] {
			if lintAPIReceiverIs(ctx, u, e.Class, false) || lintAPIReceiverIs(ctx, u, e.Class, true) {
				return featureAPI{e.Feature, e.Enforcement}, name, true
			}
		}
	}
	return featureAPI{}, "", false
}

// requiresFeatureSameFile returns the @RequiresFeature annotation of a function declared in this file that the call
// runs: one of that name and arity in a class whose instance the receiver is, or, unqualified, in the class holding
// the call.
func requiresFeatureSameFile(file *scanner.File, u lintAPIUse) (featureAPI, bool) {
	if !u.IsCall || u.Ctor {
		return featureAPI{}, false
	}
	for _, d := range requiresFeatureDeclsOf(file)[u.Names[0]] {
		if d.params != u.Args {
			continue
		}
		if u.ReceiverNode == 0 {
			if recyclerEnclosingClass(file, u.Node) != d.class {
				continue
			}
		} else if call := (lintCall{File: file, Idx: u.Node, ReceiverNode: u.ReceiverNode, ReceiverText: u.ReceiverText}); lintReceiverTypeText(file, call) != d.className {
			continue
		}
		return d.api, true
	}
	return featureAPI{}, false
}

// requiresFeatureDecl is a method of the file annotated @RequiresFeature.
type requiresFeatureDecl struct {
	params    int
	class     uint32
	className string
	api       featureAPI
}

const slotRequiresFeatureDecls = "requiresFeatureDecls"

// requiresFeatureDeclsOf indexes the file's @RequiresFeature methods by name.
func requiresFeatureDeclsOf(file *scanner.File) map[string][]requiresFeatureDecl {
	return filefacts.FileFact(fileFactsCache(), file, slotRequiresFeatureDecls, func() map[string][]requiresFeatureDecl {
		out := map[string][]requiresFeatureDecl{}
		if !fileFactsCache().Mentions(file, "RequiresFeature") {
			return out
		}
		for _, kind := range []string{"function_declaration", "method_declaration"} {
			file.FlatWalkNodes(0, kind, func(fn uint32) {
				ann, has := annotationNamed(file, fn, requiresFeatureFQN)
				cls := recyclerEnclosingClass(file, fn)
				if !has || cls == 0 {
					return
				}
				name, okName := lintAnnotationStringArg(file, ann, "name", 0)
				enforcement, okEnf := lintAnnotationStringArg(file, ann, "enforcement", 1)
				if !okName || !okEnf {
					return
				}
				method := recyclerName(file, fn)
				out[method] = append(out[method], requiresFeatureDecl{params: len(recyclerParams(file, fn)), class: cls,
					className: file.FlatNodeText(lintClassNameNode(file, cls)), api: featureAPI{name, enforcement}})
			})
		}
		return out
	})
}

// lintAnnotationStringArg evaluates the annotation argument called name, or the one at position pos when no
// argument is named.
func lintAnnotationStringArg(file *scanner.File, ann uint32, name string, pos int) (string, bool) {
	if v := lintAnnotationArg(file, ann, name, pos); v != 0 {
		return lintEvalString(file, v)
	}
	return "", false
}

// lintAnnotationArg returns the value of the annotation argument called name, or of the one at position pos when it
// is positional; 0 when there is none.
func lintAnnotationArg(file *scanner.File, ann uint32, name string, pos int) uint32 {
	for i, arg := range lintAnnotationArgs(file, ann) {
		if arg.label == name || (arg.label == "" && i == pos) {
			return arg.value
		}
	}
	return 0
}

// lintAnnArg is one annotation argument: its label ("" when positional) and value expression.
type lintAnnArg struct {
	label string
	value uint32
}

// lintAnnotationArgs lists a Kotlin or Java annotation's arguments in source order.
func lintAnnotationArgs(file *scanner.File, ann uint32) []lintAnnArg {
	var out []lintAnnArg
	file.FlatWalkAllNodes(ann, func(n uint32) {
		switch file.FlatType(n) {
		case "value_argument":
			if p, ok := file.FlatParent(n); !ok || file.FlatType(p) != "value_arguments" {
				return
			}
			out = append(out, lintAnnArg{flatValueArgumentLabel(file, n), flatValueArgumentExpression(file, n)})
		case "annotation_argument_list":
			for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
				switch {
				case file.FlatType(c) == "element_value_pair":
					key, _ := file.FlatFindChild(c, "identifier")
					out = append(out, lintAnnArg{file.FlatNodeText(key), file.FlatNamedChild(c, file.FlatNamedChildCount(c)-1)})
				case file.FlatIsNamed(c) && file.FlatType(c) != "line_comment" && file.FlatType(c) != "block_comment":
					out = append(out, lintAnnArg{"", c})
				}
			}
		}
	})
	return out
}

// featureChecker ports Lint's EnforcementChecker: whether code runs only after a check of the feature with the
// enforcement method, which the annotation names as Javadoc `pkg.Class#method(params)` text.
type featureChecker struct {
	feature, class, method string
}

func newFeatureChecker(feature, enforcement string) featureChecker {
	c := featureChecker{feature: feature}
	argBegin := strings.IndexByte(enforcement, '(')
	if argBegin < 0 {
		argBegin = len(enforcement)
	}
	classEnd := strings.IndexByte(enforcement, '#')
	if classEnd < 0 {
		classEnd = strings.LastIndexByte(enforcement[:argBegin], '.')
	}
	if classEnd >= 0 {
		c.class, c.method = enforcement[:classEnd], enforcement[classEnd+1:argBegin]
	} else {
		c.method = enforcement[:argBegin]
	}
	return c
}

// featureLookup maps the parameters of a check helper to the feature names its caller passes, as Lint's NameLookup.
type featureLookup map[string]string

// tri is Lint's Boolean?: true, false or not known.
type tri int

const (
	triUnknown tri = iota
	triTrue
	triFalse
)

func triOf(b bool) tri {
	if b {
		return triTrue
	}
	return triFalse
}

// within ports isWithinNameCheckConditional: an enclosing if, `&&`/`||`, when entry or ternary whose condition
// checks the feature for the branch idx is in, or a lambda passed to a same-file function that runs it inside such a
// check. The walk stops at a named function or the file.
func (c featureChecker) within(file *scanner.File, idx uint32, lookup featureLookup, depth int) bool {
	if depth > 3 {
		return false
	}
	var lambda uint32
	for prev := idx; ; {
		cur, ok := file.FlatParent(prev)
		if !ok {
			return false
		}
		switch file.FlatType(cur) {
		case "lambda_literal", "lambda_expression":
			lambda = cur
		case "call_expression", "method_invocation":
			// A function declared elsewhere (unknown) may run the lambda inside a check; Lint would know.
			if lambda != 0 && lintLambdaArgumentOf(file, cur, lambda) && c.lambdaCallee(file, cur, lambda, depth) != triFalse {
				return true
			}
			lambda = 0
		case "function_declaration", "method_declaration", "constructor_declaration", "source_file", "program":
			return false
		case "class_body":
			if !sdkAnonymousScope(file, cur) {
				return false
			}
		default:
			if c.guards(file, cur, prev, lookup, depth) {
				return true
			}
		}
		prev = cur
	}
}

// guards reports whether the conditional cur checks the feature for its part prev: an if, ternary or when entry
// whose condition holds there, or an `&&` / `||` operand.
func (c featureChecker) guards(file *scanner.File, cur, prev uint32, lookup featureLookup, depth int) bool {
	switch file.FlatType(cur) {
	case "if_expression", "if_statement", "ternary_expression":
		cond, then, els := sdkIfParts(file, cur)
		if file.FlatType(cur) == "ternary_expression" {
			if parts := sdkNamedParts(file, cur); len(parts) == 3 {
				cond, then, els = trimSkipParens(file, parts[0]), parts[1], parts[2]
			}
		}
		return cond != 0 && prev != cond && (prev == then || prev == els) && c.cond(file, cond, prev == then, lookup, depth) == triTrue
	case "conjunction_expression", "disjunction_expression":
		return c.joined(file, cur, prev, depth)
	case "binary_expression":
		op, _, _, ok := versionCheckComparison(file, cur)
		return ok && (op == "&&" || op == "||") && c.joined(file, cur, prev, depth)
	case "when_entry":
		if file.FlatType(prev) != "control_structure_body" {
			return false
		}
		for e := file.FlatFirstChild(cur); e != 0; e = file.FlatNextSib(e) {
			if file.FlatType(e) == "when_condition" && c.cond(file, file.FlatNamedChild(e, 0), true, lookup, depth) == triTrue {
				return true
			}
		}
	}
	return false
}

// joined ports isAndedWithConditional / isOredWithConditional for the `&&` or `||` holding prev as an operand.
func (c featureChecker) joined(file *scanner.File, bin, prev uint32, depth int) bool {
	parts := sdkNamedParts(file, bin)
	if len(parts) != 2 {
		return false
	}
	op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
	if op != "&&" && op != "||" {
		return false
	}
	and := op == "&&"
	if trimSkipParens(file, parts[0]) == trimSkipParens(file, prev) || parts[0] == prev {
		return false
	}
	if ok := c.cond(file, parts[0], and, nil, depth); ok != triUnknown {
		return ok == triTrue
	}
	return c.cond(file, parts[1], and, nil, depth) == triTrue
}

// cond ports isNameCheckConditional: whether the condition checks the feature when it is `and` (true for the then
// branch, false for else).
func (c featureChecker) cond(file *scanner.File, n uint32, and bool, lookup featureLookup, depth int) tri {
	n = trimSkipParens(file, n)
	if n == 0 || depth > 4 {
		return triUnknown
	}
	switch t := file.FlatType(n); t {
	case "conjunction_expression", "disjunction_expression", "binary_expression":
		parts := sdkNamedParts(file, n)
		if len(parts) != 2 {
			return triUnknown
		}
		op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
		if (op == "&&" && and) || (op == "||" && !and) {
			if ok := c.cond(file, parts[0], and, nil, depth+1); ok != triUnknown {
				if ok == triTrue {
					return triTrue
				}
			} else if c.cond(file, parts[1], and, nil, depth+1) == triTrue {
				return triTrue
			}
		}
		return triUnknown
	case "call_expression", "method_invocation":
		return c.checkCall(file, n, and, lookup, depth)
	case "prefix_expression", "unary_expression":
		if op := file.FlatFirstChild(n); op != 0 && file.FlatNodeText(op) == "!" {
			return c.cond(file, file.FlatNamedChild(n, 0), !and, nil, depth+1)
		}
	}
	return triUnknown
}

// checkCall ports isValidFeatureCheckCall: a call of the enforcement method with the feature's name, or of a same-file
// helper whose single expression is such a check (passing the name through its parameter, as Lint's NameLookup).
func (c featureChecker) checkCall(file *scanner.File, n uint32, and bool, lookup featureLookup, depth int) tri {
	call, ok := lintCallAt(file, n)
	if !ok {
		return triUnknown
	}
	if call.Name == c.method && and {
		if c.class != "" && call.ReceiverNode != 0 {
			if owner := c.receiverOwner(file, call); owner != "" && !strings.Contains(owner, c.class) {
				return triFalse
			}
		}
		for _, arg := range call.Args {
			if !lintMaybeString(file, arg) {
				continue
			}
			if v, ok := lintFeatureName(file, arg, 0); ok {
				return triOf(v == c.feature)
			}
			if lookup != nil {
				if v, ok := lookup[strings.TrimSpace(file.FlatNodeText(arg))]; ok {
					return triOf(v == c.feature)
				}
			}
			// A parameter, field or call can hold the feature's name where krit cannot see it, so such a check counts and
			// being unsure reports nothing. Anything else krit cannot evaluate (a reassigned var) names another feature.
			return triOf(featureArgOpaque(file, arg, 0))
		}
		return triFalse
	}
	if call.ReceiverNode != 0 && strings.TrimSpace(call.ReceiverText) != "this" {
		return triUnknown
	}
	fn := lintSameFileFunction(file, call.Name, len(call.Args), n)
	if fn == 0 {
		return triUnknown
	}
	expr := trimSkipParens(file, sdkSingleExpressionBody(file, fn))
	if expr == 0 {
		return triUnknown
	}
	switch len(call.Args) {
	case 0:
		switch file.FlatType(expr) {
		case "conjunction_expression", "disjunction_expression", "binary_expression", "call_expression", "method_invocation", "navigation_expression":
			return c.cond(file, expr, and, nil, depth+1)
		}
	case 1:
		params := recyclerParams(file, fn)
		inner := featureLookup{}
		if v, ok := lintFeatureName(file, call.Args[0], 0); ok && len(params) == 1 {
			inner[recyclerName(file, params[0])] = v
		}
		return c.cond(file, expr, and, inner, depth+1)
	}
	return triUnknown
}

// receiverOwner returns the qualified class the check's receiver names, or the declared type of the instance it reads,
// or "" when neither is known.
func (c featureChecker) receiverOwner(file *scanner.File, call lintCall) string {
	if owner := lintResolvedClassName(file, call.ReceiverText); owner != "" {
		return owner
	}
	text := strings.TrimSpace(call.ReceiverText)
	if !lintIdentOnly(text) {
		return ""
	}
	if typ := lintDeclaredTypeText(file, call.Idx, text); typ != "" {
		return lintResolvedClassName(file, typ)
	}
	return ""
}

// lambdaCallee follows a lambda passed to a call: into a same-file function that invokes the parameter it binds
// inside a check (true or false), through a Kotlin standard-library function that just runs it (false), or unknown.
func (c featureChecker) lambdaCallee(file *scanner.File, call, lambda uint32, depth int) tri {
	view, ok := lintCallAt(file, call)
	if !ok {
		return triUnknown
	}
	if view.ReceiverNode == 0 || file.Language == scanner.LangKotlin {
		if fn := lintSameFileFunction(file, view.Name, -1, call); fn != 0 {
			params := recyclerParams(file, fn)
			if len(params) == 0 {
				return triFalse
			}
			// The lambda binds the last parameter when it trails the call, its labeled or positional one otherwise.
			param := params[len(params)-1]
			for i, arg := range view.Args {
				if arg == lambda {
					if view.Labels[i] != "" {
						for _, p := range params {
							if recyclerName(file, p) == view.Labels[i] {
								param = p
							}
						}
					} else if i < len(params) {
						param = params[i]
					}
				}
			}
			name := recyclerName(file, param)
			var invocation uint32
			file.FlatWalkAllNodes(fn, func(n uint32) {
				if t := file.FlatType(n); (t == "call_expression" || t == "method_invocation") && lintCalleeName(file, n) == name {
					invocation = n
				}
			})
			if invocation == 0 {
				return triFalse
			}
			lookup := featureLookup{}
			for i, p := range params {
				if i < len(view.Args) {
					if v, ok := lintFeatureName(file, view.Args[i], 0); ok {
						lookup[recyclerName(file, p)] = v
					}
				}
			}
			return triOf(c.within(file, invocation, lookup, depth+1))
		}
	}
	if lintStdlibLambdaRunner[view.Name] {
		return triFalse
	}
	return triUnknown
}

// lintStdlibLambdaRunner names Kotlin standard-library and coroutine functions that run (or store) a lambda without
// checking anything, so a feature check around the call is what guards the lambda's body.
var lintStdlibLambdaRunner = map[string]bool{
	"run": true, "let": true, "apply": true, "also": true, "with": true, "takeIf": true, "takeUnless": true,
	"repeat": true, "forEach": true, "forEachIndexed": true, "map": true, "mapNotNull": true, "filter": true,
	"onEach": true, "use": true, "synchronized": true, "launch": true, "async": true, "lazy": true, "post": true,
	"runOnUiThread": true, "execute": true, "submit": true, "setOnClickListener": true,
}

// lintLambdaArgumentOf reports whether lambda is an argument of the call: trailing, or inside its parentheses.
func lintLambdaArgumentOf(file *scanner.File, call, lambda uint32) bool {
	for p, ok := file.FlatParent(lambda); ok && p != call; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "annotated_lambda", "call_suffix", "value_argument", "value_arguments", "argument_list":
		default:
			return false
		}
	}
	return true
}

// precededByCheck ports isPrecededByFeatureCheck, narrowed to statements that run first: an `if` that is an earlier
// statement of a block enclosing idx, whose failing feature check returns at once (`if (!check) return`, or
// `if (check) … else return`). The walk goes out through lambdas, which run after such a return, and stops at a
// function or class. An if inside an earlier statement's lambda or local function, whose return leaves only that
// lambda or function, does not count; Lint counts it.
func (c featureChecker) precededByCheck(file *scanner.File, idx uint32) bool {
	for child := idx; ; {
		block, ok := file.FlatParent(child)
		if !ok {
			return false
		}
		switch file.FlatType(block) {
		case "function_declaration", "method_declaration", "constructor_declaration", "anonymous_function", "class_body",
			"source_file", "program":
			return false
		case "statements", "block":
			for s := file.FlatFirstChild(block); s != 0 && s != child; s = file.FlatNextSib(s) {
				if c.exitsUnlessChecked(file, s) {
					return true
				}
			}
		}
		child = block
	}
}

// exitsUnlessChecked reports an if statement whose branch for a failing feature check is an unconditional return.
func (c featureChecker) exitsUnlessChecked(file *scanner.File, stmt uint32) bool {
	if t := file.FlatType(stmt); t == "expression_statement" {
		stmt = file.FlatNamedChild(stmt, 0)
	}
	switch file.FlatType(stmt) {
	case "if_expression", "if_statement":
	default:
		return false
	}
	cond, then, els := sdkIfParts(file, stmt)
	return (then != 0 && c.cond(file, cond, false, nil, 0) == triTrue && lintUnconditionalReturn(file, then)) ||
		(els != 0 && c.cond(file, cond, true, nil, 0) == triTrue && lintUnconditionalReturn(file, els))
}

// lintUnconditionalReturn reports a branch that is a return, or a block holding only one.
func lintUnconditionalReturn(file *scanner.File, branch uint32) bool {
	n := branch
	for i := 0; i < 3 && n != 0; i++ {
		switch file.FlatType(n) {
		case "return_statement":
			return true
		case "jump_expression":
			return strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(n)), "return")
		case "control_structure_body", "block", "statements":
			parts := sdkNamedParts(file, n)
			if len(parts) != 1 {
				return false
			}
			n = parts[0]
		default:
			return false
		}
	}
	return false
}

// lintMaybeString reports an argument that can be the check's String parameter: one whose type is String or unknown,
// as Lint's `expressionType == null || String`. A local or parameter declared with another type is not.
func lintMaybeString(file *scanner.File, arg uint32) bool {
	switch file.FlatType(arg) {
	case "simple_identifier", "identifier":
		typ := lintDeclaredTypeText(file, arg, file.FlatNodeText(arg))
		return typ == "" || typ == "String" || typ == "java.lang.String" || typ == "kotlin.String"
	case "this_expression", "this", "integer_literal", "decimal_integer_literal", "boolean_literal", "true", "false":
		return false
	}
	return true
}

// featureConstantTables are the classes whose feature-name constants krit knows, by their values.
var featureConstantTables = map[string]map[string]string{
	webViewFeatureFQN: lintWebViewFeatureValues,
	packageManagerFQN: lintPackageManagerFeatures,
}

// lintFeatureName evaluates a feature name: a string constant, an androidx.webkit.WebViewFeature constant (whose
// value can differ from its name) or android.content.pm.PackageManager FEATURE_ constant written qualified or
// imported, singly or on demand, or a local val holding one.
func lintFeatureName(file *scanner.File, arg uint32, depth int) (string, bool) {
	arg = trimSkipParens(file, arg)
	if arg == 0 || depth > 3 {
		return "", false
	}
	text := strings.Join(strings.Fields(file.FlatNodeText(arg)), "")
	if i := strings.LastIndexByte(text, '.'); i > 0 {
		for owner, values := range featureConstantTables {
			if lintTypeRefMatches(file, text[:i], owner) {
				v, ok := values[text[i+1:]]
				return v, ok
			}
		}
	}
	if lintIdentOnly(text) {
		if init := lintInitializerOf(file, arg, text, false); init != 0 && init != arg {
			return lintFeatureName(file, init, depth+1)
		}
		imports := lintImportsOf(file)
		for owner, values := range featureConstantTables {
			if full, ok := imports.bySimple[text]; ok {
				if full == owner+"."+text {
					v, ok := values[text]
					return v, ok
				}
			} else if v, known := values[text]; known && slices.Contains(imports.stars, owner) {
				return v, true
			}
		}
	}
	return lintEvalString(file, arg)
}

// featureArgOpaque reports a feature-name argument whose value krit cannot see from source: a call, a parameter, a
// field or property (written bare, or qualified on a class other than WebViewFeature or PackageManager, whose
// constants krit knows), or a local val holding one.
func featureArgOpaque(file *scanner.File, arg uint32, depth int) bool {
	arg = trimSkipParens(file, arg)
	if arg == 0 || depth > 3 {
		return false
	}
	switch file.FlatType(arg) {
	case "call_expression", "method_invocation":
		return true
	case "navigation_expression", "field_access":
		recv := strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(arg)))
		return !lintTypeRefMatches(file, recv, webViewFeatureFQN) && !lintTypeRefMatches(file, recv, packageManagerFQN)
	case "simple_identifier", "identifier":
	default:
		return false
	}
	name := file.FlatNodeText(arg)
	fn, hasFn := flatEnclosingCallable(file, arg)
	if binder := lintNameBinderAt(file, arg, name); binder != 0 {
		// A function or lambda parameter, or a loop variable.
		return true
	}
	if hasFn {
		var local uint32
		mutable := false
		record := func(decl uint32, isVar bool) {
			if file.FlatEndByte(decl) <= file.FlatStartByte(arg) && (local == 0 || file.FlatStartByte(decl) > file.FlatStartByte(local)) {
				local, mutable = decl, isVar
			}
		}
		file.FlatWalkNodes(fn, "property_declaration", func(decl uint32) {
			if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok && lintDeclaredName(file, vd) == name {
				kind, _ := file.FlatFindChild(decl, "binding_pattern_kind")
				record(decl, strings.TrimSpace(file.FlatNodeText(kind)) == "var")
			}
		})
		file.FlatWalkNodes(fn, "variable_declarator", func(decl uint32) {
			if id, ok := file.FlatFindChild(decl, "identifier"); ok && file.FlatNodeText(id) == name {
				if p, ok := file.FlatParent(decl); ok && file.FlatType(p) == "local_variable_declaration" {
					record(decl, lintNameReassigned(file, fn, name))
				}
			}
		})
		if local != 0 {
			return !mutable && featureArgOpaque(file, lintInitializerAfterEquals(file, local), depth+1)
		}
	}
	// A member of the file or one declared elsewhere: a field.
	return true
}

// lintResolvedClassName returns the qualified class a receiver text names through an import or the file's own
// classes, or "" when it is not a known class.
func lintResolvedClassName(file *scanner.File, text string) string {
	text = strings.TrimSpace(text)
	head, rest, _ := strings.Cut(text, ".")
	if full, ok := lintImportsOf(file).bySimple[head]; ok {
		if rest != "" {
			return full + "." + rest
		}
		return full
	}
	if lintSameFileClassOrObject(file, head) != 0 {
		if pkg := filePackageName(file); pkg != "" {
			return pkg + "." + text
		}
		return text
	}
	if strings.Count(text, ".") >= 2 {
		return text
	}
	return ""
}

// lintSameFileFunction returns the function of the file with that name (and arity, unless -1) that a call at use
// runs, as sdkSameFileCheckFunction does for parameterless ones.
func lintSameFileFunction(file *scanner.File, name string, arity int, use uint32) uint32 {
	return lintPickSameFileFunction(file, lintFunctionsByName(file)[name], arity, use)
}

// lintFunctionsByName indexes the file's function and method declarations by name, each list in tree order (Kotlin
// functions before Java methods), so a lookup costs the candidates of one name rather than a walk of the whole file.
func lintFunctionsByName(file *scanner.File) map[string][]uint32 {
	return filefacts.FileFact(fileFactsCache(), file, slotLintFunctionsByName, func() map[string][]uint32 {
		out := map[string][]uint32{}
		for _, kind := range []string{"function_declaration", "method_declaration"} {
			file.FlatWalkNodes(0, kind, func(fn uint32) {
				name := recyclerName(file, fn)
				out[name] = append(out[name], fn)
			})
		}
		return out
	})
}

// lintPickSameFileFunction chooses, among the functions named for a call at use, the one of that arity (unless -1) in
// the innermost scope enclosing use; 0 when two in one scope match.
func lintPickSameFileFunction(file *scanner.File, candidates []uint32, arity int, use uint32) uint32 {
	var found, foundScope uint32
	ambiguous := false
	for _, fn := range candidates {
		if arity >= 0 && len(recyclerParams(file, fn)) != arity {
			continue
		}
		scope, ok := file.FlatParent(fn)
		if !ok {
			continue
		}
		inScope := file.FlatStartByte(use) >= file.FlatStartByte(scope) && file.FlatEndByte(use) <= file.FlatEndByte(scope)
		switch {
		case found == 0:
			found, foundScope = fn, scope
		case inScope && file.FlatStartByte(scope) > file.FlatStartByte(foundScope):
			found, foundScope, ambiguous = fn, scope, false
		case scope == foundScope:
			ambiguous = true
		}
	}
	if ambiguous {
		return 0
	}
	return found
}

// ---------------------------------------------------------------------------
// RequiresWindowSdk
// ---------------------------------------------------------------------------

func (r *RequiresWindowSdkRule) check(ctx *api.Context) {
	file := ctx.File
	u, ok := lintAPIUseAt(file, ctx.Idx)
	if !ok {
		return
	}
	entry, name, ok := requiresWindowSdkTarget(ctx, u)
	if !ok || !librarymodel.EnsureFacts(ctx.LibraryFacts).Profile.HasAnyDependency(lintWindowCoordinates...) {
		return
	}
	current, found := windowCurrentLevel(file, ctx.Idx)
	if found && current.atLeast(entry.Version) {
		return
	}
	currentDesc := ""
	if found {
		lowest, ok := current.minLevel()
		if !ok {
			// Lint prints the lowest level of an upper bound, which krit does not model.
			return
		}
		currentDesc = fmt.Sprintf(" (current is %d)", lowest)
	}
	kind := "Call"
	if u.Property {
		kind = "Field"
	}
	at := lintAPIUseNameNode(file, u)
	ctx.Emit(lintFindingAtNode(ctx, at, "", fmt.Sprintf("%s requires window SDK extension level %d%s: `%s#%s`",
		kind, entry.Version, currentDesc, entry.Class, name)))
}

// requiresWindowSdkTarget returns the @RequiresWindowSdkExtension API the use reaches and its Java member name. A
// constructor is annotated directly or through its class.
func requiresWindowSdkTarget(ctx *api.Context, u lintAPIUse) (lintWindowSdkAPI, string, bool) {
	for _, name := range u.Names {
		key := name
		if u.Ctor {
			key = "<init>"
		}
		for _, e := range lintWindowSdkAPIs[key] {
			if (u.Args < 0 || e.Params == u.Args) && lintAPIReceiverIs(ctx, u, e.Class, e.Static) {
				return e, name, true
			}
		}
		if u.Ctor {
			for _, e := range lintWindowSdkAPIs["*"] {
				if lintAPIReceiverIs(ctx, u, e.Class, false) {
					return e, name, true
				}
			}
		}
	}
	return lintWindowSdkAPI{}, "", false
}

// windowConstraint is the extension level a check proves: at least n, at most n, exactly n or anything but n.
type windowConstraint struct {
	op string // ">=", "<=", "==", "!="
	n  int
}

func (c windowConstraint) not() windowConstraint {
	switch c.op {
	case ">=":
		return windowConstraint{"<=", c.n - 1}
	case "<=":
		return windowConstraint{">=", c.n + 1}
	case "==":
		return windowConstraint{"!=", c.n}
	}
	return windowConstraint{"==", c.n}
}

func (c windowConstraint) atLeast(v int) bool {
	return (c.op == ">=" || c.op == "==") && c.n >= v
}

func (c windowConstraint) minLevel() (int, bool) {
	if c.op == ">=" || c.op == "==" {
		return c.n, true
	}
	return 0, false
}

// windowCurrentLevel ports WindowExtensionsDetector.currentLevel: walking out from idx, the first enclosing
// @RequiresWindowSdkExtension declaration, if branch under an extension-version comparison, or `&&` / `||` holding
// one decides the level. Lint reads Java's getExtensionVersion() call; krit also reads Kotlin's extensionVersion
// property, which Lint 32.4.1 does not resolve.
func windowCurrentLevel(file *scanner.File, idx uint32) (windowConstraint, bool) {
	for prev := idx; ; {
		cur, ok := file.FlatParent(prev)
		if !ok {
			return windowConstraint{}, false
		}
		switch file.FlatType(cur) {
		case "function_declaration", "method_declaration", "constructor_declaration", "class_declaration",
			"object_declaration", "property_declaration", "field_declaration", "interface_declaration":
			if ann, ok := annotationNamed(file, cur, requiresWindowSdkFQN); ok {
				if v, ok := lintEvalInt(file, lintAnnotationArg(file, ann, "version", 0), nil); ok {
					return windowConstraint{">=", int(v)}, true
				}
			}
		case "if_expression", "if_statement", "ternary_expression":
			cond, then, els := sdkIfParts(file, cur)
			if file.FlatType(cur) == "ternary_expression" {
				if parts := sdkNamedParts(file, cur); len(parts) == 3 {
					cond, then, els = trimSkipParens(file, parts[0]), parts[1], parts[2]
				}
			}
			if cond != 0 && prev != cond && (prev == then || prev == els) {
				if c, ok := windowComparison(file, cond); ok {
					if prev == then {
						return c, true
					}
					return c.not(), true
				}
			}
		case "conjunction_expression", "disjunction_expression", "binary_expression":
			parts := sdkNamedParts(file, cur)
			if len(parts) != 2 {
				break
			}
			op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
			// Lint looks at every operand, the one holding idx too.
			switch op {
			case "&&":
				for _, operand := range parts {
					if c, ok := windowComparison(file, operand); ok {
						return c, true
					}
				}
			case "||":
				for _, operand := range parts {
					if c, ok := windowComparison(file, operand); ok {
						return c.not(), true
					}
					if inner := trimSkipParens(file, operand); windowIsOr(file, inner) {
						for _, side := range sdkNamedParts(file, inner) {
							if c, ok := windowComparison(file, side); ok {
								return c.not(), true
							}
						}
					}
				}
			}
		case "source_file", "program":
			return windowConstraint{}, false
		}
		prev = cur
	}
}

func windowIsOr(file *scanner.File, n uint32) bool {
	parts := sdkNamedParts(file, n)
	return len(parts) == 2 && (file.FlatType(n) == "disjunction_expression" || (file.FlatType(n) == "binary_expression" &&
		strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])])) == "||"))
}

// windowComparison ports getWindowsExtensionConstraint: `version op N` or `N op version`, or the first such comparison
// of an `&&`.
func windowComparison(file *scanner.File, n uint32) (windowConstraint, bool) {
	n = trimSkipParens(file, n)
	parts := sdkNamedParts(file, n)
	if len(parts) != 2 {
		return windowConstraint{}, false
	}
	switch file.FlatType(n) {
	case "comparison_expression", "equality_expression", "binary_expression", "conjunction_expression":
	default:
		return windowConstraint{}, false
	}
	op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
	if op == "&&" {
		for _, operand := range parts {
			if c, ok := windowComparison(file, operand); ok {
				return c, true
			}
		}
		return windowConstraint{}, false
	}
	left, right := trimSkipParens(file, parts[0]), trimSkipParens(file, parts[1])
	if !windowIsVersionLookup(file, left, 0) {
		if !windowIsVersionLookup(file, right, 0) {
			return windowConstraint{}, false
		}
		// `N <= version` is `version >= N`.
		op = map[string]string{">": "<", ">=": "<=", "<": ">", "<=": ">=", "==": "==", "!=": "!=", "===": "===", "!==": "!=="}[op]
		right = left
	}
	v, ok := lintEvalInt(file, right, nil)
	if !ok {
		return windowConstraint{}, false
	}
	n2 := int(v)
	switch op {
	case ">=":
		return windowConstraint{">=", n2}, true
	case ">":
		return windowConstraint{">=", n2 + 1}, true
	case "<=":
		return windowConstraint{"<=", n2}, true
	case "<":
		return windowConstraint{"<=", n2 - 1}, true
	case "==", "===":
		return windowConstraint{"==", n2}, true
	case "!=", "!==":
		return windowConstraint{"!=", n2}, true
	}
	return windowConstraint{}, false
}

// windowIsVersionLookup ports isWindowsExtensionLookup: WindowSdkExtensions' getExtensionVersion() (Kotlin's
// extensionVersion property) on an instance of the class, or a variable initialized with one.
func windowIsVersionLookup(file *scanner.File, n uint32, depth int) bool {
	n = trimSkipParens(file, n)
	if n == 0 || depth > 3 {
		return false
	}
	var recv uint32
	switch file.FlatType(n) {
	case "method_invocation", "call_expression":
		call, ok := lintCallAt(file, n)
		if !ok || call.Name != "getExtensionVersion" || len(call.Args) != 0 {
			return false
		}
		recv = call.ReceiverNode
	case "navigation_expression":
		u, ok := lintAPIUseAt(file, n)
		if !ok || !u.Property || u.Names[0] != "getExtensionVersion" {
			return false
		}
		recv = u.ReceiverNode
	case "simple_identifier", "identifier":
		init := lintInitializerOf(file, n, file.FlatNodeText(n), true)
		return init != 0 && init != n && windowIsVersionLookup(file, init, depth+1)
	default:
		return false
	}
	if recv == 0 {
		return false
	}
	recv = trimSkipParens(file, recv)
	if file.FlatType(recv) == "call_expression" || file.FlatType(recv) == "method_invocation" {
		if inner, ok := lintCallAt(file, recv); ok && inner.Name == "getInstance" && len(inner.Args) == 0 {
			return lintTypeRefMatches(file, inner.ReceiverText, windowSdkExtensionsFQN)
		}
		return false
	}
	text := strings.TrimSpace(file.FlatNodeText(recv))
	if !lintIdentOnly(text) {
		return false
	}
	if typ := lintDeclaredTypeText(file, n, text); typ != "" {
		return lintTypeRefMatches(file, typ, windowSdkExtensionsFQN)
	}
	// `val ext = WindowSdkExtensions.getInstance()`, with no declared type.
	if init := trimSkipParens(file, lintInitializerOf(file, recv, text, false)); init != 0 && init != recv {
		if inner, ok := lintCallAt(file, init); ok && inner.Name == "getInstance" && len(inner.Args) == 0 {
			return lintTypeRefMatches(file, inner.ReceiverText, windowSdkExtensionsFQN)
		}
	}
	return false
}
