package rules

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/lazyre"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Ports of Android Lint 32.4.1's ReturnThisDetector (ReturnThis), SdkSuppressDetector (UseSdkSuppress) and
// SdkIntDetector (AnnotateVersionCheck).

// ReturnThisRule mirrors Lint's ReturnThis: a method annotated with (or overriding one annotated with) @ReturnThis that
// returns something other than `this`.
type ReturnThisRule struct {
	AndroidRule
}

// UseSdkSuppressRule mirrors Lint's UseSdkSuppress: @RequiresApi on a test class or test method.
type UseSdkSuppressRule struct {
	AndroidRule
}

// AnnotateVersionCheckRule mirrors Lint's AnnotateVersionCheck: a public SDK_INT check in an Android library without
// @ChecksSdkIntAtLeast.
type AnnotateVersionCheckRule struct {
	AndroidRule
}

// Confidence reports a high base confidence: the annotation and the returns are read from source.
func (r *ReturnThisRule) Confidence() float64 { return api.ConfidenceHigh }

// Confidence reports a high base confidence: the annotations are read from source.
func (r *UseSdkSuppressRule) Confidence() float64 { return api.ConfidenceHigh }

// Confidence reports a medium-high base confidence: the SDK_INT shape and the library module are read from source.
func (r *AnnotateVersionCheckRule) Confidence() float64 { return api.ConfidenceMediumHigh }

// annotationNamed reports whether the declaration carries the annotation fqn, written by its simple or full name.
func annotationNamed(file *scanner.File, decl uint32, fqn string) (uint32, bool) {
	simple := fqn[strings.LastIndexByte(fqn, '.')+1:]
	mods, ok := file.FlatFindChild(decl, "modifiers")
	if !ok {
		return 0, false
	}
	var found uint32
	file.FlatWalkAllNodes(mods, func(n uint32) {
		if found != 0 {
			return
		}
		switch file.FlatType(n) {
		case "annotation", "marker_annotation":
			text := strings.TrimPrefix(strings.TrimSpace(file.FlatNodeText(n)), "@")
			if i := strings.IndexByte(text, '('); i >= 0 {
				text = text[:i]
			}
			text = strings.TrimSpace(text)
			if text == fqn || (text == simple && (lintTypeRefMatches(file, simple, fqn) || annotationDefaultImported(file, simple, fqn))) {
				found = n
			}
		}
	})
	return found, found != 0
}

// annotationDefaultImported reports a Kotlin annotation from a package Kotlin imports by default (kotlin.jvm,
// kotlin), named by its simple name with no import giving that name to another type.
func annotationDefaultImported(file *scanner.File, simple, fqn string) bool {
	defaultPkg := strings.HasPrefix(fqn, "kotlin.jvm.") || (strings.Count(fqn, ".") == 1 && strings.HasPrefix(fqn, "kotlin."))
	if file.Language == scanner.LangJava || !defaultPkg {
		return false
	}
	imported, ok := lintImportsOf(file).bySimple[simple]
	return !ok || imported == fqn
}

// declHasModifier reports a modifier keyword such as `override` or `private` on a declaration.
func declHasModifier(file *scanner.File, decl uint32, word string) bool {
	mods, ok := file.FlatFindChild(decl, "modifiers")
	if !ok {
		return false
	}
	found := false
	file.FlatWalkAllNodes(mods, func(n uint32) {
		if !found && file.FlatChildCount(n) == 0 && file.FlatNodeText(n) == word {
			found = true
		}
	})
	return found
}

// ---------------------------------------------------------------------------
// ReturnThis
// ---------------------------------------------------------------------------

const returnThisFQN = "androidx.annotation.ReturnThis"

var (
	returnThisBytes  = []byte("ReturnThis")
	requiresAPIBytes = []byte("RequiresApi")
)

func (r *ReturnThisRule) check(ctx *api.Context) {
	file := ctx.File
	fn := ctx.Idx
	if !bytes.Contains(file.Content, returnThisBytes) || !returnThisApplies(ctx, fn) {
		return
	}
	const msg = "This method should `return this` (because it has been annotated with `@ReturnThis`)"
	body := recyclerFunctionBody(file, fn)
	if body == 0 {
		return
	}
	// A Kotlin expression body is an implicit return of the expression.
	if file.Language != scanner.LangJava && file.FlatType(body) == "function_body" &&
		strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(body)), "=") {
		if expr := file.FlatNamedChild(body, 0); expr != 0 && file.FlatType(expr) != "this_expression" {
			// Lint reports the implicit return at the whole declaration, annotations included, and so the comments
			// directly above it, which the Kotlin parser attaches to the declaration.
			ctx.Emit(lintFindingAtNode(ctx, returnThisLeadingComment(file, fn), "", msg))
		}
		return
	}
	returnThisVisit(file, body, func(ret uint32) {
		if !returnThisReturnsThis(file, ret) {
			ctx.Emit(lintFindingAtNode(ctx, ret, "", msg))
		}
	})
}

// returnThisApplies reports a method annotated @ReturnThis, or an override of a same-file supertype method that is.
func returnThisApplies(ctx *api.Context, fn uint32) bool {
	file := ctx.File
	if _, ok := annotationNamed(file, fn, returnThisFQN); ok {
		return true
	}
	isOverride := declHasModifier(file, fn, "override")
	if file.Language == scanner.LangJava {
		_, isOverride = annotationNamed(file, fn, "java.lang.Override")
		// java.lang is imported implicitly: @Override is java.lang.Override unless an import says otherwise.
		if !isOverride {
			_, isOverride = annotationNamed(file, fn, "Override")
			if imported, ok := lintImportsOf(file).bySimple["Override"]; ok && imported != "java.lang.Override" {
				isOverride = false
			}
		}
	}
	if !isOverride {
		return false
	}
	name, params := recyclerName(file, fn), returnThisParamTypes(file, fn)
	cls := recyclerEnclosingClass(file, fn)
	if cls == 0 {
		return false
	}
	// Every supertype a class names counts, breadth first, as far as eight levels up. Each level carries what its
	// class's type parameters stand for in the overriding class, so set(value: Int) in a Setter<Int> overrides
	// set(value: T).
	type returnThisLevel struct {
		decl  uint32
		subst map[string]string
	}
	seen := map[uint32]bool{cls: true}
	level := []returnThisLevel{{decl: cls}}
	for depth := 0; depth < 8 && len(level) > 0; depth++ {
		var next []returnThisLevel
		for _, c := range level {
			for _, st := range returnThisSupertypes(file, c.decl) {
				// A Java interface is an interface_declaration; Kotlin parses every class and interface as a class.
				decl := lintSameFileClassOrObjectJS(file, st.simple)
				if decl == 0 || seen[decl] {
					continue
				}
				seen[decl] = true
				subst := returnThisSubstitution(file, decl, st.args, c.subst)
				if returnThisDeclares(file, decl, name, params, subst) {
					return true
				}
				next = append(next, returnThisLevel{decl: decl, subst: subst})
			}
		}
		level = next
	}
	return false
}

// returnThisSuper is a supertype a class names: its simple name and its type arguments, normalized by
// returnThisTypeText.
type returnThisSuper struct {
	simple string
	args   []string
}

// returnThisSupertypes returns the direct supertypes of a class, interface or object: for Java the superclass and the
// interfaces it implements, or that an interface extends.
func returnThisSupertypes(file *scanner.File, cls uint32) []returnThisSuper {
	var types []uint32
	if file.Language != scanner.LangJava {
		for child := file.FlatFirstChild(cls); child != 0; child = file.FlatNextSib(child) {
			switch file.FlatType(child) {
			case "delegation_specifier":
				types = append(types, returnThisDelegationType(file, child))
			case "delegation_specifiers":
				for spec := file.FlatFirstChild(child); spec != 0; spec = file.FlatNextSib(spec) {
					if file.FlatType(spec) == "delegation_specifier" {
						types = append(types, returnThisDelegationType(file, spec))
					}
				}
			}
		}
	} else {
		lists := []uint32{cls}
		if file.FlatType(cls) != "object_creation_expression" {
			lists = lists[:0]
			if sc, ok := file.FlatFindChild(cls, "superclass"); ok {
				lists = append(lists, sc)
			}
			for _, kind := range []string{"super_interfaces", "extends_interfaces"} {
				if list, ok := file.FlatFindChild(cls, kind); ok {
					if t, ok := file.FlatFindChild(list, "type_list"); ok {
						list = t
					}
					lists = append(lists, list)
				}
			}
		}
		for _, list := range lists {
			for t := file.FlatFirstChild(list); t != 0; t = file.FlatNextSib(t) {
				switch file.FlatType(t) {
				case "type_identifier", "scoped_type_identifier", "generic_type":
					types = append(types, t)
				}
			}
		}
	}
	var out []returnThisSuper
	for _, t := range types {
		if t == 0 {
			continue
		}
		name := file.FlatNodeText(t)
		if i := strings.Index(name, "<"); i >= 0 {
			name = name[:i]
		}
		st := returnThisSuper{simple: androidSimpleName(strings.TrimSpace(name))}
		if args, ok := file.FlatFindChild(t, "type_arguments"); ok {
			for a := file.FlatFirstChild(args); a != 0; a = file.FlatNextSib(a) {
				if file.FlatIsNamed(a) && !returnThisIsComment(file, a) {
					st.args = append(st.args, returnThisTypeText(file.FlatNodeText(a)))
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// returnThisDelegationType returns the user_type of a Kotlin supertype, written alone or as a constructor call.
func returnThisDelegationType(file *scanner.File, spec uint32) uint32 {
	if ut, ok := file.FlatFindChild(spec, "user_type"); ok {
		return ut
	}
	if call, ok := file.FlatFindChild(spec, "constructor_invocation"); ok {
		ut, _ := file.FlatFindChild(call, "user_type")
		return ut
	}
	return 0
}

func returnThisIsComment(file *scanner.File, n uint32) bool {
	switch file.FlatType(n) {
	case "line_comment", "block_comment", "multiline_comment":
		return true
	}
	return false
}

// returnThisSubstitution maps the type parameters of decl to the type arguments a subclass wrote for them, themselves
// rewritten through the subclass's own substitution. A raw Java supertype erases each parameter to its first bound, or
// Object.
func returnThisSubstitution(file *scanner.File, decl uint32, args []string, outer map[string]string) map[string]string {
	tps, ok := file.FlatFindChild(decl, "type_parameters")
	if !ok {
		return nil
	}
	subst := map[string]string{}
	i := 0
	for tp := file.FlatFirstChild(tps); tp != 0; tp = file.FlatNextSib(tp) {
		if file.FlatType(tp) != "type_parameter" {
			continue
		}
		id, ok := file.FlatFindChild(tp, "type_identifier")
		if !ok {
			continue
		}
		switch {
		case i < len(args):
			subst[file.FlatNodeText(id)] = returnThisSubstitute(args[i], outer)
		case len(args) == 0 && file.Language == scanner.LangJava:
			erased := "Object"
			if bound, ok := file.FlatFindChild(tp, "type_bound"); ok {
				for b := file.FlatFirstChild(bound); b != 0; b = file.FlatNextSib(b) {
					if file.FlatIsNamed(b) {
						erased = file.FlatNodeText(b)
						if j := strings.Index(erased, "<"); j >= 0 {
							erased = erased[:j]
						}
						break
					}
				}
			}
			subst[file.FlatNodeText(id)] = returnThisTypeText(erased)
		}
		i++
	}
	return subst
}

// returnThisSubstitute rewrites each type-parameter name in a type normalized by returnThisTypeText, skipping the
// segments of qualified names; a nullable parameter given a nullable type stays singly nullable.
func returnThisSubstitute(typ string, subst map[string]string) string {
	if len(subst) == 0 {
		return typ
	}
	var b strings.Builder
	for i := 0; i < len(typ); {
		j := i
		for j < len(typ) && (typ[j] == '_' || typ[j] == '$' || typ[j] >= '0' && typ[j] <= '9' ||
			typ[j] >= 'a' && typ[j] <= 'z' || typ[j] >= 'A' && typ[j] <= 'Z') {
			j++
		}
		if j == i {
			b.WriteByte(typ[i])
			i++
			continue
		}
		word := typ[i:j]
		if to, ok := subst[word]; ok && (i == 0 || typ[i-1] != '.') && (j == len(typ) || typ[j] != '.') {
			word = to
			if strings.HasSuffix(to, "?") && j < len(typ) && typ[j] == '?' {
				word = strings.TrimSuffix(to, "?")
			}
		}
		b.WriteString(word)
		i = j
	}
	return b.String()
}

// returnThisDeclares reports a method of the class or interface annotated @ReturnThis with the name and parameter
// types given, its own type parameters read through subst: an override of an overload with other parameters doesn't
// inherit the annotation.
func returnThisDeclares(file *scanner.File, decl uint32, name string, params []string, subst map[string]string) bool {
	for _, kind := range []string{"class_body", "interface_body"} {
		body, ok := file.FlatFindChild(decl, kind)
		if !ok {
			continue
		}
		for m := file.FlatFirstChild(body); m != 0; m = file.FlatNextSib(m) {
			if t := file.FlatType(m); (t == "function_declaration" || t == "method_declaration") && recyclerName(file, m) == name &&
				returnThisParamsMatch(file, m, params, subst) {
				if _, ok := annotationNamed(file, m, returnThisFQN); ok {
					return true
				}
			}
		}
	}
	return false
}

// returnThisParamsMatch compares a supertype method's parameter types, its class's type parameters substituted, with
// an override's. A type parameter the method declares itself shadows the class's.
func returnThisParamsMatch(file *scanner.File, m uint32, params []string, subst map[string]string) bool {
	own := returnThisParamTypes(file, m)
	if len(own) != len(params) {
		return false
	}
	if tps, ok := file.FlatFindChild(m, "type_parameters"); ok && len(subst) > 0 {
		subst = maps.Clone(subst)
		file.FlatWalkNodes(tps, "type_parameter", func(tp uint32) {
			if id, ok := file.FlatFindChild(tp, "type_identifier"); ok {
				delete(subst, file.FlatNodeText(id))
			}
		})
	}
	for i, typ := range own {
		got := returnThisSubstitute(typ, subst)
		if file.Language != scanner.LangJava {
			// The substituted type arguments are spelled as the subclass wrote them, variance included.
			got = returnThisDropVariance(got)
		}
		if got != params[i] {
			return false
		}
	}
	return true
}

// returnThisTypeText normalizes a type as written: whitespace goes, except one space between two words, so a
// use-site variance or wildcard bound stays apart from its type (`List<out T>`, `Comparator<in T>`, Java
// `List<? extends T>`) and returnThisSubstitute still sees T.
func returnThisTypeText(text string) string {
	var b strings.Builder
	for _, field := range strings.Fields(text) {
		if b.Len() > 0 && returnThisWordByte(b.String()[b.Len()-1]) && returnThisWordByte(field[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(field)
	}
	return b.String()
}

// returnThisVarianceRe matches a Kotlin use-site variance keyword opening a type argument.
var returnThisVarianceRe = lazyre.New(`([<,])(?:out|in) `)

// returnThisDropVariance removes use-site variance (`List<out T>`, `Comparable<in T>`) from a Kotlin type: an override
// may spell a parameter with or without it, as Kotlin matches the overridden method's type either way.
func returnThisDropVariance(typ string) string {
	return returnThisVarianceRe.ReplaceAllString(typ, "$1")
}

func returnThisWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// returnThisParamTypes returns the declared type of each parameter, normalized by returnThisTypeText: a Kotlin
// parameter's type after its name, a Java formal parameter's type before it.
func returnThisParamTypes(file *scanner.File, fn uint32) []string {
	params := recyclerParams(file, fn)
	// The method's own type parameters are named by position, so `<T> f(x: T)` overrides `<U> f(x: U)`.
	own := map[string]string{}
	if tps, ok := file.FlatFindChild(fn, "type_parameters"); ok {
		i := 0
		for tp := file.FlatFirstChild(tps); tp != 0; tp = file.FlatNextSib(tp) {
			if file.FlatType(tp) != "type_parameter" {
				continue
			}
			if id, ok := file.FlatFindChild(tp, "type_identifier"); ok {
				own[file.FlatNodeText(id)] = fmt.Sprintf("$tp%d", i)
			}
			i++
		}
	}
	types := make([]string, 0, len(params))
	for _, p := range params {
		name := recyclerParamNameNode(file, p)
		var typ strings.Builder
		for c := file.FlatFirstChild(p); c != 0; c = file.FlatNextSib(c) {
			if c == name || !file.FlatIsNamed(c) {
				continue
			}
			switch file.FlatType(c) {
			case "modifiers", "parameter_modifiers", "annotation", "marker_annotation", "line_comment", "block_comment", "multiline_comment":
				continue
			}
			typ.WriteString(returnThisTypeText(file.FlatNodeText(c)))
		}
		text := returnThisSubstitute(typ.String(), own)
		if file.Language != scanner.LangJava {
			text = returnThisDropVariance(text)
		}
		types = append(types, text)
	}
	return types
}

// returnThisLeadingComment returns the first of the comments right above a declaration, with no blank line between
// them and it, or the declaration itself.
func returnThisLeadingComment(file *scanner.File, decl uint32) uint32 {
	start := decl
	for prev, ok := file.FlatPrevSibling(start); ok; prev, ok = file.FlatPrevSibling(prev) {
		switch file.FlatType(prev) {
		case "line_comment", "multiline_comment", "block_comment":
		default:
			return start
		}
		gap := file.Content[file.FlatEndByte(prev):file.FlatStartByte(start)]
		if bytes.Count(gap, []byte("\n")) > 1 {
			return start
		}
		start = prev
	}
	return start
}

// returnThisVisit calls visit for each return that targets the function: labeled returns, nested functions, Java
// lambdas and classes are skipped, as UAST's jump targets and Lint's visitClass skip them.
func returnThisVisit(file *scanner.File, body uint32, visit func(uint32)) {
	var walk func(n uint32)
	walk = func(n uint32) {
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "function_declaration", "anonymous_function", "method_declaration", "lambda_expression",
				"class_declaration", "object_literal", "object_declaration", "class_body":
				continue
			case "jump_expression":
				text := strings.TrimSpace(file.FlatNodeText(c))
				if strings.HasPrefix(text, "return") && !strings.HasPrefix(text, "return@") {
					visit(c)
				}
			case "return_statement":
				visit(c)
			}
			walk(c)
		}
	}
	walk(body)
}

func returnThisReturnsThis(file *scanner.File, ret uint32) bool {
	expr := file.FlatNamedChild(ret, 0)
	// Kotlin parses `this` as this_expression, Java as this.
	return expr != 0 && (file.FlatType(expr) == "this_expression" || file.FlatType(expr) == "this")
}

// ---------------------------------------------------------------------------
// UseSdkSuppress
// ---------------------------------------------------------------------------

var requiresAPIAnnotations = []string{"androidx.annotation.RequiresApi", "android.support.annotation.RequiresApi"}

func (r *UseSdkSuppressRule) check(ctx *api.Context) {
	file := ctx.File
	decl := ctx.Idx
	if !isProjectTestFile(ctx, file.Path) || !bytes.Contains(file.Content, requiresAPIBytes) {
		return
	}
	var ann uint32
	for _, fqn := range requiresAPIAnnotations {
		if a, ok := annotationNamed(file, decl, fqn); ok {
			ann = a
			break
		}
	}
	if ann == 0 || !sdkSuppressIsPublic(file, decl) {
		return
	}
	switch file.FlatType(decl) {
	case "function_declaration", "method_declaration":
		if !sdkSuppressIsTest(file, decl) && !sdkSuppressIsTestCaseMethod(file, decl) {
			return
		}
	default:
		if !sdkSuppressIsTestCase(file, decl, 0) && !sdkSuppressHasTestMethod(file, decl) {
			return
		}
	}
	ctx.Emit(lintFindingAtNode(ctx, ann, "", "Don't use @RequiresApi from tests; use @SdkSuppress on `"+
		sdkSuppressName(file, decl)+"` instead"))
}

func sdkSuppressName(file *scanner.File, decl uint32) string {
	if n := recyclerName(file, decl); n != "" {
		return n
	}
	for _, t := range []string{"type_identifier", "identifier"} {
		if n, ok := file.FlatFindChild(decl, t); ok {
			return file.FlatNodeText(n)
		}
	}
	return ""
}

// sdkSuppressIsPublic reports Kotlin declarations without a narrowing visibility and Java ones marked public.
func sdkSuppressIsPublic(file *scanner.File, decl uint32) bool {
	if file.Language == scanner.LangJava {
		return declHasModifier(file, decl, "public")
	}
	return !declHasModifier(file, decl, "private") && !declHasModifier(file, decl, "protected") &&
		!declHasModifier(file, decl, "internal")
}

func sdkSuppressIsTest(file *scanner.File, fn uint32) bool {
	_, ok := annotationNamed(file, fn, "org.junit.Test")
	return ok
}

func sdkSuppressIsTestCaseMethod(file *scanner.File, fn uint32) bool {
	if !strings.HasPrefix(recyclerName(file, fn), "test") {
		return false
	}
	cls := recyclerEnclosingClass(file, fn)
	return cls != 0 && sdkSuppressIsTestCase(file, cls, 0)
}

// sdkSuppressIsTestCase reports a class extending junit.framework.TestCase, directly or through same-file classes.
func sdkSuppressIsTestCase(file *scanner.File, cls uint32, depth int) bool {
	if depth > 6 {
		return false
	}
	for _, ref := range lintDirectSupertypeRefs(file, cls) {
		if lintTypeRefMatches(file, ref.name, "junit.framework.TestCase") {
			return true
		}
		if decl := lintSameFileClass(file, ref.simple); decl != 0 && decl != cls && sdkSuppressIsTestCase(file, decl, depth+1) {
			return true
		}
	}
	return false
}

func sdkSuppressHasTestMethod(file *scanner.File, cls uint32) bool {
	body, ok := file.FlatFindChild(cls, "class_body")
	if !ok {
		return false
	}
	for m := file.FlatFirstChild(body); m != 0; m = file.FlatNextSib(m) {
		if t := file.FlatType(m); (t == "function_declaration" || t == "method_declaration") && sdkSuppressIsTest(file, m) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// AnnotateVersionCheck
// ---------------------------------------------------------------------------

const checksSdkIntAtLeastFQN = "androidx.annotation.ChecksSdkIntAtLeast"

func (r *AnnotateVersionCheckRule) check(ctx *api.Context) {
	file := ctx.File
	cmp := ctx.Idx
	op, left, right, ok := versionCheckComparison(file, cmp)
	if !ok || (op != ">" && op != ">=") || !versionCheckIsSdkInt(file, left) || !versionCheckInLibrary(file) {
		return
	}
	parent := versionCheckParent(file, cmp)
	if parent == 0 {
		return
	}
	// SDK_INT > 36 && SDK_INT_FULL >= ... counts as one check; any other && does not.
	if t := file.FlatType(parent); t == "conjunction_expression" || (t == "binary_expression" && strings.Contains(file.FlatNodeText(parent), "&&")) {
		l, rr := file.FlatNamedChild(parent, 0), file.FlatNamedChild(parent, file.FlatNamedChildCount(parent)-1)
		switch {
		case l == cmp && strings.Contains(file.FlatNodeText(rr), "SDK_INT_FULL"):
			return
		case rr == cmp:
			if parent = versionCheckParent(file, parent); parent == 0 {
				return
			}
		default:
			return
		}
	}
	atLeast, code, param := versionCheckAPI(file, right, op == ">=")
	switch file.FlatType(parent) {
	case "property_declaration", "variable_declarator":
		decl, at := parent, uint32(0)
		if file.FlatType(parent) == "variable_declarator" {
			// `boolean ALWAYS = true, SUPPORTED = SDK_INT >= 26;` is reported at the field the check initializes.
			decl, _ = file.FlatParent(parent)
			at = recyclerParamNameNode(file, parent)
		}
		if atLeast > 0 && versionCheckFieldIsPublic(file, decl) {
			r.report(ctx, decl, at, atLeast, "field", "ChecksSdkIntAtLeast(api="+code+")")
		}
	case "jump_expression", "return_statement", "function_body":
		fn := versionCheckSingleStatementMethod(file, parent)
		if fn != 0 {
			r.reportMethod(ctx, fn, atLeast, code, param, -1)
		}
	case "if_expression", "if_statement":
		param, fn := versionCheckLambdaParam(file, parent)
		if fn != 0 && param >= 0 {
			r.reportMethod(ctx, fn, atLeast, code, -1, param)
		}
	}
}

func (r *AnnotateVersionCheckRule) reportMethod(ctx *api.Context, fn uint32, atLeast int, code string, param, lambda int) {
	file := ctx.File
	if !sdkSuppressIsPublic(file, fn) {
		return
	}
	suffix := ""
	if lambda >= 0 {
		suffix = ", lambda=" + strconv.Itoa(lambda)
	}
	switch {
	case atLeast > 0:
		r.report(ctx, fn, 0, atLeast, "method", "@ChecksSdkIntAtLeast(api="+code+suffix+")")
	case param >= 0:
		if _, ok := annotationNamed(file, fn, checksSdkIntAtLeastFQN); !ok {
			ctx.Emit(lintFindingAtNode(ctx, versionCheckNameNode(file, fn), "",
				"This method should be annotated with `@ChecksSdkIntAtLeast(parameter="+strconv.Itoa(param)+suffix+")`"))
		}
	}
}

// report emits the missing-annotation finding at at (the declaration's name when 0), or the discrepancy finding when
// the annotation names another level.
func (r *AnnotateVersionCheckRule) report(ctx *api.Context, decl, at uint32, atLeast int, kind, args string) {
	file := ctx.File
	if ann, ok := annotationNamed(file, decl, checksSdkIntAtLeastFQN); ok {
		if declared, ok := versionCheckAnnotationAPI(file, ann); ok && declared != atLeast {
			ctx.Emit(lintFindingAtNode(ctx, ann, "", fmt.Sprintf("API level discrepancy: annotation says %d and code checks %d", declared, atLeast)))
		}
		return
	}
	if at == 0 {
		at = versionCheckNameNode(file, decl)
	}
	ctx.Emit(lintFindingAtNode(ctx, at, "", "This "+kind+" should be annotated with `"+args+"`"))
}

// versionCheckComparison splits a Kotlin comparison or a Java relational binary expression.
func versionCheckComparison(file *scanner.File, n uint32) (op string, left, right uint32, ok bool) {
	switch file.FlatType(n) {
	case "comparison_expression", "binary_expression":
	default:
		return "", 0, 0, false
	}
	if file.FlatNamedChildCount(n) != 2 {
		return "", 0, 0, false
	}
	left, right = file.FlatNamedChild(n, 0), file.FlatNamedChild(n, 1)
	op = strings.TrimSpace(string(file.Content[file.FlatEndByte(left):file.FlatStartByte(right)]))
	return op, trimSkipParens(file, left), trimSkipParens(file, right), true
}

// versionCheckIsSdkInt reports android.os.Build.VERSION.SDK_INT written fully, as Build.VERSION.SDK_INT, VERSION.SDK_INT
// or an imported SDK_INT.
func versionCheckIsSdkInt(file *scanner.File, n uint32) bool {
	text := strings.Join(strings.Fields(file.FlatNodeText(n)), "")
	switch text {
	case "android.os.Build.VERSION.SDK_INT":
		return true
	case "Build.VERSION.SDK_INT":
		return lintTypeRefMatches(file, "Build", "android.os.Build")
	case "VERSION.SDK_INT":
		return lintTypeRefMatches(file, "VERSION", "android.os.Build.VERSION")
	case "SDK_INT":
		return lintImportsOf(file).bySimple["SDK_INT"] == "android.os.Build.VERSION.SDK_INT" && !versionCheckSdkIntShadowed(file, n)
	}
	return false
}

// versionCheckSdkIntShadowed reports a bare SDK_INT that names a local, a parameter of an enclosing function or
// lambda, or a property or field of an enclosing class: each wins over an imported name in Kotlin and Java alike.
func versionCheckSdkIntShadowed(file *scanner.File, use uint32) bool {
	const name = "SDK_INT"
	if lintLocalDeclarationBefore(file, use, name) != 0 {
		return true
	}
	for n, ok := file.FlatParent(use); ok; n, ok = file.FlatParent(n) {
		switch file.FlatType(n) {
		case "function_declaration", "method_declaration", "constructor_declaration", "anonymous_function", "secondary_constructor":
			for _, p := range recyclerParams(file, n) {
				if recyclerName(file, p) == name {
					return true
				}
			}
		case "lambda_literal", "lambda_expression":
			if strings.Contains(versionCheckLambdaParamsText(file, n), name) {
				return true
			}
		case "class_body":
			for m := file.FlatFirstChild(n); m != 0; m = file.FlatNextSib(m) {
				switch file.FlatType(m) {
				case "property_declaration":
					if vd, ok := file.FlatFindChild(m, "variable_declaration"); ok && lintDeclaredName(file, vd) == name {
						return true
					}
				case "field_declaration":
					for vd := file.FlatFirstChild(m); vd != 0; vd = file.FlatNextSib(vd) {
						if file.FlatType(vd) == "variable_declarator" && recyclerName(file, vd) == name {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// versionCheckLambdaParamsText returns the parameter list of a Kotlin or Java lambda, the text before its arrow.
func versionCheckLambdaParamsText(file *scanner.File, lambda uint32) string {
	text := file.FlatNodeText(lambda)
	if i := strings.Index(text, "->"); i >= 0 {
		return strings.TrimPrefix(strings.TrimSpace(text[:i]), "{")
	}
	return ""
}

// versionCheckInLibrary reports a file in an Android library module, where Lint asks for the annotation; an app
// module has the method bodies in source anyway. The module's build script must apply the library plugin.
func versionCheckInLibrary(file *scanner.File) bool {
	root := workModuleRoot(file.Path, map[string]string{})
	if root == "" {
		return false
	}
	// The verdict reads the build script and catalogs on disk, so it lasts one request: the LSP, the daemon and MCP
	// keep the cache across requests, and a module switched to the application plugin must stop reporting.
	return filefacts.RequestFact(fileFactsCache(), root, slotVersionCheckLibrary, func() bool {
		return readModuleIsLibrary(root)
	})
}

// slotVersionCheckLibrary memoizes versionCheckInLibrary per module directory for one request.
const slotVersionCheckLibrary = "lintVersionCheckLibrary"

func readModuleIsLibrary(root string) bool {
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		ids := ModulePluginIDs(catalogDiscovery(fileFactsCache()), LoadCatalogPluginTables, root, string(data))
		return appliesAndroidPlugin(ids, "library") && !appliesAndroidPlugin(ids, "application")
	}
	return false
}

// modulePluginIDPattern matches a plugin a build script applies by id: `id("x")`, `id 'x'`, `apply(plugin = "x")` and
// `apply plugin: 'x'`.
var modulePluginIDPattern = lazyre.New(`\b(?:id|apply\s*\(?\s*plugin\s*[:=])\s*\(?\s*["']([^"']+)["']`)

// ModulePluginIDs returns the ids of the plugins a module's build script applies: by id, and through version-catalog
// aliases resolved by BuildScriptPluginIDs. Comments don't count, and neither do other strings, such as a dependency
// on project(":core-application"). The pipeline folds the result into the per-file cache key, so a rule that reads a
// module's plugins must read them through this function.
func ModulePluginIDs(discovery *librarymodel.CatalogDiscovery, load func([]librarymodel.CatalogSource) CatalogPluginTables, moduleDir, buildScript string) []string {
	code := gradleWithoutComments(buildScript)
	var ids []string
	for _, m := range modulePluginIDPattern.Re().FindAllStringSubmatch(code, -1) {
		ids = append(ids, m[1])
	}
	return append(ids, BuildScriptPluginIDs(discovery, load, moduleDir, code)...)
}

// appliesAndroidPlugin reports a plugin id that is com.android.<kind> or one of its sub-plugins, or a convention plugin
// whose id ends in .<kind> or -<kind>, such as nowinandroid.android.library. A JVM plugin is no Android one: Gradle's
// java-library, or a convention id with a jvm or java segment, such as nowinandroid.jvm.library.
func appliesAndroidPlugin(ids []string, kind string) bool {
	for _, id := range ids {
		if strings.HasPrefix(id, "com.android."+kind+".") {
			return true
		}
		if (id == kind || strings.HasSuffix(id, "."+kind) || strings.HasSuffix(id, "-"+kind)) && !jvmPluginID(id) {
			return true
		}
	}
	return false
}

// jvmPluginID reports a plugin id with a jvm or java segment, split at dots and dashes: java-library,
// nowinandroid.jvm.library, buildlogic.kotlin-jvm-library. com.android.* ids never reach it.
func jvmPluginID(id string) bool {
	for _, seg := range strings.FieldsFunc(id, func(r rune) bool { return r == '.' || r == '-' }) {
		if seg == "jvm" || seg == "java" {
			return true
		}
	}
	return false
}

// versionCheckParent returns the expression's parent, skipping parentheses.
func versionCheckParent(file *scanner.File, n uint32) uint32 {
	for {
		p, ok := file.FlatParent(n)
		if !ok {
			return 0
		}
		if file.FlatType(p) != "parenthesized_expression" {
			return p
		}
		n = p
	}
}

// versionCheckAPI evaluates the level operand: the checked level (one more for `>`), the code Lint prints for it
// (the operand's source for `>=` with a constant reference, else the VERSION_CODES field), and the parameter index
// when the operand is a parameter of the enclosing function.
func versionCheckAPI(file *scanner.File, operand uint32, orEqual bool) (atLeast int, code string, param int) {
	param = -1
	text := strings.TrimSpace(file.FlatNodeText(operand))
	v, ok := lintEvalInt(file, operand, sdkVersionCodes)
	if i := strings.LastIndex(text, "VERSION_CODES."); !ok && i >= 0 {
		if lvl, known := versionCodeLevels[text[i+len("VERSION_CODES."):]]; known {
			v, ok = int64(lvl), true
		}
	}
	if !ok {
		if lintIdentOnly(text) {
			if fn, _ := flatEnclosingCallable(file, operand); fn != 0 {
				for i, p := range recyclerParams(file, fn) {
					if recyclerName(file, p) == text {
						param = i
					}
				}
			}
		}
		return 0, "", param
	}
	atLeast = int(v)
	if !orEqual {
		atLeast++
	}
	if orEqual && file.FlatType(operand) != "integer_literal" && file.FlatType(operand) != "decimal_integer_literal" {
		return atLeast, text, -1
	}
	return atLeast, versionCodeField(atLeast), -1
}

// versionCodeField returns android.os.Build.VERSION_CODES.<NAME> for a level, or the number when it has no name.
func versionCodeField(level int) string {
	for name, l := range versionCodeLevels {
		if l == level {
			return "android.os.Build.VERSION_CODES." + name
		}
	}
	return strconv.Itoa(level)
}

func versionCheckAnnotationAPI(file *scanner.File, ann uint32) (int, bool) {
	text := file.FlatNodeText(ann)
	i := strings.Index(text, "api")
	if i < 0 {
		return 0, false
	}
	rest := strings.TrimSpace(text[i+3:])
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "="))
	end := strings.IndexAny(rest, ",)")
	if end < 0 {
		return 0, false
	}
	value := strings.TrimSpace(rest[:end])
	if n, err := strconv.Atoi(value); err == nil {
		return n, true
	}
	if j := strings.LastIndex(value, "VERSION_CODES."); j >= 0 {
		if lvl, ok := versionCodeLevels[value[j+len("VERSION_CODES."):]]; ok {
			return lvl, true
		}
	}
	return 0, false
}

// versionCheckFieldIsPublic reports a public Java field, or a Kotlin property compiled to a public field
// (@JvmField or const) outside a function body.
func versionCheckFieldIsPublic(file *scanner.File, decl uint32) bool {
	switch file.FlatType(decl) {
	case "field_declaration":
		return declHasModifier(file, decl, "public")
	case "property_declaration":
		if p, ok := file.FlatParent(decl); !ok || (file.FlatType(p) != "class_body" && file.FlatType(p) != "source_file") {
			return false
		}
		_, jvmField := annotationNamed(file, decl, "kotlin.jvm.JvmField")
		return sdkSuppressIsPublic(file, decl) && (jvmField || declHasModifier(file, decl, "const"))
	}
	return false
}

// versionCheckSingleStatementMethod returns the function whose body is only the return (or expression body) holding
// the comparison.
func versionCheckSingleStatementMethod(file *scanner.File, parent uint32) uint32 {
	if file.FlatType(parent) == "function_body" {
		if fn, ok := file.FlatParent(parent); ok && file.FlatType(fn) == "function_declaration" {
			return versionCheckNonLocal(file, fn)
		}
		return 0
	}
	if t := file.FlatType(parent); t == "jump_expression" && !strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(parent)), "return") {
		return 0
	}
	block, ok := file.FlatParent(parent)
	if ok && file.FlatType(block) == "statements" {
		block, ok = file.FlatParent(block)
	}
	if !ok || versionCheckStatementCount(file, versionCheckStatements(file, block)) != 1 {
		return 0
	}
	fn, ok := file.FlatParent(block)
	if ok && file.FlatType(fn) == "function_body" {
		fn, ok = file.FlatParent(fn)
	}
	if !ok || (file.FlatType(fn) != "function_declaration" && file.FlatType(fn) != "method_declaration") {
		return 0
	}
	return versionCheckNonLocal(file, fn)
}

// versionCheckNonLocal returns fn unless it is a local function, which is not API Lint asks to annotate.
func versionCheckNonLocal(file *scanner.File, fn uint32) uint32 {
	if p, ok := file.FlatParent(fn); ok && file.FlatType(p) == "statements" {
		return 0
	}
	return fn
}

// versionCheckStatementCount counts the statements of a block, leaving out comments.
func versionCheckStatementCount(file *scanner.File, block uint32) int {
	n := 0
	for c := file.FlatFirstChild(block); c != 0; c = file.FlatNextSib(c) {
		if t := file.FlatType(c); file.FlatIsNamed(c) && t != "line_comment" && t != "block_comment" && t != "multiline_comment" {
			n++
		}
	}
	return n
}

func versionCheckStatements(file *scanner.File, block uint32) uint32 {
	if s, ok := file.FlatFindChild(block, "statements"); ok {
		return s
	}
	return block
}

// versionCheckLambdaParam handles `if (SDK_INT >= N) { param.call() }` as the body of a function: it returns the index
// of the lambda-typed parameter called first in the branch and the function.
func versionCheckLambdaParam(file *scanner.File, ifNode uint32) (int, uint32) {
	first := trimSkipParens(file, versionCheckIfFirstStatement(file, ifNode))
	recv := ""
	switch file.FlatType(first) {
	case "call_expression", "method_invocation":
		if call, ok := lintCallAt(file, first); ok && call.ReceiverNode != 0 {
			recv = strings.TrimSpace(call.ReceiverText)
		} else if ok && file.Language == scanner.LangKotlin {
			// `block()` invokes a function-typed parameter directly.
			recv = call.Name
		}
	}
	if !lintIdentOnly(recv) {
		return -1, 0
	}
	fn := versionCheckSingleStatementMethod(file, ifNode)
	if fn == 0 {
		// The if may also be followed by a return.
		fn = versionCheckIfThenReturnMethod(file, ifNode)
	}
	if fn == 0 {
		return -1, 0
	}
	for i, p := range recyclerParams(file, fn) {
		if recyclerName(file, p) == recv && versionCheckIsLambdaType(lintChildTypeText(file, p), file.FlatNodeText(p)) {
			return i, fn
		}
	}
	return -1, 0
}

// versionCheckIfFirstStatement returns the first statement of an if's then branch, with or without braces. A Java
// expression statement counts as its expression, so `r.run();` is the call.
func versionCheckIfFirstStatement(file *scanner.File, ifNode uint32) uint32 {
	if file.Language == scanner.LangJava {
		// An if_statement's named children are the condition, the consequence and the alternative.
		then := file.FlatNamedChild(ifNode, 1)
		if file.FlatType(then) == "block" {
			then = versionCheckFirstStatement(file, then)
		}
		if file.FlatType(then) == "expression_statement" {
			then = file.FlatNamedChild(then, 0)
		}
		return then
	}
	for c := file.FlatFirstChild(ifNode); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "control_structure_body" {
			if b, ok := file.FlatFindChild(c, "statements"); ok {
				return versionCheckFirstStatement(file, b)
			}
			return versionCheckFirstStatement(file, c)
		}
	}
	return 0
}

// versionCheckFirstStatement returns the first named child of a block that is not a comment.
func versionCheckFirstStatement(file *scanner.File, block uint32) uint32 {
	for c := file.FlatFirstChild(block); c != 0; c = file.FlatNextSib(c) {
		if t := file.FlatType(c); file.FlatIsNamed(c) && t != "line_comment" && t != "block_comment" && t != "multiline_comment" {
			return c
		}
	}
	return 0
}

func versionCheckIfThenReturnMethod(file *scanner.File, ifNode uint32) uint32 {
	block, ok := file.FlatParent(ifNode)
	if !ok {
		return 0
	}
	stmts := versionCheckStatements(file, block)
	if file.FlatNamedChildCount(stmts) != 2 || file.FlatNamedChild(stmts, 0) != ifNode {
		return 0
	}
	second := file.FlatNamedChild(stmts, 1)
	isReturn := file.FlatType(second) == "return_statement" ||
		(file.FlatType(second) == "jump_expression" && strings.HasPrefix(file.FlatNodeText(second), "return"))
	if !isReturn {
		return 0
	}
	if b := block; file.FlatType(b) == "statements" {
		block, _ = file.FlatParent(b)
	}
	fn, ok := file.FlatParent(block)
	if ok && file.FlatType(fn) == "function_body" {
		fn, ok = file.FlatParent(fn)
	}
	if !ok {
		return 0
	}
	return fn
}

// versionCheckIsLambdaType mirrors isLambdaType for the types a parameter declares: Runnable, Kotlin function types and
// the java.util.function interfaces.
func versionCheckIsLambdaType(typ, paramText string) bool {
	if strings.Contains(paramText, "->") {
		return true
	}
	switch typ {
	case "Runnable", "java.lang.Runnable", "Function", "java.util.function.Function", "Supplier", "Consumer", "Callable":
		return true
	}
	return strings.HasPrefix(typ, "Function") || strings.HasPrefix(typ, "kotlin.jvm.functions.Function")
}

func versionCheckNameNode(file *scanner.File, decl uint32) uint32 {
	switch file.FlatType(decl) {
	case "property_declaration":
		if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok {
			return recyclerParamNameNode(file, vd)
		}
	case "field_declaration":
		if vd, ok := file.FlatFindChild(decl, "variable_declarator"); ok {
			return recyclerParamNameNode(file, vd)
		}
	}
	return recyclerParamNameNode(file, decl)
}
