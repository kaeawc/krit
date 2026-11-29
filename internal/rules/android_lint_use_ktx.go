package rules

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/kaeawc/krit/internal/analyzers/nullflow"
	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's UseKtxDetector (UseKtx), method extensions: a Kotlin call of an SDK or androidx
// method that a KTX extension replaces (`Uri.parse(s)` -> `s.toUri()`, `menu.size() == 0` -> `menu.isEmpty()`,
// `view.visibility == View.VISIBLE` -> `view.isVisible`). As in Lint, the call must resolve to the extension's
// overload, the argument that becomes the receiver must be definitely non-null, the file must not declare or import
// another symbol of the extension's name, and the extension's library must be on the classpath. Lint's block
// extensions (SharedPreferences.edit, obtainStyledAttributes, SQLiteDatabase transactions, Canvas.save) are not
// ported.

// UseKtxRule mirrors Lint's UseKtx.
type UseKtxRule struct {
	AndroidRule
}

// Confidence reports a medium-high base confidence: the overload, receiver nullability and library presence are
// proven from source, and the rule abstains where they are not.
func (r *UseKtxRule) Confidence() float64 { return api.ConfidenceMediumHigh }

// useKtxNodeTypes are the calls, and the comparisons whose left side reads a Kotlin property for a Java getter
// (`group.childCount == 0`).
var useKtxNodeTypes = []string{"call_expression", "equality_expression", "comparison_expression"}

var (
	// ktxCoreCoordinates bring androidx.core:core-ktx onto the compile classpath, declared or through a compile-scope
	// dependency (activity and navigation through lifecycle-viewmodel-savedstate, fragment directly, appcompat and
	// material through activity).
	ktxCoreCoordinates = []librarymodel.Coordinate{
		{Group: "androidx.core", Name: "core-ktx"},
		{Group: "androidx.activity", Name: "activity"}, {Group: "androidx.activity", Name: "activity-ktx"},
		{Group: "androidx.activity", Name: "activity-compose"},
		{Group: "androidx.fragment", Name: "fragment"}, {Group: "androidx.fragment", Name: "fragment-ktx"},
		{Group: "androidx.fragment", Name: "fragment-compose"},
		{Group: "androidx.appcompat", Name: "appcompat"},
		{Group: "com.google.android.material", Name: "material"},
		{Group: "androidx.lifecycle", Name: "lifecycle-viewmodel-savedstate"},
		{Group: "androidx.navigation", Name: "navigation-common"}, {Group: "androidx.navigation", Name: "navigation-common-ktx"},
		{Group: "androidx.navigation", Name: "navigation-runtime"}, {Group: "androidx.navigation", Name: "navigation-runtime-ktx"},
		{Group: "androidx.navigation", Name: "navigation-fragment"}, {Group: "androidx.navigation", Name: "navigation-fragment-ktx"},
		{Group: "androidx.navigation", Name: "navigation-ui"}, {Group: "androidx.navigation", Name: "navigation-ui-ktx"},
		{Group: "androidx.navigation", Name: "navigation-compose"},
	}
	// ktxNavigationCoordinates hold androidx.navigation's ActivityKt and ViewKt.
	ktxNavigationCoordinates = []librarymodel.Coordinate{
		{Group: "androidx.navigation", Name: "navigation-runtime"}, {Group: "androidx.navigation", Name: "navigation-runtime-ktx"},
		{Group: "androidx.navigation", Name: "navigation-fragment"}, {Group: "androidx.navigation", Name: "navigation-fragment-ktx"},
		{Group: "androidx.navigation", Name: "navigation-ui"}, {Group: "androidx.navigation", Name: "navigation-ui-ktx"},
		{Group: "androidx.navigation", Name: "navigation-compose"},
	}
)

// ktxCall is one row of Lint's checkMethodExtensions table.
type ktxCall struct {
	owner  string // the class declaring the method
	static bool
	ctor   bool
	// params are the Java parameter types of the overload the extension replaces.
	params []string
	ext    string // the extension
	pkg    string // the extension's package
	// class is the extension's receiver as the message names it, "" for a top-level function.
	class    string
	op, rhs  string // a comparison the call must be the left side of
	argMap   string // where each argument goes: R for the receiver, a digit for an extension parameter
	property bool
	lib      []librarymodel.Coordinate
	// proofs names, for an overload the argument count does not pick, the type an argument must be proven to have.
	proofs map[int]string
}

const (
	ktxView      = "android.view.View"
	ktxViewGroup = "android.view.ViewGroup"
	ktxMenu      = "android.view.Menu"
	ktxBitmap    = "android.graphics.Bitmap"
)

// ktxSizeClasses are the classes whose size() has KTX isEmpty / isNotEmpty / size extensions, with the extensions'
// package.
var ktxSizeClasses = []struct{ fqn, pkg, valueParam string }{
	{ktxMenu, "androidx.core.view", ""},
	{"android.util.SparseArray", "androidx.core.util", "java.lang.Object"},
	{"android.util.LongSparseArray", "androidx.core.util", "java.lang.Object"},
	{"android.util.SparseBooleanArray", "androidx.core.util", "boolean"},
	{"android.util.SparseIntArray", "androidx.core.util", "int"},
	{"android.util.SparseLongArray", "androidx.core.util", "long"},
}

// ktxCalls maps a Java method name (a class's simple name for a constructor) to its table rows, in Lint's order:
// the first that matches is reported.
var ktxCalls = buildKtxCalls()

func buildKtxCalls() map[string][]ktxCall {
	core := ktxCoreCoordinates
	m := map[string][]ktxCall{
		"parse": {{owner: "android.net.Uri", static: true, params: []string{"java.lang.String"}, ext: "toUri", pkg: "androidx.core.net",
			class: "String", argMap: "R", lib: core}},
		"getTrimmedLength": {{owner: "android.text.TextUtils", static: true, params: []string{"java.lang.CharSequence"},
			ext: "trimmedLength", pkg: "androidx.core.text", class: "CharSequence", argMap: "R", lib: core}},
		"isDigitsOnly": {{owner: "android.text.TextUtils", static: true, params: []string{"java.lang.CharSequence"},
			ext: "isDigitsOnly", pkg: "androidx.core.text", class: "CharSequence", argMap: "R", lib: core}},
		"fromHtml": {{owner: "androidx.core.text.HtmlCompat", static: true,
			params: []string{"java.lang.String", "int", "android.text.Html.ImageGetter", "android.text.Html.TagHandler"},
			ext:    "parseAsHtml", pkg: "androidx.core.text", class: "String", argMap: "R012", lib: core}},
		"toHtml": {{owner: "androidx.core.text.HtmlCompat", static: true, params: []string{"android.text.Spanned", "int"},
			ext: "toHtml", pkg: "androidx.core.text", class: "Spanned", argMap: "R0", lib: core}},
		"htmlEncode": {{owner: "android.text.TextUtils", static: true, params: []string{"java.lang.String"}, ext: "htmlEncode",
			pkg: "androidx.core.text", class: "String", argMap: "R", lib: core}},
		"getLayoutDirectionFromLocale": {{owner: "android.text.TextUtils", static: true, params: []string{"java.util.Locale"},
			ext: "layoutDirection", pkg: "androidx.core.text", class: "Locale", argMap: "R", property: true, lib: core}},
		"createBitmap": {
			{owner: ktxBitmap, static: true, params: []string{"int", "int", "android.graphics.Bitmap.Config"}, ext: "createBitmap",
				pkg: "androidx.core.graphics", argMap: "012", lib: core},
			// Five-argument overloads also take (Bitmap, int, int, int, int) and (DisplayMetrics, int, int, Config,
			// boolean); only this one has a Config third.
			{owner: ktxBitmap, static: true,
				params: []string{"int", "int", "android.graphics.Bitmap.Config", "boolean", "android.graphics.ColorSpace"},
				ext:    "createBitmap", pkg: "androidx.core.graphics", argMap: "01234", lib: core,
				proofs: map[int]string{2: "android.graphics.Bitmap.Config"}},
		},
		"createScaledBitmap": {{owner: ktxBitmap, static: true, params: []string{ktxBitmap, "int", "int", "boolean"}, ext: "scale",
			pkg: "androidx.core.graphics", class: "Bitmap", argMap: "R012", lib: core}},
		// BitmapDrawable(Resources, x) also takes an InputStream or a path.
		"BitmapDrawable": {{owner: "android.graphics.drawable.BitmapDrawable", ctor: true,
			params: []string{"android.content.res.Resources", ktxBitmap}, ext: "toDrawable", pkg: "androidx.core.graphics.drawable",
			class: "Bitmap", argMap: "0R", lib: core, proofs: map[int]string{1: ktxBitmap}}},
		"ColorDrawable": {{owner: "android.graphics.drawable.ColorDrawable", ctor: true, params: []string{"int"}, ext: "toDrawable",
			pkg: "androidx.core.graphics.drawable", class: "Int", argMap: "R", lib: core}},
		"parseColor": {{owner: "android.graphics.Color", static: true, params: []string{"java.lang.String"}, ext: "toColorInt",
			pkg: "androidx.core.graphics", class: "String", argMap: "R", lib: core}},
		"toArgb": {{owner: "android.graphics.Color", static: true, params: []string{"long"}, ext: "toColorInt",
			pkg: "androidx.core.graphics", class: "Long", argMap: "R", lib: core}},
		"findNavController": {
			{owner: "androidx.navigation.Navigation", static: true, params: []string{"android.app.Activity", "int"},
				ext: "findNavController", pkg: "androidx.navigation", class: "Activity", argMap: "R0", lib: ktxNavigationCoordinates},
			{owner: "androidx.navigation.Navigation", static: true, params: []string{ktxView}, ext: "findNavController",
				pkg: "androidx.navigation", class: "View", argMap: "R", lib: ktxNavigationCoordinates},
		},
		"getChildCount": {
			{owner: ktxViewGroup, ext: "isEmpty", pkg: "androidx.core.view", class: "ViewGroup", op: "==", rhs: "0", lib: core},
			{owner: ktxViewGroup, ext: "isNotEmpty", pkg: "androidx.core.view", class: "ViewGroup", op: "!=", rhs: "0", lib: core},
			{owner: ktxViewGroup, ext: "size", pkg: "androidx.core.view", class: "ViewGroup", property: true, lib: core},
		},
		"indexOfChild": {{owner: ktxViewGroup, params: []string{ktxView}, ext: "contains", pkg: "androidx.core.view",
			class: "ViewGroup", op: "!=", rhs: "-1", argMap: "0", lib: core}},
		"getVisibility": {
			{owner: ktxView, ext: "isVisible", pkg: "androidx.core.view", class: "View", op: "==", rhs: "android.view.View.VISIBLE",
				property: true, lib: core},
			{owner: ktxView, ext: "isInvisible", pkg: "androidx.core.view", class: "View", op: "==",
				rhs: "android.view.View.INVISIBLE", property: true, lib: core},
			{owner: ktxView, ext: "isGone", pkg: "androidx.core.view", class: "View", op: "==", rhs: "android.view.View.GONE",
				property: true, lib: core},
		},
		"intersect": {{owner: "android.util.Range", params: []string{"android.util.Range"}, ext: "and", pkg: "androidx.core.util",
			class: "Range", argMap: "0", lib: core}},
		"getItem": {{owner: ktxMenu, params: []string{"int"}, ext: "get", pkg: "androidx.core.view", class: "Menu", argMap: "0",
			lib: core}},
		"getPixel": {{owner: ktxBitmap, params: []string{"int", "int"}, ext: "get", pkg: "androidx.core.graphics", class: "Bitmap",
			argMap: "01", lib: core}},
		"setPixel": {{owner: ktxBitmap, params: []string{"int", "int", "int"}, ext: "set", pkg: "androidx.core.graphics",
			class: "Bitmap", argMap: "012", lib: core}},
		// Color.red(long) and the like: the int overloads have no extension.
		"red":   {ktxColorComponent("red")},
		"green": {ktxColorComponent("green")},
		"blue":  {ktxColorComponent("blue")},
		"alpha": {ktxColorComponent("alpha")},
	}
	for _, c := range ktxSizeClasses {
		simple := c.fqn[strings.LastIndex(c.fqn, ".")+1:]
		m["size"] = append(m["size"],
			ktxCall{owner: c.fqn, ext: "isEmpty", pkg: c.pkg, class: simple, op: "==", rhs: "0", lib: core},
			ktxCall{owner: c.fqn, ext: "isNotEmpty", pkg: c.pkg, class: simple, op: "!=", rhs: "0", lib: core},
			ktxCall{owner: c.fqn, ext: "size", pkg: c.pkg, class: simple, property: true, lib: core})
		if c.valueParam != "" {
			m["indexOfValue"] = append(m["indexOfValue"], ktxCall{owner: c.fqn, params: []string{c.valueParam},
				ext: "containsValue", pkg: c.pkg, class: simple, op: ">=", rhs: "0", argMap: "0", lib: core})
		}
	}
	return m
}

func ktxColorComponent(name string) ktxCall {
	return ktxCall{owner: "android.graphics.Color", static: true, params: []string{"long"}, ext: name, pkg: "androidx.core.graphics",
		class: "Long", argMap: "R", property: true, lib: ktxCoreCoordinates, proofs: map[int]string{0: "long"}}
}

// ktxGetterProperties maps a Kotlin property read to the Java getter of the table it stands for.
var ktxGetterProperties = map[string]string{"childCount": "getChildCount", "visibility": "getVisibility"}

func (r *UseKtxRule) fileMentionsAny() []string {
	names := make([]string, 0, len(ktxCalls)+len(ktxGetterProperties))
	for name := range ktxCalls {
		names = append(names, name)
	}
	for name := range ktxGetterProperties {
		names = append(names, name)
	}
	return names
}

func (r *UseKtxRule) check(ctx *api.Context) {
	file := ctx.File
	if file.Language != scanner.LangKotlin {
		return
	}
	if file.FlatType(ctx.Idx) == "call_expression" {
		ktxCheckCall(ctx)
		return
	}
	ktxCheckPropertyComparison(ctx)
}

// ktxCheckCall checks a call against the rows for its method.
func ktxCheckCall(ctx *api.Context) {
	file := ctx.File
	if _, ok := ktxCalls[lintCalleeName(file, ctx.Idx)]; !ok {
		return
	}
	u, ok := lintAPIUseAt(file, ctx.Idx)
	if !ok || !u.IsCall {
		return
	}
	for _, label := range u.Call.Labels {
		if label != "" {
			// Java methods take no named arguments.
			return
		}
	}
	if u.Args != len(u.Call.Args) {
		// A trailing lambda is no argument of these methods.
		return
	}
	owners := map[string]bool{}
	for _, row := range ktxCalls[u.Names[0]] {
		if row.ctor != u.Ctor || len(row.params) != u.Args {
			continue
		}
		owned, seen := owners[row.owner]
		if !seen {
			owned = ktxOwnerMatches(ctx, u, row)
			owners[row.owner] = owned
		}
		if !owned || !ktxProofsHold(ctx, u.Call, row) {
			continue
		}
		at := ktxCallLocation(file, u.Call)
		if row.op != "" {
			cmp, ok := ktxComparisonOf(file, ctx.Idx)
			if !ok || !ktxSameComparison(file, cmp, row.op, row.rhs, u.Names[0]) {
				continue
			}
			at = cmp
		}
		if !ktxReceiverArgNonNull(ctx, u.Call, row) || !ktxAvailable(ctx, row) {
			continue
		}
		ktxEmit(ctx, at, row)
		return
	}
}

// ktxCheckPropertyComparison checks `group.childCount == 0` and the like: a comparison whose left side reads the
// Kotlin property of a table getter.
func ktxCheckPropertyComparison(ctx *api.Context) {
	file := ctx.File
	parts := sdkNamedParts(file, ctx.Idx)
	if len(parts) != 2 {
		return
	}
	left := trimSkipParens(file, parts[0])
	var name string
	var recv uint32
	switch file.FlatType(left) {
	case "simple_identifier":
		name = file.FlatNodeText(left)
	case "navigation_expression":
		suffix, ok := file.FlatFindChild(left, "navigation_suffix")
		if !ok || strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.") {
			return
		}
		id, ok := file.FlatFindChild(suffix, "simple_identifier")
		if !ok {
			return
		}
		name, recv = file.FlatNodeText(id), file.FlatFirstChild(left)
	default:
		return
	}
	getter, ok := ktxGetterProperties[name]
	if !ok {
		return
	}
	if recv == 0 && nullflow.ResolveSimpleReferenceDeclaration(file, left) != 0 {
		// A local, parameter or property of this file by that name, not the getter.
		return
	}
	call := lintCall{File: file, Idx: left, Name: getter}
	if recv != 0 {
		call.ReceiverNode, call.ReceiverText = recv, strings.TrimSpace(file.FlatNodeText(recv))
	}
	owners := map[string]bool{}
	for _, row := range ktxCalls[getter] {
		if row.op == "" {
			continue
		}
		owned, seen := owners[row.owner]
		if !seen {
			owned = ktxInstanceOwnerMatches(ctx, call, row.owner)
			owners[row.owner] = owned
		}
		if !owned {
			continue
		}
		if !ktxSameComparison(file, ctx.Idx, row.op, row.rhs, getter) || !ktxAvailable(ctx, row) {
			continue
		}
		ktxEmit(ctx, ctx.Idx, row)
		return
	}
}

func ktxEmit(ctx *api.Context, at uint32, row ktxCall) {
	library, kind := "KTX", "function"
	if row.property {
		kind = "property"
	}
	msg := "Use the " + library + " " + kind + " `" + row.ext + "` instead?"
	if row.class != "" {
		msg = "Use the " + library + " extension " + kind + " `" + row.class + "." + row.ext + "` instead?"
	}
	ctx.Emit(lintFindingAtNode(ctx, at, "", msg))
}

// ktxCallLocation is where Lint reports a call: the qualified expression `recv.call(...)` it is the selector of, or,
// through `?.` or without a receiver, the call itself from its name.
func ktxCallLocation(file *scanner.File, call lintCall) uint32 {
	callee := file.FlatFirstChild(call.Idx)
	if file.FlatType(callee) != "navigation_expression" {
		return call.Idx
	}
	suffix, ok := file.FlatFindChild(callee, "navigation_suffix")
	if ok && strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.") {
		if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
			return id
		}
	}
	return call.Idx
}

// ktxOwnerMatches proves the call runs the row's class: the class named for a static call or constructor, the
// receiver's type (or the implicit receiver's) for a member.
func ktxOwnerMatches(ctx *api.Context, u lintAPIUse, row ktxCall) bool {
	switch {
	case row.ctor:
		return lintTypeRefMatches(ctx.File, u.CtorType, row.owner)
	case row.static:
		return u.ReceiverNode != 0 && lintAPIReceiverIs(ctx, u, row.owner, true)
	}
	return ktxInstanceOwnerMatches(ctx, u.Call, row.owner)
}

// ktxKnownSubtypes holds, for each member owner, the simple names of SDK and common androidx classes that inherit the
// method, accepted when their import (or no import) names an Android class.
var ktxKnownSubtypes = map[string]map[string]struct{}{
	ktxView:      lintKnownViewSimpleNames,
	ktxViewGroup: ktxViewGroupSimpleNames(),
	ktxMenu:      lintMergeNames(nil, []string{"Menu", "ContextMenu", "SubMenu"}),
}

func ktxViewGroupSimpleNames() map[string]struct{} {
	var names []string
	for cls := range lintViewSuperclass {
		for c := cls; c != ""; c = lintViewSuperclass[c] {
			if c == ktxViewGroup {
				names = append(names, androidSimpleName(cls))
				break
			}
		}
	}
	names = append(names, "ViewGroup", "ConstraintLayout", "CoordinatorLayout", "RecyclerView", "NestedScrollView",
		"ViewPager", "ViewPager2", "DrawerLayout", "SwipeRefreshLayout", "CardView", "MaterialCardView", "ChipGroup",
		"AppBarLayout", "CollapsingToolbarLayout", "TabLayout", "BottomNavigationView", "NavigationView", "FragmentContainerView",
		"MotionLayout", "LinearLayoutCompat", "Toolbar", "SlidingPaneLayout", "TextInputLayout", "MaterialToolbar")
	return lintMergeNames(nil, names)
}

// ktxInstanceOwnerMatches proves a member call's receiver is the owner class or a subtype: a qualified receiver's type,
// the class around an unqualified call, or the receiver an apply, run or with lambda binds.
func ktxInstanceOwnerMatches(ctx *api.Context, call lintCall, owner string) bool {
	known := ktxKnownSubtypes[owner]
	if call.ReceiverNode == 0 || lintIsSelfReceiver(call.ReceiverText) {
		if recv, ok := lintThisBinding(ctx.File, call.Idx); ok {
			return lintCallIsMemberOf(ctx, lintWithReceiver(ctx.File, lintCall{File: ctx.File, Idx: call.Idx, Name: call.Name}, recv), owner, known)
		}
	}
	return lintCallIsMemberOf(ctx, call, owner, known)
}

// ktxProofsHold proves the argument types that pick the row's overload among those of the same argument count.
func ktxProofsHold(ctx *api.Context, call lintCall, row ktxCall) bool {
	for i, typ := range row.proofs {
		if i >= len(call.Args) || !ktxArgHasType(ctx, call.Args[i], typ) {
			return false
		}
	}
	return true
}

// ktxArgHasType proves an expression has a type: a Long literal for long; a constant of the enum class
// (`Bitmap.Config.ARGB_8888`) for an enum; otherwise a name declared with that type.
func ktxArgHasType(ctx *api.Context, expr uint32, typ string) bool {
	file := ctx.File
	expr = trimSkipParens(file, expr)
	text := strings.TrimSpace(file.FlatNodeText(expr))
	if typ == "long" {
		return ktxIsLongLiteral(file, expr) || ktxNameDeclaredAs(ctx, expr, "kotlin.Long")
	}
	if file.FlatType(expr) == "navigation_expression" {
		if dot := strings.LastIndex(text, "."); dot > 0 && lintTypeRefMatches(file, strings.TrimSpace(text[:dot]), typ) {
			return true
		}
	}
	return ktxNameDeclaredAs(ctx, expr, typ)
}

// ktxIsLongLiteral reports an integer literal of type Long: an L suffix, or a value beyond Int's range.
func ktxIsLongLiteral(file *scanner.File, expr uint32) bool {
	switch file.FlatType(expr) {
	case "long_literal":
		return true
	case "integer_literal", "hex_literal", "bin_literal":
		text := strings.ReplaceAll(strings.TrimSpace(file.FlatNodeText(expr)), "_", "")
		if strings.HasSuffix(text, "L") {
			return true
		}
		v, err := strconv.ParseUint(text, 0, 64)
		return err == nil && v > 1<<31-1
	}
	return false
}

// ktxNameDeclaredAs reports a simple name whose declaration gives it the type.
func ktxNameDeclaredAs(ctx *api.Context, expr uint32, fqn string) bool {
	file := ctx.File
	if file.FlatType(expr) != "simple_identifier" {
		return false
	}
	decl := nullflow.ResolveSimpleReferenceDeclaration(file, expr)
	if decl == 0 {
		return false
	}
	typ, nullable := ktxDeclaredType(file, ktxTypedNode(file, decl))
	if typ == "" || nullable {
		return false
	}
	if fqn == "kotlin.Long" {
		return typ == "Long" || typ == "kotlin.Long"
	}
	return lintTypeRefMatches(file, typ, fqn)
}

// ktxDeclaredType returns the type a declaration names, without generics, and whether it is nullable; "" when it
// names none.
func ktxDeclaredType(file *scanner.File, typed uint32) (string, bool) {
	for c := file.FlatFirstChild(typed); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "user_type":
			return lintTrimGenerics(strings.TrimSpace(file.FlatNodeText(c))), false
		case "nullable_type":
			return lintTrimGenerics(strings.TrimSuffix(strings.TrimSpace(file.FlatNodeText(c)), "?")), true
		case "function_type", "parenthesized_type":
			return "", false
		}
	}
	return "", false
}

// ktxTypedNode returns the node holding a declaration's type: a property's variable_declaration, or the parameter.
func ktxTypedNode(file *scanner.File, decl uint32) uint32 {
	if file.FlatType(decl) == "property_declaration" {
		if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok {
			return vd
		}
	}
	return decl
}

// ktxComparisonOf returns the equality or comparison holding the call, through parentheses. A call on the right side
// never matches: ktxSameComparison compares the right side's text with a constant.
func ktxComparisonOf(file *scanner.File, call uint32) (uint32, bool) {
	for p, ok := file.FlatParent(call); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "parenthesized_expression":
			continue
		case "equality_expression", "comparison_expression":
			return p, true
		}
		return 0, false
	}
	return 0, false
}

// ktxSameComparison ports Lint's isSameComparison: the operator and right side match the row's, the right side by
// text (a constant also by its unqualified or partly qualified name); `> 0` counts as `!= 0` for a size or count,
// and `>= 0` as `!= -1` (`!= -1` as `>= 0` for an index method).
func ktxSameComparison(file *scanner.File, cmp uint32, op, rhs, method string) bool {
	parts := sdkNamedParts(file, cmp)
	if len(parts) != 2 {
		return false
	}
	operator := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
	value := strings.TrimSpace(file.FlatNodeText(parts[1]))
	if operator == op {
		if ktxEqualsIgnoringSpace(value, rhs) {
			return true
		}
		if strings.HasSuffix(rhs, value) && len(rhs) > len(value) && rhs[len(rhs)-len(value)-1] == '.' {
			return true
		}
	}
	lower := strings.ToLower(method)
	if (strings.Contains(lower, "size") || strings.Contains(lower, "count")) && op == "!=" && rhs == "0" && operator == ">" && value == "0" {
		return true
	}
	if strings.HasPrefix(method, "index") && op == ">=" && rhs == "0" && operator == "!=" && ktxEqualsIgnoringSpace(value, "-1") {
		return true
	}
	return op == "!=" && rhs == "-1" && operator == ">=" && value == "0"
}

func ktxEqualsIgnoringSpace(a, b string) bool {
	strip := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, s)
	}
	return strip(a) == strip(b)
}

// ktxReceiverArgNonNull proves the argument that becomes the extension's receiver is definitely non-null, as Lint
// requires: the extension's receiver is not nullable where the Java parameter accepted null.
func ktxReceiverArgNonNull(ctx *api.Context, call lintCall, row ktxCall) bool {
	i := strings.IndexByte(row.argMap, 'R')
	if i < 0 {
		return true
	}
	if i >= len(call.Args) {
		return false
	}
	switch row.params[i] {
	case "int", "long", "boolean", "float", "double":
		// A Kotlin argument for a primitive parameter is never null.
		return true
	}
	return ktxDefinitelyNonNull(ctx, call.Args[i], 0)
}

// ktxNonNullStringCalls are Kotlin stdlib calls returning a non-null String for a non-null receiver.
var ktxNonNullStringCalls = map[string]bool{
	"trim": true, "trimStart": true, "trimEnd": true, "lowercase": true, "uppercase": true, "replace": true,
	"removePrefix": true, "removeSuffix": true, "removeSurrounding": true, "substring": true, "substringBefore": true,
	"substringAfter": true, "substringBeforeLast": true, "substringAfterLast": true, "padStart": true, "padEnd": true,
	"repeat": true, "plus": true, "format": true,
}

// ktxDefinitelyNonNull proves an expression is definitely non-null from source, as Kotlin's type checker sees it
// without Java nullability annotations: literals and templates, `!!`, `as T`, an elvis with a non-null or jumping
// right side, `requireNotNull` / `checkNotNull`, toString() and string stdlib calls on a non-null receiver, a
// concatenation, and names declared (or initialized) non-null or smart-cast by a null check.
func ktxDefinitelyNonNull(ctx *api.Context, expr uint32, depth int) bool {
	file := ctx.File
	expr = trimSkipParens(file, expr)
	if expr == 0 || depth > 6 {
		return false
	}
	switch file.FlatType(expr) {
	case "string_literal", "line_string_literal", "multi_line_string_literal", "integer_literal", "long_literal",
		"hex_literal", "bin_literal", "real_literal", "boolean_literal", "character_literal", "this_expression":
		return true
	case "postfix_expression":
		return strings.HasSuffix(strings.TrimSpace(file.FlatNodeText(expr)), "!!")
	case "as_expression":
		return !strings.Contains(file.FlatNodeText(expr), "as?") && !strings.HasSuffix(strings.TrimSpace(file.FlatNodeText(expr)), "?")
	case "elvis_expression":
		parts := sdkNamedParts(file, expr)
		if len(parts) != 2 {
			return false
		}
		right := trimSkipParens(file, parts[1])
		return file.FlatType(right) == "jump_expression" || ktxDefinitelyNonNull(ctx, right, depth+1)
	case "additive_expression":
		// A `+` passed for a String is String.plus or String?.plus, both returning a non-null String.
		parts := sdkNamedParts(file, expr)
		return len(parts) == 2 && strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])])) == "+"
	case "call_expression":
		call, ok := lintCallAt(file, expr)
		if !ok {
			return false
		}
		switch {
		case call.ReceiverNode == 0 && (call.Name == "requireNotNull" || call.Name == "checkNotNull"):
			return true
		case call.ReceiverNode != 0 && call.Name == "toString" && len(call.Args) == 0:
			return !ktxSafeCall(file, expr)
		case call.ReceiverNode != 0 && ktxNonNullStringCalls[call.Name]:
			return !ktxSafeCall(file, expr) && ktxDefinitelyNonNull(ctx, call.ReceiverNode, depth+1)
		}
		return false
	case "navigation_expression":
		// `this.name` reads a member of this class.
		recv := file.FlatFirstChild(expr)
		suffix, ok := file.FlatFindChild(expr, "navigation_suffix")
		if !ok || file.FlatType(recv) != "this_expression" || strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.") {
			return false
		}
		if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
			return ktxNameNonNull(ctx, id, depth)
		}
		return false
	case "simple_identifier":
		return ktxNameNonNull(ctx, expr, depth)
	}
	return false
}

func ktxSafeCall(file *scanner.File, call uint32) bool {
	callee := file.FlatFirstChild(call)
	if file.FlatType(callee) != "navigation_expression" {
		return false
	}
	suffix, ok := file.FlatFindChild(callee, "navigation_suffix")
	return ok && strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.")
}

// ktxNameNonNull proves a name non-null: a same-file parameter or property declared with a non-null type, a local
// whose initializer is non-null, or a parameter or local val that a null check before the use smart-casts.
func ktxNameNonNull(ctx *api.Context, ref uint32, depth int) bool {
	file := ctx.File
	decl := nullflow.ResolveSimpleReferenceDeclaration(file, ref)
	if decl == 0 {
		return false
	}
	typ, nullable := ktxDeclaredType(file, ktxTypedNode(file, decl))
	switch {
	case typ != "" && !nullable:
		return !ktxIsTypeParameterName(file, decl, typ)
	case typ == "" && file.FlatType(decl) == "property_declaration":
		if init := ktxPropertyInitializer(file, decl); init != 0 && ktxDefinitelyNonNull(ctx, init, depth+1) {
			return true
		}
	}
	// A null check smart-casts a parameter or a local val.
	if file.FlatType(decl) == "property_declaration" && !ktxIsVal(file, decl) {
		return false
	}
	return nullflow.IsGuardedNonNull(file, ref, ref) || nullflow.IsEarlyReturnGuarded(file, ref, ref, bodyAlwaysExitsFlat)
}

func ktxIsVal(file *scanner.File, decl uint32) bool {
	kind, _ := file.FlatFindChild(decl, "binding_pattern_kind")
	return strings.TrimSpace(file.FlatNodeText(kind)) == "val"
}

// ktxIsTypeParameterName reports a declared type that names a type parameter of an enclosing function or class,
// which may be nullable.
func ktxIsTypeParameterName(file *scanner.File, decl uint32, typ string) bool {
	if strings.ContainsAny(typ, ".<") {
		return false
	}
	for p, ok := file.FlatParent(decl); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration", "class_declaration":
			if tps, ok := file.FlatFindChild(p, "type_parameters"); ok {
				found := false
				file.FlatWalkNodes(tps, "type_parameter", func(tp uint32) {
					if id, ok := file.FlatFindChild(tp, "type_identifier"); ok && file.FlatNodeText(id) == typ {
						found = true
					}
				})
				if found {
					return true
				}
			}
		}
	}
	return false
}

// ktxPropertyInitializer returns the expression a property declaration is initialized with, or 0.
func ktxPropertyInitializer(file *scanner.File, decl uint32) uint32 {
	seenEq := false
	for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
		switch {
		case file.FlatType(c) == "=":
			seenEq = true
		case seenEq && file.FlatIsNamed(c):
			return c
		}
	}
	return 0
}

// ktxAvailable ports Lint's checks before reporting: the file declares no other symbol of the extension's name, and
// the extension's library is on the classpath.
func ktxAvailable(ctx *api.Context, row ktxCall) bool {
	if ktxConflictingSymbol(ctx.File, row.ext, row.pkg+"."+row.ext) {
		return false
	}
	return librarymodel.EnsureFacts(ctx.LibraryFacts).Profile.HasAnyDependency(row.lib...)
}

// ktxConflictingSymbol ports definesConflictingSymbol: an import of the name from elsewhere, or a non-local function
// or property of the name declared in the file.
func ktxConflictingSymbol(file *scanner.File, symbol, fqn string) bool {
	if full, ok := lintImportsOf(file).bySimple[symbol]; ok {
		return full != fqn
	}
	return ktxDeclaredNames(file)[symbol]
}

// ktxDeclaredNames returns the names of the file's functions and properties that are not local to a function body.
func ktxDeclaredNames(file *scanner.File) map[string]bool {
	return filefacts.FileFact(fileFactsCache(), file, slotKtxDeclaredNames, func() map[string]bool {
		out := map[string]bool{}
		add := func(decl uint32, name string) {
			for p, ok := file.FlatParent(decl); ok; p, ok = file.FlatParent(p) {
				switch file.FlatType(p) {
				case "function_body", "statements", "lambda_literal", "anonymous_initializer":
					return
				case "class_body", "source_file":
					out[name] = true
					return
				}
			}
		}
		file.FlatWalkNodes(0, "function_declaration", func(fn uint32) {
			add(fn, recyclerName(file, fn))
		})
		file.FlatWalkNodes(0, "property_declaration", func(decl uint32) {
			if vd, ok := file.FlatFindChild(decl, "variable_declaration"); ok {
				add(decl, lintDeclaredName(file, vd))
			}
		})
		// A constructor `val` or `var` parameter declares a property.
		file.FlatWalkNodes(0, "class_parameter", func(p uint32) {
			if _, ok := file.FlatFindChild(p, "binding_pattern_kind"); ok {
				if id, ok := file.FlatFindChild(p, "simple_identifier"); ok {
					out[file.FlatNodeText(id)] = true
				}
			}
		})
		return out
	})
}
