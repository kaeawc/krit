package rules

import (
	"slices"
	"strings"
	"unicode"

	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's SamDetector (ImplicitSamInstance), which checks Kotlin files only. Lint reports:
//
//   - a function-typed value (a lambda, or a variable holding one) passed for a functional-interface parameter of a
//     method that removes instances: the SAM conversion makes a new instance that matches nothing;
//   - a new functional-interface instance passed as the only argument of such a method;
//   - a callable reference passed for the Runnable parameter of a Handler, View, ViewTreeObserver or Drawable.Callback
//     removal method.
//
// The SDK's removal methods and interfaces come from lint_sam_tables_gen.go; removal methods and `fun interface`s
// declared in the same file count too. Lint also checks methods of Java sources in the project, which krit does not
// see from a Kotlin file.

// ImplicitSamInstanceRule mirrors Lint's ImplicitSamInstance.
type ImplicitSamInstanceRule struct {
	AndroidRule
}

// Confidence reports a medium-high base confidence: the removal method's receiver and the argument's function type are
// read from source.
func (r *ImplicitSamInstanceRule) Confidence() float64 { return api.ConfidenceMediumHigh }

// fileMentionsAny skips files without a removal method name, which every report needs.
func (r *ImplicitSamInstanceRule) fileMentionsAny() []string {
	return []string{"remove", "unregister", "stop"}
}

// samTarget is the removal method a call reaches and the functional-interface type of each SAM parameter.
type samTarget struct {
	class   string // declaring class, qualified for an SDK method
	sdk     bool
	samArgs map[int]string // parameter index → qualified (SDK) or simple (same-file) interface name
	params  []string       // the parameter names of a same-file method, for named arguments
}

func (r *ImplicitSamInstanceRule) check(ctx *api.Context) {
	switch ctx.File.FlatType(ctx.Idx) {
	case "callable_reference":
		r.checkReference(ctx)
	case "call_expression":
		r.checkRemoval(ctx)
	}
}

// checkRemoval ports checkRemoveMethod: function-typed arguments and new instances passed to a removal method.
func (r *ImplicitSamInstanceRule) checkRemoval(ctx *api.Context) {
	file := ctx.File
	if !samIsRemoveMethodName(lintCalleeName(file, ctx.Idx)) {
		return
	}
	if inner := file.FlatFirstChild(ctx.Idx); file.FlatType(inner) == "call_expression" {
		return
	}
	call, ok := lintCallAt(file, ctx.Idx)
	if !ok {
		return
	}
	args := samCallArgs(file, call)
	target, ok := samRemovalTarget(ctx, call, len(args))
	if !ok {
		return
	}
	for i, arg := range args {
		if file.FlatType(arg) == "callable_reference" {
			continue
		}
		sam, isSam := target.samArgs[samArgParam(call, len(args), i, target)]
		if !isSam {
			continue
		}
		simple := samPresentable(sam, target.sdk)
		switch {
		case samIsFunctionTyped(file, arg):
			ctx.Emit(lintFindingAtNode(ctx, arg, "", samConversionMessage(file, arg, simple, target.class)))
			return
		case len(args) == 1 && samIsNewInstance(file, arg, sam, target.sdk):
			ctx.Emit(lintFindingAtNode(ctx, arg, "", "This argument is a new instance so `"+call.Name+"` will not remove anything"))
			return
		}
	}
}

// samArgParam returns the parameter the argument at position i binds: a named argument's, a trailing lambda's (the
// last), otherwise the next positional one; -1 when unknown. SDK methods are Java, which Kotlin cannot call with named
// arguments.
func samArgParam(call lintCall, argc, i int, target samTarget) int {
	if i >= len(call.Args) {
		return argc - 1
	}
	if label := call.Labels[i]; label != "" {
		return slices.Index(target.params, label)
	}
	pos := 0
	for j := 0; j < i; j++ {
		if call.Labels[j] == "" {
			pos++
		}
	}
	return pos
}

// checkReference ports the callable-reference path of checkLambda: `::f` passed for the Runnable of a Handler, View,
// ViewTreeObserver or Drawable.Callback removal method.
func (r *ImplicitSamInstanceRule) checkReference(ctx *api.Context) {
	file := ctx.File
	callNode, index := samArgumentPosition(file, ctx.Idx)
	if callNode == 0 || !samIsRemoveMethodName(lintCalleeName(file, callNode)) {
		return
	}
	call, ok := lintCallAt(file, callNode)
	if !ok {
		return
	}
	target, ok := samRemovalTarget(ctx, call, len(samCallArgs(file, call)))
	if !ok || !target.sdk || target.samArgs[index] != "java.lang.Runnable" || !samRunnableOwner(target.class) {
		return
	}
	ctx.Emit(lintFindingAtNode(ctx, ctx.Idx, "", "Implicit new `Runnable` instance being passed to method which ends up "+
		"checking instance equality; this can lead to subtle bugs"))
}

// samRunnableOwner reports the classes whose Runnable methods SamDetector checks: Handler, and View, ViewTreeObserver
// and Drawable.Callback with their subclasses.
func samRunnableOwner(class string) bool {
	switch class {
	case "android.os.Handler", "android.view.ViewTreeObserver", "android.graphics.drawable.Drawable.Callback":
		return true
	}
	return viewClassExtendsView(class)
}

func viewClassExtendsView(class string) bool {
	for i := 0; class != "" && i < 32; i++ {
		if class == "android.view.View" {
			return true
		}
		class = lintViewSuperclass[class]
	}
	return false
}

// samCallArgs lists a call's arguments, a trailing lambda last.
func samCallArgs(file *scanner.File, call lintCall) []uint32 {
	args := append([]uint32(nil), call.Args...)
	if suffix, ok := file.FlatFindChild(call.Idx, "call_suffix"); ok {
		for c := file.FlatFirstChild(suffix); c != 0; c = file.FlatNextSib(c) {
			if file.FlatType(c) == "annotated_lambda" {
				args = append(args, c)
			}
		}
	}
	return args
}

// samArgumentPosition returns the call a callable reference is an argument of, and its position.
func samArgumentPosition(file *scanner.File, ref uint32) (uint32, int) {
	arg, ok := file.FlatParent(ref)
	if !ok || file.FlatType(arg) != "value_argument" || flatValueArgumentExpression(file, arg) != ref {
		return 0, 0
	}
	list, ok := file.FlatParent(arg)
	if !ok || file.FlatType(list) != "value_arguments" {
		return 0, 0
	}
	suffix, ok := file.FlatParent(list)
	if !ok || file.FlatType(suffix) != "call_suffix" {
		return 0, 0
	}
	call, ok := file.FlatParent(suffix)
	if !ok || file.FlatType(call) != "call_expression" {
		return 0, 0
	}
	index := 0
	for c := file.FlatFirstChild(list); c != 0 && c != arg; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "value_argument" {
			index++
		}
	}
	return call, index
}

// samRemovalTarget returns the removal method the call reaches with argc arguments: an SDK method whose class the
// receiver is (or, for a view, extends), or a method of a class declared in this file.
func samRemovalTarget(ctx *api.Context, call lintCall, argc int) (samTarget, bool) {
	file := ctx.File
	if entries := lintSamRemovals[call.Name]; len(entries) > 0 {
		if recv := samReceiverClass(ctx, call); recv != "" {
			t := samTarget{sdk: true, samArgs: map[int]string{}}
			for _, e := range entries {
				if e.Params == argc && samClassIs(recv, e.Class) {
					t.class = e.Class
					t.samArgs[e.Param] = e.Sam
				}
			}
			if t.class != "" {
				return t, true
			}
		}
	}
	return samSameFileTarget(file, call, argc)
}

// samClassIs reports whether recv is cls or, for a view, one of its subclasses.
func samClassIs(recv, cls string) bool {
	if recv == cls {
		return true
	}
	for i := 0; recv != "" && i < 32; i++ {
		recv = lintViewSuperclass[recv]
		if recv == cls {
			return true
		}
	}
	return false
}

// samReceiverGetters are Kotlin property reads on views whose SDK type is known.
var samReceiverGetters = map[string]string{"viewTreeObserver": "android.view.ViewTreeObserver", "handler": "android.os.Handler"}

// samReceiverClass returns the qualified SDK class of the call's receiver, or "".
func samReceiverClass(ctx *api.Context, call lintCall) string {
	file := ctx.File
	if call.ReceiverNode == 0 {
		// An unqualified call in a class extending an SDK view or Handler runs on that instance.
		if cls := recyclerEnclosingClass(file, call.Idx); cls != 0 && file.FlatType(cls) == "class_declaration" {
			for _, ref := range lintDirectSupertypeRefs(file, cls) {
				if super := samQualifiedType(file, ref.name); viewClassExtendsView(super) || super == "android.os.Handler" {
					return super
				}
			}
		}
		return ""
	}
	recv := trimSkipParens(file, call.ReceiverNode)
	if file.FlatType(recv) == "navigation_expression" {
		// `view.viewTreeObserver`
		if suffix, ok := file.FlatFindChild(recv, "navigation_suffix"); ok {
			if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
				if cls, known := samReceiverGetters[file.FlatNodeText(id)]; known {
					inner := lintCall{File: file, Idx: recv, ReceiverNode: file.FlatFirstChild(recv),
						ReceiverText: strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(recv)))}
					if owner := samQualifiedType(file, lintReceiverTypeText(file, inner)); viewClassExtendsView(owner) {
						return cls
					}
				}
			}
		}
		return ""
	}
	return samQualifiedType(file, lintReceiverTypeText(file, call))
}

// samQualifiedType resolves a written type to its qualified name through the file's imports.
func samQualifiedType(file *scanner.File, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	head, rest, _ := strings.Cut(text, ".")
	if full, ok := lintImportsOf(file).bySimple[head]; ok {
		if rest != "" {
			return full + "." + rest
		}
		return full
	}
	if strings.Contains(text, ".") {
		return text
	}
	// Kotlin imports java.lang by default, unless a class of the file takes the name.
	if lintSamInterfaces["java.lang."+text] != "" && lintSameFileClass(file, text) == 0 {
		return "java.lang." + text
	}
	return ""
}

// samSameFileTarget returns a removal method declared in a class of this file: the call's receiver is an instance of
// the class, the method takes a `fun interface` of the file (or an SDK interface) and, as Lint's isInstanceRemoval,
// its name ends with Listener or the class declares the paired add method.
func samSameFileTarget(file *scanner.File, call lintCall, argc int) (samTarget, bool) {
	var cls uint32
	clsName := ""
	if call.ReceiverNode == 0 {
		// An unqualified call inside the class that declares the method.
		if c := recyclerEnclosingClass(file, call.Idx); c != 0 && file.FlatType(c) == "class_declaration" {
			cls, clsName = c, file.FlatNodeText(lintClassNameNode(file, c))
		}
	} else if clsName = lintReceiverTypeText(file, call); clsName != "" {
		cls = lintSameFileClass(file, clsName)
	}
	if cls == 0 {
		return samTarget{}, false
	}
	body, ok := file.FlatFindChild(cls, "class_body")
	if !ok {
		return samTarget{}, false
	}
	paired := samPairedName(call.Name)
	hasPaired := false
	var candidates []uint32
	for m := file.FlatFirstChild(body); m != 0; m = file.FlatNextSib(m) {
		if file.FlatType(m) != "function_declaration" {
			continue
		}
		switch name := recyclerName(file, m); {
		case name == paired:
			hasPaired = true
		case name == call.Name && len(recyclerParams(file, m)) == argc:
			candidates = append(candidates, m)
		}
	}
	// Overloads of the same arity need the argument types to pick one, which krit does not resolve.
	if len(candidates) != 1 || (!strings.HasSuffix(call.Name, "Listener") && !hasPaired) {
		return samTarget{}, false
	}
	t := samTarget{class: clsName, samArgs: map[int]string{}}
	for i, p := range recyclerParams(file, candidates[0]) {
		t.params = append(t.params, recyclerName(file, p))
		typ := lintChildTypeText(file, p)
		switch {
		case samSameFileFunInterface(file, typ):
			t.samArgs[i] = typ
		case lintSamInterfaces[samQualifiedType(file, typ)] != "":
			t.samArgs[i] = samQualifiedType(file, typ)
			t.sdk = true
		}
	}
	return t, len(t.samArgs) > 0
}

// samSameFileFunInterface reports a `fun interface` of that name declared in this file. The grammar keeps no node for
// the `fun` modifier, so the text before the `interface` keyword is read.
func samSameFileFunInterface(file *scanner.File, name string) bool {
	decl := lintSameFileClass(file, name)
	if decl == 0 {
		return false
	}
	kw, ok := file.FlatFindChild(decl, "interface")
	if !ok {
		return false
	}
	for _, word := range strings.Fields(string(file.Content[file.FlatStartByte(decl):file.FlatStartByte(kw)])) {
		if word == "fun" {
			return true
		}
	}
	return false
}

// samPresentable is the interface name Lint prints: the SDK's simple name, or the same-file name.
func samPresentable(sam string, sdk bool) string {
	if name, ok := lintSamInterfaces[sam]; ok && sdk {
		return name
	}
	return sam[strings.LastIndexByte(sam, '.')+1:]
}

// samConversionMessage is Lint's checkRemoveLambda message.
func samConversionMessage(file *scanner.File, arg uint32, samType, class string) string {
	argText := strings.TrimSpace(file.FlatNodeText(arg))
	variable := samType
	if i := strings.IndexByte(variable, '<'); i >= 0 {
		variable = variable[:i]
	}
	if variable != "" {
		r := []rune(variable)
		r[0] = unicode.ToLower(r[0])
		variable = string(r)
	}
	example := "val " + variable + " = " + samType + " { " + argText + "() }"
	if samIsLambdaLiteral(file, arg) {
		example = "val " + variable + " = " + samType + " " + argText
	}
	verb := "add"
	if class == "android.os.Handler" || class == "android.view.View" {
		verb = "post"
	}
	return "`" + argText + "` is an implicit SAM conversion, so the instance you are removing here will not match anything. " +
		"To fix this, use for example `" + example + "` and " + verb + " and remove the `" + variable + "` val instead."
}

func samIsLambdaLiteral(file *scanner.File, arg uint32) bool {
	switch file.FlatType(trimSkipParens(file, arg)) {
	case "lambda_literal", "annotated_lambda":
		return true
	}
	return false
}

// samIsFunctionTyped reports an argument of a Kotlin function type: a lambda, or a name declared with a function
// type or initialized with a lambda.
func samIsFunctionTyped(file *scanner.File, arg uint32) bool {
	arg = trimSkipParens(file, arg)
	if samIsLambdaLiteral(file, arg) {
		return true
	}
	if file.FlatType(arg) != "simple_identifier" {
		return false
	}
	decl := samDeclarationOf(file, arg, file.FlatNodeText(arg))
	if decl == 0 {
		return false
	}
	for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "function_type":
			return true
		case "variable_declaration":
			if _, ok := file.FlatFindChild(c, "function_type"); ok {
				return true
			}
		}
	}
	if file.FlatType(decl) == "property_declaration" {
		if init := lintInitializerAfterEquals(file, decl); init != 0 && file.FlatType(trimSkipParens(file, init)) == "lambda_literal" {
			return true
		}
	}
	return false
}

// samDeclarationOf returns the parameter or property declaration a name reads: of those visible at use (a local
// declared before it), the one in the nearest enclosing scope. A lambda parameter or loop variable of that name has no
// known declaration.
func samDeclarationOf(file *scanner.File, use uint32, name string) uint32 {
	fn, hasFn := flatEnclosingCallable(file, use)
	if binder := lintNameBinderAt(file, use, name); binder != 0 && (!hasFn || binder != fn) {
		return 0
	}
	var best, bestScope uint32
	consider := func(decl, scope uint32, local bool) {
		if scope == 0 || !lintDeclVisibleAt(file, decl, use) ||
			file.FlatStartByte(use) < file.FlatStartByte(scope) || file.FlatEndByte(use) > file.FlatEndByte(scope) ||
			(local && file.FlatEndByte(decl) > file.FlatStartByte(use)) {
			return
		}
		// The innermost scope wins; within one scope, the latest declaration before use.
		if best == 0 || file.FlatStartByte(scope) > file.FlatStartByte(bestScope) ||
			(scope == bestScope && file.FlatStartByte(decl) > file.FlatStartByte(best)) {
			best, bestScope = decl, scope
		}
	}
	if hasFn {
		for _, p := range recyclerParams(file, fn) {
			if recyclerName(file, p) == name {
				consider(p, fn, false)
			}
		}
	}
	file.FlatWalkNodes(0, "property_declaration", func(decl uint32) {
		vd, ok := file.FlatFindChild(decl, "variable_declaration")
		if !ok || lintDeclaredName(file, vd) != name {
			return
		}
		scope, _ := file.FlatParent(decl)
		local := file.FlatType(scope) != "class_body" && file.FlatType(scope) != "source_file"
		consider(decl, scope, local)
	})
	return best
}

// samIsNewInstance reports an argument that creates a functional-interface instance of the parameter's type:
// `Runnable { }` or `Listener(...)`.
func samIsNewInstance(file *scanner.File, arg uint32, sam string, sdk bool) bool {
	arg = trimSkipParens(file, arg)
	if file.FlatType(arg) != "call_expression" {
		return false
	}
	call, ok := lintCallAt(file, arg)
	if !ok || call.Name == "" || !unicode.IsUpper(rune(call.Name[0])) {
		return false
	}
	if sdk {
		return samQualifiedType(file, call.TypeText) == sam || (call.TypeText == "Runnable" && sam == "java.lang.Runnable" &&
			lintSameFileClass(file, "Runnable") == 0)
	}
	return call.TypeText == sam && samSameFileFunInterface(file, sam)
}

// samIsRemoveMethodName ports String.isRemoveMethodName: a remove, unregister or stop word prefix.
func samIsRemoveMethodName(name string) bool {
	return samHasWordPrefix(name, "remove") || samHasWordPrefix(name, "unregister") || samHasWordPrefix(name, "stop")
}

func samHasWordPrefix(s, prefix string) bool {
	return strings.HasPrefix(s, prefix) && (len(s) == len(prefix) || unicode.IsUpper(rune(s[len(prefix)])))
}

// samPairedName ports getPairedName: the add method expected next to a removal method.
func samPairedName(name string) string {
	switch name {
	case "remove", "removeAll":
		return "add"
	case "removeCallbacks":
		return "postDelayed"
	case "unregister":
		return "register"
	}
	switch {
	case strings.HasPrefix(name, "remove"):
		return "add" + strings.TrimPrefix(name, "remove")
	case strings.HasPrefix(name, "unregister"):
		return name[2:]
	case strings.HasPrefix(name, "stop"):
		return "start" + strings.TrimPrefix(name, "stop")
	}
	return ""
}
