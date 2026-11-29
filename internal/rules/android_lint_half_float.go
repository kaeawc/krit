package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's HalfFloat check (ResourceTypeDetector.checkHalfFloat). Lint visits each use of a
// @HalfFloat value: a reference to an annotated parameter, field or android.util.Half constant, a call returning
// one, and an argument passed for an annotated parameter. A resource id passed for a half float is reported; any other
// use is reported when the nearest enclosing expression whose type is not short (or boolean, byte, void or Half),
// with no cast in between, has another type: the value was widened.
//
// The types come from source. krit reports a use only when it knows each enclosing expression's type up to the
// widening one, and leaves out the Kotlin shapes whose UAST types Lint reads unpredictably: local declarations,
// assignments, branches and lambdas.

// HalfFloatRule mirrors Lint's HalfFloat.
type HalfFloatRule struct {
	AndroidRule
}

// Confidence reports a medium-high base confidence: the annotations and the expression types are read from source.
func (r *HalfFloatRule) Confidence() float64 { return api.ConfidenceMediumHigh }

func (r *HalfFloatRule) fileMentionsAny() []string { return []string{"HalfFloat", halfClassFQN} }

const (
	halfFloatFQN    = "androidx.annotation.HalfFloat"
	halfFloatOldFQN = "android.support.annotation.HalfFloat"
	halfClassFQN    = "android.util.Half"
)

var halfFloatNodeTypes = []string{"call_expression", "method_invocation", "object_creation_expression",
	"simple_identifier", "identifier", "interpolated_identifier", "navigation_expression", "field_access",
	"assignment_expression", "jump_expression"}

// halfReturnTypes are the return types of android.util.Half's methods that do not return a half float.
var halfReturnTypes = map[string]string{
	"compare": "int", "getExponent": "int", "getSign": "int", "getSignificand": "int", "halfToIntBits": "int",
	"halfToRawIntBits": "int", "hashCode": "int",
	"equals": "boolean", "greater": "boolean", "greaterEquals": "boolean", "less": "boolean", "lessEquals": "boolean",
	"isInfinite": "boolean", "isNaN": "boolean", "isNormalized": "boolean",
	"toFloat": "float", "toHexString": "java.lang.String", "toString": "java.lang.String", "valueOf": halfClassFQN,
	"<init>": halfClassFQN,
}

// halfFunc is a function or method of the file: its parameters, which of them are @HalfFloat, whether its return
// value is, and its declared return type ("void" for none, "" when unknown).
type halfFunc struct {
	decl       uint32
	params     int
	halfParams map[int]bool
	halfReturn bool
	returnType string
}

// halfFileFacts are the file's @HalfFloat declarations.
type halfFileFacts struct {
	funcs      map[string][]halfFunc
	halfDecls  map[uint32]bool // annotated parameter, property and field declarations
	halfNames  map[string]bool // their names
	halfFields map[string][]uint32
}

const slotHalfFacts = "halfFloatFacts"

func halfFactsOf(file *scanner.File) *halfFileFacts {
	return filefacts.FileFact(fileFactsCache(), file, slotHalfFacts, func() *halfFileFacts {
		f := &halfFileFacts{funcs: map[string][]halfFunc{}, halfDecls: map[uint32]bool{}, halfNames: map[string]bool{},
			halfFields: map[string][]uint32{}}
		for _, kind := range []string{"function_declaration", "method_declaration"} {
			file.FlatWalkNodes(0, kind, func(fn uint32) {
				params := recyclerParams(file, fn)
				h := halfFunc{decl: fn, params: len(params), halfParams: map[int]bool{}, halfReturn: halfAnnotated(file, fn),
					returnType: halfDeclaredReturnType(file, fn)}
				for i, p := range params {
					if halfAnnotated(file, p) {
						h.halfParams[i] = true
						f.halfDecls[p] = true
						f.halfNames[recyclerName(file, p)] = true
					}
				}
				f.funcs[recyclerName(file, fn)] = append(f.funcs[recyclerName(file, fn)], h)
			})
		}
		file.FlatWalkNodes(0, "property_declaration", func(decl uint32) {
			if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok && halfAnnotated(file, decl) {
				f.halfDecls[decl] = true
				name := lintDeclaredName(file, vd)
				f.halfNames[name] = true
				f.halfFields[name] = append(f.halfFields[name], decl)
			}
		})
		file.FlatWalkNodes(0, "class_parameter", func(decl uint32) {
			if halfAnnotated(file, decl) {
				f.halfDecls[decl] = true
				name := lintDeclaredName(file, decl)
				f.halfNames[name] = true
				f.halfFields[name] = append(f.halfFields[name], decl)
			}
		})
		file.FlatWalkNodes(0, "field_declaration", func(decl uint32) {
			if !halfAnnotated(file, decl) {
				return
			}
			f.halfDecls[decl] = true
			for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
				if file.FlatType(c) == "variable_declarator" {
					if id, ok := file.FlatFindChild(c, "identifier"); ok {
						name := file.FlatNodeText(id)
						f.halfNames[name] = true
						f.halfFields[name] = append(f.halfFields[name], decl)
					}
				}
			}
		})
		return f
	})
}

func halfAnnotated(file *scanner.File, decl uint32) bool {
	if _, ok := annotationNamed(file, decl, halfFloatFQN); ok {
		return true
	}
	if _, ok := annotationNamed(file, decl, halfFloatOldFQN); ok {
		return true
	}
	// A Kotlin function parameter's annotations are in the parameter_modifiers node before it.
	if file.FlatType(decl) == "parameter" {
		if prev, ok := file.FlatPrevSibling(decl); ok && file.FlatType(prev) == "parameter_modifiers" {
			for c := file.FlatFirstChild(prev); c != 0; c = file.FlatNextSib(c) {
				if file.FlatType(c) != "annotation" {
					continue
				}
				text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(file.FlatNodeText(c)), "@"))
				for _, fqn := range []string{halfFloatFQN, halfFloatOldFQN} {
					if text == fqn || (text == "HalfFloat" && lintTypeRefMatches(file, "HalfFloat", fqn)) {
						return true
					}
				}
			}
		}
	}
	return false
}

// halfDeclaredReturnType returns a function's declared return type as Lint prints it: a primitive or qualified
// name, "void" for Java void or a Kotlin block body without one, or "" when it is not written.
func halfDeclaredReturnType(file *scanner.File, fn uint32) string {
	if file.Language == scanner.LangJava {
		for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "void_type":
				return "void"
			case "integral_type", "floating_point_type", "boolean_type", "type_identifier", "scoped_type_identifier":
				return halfJavaTypeName(file, file.FlatNodeText(c))
			case "identifier", "formal_parameters":
				return ""
			}
		}
		return ""
	}
	sawParams := false
	for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "function_value_parameters":
			sawParams = true
		case "user_type", "nullable_type":
			if sawParams {
				return halfKotlinTypeName(strings.TrimSpace(file.FlatNodeText(c)))
			}
		case "function_body":
			if strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(c)), "=") {
				return ""
			}
			return "kotlin.Unit"
		}
	}
	return ""
}

// halfKotlinTypeName maps a Kotlin type to the PSI type Lint prints.
func halfKotlinTypeName(t string) string {
	switch t {
	case "Short":
		return "short"
	case "Int":
		return "int"
	case "Long":
		return "long"
	case "Float":
		return "float"
	case "Double":
		return "double"
	case "Char":
		return "char"
	case "Byte":
		return "byte"
	case "Boolean":
		return "boolean"
	case "String":
		return "java.lang.String"
	case "Unit":
		return "kotlin.Unit"
	}
	return ""
}

func halfJavaTypeName(file *scanner.File, t string) string {
	t = strings.TrimSpace(t)
	switch t {
	case "short", "int", "long", "float", "double", "char", "byte", "boolean", "void":
		return t
	case "String", "Short", "Integer", "Long", "Float", "Double", "Object", "Character", "Byte", "Boolean":
		if _, imported := lintImportsOf(file).bySimple[t]; !imported && lintSameFileClass(file, t) == 0 {
			return "java.lang." + t
		}
	}
	return ""
}

// halfUse is one use Lint visits: where it reports and the expression whose enclosing types decide it.
type halfUse struct {
	at, expr uint32
	// arg marks an argument passed for a @HalfFloat parameter, which may be a resource id.
	arg bool
}

func (r *HalfFloatRule) check(ctx *api.Context) {
	file := ctx.File
	for _, u := range halfUsesAt(file, ctx.Idx) {
		if u.arg && halfIsResourceID(file, u.expr) {
			ctx.Emit(lintFindingAtNode(ctx, u.at, "", "Expected a half float here, not a resource id"))
			continue
		}
		if t, ok := halfWidenedType(file, u.expr); ok {
			ctx.Emit(lintFindingAtNode(ctx, u.at, "", "Half-float type in expression widened to "+t))
		}
	}
}

// halfUsesAt returns the uses Lint visits at the node.
func halfUsesAt(file *scanner.File, idx uint32) []halfUse {
	switch file.FlatType(idx) {
	case "call_expression", "method_invocation", "object_creation_expression":
		return halfCallUses(file, idx)
	case "simple_identifier", "identifier", "interpolated_identifier":
		if halfIsBareReference(file, idx) && halfRefersToHalf(file, idx, file.FlatNodeText(idx)) {
			return []halfUse{{at: idx, expr: idx}}
		}
	case "navigation_expression", "field_access":
		// `Half.MAX_VALUE` and `this.field`: Lint reports at the member name.
		if u, ok := lintAPIUseAt(file, idx); file.FlatType(idx) == "navigation_expression" && (!ok || !u.Property) {
			return nil
		}
		name := halfSelector(file, idx)
		if name == 0 {
			return nil
		}
		recv := strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(idx)))
		member := file.FlatNodeText(name)
		switch {
		case lintHalfConstants[member] && lintTypeRefMatches(file, recv, halfClassFQN):
			return []halfUse{{at: name, expr: idx}}
		case recv == "this" && halfRefersToField(file, idx, member):
			return []halfUse{{at: name, expr: idx}}
		}
	case "assignment_expression":
		// Java `half = x` and `half += x` check the value assigned.
		parts := sdkNamedParts(file, idx)
		if len(parts) == 2 && halfIsHalfTarget(file, parts[0]) {
			return []halfUse{{at: parts[1], expr: parts[1]}}
		}
	case "jump_expression":
		// Kotlin `return x` in a @HalfFloat function returns a half float.
		text := strings.TrimSpace(file.FlatNodeText(idx))
		value := file.FlatNamedChild(idx, 0)
		if strings.HasPrefix(text, "return") && !strings.HasPrefix(text, "return@") && value != 0 {
			if fn, ok := flatEnclosingCallable(file, idx); ok && halfAnnotated(file, fn) {
				return []halfUse{{at: value, expr: value}}
			}
		}
	}
	return nil
}

// halfCallUses returns a call's own use, when it returns a half float, and the uses of the arguments it passes for
// @HalfFloat parameters. A call returning a half float also makes Lint visit the other operand of an enclosing binary
// expression.
func halfCallUses(file *scanner.File, idx uint32) []halfUse {
	call, ok := lintCallAt(file, idx)
	if !ok {
		return nil
	}
	if file.FlatType(idx) == "call_expression" {
		if inner := file.FlatFirstChild(idx); file.FlatType(inner) == "call_expression" {
			return nil
		}
	}
	halfReturn, halfParams := halfCallTarget(file, call)
	var uses []halfUse
	if halfReturn {
		uses = append(uses, halfUse{at: idx, expr: idx})
		if other := halfOtherOperand(file, idx); other != 0 {
			uses = append(uses, halfUse{at: other, expr: other})
		}
	}
	for i, arg := range call.Args {
		if halfParams[i] && arg != 0 {
			uses = append(uses, halfUse{at: arg, expr: arg, arg: true})
		}
	}
	return uses
}

// halfCallTarget returns whether the call returns a half float and which argument positions are @HalfFloat
// parameters: an android.util.Half method or constructor, or a function of this file.
func halfCallTarget(file *scanner.File, call lintCall) (bool, map[int]bool) {
	params := map[int]bool{}
	isHalfCtor := file.FlatType(call.Idx) == "object_creation_expression" ||
		(file.Language == scanner.LangKotlin && call.Name == "Half" && call.ReceiverNode == 0)
	if isHalfCtor {
		if !lintTypeRefMatches(file, call.TypeText, halfClassFQN) {
			return false, nil
		}
		for _, e := range lintHalfAPIs["<init>"] {
			if e.Params == len(call.Args) && e.Param >= 0 {
				params[e.Param] = true
			}
		}
		return false, params
	}
	if halfIsHalfStatic(file, call) {
		ret := false
		for _, e := range lintHalfAPIs[call.Name] {
			if e.Params != len(call.Args) {
				continue
			}
			if e.Param < 0 {
				ret = true
			} else {
				params[e.Param] = true
			}
		}
		return ret, params
	}
	if call.ReceiverNode != 0 && strings.TrimSpace(call.ReceiverText) != "this" {
		return false, nil
	}
	fn, ok := halfSameFileFunc(file, call)
	if !ok {
		return false, nil
	}
	return fn.halfReturn, fn.halfParams
}

// halfIsHalfStatic reports a call of an android.util.Half static method: `Half.m(…)` or a statically imported m.
func halfIsHalfStatic(file *scanner.File, call lintCall) bool {
	if _, known := lintHalfAPIs[call.Name]; !known {
		return false
	}
	if call.ReceiverNode != 0 {
		return lintTypeRefMatches(file, call.ReceiverText, halfClassFQN)
	}
	full, ok := lintImportsOf(file).bySimple[call.Name]
	return ok && full == halfClassFQN+"."+call.Name
}

// halfSameFileFunc returns the unqualified call's function in this file, when one alone has that name and arity.
func halfSameFileFunc(file *scanner.File, call lintCall) (halfFunc, bool) {
	var found halfFunc
	n := 0
	for _, fn := range halfFactsOf(file).funcs[call.Name] {
		if fn.params == len(call.Args)+halfTrailingLambdas(file, call) {
			found = fn
			n++
		}
	}
	return found, n == 1
}

func halfTrailingLambdas(file *scanner.File, call lintCall) int {
	if file.FlatType(call.Idx) != "call_expression" {
		return 0
	}
	return webViewTrailingLambdas(file, call.Idx)
}

// halfOtherOperand returns the other operand of the binary expression holding the node, or 0.
func halfOtherOperand(file *scanner.File, idx uint32) uint32 {
	child := idx
	p, ok := file.FlatParent(child)
	for ok && file.FlatType(p) == "parenthesized_expression" {
		child = p
		p, ok = file.FlatParent(p)
	}
	if !ok {
		return 0
	}
	switch file.FlatType(p) {
	case "additive_expression", "multiplicative_expression", "binary_expression":
	default:
		return 0
	}
	parts := sdkNamedParts(file, p)
	if len(parts) != 2 {
		return 0
	}
	if parts[0] == child {
		return parts[1]
	}
	return parts[0]
}

// halfIsResourceID reports an R.<type>.<name> reference.
func halfIsResourceID(file *scanner.File, expr uint32) bool {
	text := strings.Join(strings.Fields(file.FlatNodeText(trimSkipParens(file, expr))), "")
	text = strings.TrimPrefix(text, "android.")
	parts := strings.Split(text, ".")
	return len(parts) == 3 && parts[0] == "R" && lintIdentOnly(parts[1]) && lintIdentOnly(parts[2])
}

// halfSelector returns the member name node of a navigation or field access.
func halfSelector(file *scanner.File, idx uint32) uint32 {
	if file.FlatType(idx) == "field_access" {
		parts := sdkNamedParts(file, idx)
		if len(parts) == 2 && file.FlatType(parts[1]) == "identifier" {
			return parts[1]
		}
		return 0
	}
	if suffix, ok := file.FlatFindChild(idx, "navigation_suffix"); ok {
		if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
			return id
		}
	}
	return 0
}

// halfIsBareReference reports an identifier read as a value on its own: not a declaration, a callee, a label, a
// member name or a type.
func halfIsBareReference(file *scanner.File, idx uint32) bool {
	if file.FlatType(idx) == "interpolated_identifier" {
		return true
	}
	p, ok := file.FlatParent(idx)
	if !ok {
		return false
	}
	switch file.FlatType(p) {
	case "statements", "parenthesized_expression", "additive_expression", "multiplicative_expression",
		"comparison_expression", "equality_expression", "prefix_expression", "postfix_expression", "as_expression",
		"jump_expression", "binary_expression", "unary_expression", "update_expression", "cast_expression",
		"ternary_expression", "array_initializer", "argument_list", "return_statement", "expression_statement",
		"directly_assignable_expression", "assignment", "control_structure_body":
		return true
	case "assignment_expression":
		return true
	case "value_argument":
		return flatValueArgumentExpression(file, p) == idx
	case "navigation_expression":
		return file.FlatFirstChild(p) == idx
	case "property_declaration":
		return lintInitializerAfterEquals(file, p) == idx
	case "variable_declarator":
		parts := sdkNamedParts(file, p)
		return len(parts) == 2 && parts[1] == idx
	}
	return false
}

// halfRefersToHalf reports whether the name at use reads a @HalfFloat parameter of the enclosing function, or a
// @HalfFloat field or property, with no nearer local declaration of the name.
func halfRefersToHalf(file *scanner.File, use uint32, name string) bool {
	facts := halfFactsOf(file)
	if !facts.halfNames[name] {
		return false
	}
	if fn, ok := flatEnclosingCallable(file, use); ok {
		// A lambda parameter or loop variable of that name inside the function hides the function's own.
		if binder := lintNameBinderAt(file, use, name); binder != 0 && binder != fn {
			return false
		}
		if halfLocalBefore(file, fn, use, name) {
			return false
		}
		for _, p := range recyclerParams(file, fn) {
			if recyclerName(file, p) == name {
				return facts.halfDecls[p]
			}
		}
	}
	return halfRefersToField(file, use, name)
}

// halfRefersToField reports a @HalfFloat field or property of that name declared in a class holding use, or at the
// top level of the file.
func halfRefersToField(file *scanner.File, use uint32, name string) bool {
	for _, decl := range halfFactsOf(file).halfFields[name] {
		scope, ok := file.FlatParent(decl)
		if file.FlatType(decl) == "class_parameter" {
			// A constructor property is a member of its class.
			scope = recyclerEnclosingClass(file, decl)
			ok = scope != 0
		}
		if ok && file.FlatStartByte(use) >= file.FlatStartByte(scope) && file.FlatEndByte(use) <= file.FlatEndByte(scope) {
			return true
		}
	}
	return false
}

// halfLocalBefore reports a local of that name declared in the function before use.
func halfLocalBefore(file *scanner.File, fn, use uint32, name string) bool {
	found := false
	file.FlatWalkNodes(fn, "property_declaration", func(decl uint32) {
		if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok && lintDeclaredName(file, vd) == name &&
			file.FlatEndByte(decl) <= file.FlatStartByte(use) {
			found = true
		}
	})
	file.FlatWalkNodes(fn, "variable_declarator", func(decl uint32) {
		if id, ok := file.FlatFindChild(decl, "identifier"); ok && file.FlatNodeText(id) == name &&
			file.FlatEndByte(decl) <= file.FlatStartByte(use) {
			found = true
		}
	})
	return found
}

// halfIsHalfTarget reports an assignment target that is a @HalfFloat parameter or field.
func halfIsHalfTarget(file *scanner.File, target uint32) bool {
	switch file.FlatType(target) {
	case "identifier":
		return halfRefersToHalf(file, target, file.FlatNodeText(target))
	case "field_access":
		parts := sdkNamedParts(file, target)
		return len(parts) == 2 && file.FlatType(parts[0]) == "this" && halfRefersToField(file, target, file.FlatNodeText(parts[1]))
	}
	return false
}

// ---------------------------------------------------------------------------
// Widening
// ---------------------------------------------------------------------------

// halfWidenedType walks out from the use as Lint's getParentSequence does: the first expression, the use itself
// first, whose type is not short decides. A cast ends the walk; so do boolean, byte, void and Half types. ok is false
// when nothing is widened or an expression's type is not known.
func halfWidenedType(file *scanner.File, expr uint32) (string, bool) {
	t, known := halfOwnType(file, expr)
	if !known {
		return "", false
	}
	for cur := expr; ; {
		switch t {
		case "short":
		case "boolean", "byte", "void", halfClassFQN:
			return "", false
		case "kotlin.Unit", "java.lang.Void":
			// Lint reports these: Kotlin UAST types a Unit call and a return as such. A value passed to a function or
			// returned is not widened, so krit stops here as it does at Java's void (a recorded divergence).
			return "", false
		default:
			return t, true
		}
		p, ok := file.FlatParent(cur)
		if !ok {
			return "", false
		}
		var next uint32
		t, next, known = halfParentType(file, p, cur)
		if !known {
			return "", false
		}
		cur = next
	}
}

// halfOwnType is the type of the use's expression itself.
func halfOwnType(file *scanner.File, n uint32) (string, bool) {
	n = trimSkipParens(file, n)
	switch file.FlatType(n) {
	case "cast_expression", "as_expression":
		return "", false
	case "simple_identifier", "identifier", "interpolated_identifier":
		if halfRefersToHalf(file, n, file.FlatNodeText(n)) {
			return "short", true
		}
		return halfNameType(file, n)
	case "navigation_expression", "field_access":
		if sel := halfSelector(file, n); sel != 0 && (lintHalfConstants[file.FlatNodeText(sel)] || halfRefersToField(file, n, file.FlatNodeText(sel))) {
			return "short", true
		}
		return halfExprType(file, n)
	}
	return halfExprType(file, n)
}

// halfExprType is the source-visible type of an operand: a literal, a name, a call of a known function, or an
// arithmetic expression of those.
func halfExprType(file *scanner.File, n uint32) (string, bool) {
	n = trimSkipParens(file, n)
	text := strings.TrimSpace(file.FlatNodeText(n))
	switch file.FlatType(n) {
	case "integer_literal", "hex_literal", "bin_literal", "decimal_integer_literal", "hex_integer_literal":
		if strings.HasSuffix(text, "L") || strings.HasSuffix(text, "l") {
			return "long", true
		}
		return "int", true
	case "long_literal":
		return "long", true
	case "real_literal", "decimal_floating_point_literal":
		if strings.HasSuffix(text, "f") || strings.HasSuffix(text, "F") {
			return "float", true
		}
		return "double", true
	case "character_literal":
		return "char", true
	case "string_literal":
		return "java.lang.String", true
	case "simple_identifier", "identifier":
		if halfRefersToHalf(file, n, text) {
			return "short", true
		}
		return halfNameType(file, n)
	case "call_expression", "method_invocation":
		call, ok := lintCallAt(file, n)
		if !ok {
			return "", false
		}
		if halfIsHalfStatic(file, call) {
			if t, ok := halfReturnTypes[call.Name]; ok {
				return t, true
			}
			return "short", true
		}
		if call.ReceiverNode == 0 {
			if fn, ok := halfSameFileFunc(file, call); ok && fn.returnType != "" {
				return fn.returnType, true
			}
			return "", false
		}
		// Kotlin `(x + 1).toShort()` on a number.
		if t, known := halfKotlinConversions[call.Name]; known && file.Language == scanner.LangKotlin {
			if rt, ok := halfExprType(file, call.ReceiverNode); ok && rt != "java.lang.String" && rt != "boolean" {
				return t, true
			}
		}
	case "additive_expression", "multiplicative_expression", "binary_expression":
		parts := sdkNamedParts(file, n)
		if len(parts) != 2 {
			return "", false
		}
		op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
		l, okL := halfExprType(file, parts[0])
		r, okR := halfExprType(file, parts[1])
		if !okL || !okR {
			return "", false
		}
		return halfBinaryType(file, op, l, r)
	}
	return "", false
}

// halfNameType is the declared type of the local, parameter or field a name reads.
func halfNameType(file *scanner.File, n uint32) (string, bool) {
	name := file.FlatNodeText(n)
	if file.Language == scanner.LangJava {
		if decl := halfJavaDeclOf(file, n, name); decl != 0 {
			for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
				switch file.FlatType(c) {
				case "integral_type", "floating_point_type", "boolean_type", "type_identifier":
					if t := halfJavaTypeName(file, file.FlatNodeText(c)); t != "" {
						return t, true
					}
					return "", false
				}
			}
		}
		return "", false
	}
	if t := halfKotlinTypeName(lintDeclaredTypeText(file, n, name)); t != "" {
		return t, true
	}
	return "", false
}

// halfJavaDeclOf returns the parameter, local or field declaration a Java name reads.
func halfJavaDeclOf(file *scanner.File, use uint32, name string) uint32 {
	if fn, ok := flatEnclosingCallable(file, use); ok {
		for _, p := range recyclerParams(file, fn) {
			if recyclerName(file, p) == name {
				return p
			}
		}
		var local uint32
		file.FlatWalkNodes(fn, "local_variable_declaration", func(decl uint32) {
			for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
				if file.FlatType(c) == "variable_declarator" && file.FlatEndByte(c) <= file.FlatStartByte(use) {
					if id, ok := file.FlatFindChild(c, "identifier"); ok && file.FlatNodeText(id) == name {
						local = decl
					}
				}
			}
		})
		if local != 0 {
			return local
		}
	}
	var field uint32
	file.FlatWalkNodes(0, "field_declaration", func(decl uint32) {
		for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
			if file.FlatType(c) == "variable_declarator" {
				if id, ok := file.FlatFindChild(c, "identifier"); ok && file.FlatNodeText(id) == name {
					field = decl
				}
			}
		}
	})
	return field
}

// halfBinaryType applies binary numeric promotion (and string concatenation) to an arithmetic operator.
func halfBinaryType(file *scanner.File, op, l, r string) (string, bool) {
	switch op {
	case "+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>", ">>>":
	default:
		return "", false
	}
	if op == "+" && (l == "java.lang.String" || (r == "java.lang.String" && file.Language == scanner.LangJava)) {
		return "java.lang.String", true
	}
	rank := map[string]int{"byte": 1, "short": 1, "char": 1, "int": 1, "long": 2, "float": 3, "double": 4}
	lr, okL := rank[l]
	rr, okR := rank[r]
	if !okL || !okR {
		return "", false
	}
	switch max(lr, rr) {
	case 4:
		return "double", true
	case 3:
		return "float", true
	case 2:
		return "long", true
	}
	return "int", true
}

// halfKotlinConversions are the Short members whose result type Lint prints.
var halfKotlinConversions = map[string]string{
	"toInt": "int", "toLong": "long", "toFloat": "float", "toDouble": "double", "toChar": "char", "toByte": "byte",
	"toShort": "short", "hashCode": "int", "compareTo": "int", "toString": "java.lang.String", "equals": "boolean",
}

// halfParentType is the type of the expression enclosing cur through its parent p, and that expression's node: p
// itself, or the call an argument or a member call's receiver belongs to.
func halfParentType(file *scanner.File, p, cur uint32) (string, uint32, bool) {
	switch file.FlatType(p) {
	case "parenthesized_expression", "update_expression", "interpolated_expression":
		return "short", p, true
	case "additive_expression", "multiplicative_expression", "binary_expression":
		t, ok := halfBinaryParentType(file, p, cur)
		return t, p, ok
	case "comparison_expression", "equality_expression", "conjunction_expression", "disjunction_expression",
		"check_expression", "range_test", "type_test", "instanceof_expression":
		return "boolean", p, true
	case "prefix_expression", "unary_expression":
		switch strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(p))) {
		case "-", "+", "~":
			return "int", p, true
		case "!":
			return "boolean", p, true
		}
	case "string_literal":
		// A Kotlin string template.
		return "java.lang.String", p, true
	case "navigation_expression":
		return halfMemberCallType(file, p, cur)
	case "value_argument", "value_arguments", "call_suffix", "argument_list":
		return halfArgumentCallType(file, p)
	case "array_initializer":
		t := halfArrayInitializerType(file, p)
		return t, p, t != ""
	case "jump_expression":
		// Kotlin `return x` is of type Nothing, which Lint prints as java.lang.Void.
		if strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(p)), "return") {
			return "java.lang.Void", p, true
		}
	}
	// Casts, declarations, assignments, statements and anything else end the walk.
	return "", 0, false
}

// halfBinaryParentType is the type of the binary expression p with cur as one operand: boolean for a comparison,
// otherwise the promoted type of the other operand and a short.
func halfBinaryParentType(file *scanner.File, p, cur uint32) (string, bool) {
	parts := sdkNamedParts(file, p)
	if len(parts) != 2 {
		return "", false
	}
	op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
	switch op {
	case "==", "!=", "<", ">", "<=", ">=", "&&", "||", "instanceof":
		return "boolean", true
	}
	other := parts[0]
	if other == cur {
		other = parts[1]
	}
	ot, ok := halfOwnType(file, other)
	if !ok {
		return "", false
	}
	if other == parts[0] {
		return halfBinaryType(file, op, ot, "short")
	}
	return halfBinaryType(file, op, "short", ot)
}

// halfMemberCallType is the type of `cur.m()` for a Kotlin Short member m, from the call's node.
func halfMemberCallType(file *scanner.File, nav, cur uint32) (string, uint32, bool) {
	if file.FlatFirstChild(nav) != cur {
		return "", 0, false
	}
	call, ok := file.FlatParent(nav)
	if !ok || file.FlatType(call) != "call_expression" || file.FlatFirstChild(call) != nav {
		return "", 0, false
	}
	suffix, _ := file.FlatFindChild(nav, "navigation_suffix")
	id, _ := file.FlatFindChild(suffix, "simple_identifier")
	t, known := halfKotlinConversions[file.FlatNodeText(id)]
	return t, call, known
}

// halfArgumentCallType is the result type of the call an argument list node p belongs to, and the call's node.
func halfArgumentCallType(file *scanner.File, p uint32) (string, uint32, bool) {
	call := p
	for {
		switch file.FlatType(call) {
		case "call_expression", "method_invocation", "object_creation_expression":
			t := halfCallResultType(file, call)
			return t, call, t != ""
		case "value_argument", "value_arguments", "call_suffix", "argument_list":
		default:
			return "", 0, false
		}
		next, ok := file.FlatParent(call)
		if !ok {
			return "", 0, false
		}
		call = next
	}
}

// halfArrayInitializerType is the declared array type of a Java `short[] a = {half}` initializer, or "".
func halfArrayInitializerType(file *scanner.File, init uint32) string {
	decl, ok := file.FlatParent(init)
	if !ok || file.FlatType(decl) != "variable_declarator" {
		return ""
	}
	local, ok := file.FlatParent(decl)
	if !ok {
		return ""
	}
	at, ok := file.FlatFindChild(local, "array_type")
	if !ok {
		return ""
	}
	if el := halfJavaTypeName(file, file.FlatNodeText(file.FlatFirstChild(at))); el != "" {
		return el + "[]"
	}
	return ""
}

// halfCallResultType is the type of a call an argument is passed to: an android.util.Half method or constructor, or
// a function of this file with a declared return type ("kotlin.Unit" for a Kotlin block body without one).
func halfCallResultType(file *scanner.File, n uint32) string {
	call, ok := lintCallAt(file, n)
	if !ok {
		return ""
	}
	if file.FlatType(n) == "object_creation_expression" {
		if t := halfJavaTypeName(file, call.TypeText); t != "" {
			return t
		}
		if lintTypeRefMatches(file, call.TypeText, halfClassFQN) {
			return halfClassFQN
		}
		return ""
	}
	if file.Language == scanner.LangKotlin && call.Name == "Half" && call.ReceiverNode == 0 && lintTypeRefMatches(file, "Half", halfClassFQN) {
		return halfClassFQN
	}
	if halfIsHalfStatic(file, call) {
		if t, ok := halfReturnTypes[call.Name]; ok {
			return t
		}
		return "short"
	}
	if call.ReceiverNode == 0 || strings.TrimSpace(call.ReceiverText) == "this" {
		if fn, ok := halfSameFileFunc(file, call); ok {
			return fn.returnType
		}
	}
	return ""
}
