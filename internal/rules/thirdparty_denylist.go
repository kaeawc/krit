package rules

// Port of slack-lints' DenyListedApiDetector (slackhq/slack-lints 0.11.1,
// slack-lint-checks/src/main/java/slack/lint/denylistedapis/DenyListedApiDetector.kt): DenyListedApi and
// DenyListedBlockingApi report calls, constructors, static field references and static field imports of a fixed
// list of APIs, each with the entry's own message.
//
// Lint matches an entry by the resolved member's containing class. krit proves the owner from source: a static or
// constructor call through the class name (imported, in full, or through an on-demand import), a static import, a
// Kotlin top-level function through its import, or an instance call through the receiver's resolved or declared
// type. A receiver whose type is not shown abstains. Entries that Lint 0.11.1 cannot match on real libraries are
// left out: ResourcesCompat.getDrawable lists (Context, int), which the method does not take; ViewPager2.setId
// resolves to View.setId; and runBlocking resolves to kotlinx-coroutines' BuildersKt__BuildersKt part class, not
// the BuildersKt the entry names. As in Lint, a Kotlin property of a listed class (`date.time`) is its getter call.

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

const (
	slackDenyListedAPI         = "DenyListedApi"
	slackDenyListedBlockingAPI = "DenyListedBlockingApi"
)

// denyEntry is one deny-listed function. owner is the class FQN, or for a Kotlin top-level function its package
// (topLevel). member is the function name or "<init>" for a constructor. args, when set, are the exact argument
// texts the call must have; otherwise nargs is the argument count the call must have, or -1 for any.
type denyEntry struct {
	issue    string
	owner    string
	topLevel bool
	member   string
	args     []string
	nargs    int
	message  string
}

const (
	denyDateMessage       = "Use java.time.Instant or java.time.ZonedDateTime instead. There is no reason to use java.util.Date in Java 8+."
	denyCalendarMessage   = "Use java.time.Instant or java.time.ZonedDateTime instead. There is no reason to use java.util.Calendar in Java 8+."
	denyDateFormatMessage = "Use java.time.DateTimeFormatter instead. There is no reason to use java.text.DateFormat in Java 8+."
)

func denyRxHideMessage(typ, sub, example string) string {
	return "There should be no reason to defend against downcasting " + typ + " to an implementation type like " + sub +
		" in a closed codebase. Doing this incurs needless runtime memory and performance overhead. " + example
}

func denyRxBlockingMessage(short string) string {
	or := " Completable (if you want to hide emission values but defer subscription),"
	if short == "Completable" {
		or = ""
	}
	return "Blocking calls in RxJava can cause deadlocks and application jank. Prefer making the enclosing method/function return this " +
		short + ", a Disposable to grant control to the caller," + or + " or refactoring this in a way to use non-blocking calls. " +
		"If running in a test, use the .test()/TestObserver API (https://reactivex.io/RxJava/3.x/javadoc/io/reactivex/rxjava3/observers/TestObserver.html) test synchronous values."
}

var denyEntries = func() []denyEntry {
	rx := "io.reactivex.rxjava3.core."
	e := []denyEntry{
		{issue: slackDenyListedAPI, owner: rx + "Observable", member: "hide", nargs: -1, message: denyRxHideMessage("an Observable", "Relay or Subject",
			"Relays and Subjects both extend from Observable and can be supplied to functions accepting Observable directly. When returning a Relay or Subject, declare the return type explicitly as Observable (e.g., fun foo(): Observable<Foo> = fooRelay).")},
		{issue: slackDenyListedAPI, owner: rx + "Flowable", member: "hide", nargs: -1, message: denyRxHideMessage("an Flowable", "FlowableProcessor",
			"FlowableProcessor extends from Flowable and can be supplied to functions accepting Flowable directly. When returning a FlowableProcessor, declare the return type explicitly as Flowable (e.g., fun foo(): Flowable<Foo> = fooProcessor).")},
		{issue: slackDenyListedAPI, owner: rx + "Completable", member: "hide", nargs: -1, message: denyRxHideMessage("a Completable", "CompletableSubject",
			"CompletableSubject extends from Completable and can be supplied to functions accepting Completable directly. When returning a CompletableSubject, declare the return type explicitly as Completable (e.g., fun foo(): Completable<Foo> = fooSubject).")},
		{issue: slackDenyListedAPI, owner: rx + "Maybe", member: "hide", nargs: -1, message: denyRxHideMessage("a Maybe", "MaybeSubject",
			"MaybeSubject extends from Maybe and can be supplied to functions accepting Maybe directly. When returning a MaybeSubject, declare the return type explicitly as Maybe (e.g., fun foo(): Maybe<Foo> = fooSubject).")},
		{issue: slackDenyListedAPI, owner: rx + "Single", member: "hide", nargs: -1, message: denyRxHideMessage("a Single", "SingleSubject",
			"SingleSubject extends from Single and can be supplied to functions accepting Single directly. When returning a SingleSubject, declare the return type explicitly as Single (e.g., fun foo(): Single<Foo> = fooSubject).")},
		{issue: slackDenyListedAPI, owner: "androidx.core.content.ContextCompat", member: "getDrawable", nargs: 2, message: "Use Context#getDrawableCompat() instead"},
		{issue: slackDenyListedAPI, owner: "android.support.test.espresso.matcher.ViewMatchers", member: "withId", nargs: 1, message: "Consider matching the content description instead. IDs are implementation details of how a screen is built, not how it works. You can't tell a user to click on the button with ID 428194727 so our tests should not be doing that."},
		{issue: slackDenyListedAPI, owner: "android.view.View", member: "setOnClickListener", args: []string{"null"}, message: "This fails to also set View#isClickable. Use View#clearOnClickListener() instead"},
		{issue: slackDenyListedAPI, owner: "kotlinx.coroutines.flow", topLevel: true, member: "launchIn", nargs: -1, message: "Use the structured concurrent CoroutineScope#launch and Flow#collect APIs instead of reactive Flow#onEach and Flow#launchIn. Suspend calls like Flow#collect can be refactored into standalone suspend funs and mixed in with regular control flow in a suspend context, but calls that invoke CoroutineScope#launch and Flow#collect at the same time hide the suspend context, encouraging the developer to continue working in the reactive domain."},
		{issue: slackDenyListedAPI, owner: "java.util.LinkedList", member: "<init>", nargs: -1, message: "For a stack/queue/double-ended queue use ArrayDeque, for a list use ArrayList. Both are more efficient internally."},
		{issue: slackDenyListedAPI, owner: "java.util.Stack", member: "<init>", nargs: -1, message: "For a stack use ArrayDeque which is more efficient internally."},
		{issue: slackDenyListedAPI, owner: "java.util.Vector", member: "<init>", nargs: -1, message: "For a vector use ArrayList or ArrayDeque which are more efficient internally."},
		{issue: slackDenyListedAPI, owner: "io.reactivex.rxjava3.schedulers.Schedulers", member: "newThread", nargs: -1, message: "Use a scheduler which wraps a cached set of threads. There should be no reason to be arbitrarily creating threads on Android."},
		{issue: slackDenyListedAPI, owner: "kotlin", topLevel: true, member: "runCatching", nargs: -1, message: "runCatching has hidden issues when used with coroutines as it catches and doesn't rethrow CancellationException. This can interfere with coroutines cancellation handling! Prefer catching specific exceptions based on the current case."},
	}
	for _, name := range []string{"rxCompletable", "rxMaybe", "rxSingle", "rxObservable"} {
		// The entry lists the overload's arguments as `*`: one argument, the block, so no dispatcher.
		e = append(e, denyEntry{issue: slackDenyListedAPI, owner: "kotlinx.coroutines.rx3", topLevel: true, member: name, nargs: 1,
			message: name + " defaults to Dispatchers.Default. Provide an explicit dispatcher which can be replaced with a test dispatcher to make your tests more deterministic."})
	}
	streams := []string{"blockingFirst", "blockingForEach", "blockingIterable", "blockingLatest", "blockingMostRecent", "blockingNext", "blockingSingle", "blockingSubscribe"}
	for _, blocking := range []struct {
		short   string
		methods []string
	}{
		{"Completable", []string{"blockingAwait"}},
		{"Single", []string{"blockingGet", "blockingSubscribe"}},
		{"Maybe", []string{"blockingGet", "blockingSubscribe"}},
		{"Observable", streams},
		{"Flowable", streams},
	} {
		for _, m := range blocking.methods {
			e = append(e, denyEntry{issue: slackDenyListedBlockingAPI, owner: rx + blocking.short, member: m, nargs: -1, message: denyRxBlockingMessage(blocking.short)})
		}
	}
	return e
}()

// denyAllMemberOwners are the classes whose every function and constructor is deny-listed.
var denyAllMemberOwners = map[string]string{"java.util.Date": denyDateMessage, "java.util.Calendar": denyCalendarMessage,
	"java.text.DateFormat": denyDateFormatMessage, "java.text.SimpleDateFormat": denyDateFormatMessage}

// denyAllFieldOwners are the classes whose every field is deny-listed.
var denyAllFieldOwners = map[string]string{"java.util.Calendar": denyCalendarMessage, "java.text.DateFormat": denyDateFormatMessage,
	"java.text.SimpleDateFormat": denyDateFormatMessage}

// denyKnownClasses are the classes the list names, by FQN, with the simple name of each.
var denyKnownClasses = func() map[string]string {
	m := map[string]string{"android.view.View": "View"}
	for _, e := range denyEntries {
		if !e.topLevel {
			m[e.owner] = e.owner[strings.LastIndexByte(e.owner, '.')+1:]
		}
	}
	for owner := range denyAllMemberOwners {
		m[owner] = owner[strings.LastIndexByte(owner, '.')+1:]
	}
	return m
}()

// denyMemberNames are the names of the listed functions outside denyAllMemberOwners, which every other call is
// filtered by before any resolution.
var denyMemberNames = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range denyEntries {
		m[e.member] = true
	}
	return m
}()

// denyFileGateWords are the texts a file must contain for DenyListedApi to look at it: an import or full name of a
// listed package or class, or a listed function name (without call syntax, which may be spaced or commented).
var denyFileGateWords = [][]byte{[]byte("java.util"), []byte("java.text"), []byte("hide"), []byte("newThread"),
	[]byte("launchIn"), []byte("runCatching"), []byte("kotlinx.coroutines.rx3"), []byte("ContextCompat"),
	[]byte("setOnClickListener"), []byte("withId")}

func denyListFileGate(file *scanner.File) bool {
	for _, w := range denyFileGateWords {
		if bytes.Contains(file.Content, w) {
			return true
		}
	}
	return false
}

func denyBlockingFileGate(file *scanner.File) bool {
	// No `.` before blocking: a subclass can call an inherited blockingGet() without a receiver.
	return bytes.Contains(file.Content, []byte("rxjava3")) && bytes.Contains(file.Content, []byte("blocking"))
}

// checkDenyListedAPI reports DenyListedApi findings at a call, constructor call, static field reference or import.
func checkDenyListedAPI(ctx *api.Context) {
	var hits []denyHit
	switch ctx.File.FlatType(ctx.Idx) {
	case "call_expression", "method_invocation", "object_creation_expression":
		hits = denyCallHits(ctx, ctx.Idx)
	case "navigation_expression", "field_access", "directly_assignable_expression":
		// A property write (`cal.timeInMillis = t`) is the setter call.
		hits = denyFieldHits(ctx, ctx.Idx)
	case "import_header", "import_declaration":
		hits = denyImportHits(ctx.File, ctx.Idx)
	case "lambda_literal", "function_declaration":
		hits = denyImplicitPropertyReads(ctx, ctx.Idx)
	}
	denyEmit(ctx, hits, slackDenyListedAPI)
}

// checkDenyListedBlockingAPI reports DenyListedBlockingApi findings at a blocking RxJava 3 call.
func checkDenyListedBlockingAPI(ctx *api.Context) {
	if name := slackCalleeNameNode(ctx.File, ctx.Idx); name == 0 || !strings.HasPrefix(ctx.File.FlatNodeText(name), "blocking") {
		return
	}
	denyEmit(ctx, denyCallHits(ctx, ctx.Idx), slackDenyListedBlockingAPI)
}

func denyEmit(ctx *api.Context, hits []denyHit, issue string) {
	for _, h := range hits {
		if h.issue == issue {
			ctx.EmitAtNode(h.node, h.message)
		}
	}
}

type denyHit struct {
	issue, message string
	node           uint32
}

// denyCallHits matches a call or constructor call against the list.
func denyCallHits(ctx *api.Context, idx uint32) []denyHit {
	file := ctx.File
	isJavaNew := file.FlatType(idx) == "object_creation_expression"
	// `f(x) { ... }` parses as a call whose callee is the call `f(x)`: the inner call is matched, and the outer
	// one's trailing lambda counts as its argument.
	if !isJavaNew && file.FlatType(file.FlatFirstChild(idx)) == "call_expression" {
		return nil
	}
	if !isJavaNew {
		if name := slackCalleeNameNode(file, idx); name == 0 || !denyCallMayMatch(file, file.FlatNodeText(name)) {
			if name != 0 {
				return denyAliasedCallHits(ctx, idx, name)
			}
			return nil
		}
	}
	call, ok := lintCallAt(file, idx)
	if !ok {
		return nil
	}
	if isJavaNew {
		return denyConstructorHits(denyClassFQN(ctx.Resolver, file, call.TypeText), call, idx)
	}
	name := slackCalleeNameNode(file, idx)
	if name == 0 {
		return nil
	}
	if file.Language == scanner.LangKotlin && call.Name != "" && call.Name[0] >= 'A' && call.Name[0] <= 'Z' {
		// A Kotlin constructor call, `LinkedList<T>()` or `java.util.LinkedList()`.
		return denyConstructorHits(denyClassFQN(ctx.Resolver, file, call.TypeText), call, name)
	}
	nargs := denyCallNargs(file, idx, call)
	var out []denyHit
	for _, owner := range denyCallOwners(ctx, call, nargs) {
		if msg, ok := denyAllMemberOwners[owner]; ok {
			if denyDeclares(owner, call.Name) {
				return []denyHit{{slackDenyListedAPI, msg, name}}
			}
			continue
		}
		out = append(out, denyMatch(owner, call.Name, call, nargs, name)...)
	}
	return out
}

// denyCallNargs returns how many arguments a call passes, a trailing lambda included.
func denyCallNargs(file *scanner.File, idx uint32, call lintCall) int {
	nargs := len(call.Args)
	if denyTrailingLambda(file, idx) {
		nargs++
	}
	if parent, ok := file.FlatParent(idx); ok && file.FlatType(parent) == "call_expression" && file.FlatFirstChild(parent) == idx && denyTrailingLambda(file, parent) {
		nargs++
	}
	return nargs
}

// denyAliasedCallHits matches an unqualified Kotlin call through an import alias of a listed top-level function,
// `rc { 1 }` after `import kotlin.runCatching as rc`, unless a local declaration or parameter of the alias's name
// shadows it.
func denyAliasedCallHits(ctx *api.Context, idx, name uint32) []denyHit {
	file := ctx.File
	if file.Language != scanner.LangKotlin {
		return nil
	}
	alias := file.FlatNodeText(name)
	full, ok := lintImportsOf(file).bySimple[alias]
	dot := strings.LastIndexByte(full, '.')
	if !ok || dot <= 0 || full[dot+1:] == alias || !denyMemberNames[full[dot+1:]] {
		return nil
	}
	call, ok := lintCallAt(file, idx)
	if !ok || call.ReceiverNode != 0 || slackLocallyShadowed(file, idx, alias) {
		return nil
	}
	owner, member := full[:dot], full[dot+1:]
	for _, e := range denyEntries {
		if e.topLevel && e.owner == owner && e.member == member {
			return denyMatch(owner, member, call, denyCallNargs(file, idx, call), name)
		}
	}
	return nil
}

func denyConstructorHits(owner string, call lintCall, at uint32) []denyHit {
	if msg, ok := denyAllMemberOwners[owner]; ok {
		return []denyHit{{slackDenyListedAPI, msg, at}}
	}
	return denyMatch(owner, "<init>", call, len(call.Args), at)
}

// denyTrailingLambda reports whether a Kotlin call passes a lambda after its parentheses.
func denyTrailingLambda(file *scanner.File, call uint32) bool {
	suffix, ok := file.FlatFindChild(call, "call_suffix")
	if !ok {
		return false
	}
	_, ok = file.FlatFindChild(suffix, "annotated_lambda")
	return ok
}

// denyMatch returns the hits of the entries for owner.member whose arguments the call matches.
func denyMatch(owner, member string, call lintCall, nargs int, at uint32) []denyHit {
	var out []denyHit
	for _, e := range denyEntries {
		if e.owner != owner || e.member != member {
			continue
		}
		if e.args != nil {
			if nargs != len(e.args) || len(call.Args) != len(e.args) {
				continue
			}
			matched := true
			for i, want := range e.args {
				if denyArgText(call, i) != want {
					matched = false
				}
			}
			if !matched {
				continue
			}
		} else if e.nargs >= 0 && nargs != e.nargs {
			continue
		}
		out = append(out, denyHit{e.issue, e.message, at})
	}
	return out
}

// denyArgText returns the source text of a call's argument i. A Kotlin `null` argument has no expression node, so
// its value_argument's text is used.
func denyArgText(call lintCall, i int) string {
	file := call.File
	if call.Args[i] != 0 {
		return strings.TrimSpace(file.FlatNodeText(call.Args[i]))
	}
	n := 0
	for arg := file.FlatFirstChild(flatCallKeyArguments(file, call.Idx)); arg != 0; arg = file.FlatNextSib(arg) {
		if file.FlatType(arg) == "value_argument" {
			if n == i {
				return strings.TrimSpace(file.FlatNodeText(arg))
			}
			n++
		}
	}
	return ""
}

// denyCallOwners returns the classes, or for Kotlin top-level functions the packages, a call is proven to belong
// to.
func denyCallOwners(ctx *api.Context, call lintCall, nargs int) []string {
	file := ctx.File
	if call.ReceiverNode == 0 {
		return denyUnqualifiedOwners(ctx, call, nargs)
	}
	// A static call through the class name, unless the name is a variable or parameter in scope (`Object Date`).
	if fqn := denyClassFQN(ctx.Resolver, file, call.ReceiverText); fqn != "" && !denyNamesVariable(file, call.ReceiverNode) {
		return []string{fqn}
	}
	owners := denyExtensionOwners(ctx, call)
	if !denyMemberNames[call.Name] && !denyMentionsAllMemberOwner(file) {
		return owners
	}
	if denyNullableAnyExtension(ctx, call) {
		return owners
	}
	if typ := denyReceiverType(ctx, call.ReceiverNode); typ != "" {
		owners = append(owners, denyMethodOwner(ctx, typ))
	}
	return owners
}

// denyUnqualifiedOwners returns the owners of a call without a receiver: a statically imported function, a Kotlin
// top-level function of an on-demand-imported package or kotlin's default import (unless a declaration in scope or
// in the file's package shadows it), or a Java superclass's method.
func denyUnqualifiedOwners(ctx *api.Context, call lintCall, nargs int) []string {
	file := ctx.File
	imp := lintImportsOf(file)
	full, imported := imp.bySimple[call.Name]
	if !denyMemberNames[call.Name] && !denyMentionsAllMemberOwner(file) {
		return nil
	}
	if file.Language == scanner.LangKotlin {
		// Kotlin resolves an unqualified call to a local declaration first, then to a member of an implicit
		// receiver, innermost first (`cal.apply { }`, an extension's receiver, `this` of the enclosing class and of
		// the classes an inner class is nested in), and only then to an imported or top-level function of the file
		// or its package (#1940).
		if slackLocallyShadowed(file, call.Idx, call.Name) {
			return nil
		}
		if owner, found := denyImplicitMemberOwner(ctx, call.Idx, call.Name, false); found {
			if owner == "" {
				return nil
			}
			return []string{owner}
		}
		if !imported && (denyFileTopLevelShadows(file, call.Name, nargs) || denyPackageDeclaresFunction(ctx, call.Name, nargs)) {
			return nil
		}
	}
	if imported {
		if dot := strings.LastIndexByte(full, '.'); dot > 0 && full[dot+1:] == call.Name {
			return []string{full[:dot]}
		}
		return nil
	}
	owners := append([]string(nil), imp.stars...)
	switch file.Language {
	case scanner.LangKotlin:
		owners = append(owners, "kotlin")
	case scanner.LangJava:
		if cls := denyEnclosingJavaSuperclass(ctx.Resolver, file, call.Idx); cls != "" {
			owners = append(owners, cls)
		}
	}
	return owners
}

// denyFileTopLevelShadows reports whether the file declares a top-level function called name that a call passing
// nargs arguments without a receiver can resolve to: not an extension, and taking that many arguments.
func denyFileTopLevelShadows(file *scanner.File, name string, nargs int) bool {
	for member := file.FlatFirstChild(0); member != 0; member = file.FlatNextSib(member) {
		if file.FlatType(member) != "function_declaration" || extractIdentifierFlat(file, member) != name ||
			denyExtensionReceiverText(file, member) != "" {
			continue
		}
		if minArgs, maxArgs := denyFunctionArity(file, member); nargs >= minArgs && (maxArgs < 0 || nargs <= maxArgs) {
			return true
		}
	}
	return false
}

// denyFileTopLevelExtension reports whether the file declares a top-level extension function called name.
func denyFileTopLevelExtension(file *scanner.File, name string) bool {
	for member := file.FlatFirstChild(0); member != 0; member = file.FlatNextSib(member) {
		if file.FlatType(member) == "function_declaration" && extractIdentifierFlat(file, member) == name &&
			denyExtensionReceiverText(file, member) != "" {
			return true
		}
	}
	return false
}

// denyFunctionArity returns how many arguments a call can pass a Kotlin function: at least its parameters without a
// default value or vararg, at most all of them, or -1 with a vararg.
func denyFunctionArity(file *scanner.File, fn uint32) (minArgs, maxArgs int) {
	params, ok := file.FlatFindChild(fn, "function_value_parameters")
	if !ok {
		return 0, 0
	}
	vararg := false
	for c := file.FlatFirstChild(params); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "parameter_modifiers":
			vararg = vararg || strings.Contains(file.FlatNodeText(c), "vararg")
		case "parameter":
			hasDefault := false
			for n := file.FlatNextSib(c); n != 0 && file.FlatType(n) != "," && file.FlatType(n) != ")"; n = file.FlatNextSib(n) {
				hasDefault = hasDefault || file.FlatType(n) == "="
			}
			switch {
			case vararg:
				maxArgs = -1
			case maxArgs >= 0:
				maxArgs++
			}
			if !vararg && !hasDefault {
				minArgs++
			}
			vararg = false
		}
	}
	return minArgs, maxArgs
}

// denyExtensionReceiverText returns the receiver type a Kotlin extension function declares (`View` in
// `fun View.g()`), or "".
func denyExtensionReceiverText(file *scanner.File, fn uint32) string {
	for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "user_type", "nullable_type":
			if next := file.FlatNextSib(c); next != 0 && file.FlatType(next) == "." {
				return denyKotlinTypeText(file, c)
			}
		case "simple_identifier", "function_value_parameters":
			return ""
		}
	}
	return ""
}

// denyPackageDeclaresFunction reports whether the file's package declares, in a file the call can see
// (denyDeclarationVisible), a top-level function called name that a call passing nargs arguments without a receiver
// can resolve to, which wins over a default import. An extension or a function taking another number of arguments
// does not.
func denyPackageDeclaresFunction(ctx *api.Context, name string, nargs int) bool {
	pkg := moshiFilePackage(ctx.File)
	if ctx.Resolver == nil || pkg == "" {
		return false
	}
	// A member of a class in the package is recorded under pkg.name too, but only shadows inside its class.
	if paths, ok := typeinfer.TopLevelFunctionPaths(ctx.Resolver, pkg+"."+name, nargs); ok {
		return denyAnyVisible(ctx, paths)
	}
	return typeinfer.HasTopLevelFunctionTaking(ctx.Resolver, pkg+"."+name, nargs)
}

// denyPackageDeclaresExtension reports whether the file or its package declares a top-level extension function
// called name, in a file the call can see, which wins over kotlin's default-imported or a star-imported extension of
// that name.
func denyPackageDeclaresExtension(ctx *api.Context, name string) bool {
	if denyFileTopLevelExtension(ctx.File, name) {
		return true
	}
	pkg := moshiFilePackage(ctx.File)
	if ctx.Resolver == nil || pkg == "" {
		return false
	}
	if paths, ok := typeinfer.TopLevelExtensionPaths(ctx.Resolver, pkg+"."+name); ok {
		return denyAnyVisible(ctx, paths)
	}
	return typeinfer.HasTopLevelExtension(ctx.Resolver, pkg+"."+name)
}

// denyAnyVisible reports whether the call's file can see a declaration in one of paths.
func denyAnyVisible(ctx *api.Context, paths []string) bool {
	for _, path := range paths {
		if denyDeclarationVisible(ctx, path) {
			return true
		}
	}
	return false
}

// PerFileModuleGraphRuleIDs lists the per-file rules that read api.Context.ResourceModulesFor. The pipeline hands
// the per-file dispatcher the module graph, and keys their cached findings on it, only when one of them is active.
func PerFileModuleGraphRuleIDs() []string { return []string{"DenyListedApi"} }

// denyDeclarationVisible reports whether code in the file being checked can see a public top-level declaration in
// path (#2153). Code in a main source set sees neither test code nor a module its module does not depend on; test
// code's view is not narrowed, since its test-only dependencies are not in the module graph. Without a module graph,
// or for a file in no module, only the source set counts.
func denyDeclarationVisible(ctx *api.Context, path string) bool {
	caller := ctx.File.Path
	if path == caller {
		return true
	}
	// rawpath-ok: denyTestRoot and denyIsTestCode read the paths relative to the project root themselves.
	root := denyTestRoot(ctx, caller, path)
	// rawpath-ok: denyIsTestCode reads the path relative to root.
	if denyIsTestCode(ctx, root, caller) {
		return true
	}
	if denyIsTestCode(ctx, root, path) {
		return false
	}
	if ctx.ResourceModulesFor == nil {
		return true
	}
	mod, deps, ok := ctx.ResourceModulesFor(caller)
	if !ok || mod == "" {
		return true
	}
	declMod, _, _ := ctx.ResourceModulesFor(path)
	return declMod == "" || declMod == mod || deps[declMod]
}

// denyTestRoot returns the folder whose relative paths decide whether a and b are test code: the project root the
// run recorded or, without one, the deepest folder holding both absolute paths, so a folder above the project named
// like a test source set marks neither (#2229). A src folder gives way to its parent, which keeps the source set
// names in the relative paths.
func denyTestRoot(ctx *api.Context, a, b string) string {
	if root := projectRoot(ctx); root != "" {
		return root
	}
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return ""
	}
	dir := filepath.Dir(a)
	for other := filepath.Dir(b); dir != other && !strings.HasPrefix(other, dir+string(filepath.Separator)); {
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	if filepath.Base(dir) == "src" {
		dir = filepath.Dir(dir)
	}
	return dir
}

// denyIsTestCode reports whether path, read below root, is test code that main code cannot see: a Gradle test
// source set (src/test, src/androidTest, src/testFixtures, ...), a Bazel test folder (javatests/, kotlintests/,
// javatest/, kotlintest/), a test/ folder directly under its module's folder, or a test path the config adds
// (#2229). Default test markers such as test-utils/ or benchmark/ name modules whose main code others depend on, so
// they do not count.
func denyIsTestCode(ctx *api.Context, root, path string) bool {
	var rel string
	if root != "" && root == projectRoot(ctx) {
		rel = projectPath(ctx, path)
	} else {
		rel = scanner.RootRelativePath(root, path)
	}
	parts := strings.Split(strings.TrimPrefix(filepath.ToSlash(rel), "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		switch {
		case parts[i] == "src" && i+2 < len(parts) && scanner.IsTestSourceSetName(parts[i+1]):
			return true
		case parts[i] == "javatests" || parts[i] == "kotlintests" || parts[i] == "javatest" || parts[i] == "kotlintest":
			return true
		}
	}
	return denyInModuleRootTestFolder(ctx, path) || scanner.IsConfiguredTestPath(root, path, rel)
}

// denyInModuleRootTestFolder reports whether path is under a test/ folder whose parent is the folder of the module
// that owns path. It needs a module graph that maps folders to modules; without one it reports false.
func denyInModuleRootTestFolder(ctx *api.Context, path string) bool {
	if ctx.ResourceModulesFor == nil {
		return false
	}
	mod, _, ok := ctx.ResourceModulesFor(path)
	if !ok || mod == "" {
		return false
	}
	for dir := filepath.Dir(path); ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		if filepath.Base(dir) == "test" {
			// parent is the module folder when it is in the module and the folder above it is not.
			owner, _, _ := ctx.ResourceModulesFor(parent)
			if above, _, _ := ctx.ResourceModulesFor(filepath.Dir(parent)); owner == mod && above != mod {
				return true
			}
		}
		dir = parent
	}
}

// denyExtensionOwners returns the packages of the listed Kotlin extension functions a qualified call can be: through
// its import, an on-demand import of its package, or kotlin's default import, unless the receiver's class declares
// the member itself.
func denyExtensionOwners(ctx *api.Context, call lintCall) []string {
	file := ctx.File
	if file.Language != scanner.LangKotlin {
		return nil
	}
	imp := lintImportsOf(file)
	full := imp.bySimple[call.Name]
	var owners []string
	for _, e := range denyEntries {
		if !e.topLevel || e.member != call.Name || denyReceiverDeclaresMember(ctx, call) {
			continue
		}
		if full == e.owner+"."+call.Name {
			owners = append(owners, e.owner)
			continue
		}
		// An extension of the file's package wins over a default or on-demand import; krit does not match receiver
		// types, so any such extension makes the call unproven.
		if (e.owner == "kotlin" || denyHasStar(imp, e.owner)) && !denyPackageDeclaresExtension(ctx, call.Name) {
			owners = append(owners, e.owner)
		}
	}
	return owners
}

func denyHasStar(imp *lintImports, pkg string) bool {
	for _, s := range imp.stars {
		if s == pkg {
			return true
		}
	}
	return false
}

// denyMentionsAllMemberOwner reports whether the file imports or names in full one of denyAllMemberOwners, whose
// every method is listed, so that calls and properties of any name need their receiver typed. It is computed once per
// file.
func denyMentionsAllMemberOwner(file *scanner.File) bool {
	return filefacts.FileFact(fileFactsCache(), file, slotDenyAllMemberOwner, func() bool {
		imp := lintImportsOf(file)
		for _, full := range imp.bySimple {
			if _, ok := denyAllMemberOwners[full]; ok {
				return true
			}
		}
		for _, star := range imp.stars {
			if star == "java.util" || star == "java.text" {
				return true
			}
		}
		return bytes.Contains(file.Content, []byte("java.util.Date")) || bytes.Contains(file.Content, []byte("java.util.Calendar")) ||
			bytes.Contains(file.Content, []byte("java.text."))
	})
}

const slotDenyAllMemberOwner = "denyAllMemberOwner"

// denyConstructorNames are the simple names of the listed classes whose constructors are listed.
var denyConstructorNames = map[string]bool{"LinkedList": true, "Stack": true, "Vector": true, "Date": true, "SimpleDateFormat": true}

// denyCallMayMatch is the cheap filter run before a call is resolved: a listed function name, a listed constructor's
// class name, or any name in a file that can reach a class whose every method is listed.
func denyCallMayMatch(file *scanner.File, name string) bool {
	if denyMemberNames[name] || denyConstructorNames[name] || denyMentionsAllMemberOwner(file) {
		return true
	}
	// A listed class imported under an alias, `import java.util.LinkedList as LL`.
	_, listed := denyKnownClasses[lintImportsOf(file).bySimple[name]]
	return listed
}

// denyNamesVariable reports whether a receiver is a simple name that a variable or parameter in scope declares, so
// it is a value, not the class an import gives that name.
func denyNamesVariable(file *scanner.File, recv uint32) bool {
	switch file.FlatType(recv) {
	case "simple_identifier", "identifier":
	default:
		return false
	}
	return denyVariableTypeText(nil, file, recv) != "" || lintNameIsParameterAt(file, recv, file.FlatNodeText(recv))
}

// denyReceiverDeclaresMember reports whether the receiver's class is a source class whose own member has the
// call's name, which Kotlin picks over an extension (`class Local { fun runCatching(...) }`).
func denyReceiverDeclaresMember(ctx *api.Context, call lintCall) bool {
	if ctx.Resolver == nil {
		return false
	}
	typ := denyReceiverType(ctx, call.ReceiverNode)
	if typ == "" {
		return false
	}
	info := ctx.Resolver.ClassHierarchy(typ)
	if info == nil {
		return false
	}
	for _, m := range info.Members {
		if m.Name == call.Name && m.Kind == "function" {
			return true
		}
	}
	return false
}

// denyNullableAnyExtension reports whether a Kotlin `x.toString()`, `x.equals(y)` or `x.hashCode()` without a safe
// call has a nullable receiver, which makes it kotlin's `Any?` extension rather than the class's method.
func denyNullableAnyExtension(ctx *api.Context, call lintCall) bool {
	file := ctx.File
	if file.Language != scanner.LangKotlin || (call.Name != "toString" && call.Name != "equals" && call.Name != "hashCode") {
		return false
	}
	if nav := file.FlatFirstChild(call.Idx); file.FlatType(nav) == "navigation_expression" && strings.Contains(file.FlatNodeText(nav), "?.") {
		return false
	}
	if ctx.Resolver != nil {
		if typ := ctx.Resolver.ResolveFlatNode(call.ReceiverNode, file); typ != nil && typ.Name != "" {
			return typ.Nullable
		}
	}
	return file.FlatType(call.ReceiverNode) == "simple_identifier" && strings.HasSuffix(denyVariableTypeText(ctx.Resolver, file, call.ReceiverNode), "?")
}

// denyMethodOwner maps a receiver type to the listed class a method called on it is declared in: RxJava 3 subjects,
// processors, connectable and grouped streams and RxRelay relays inherit the five base types' methods, and every
// View subtype inherits View's.
func denyMethodOwner(ctx *api.Context, fqn string) string {
	simple := fqn[strings.LastIndexByte(fqn, '.')+1:]
	pkg := strings.TrimSuffix(fqn, "."+simple)
	switch pkg {
	case "io.reactivex.rxjava3.core", "io.reactivex.rxjava3.subjects", "io.reactivex.rxjava3.processors",
		"io.reactivex.rxjava3.observables", "io.reactivex.rxjava3.flowables", "com.jakewharton.rxrelay3":
		for _, base := range []string{"Completable", "Single", "Maybe", "Flowable"} {
			if strings.Contains(simple, base) {
				return "io.reactivex.rxjava3.core." + base
			}
		}
		if strings.HasSuffix(simple, "Processor") {
			return "io.reactivex.rxjava3.core.Flowable"
		}
		return "io.reactivex.rxjava3.core.Observable"
	}
	if slackClassExtends(ctx.Resolver, fqn, "android.view.View") {
		return "android.view.View"
	}
	return fqn
}

// denyReceiverType returns the FQN of a receiver's type: the source resolver's, the declared type of the variable a
// name refers to (or the listed class its initializer constructs), or the class a constructor call or a listed
// class's static factory returns.
func denyReceiverType(ctx *api.Context, recv uint32) string {
	file := ctx.File
	if ctx.Resolver != nil {
		if typ := denyResolvedType(ctx, recv); typ != nil {
			// The file's imports decide which listed class a simple name is: the resolver can pick a same-named
			// source class from another package (HOM-31).
			if alt := denyAnyClassFQN(ctx.Resolver, file, typ.Name); strings.Contains(alt, ".") && alt != typ.FQN &&
				lintImportsOf(file).bySimple[typ.Name] != typ.FQN {
				return alt
			}
			if strings.Contains(typ.FQN, ".") {
				return typ.FQN
			}
			if fqn := lintImportsOf(file).bySimple[typ.Name]; fqn != "" {
				return fqn
			}
			// A source class the resolver names without its package.
			if info := ctx.Resolver.ClassHierarchy(typ.Name); info != nil && strings.Contains(info.FQN, ".") {
				return info.FQN
			}
		}
	}
	switch file.FlatType(recv) {
	case "simple_identifier", "identifier":
		return denyAnyClassFQN(ctx.Resolver, file, denyVariableTypeText(ctx.Resolver, file, recv))
	case "call_expression", "object_creation_expression":
		return denyCallResultClass(ctx.Resolver, file, recv)
	case "navigation_expression":
		sel := denySelectorNode(file, recv)
		if sel == 0 {
			return ""
		}
		owner := denyReceiverType(ctx, file.FlatFirstChild(recv))
		// `calendar.time` is Calendar.getTime(), a Date.
		if owner == "java.util.Calendar" && file.FlatNodeText(sel) == "time" {
			return "java.util.Date"
		}
		return denyMemberPropertyType(ctx, owner, file.FlatNodeText(sel))
	case "indexing_expression":
		// `views[0]`: the element type, the last type argument of the collection's type.
		if ctx.Resolver != nil {
			if typ := ctx.Resolver.ResolveFlatNode(file.FlatFirstChild(recv), file); typ != nil && len(typ.TypeArgs) > 0 {
				if el := typ.TypeArgs[len(typ.TypeArgs)-1]; el.Name != "" {
					if strings.Contains(el.FQN, ".") {
						return el.FQN
					}
					return denyAnyClassFQN(ctx.Resolver, file, el.Name)
				}
			}
		}
	case "parenthesized_expression":
		for c := file.FlatFirstChild(recv); c != 0; c = file.FlatNextSib(c) {
			if file.FlatIsNamed(c) {
				return denyReceiverType(ctx, c)
			}
		}
	}
	return ""
}

// denyResolvedType returns the resolver's type for a receiver, or nil. The resolver answers a member it does not
// know with the owner's type (`cal.time` as Calendar), so for a navigation `a.b` its answer counts only when it differs
// from a's type; otherwise the navigation is typed from source.
func denyResolvedType(ctx *api.Context, recv uint32) *typeinfer.ResolvedType {
	file := ctx.File
	typ := ctx.Resolver.ResolveFlatNode(recv, file)
	if typ == nil || typ.Name == "" {
		return nil
	}
	if file.FlatType(recv) == "navigation_expression" {
		if owner := ctx.Resolver.ResolveFlatNode(file.FlatFirstChild(recv), file); owner != nil && owner.Name == typ.Name && owner.FQN == typ.FQN {
			return nil
		}
	}
	return typ
}

// denyCallResultClass returns the listed class a constructor call (`Date()`, `new Date()`) creates or a listed
// class's static call (`Calendar.getInstance()`) returns, or "".
func denyCallResultClass(res typeinfer.TypeResolver, file *scanner.File, call uint32) string {
	c, ok := lintCallAt(file, call)
	if !ok {
		return ""
	}
	if file.FlatType(call) == "object_creation_expression" || c.ReceiverText == "" {
		return denyClassFQN(res, file, c.TypeText)
	}
	if fqn := denyClassFQN(res, file, c.ReceiverText); denyAllMemberOwners[fqn] != "" && (c.Name == "getInstance" || c.Name == "getDateInstance" ||
		c.Name == "getTimeInstance" || c.Name == "getDateTimeInstance") {
		return fqn
	}
	// RxJava 3's static factories return their own type (`Observable.just(1)`), and a subject's, processor's or
	// relay's `create*` returns it (`BehaviorSubject.createDefault(0)`).
	fqn := denyAnyClassFQN(res, file, c.ReceiverText)
	switch denyRxPackage(fqn) {
	case "io.reactivex.rxjava3.core":
		return fqn
	case "io.reactivex.rxjava3.subjects", "io.reactivex.rxjava3.processors", "com.jakewharton.rxrelay3":
		if strings.HasPrefix(c.Name, "create") {
			return fqn
		}
	}
	return ""
}

// denyRxPackage returns the RxJava 3 or RxRelay 3 package of a class FQN, or "".
func denyRxPackage(fqn string) string {
	dot := strings.LastIndexByte(fqn, '.')
	if dot < 0 {
		return ""
	}
	switch pkg := fqn[:dot]; pkg {
	case "io.reactivex.rxjava3.core", "io.reactivex.rxjava3.subjects", "io.reactivex.rxjava3.processors", "com.jakewharton.rxrelay3":
		return pkg
	}
	return ""
}

// denyFieldHits reports a static field reference through the class name (`Calendar.YEAR`), and a Kotlin property
// of a class whose every method is listed (`date.time`), which Lint resolves to its getter.
func denyFieldHits(ctx *api.Context, idx uint32) []denyHit {
	file := ctx.File
	if !denyMentionsAllMemberOwner(file) {
		return nil
	}
	if parent, ok := file.FlatParent(idx); ok && file.FlatType(parent) == "call_expression" && file.FlatFirstChild(parent) == idx {
		return nil
	}
	if hits, ok := denyImplicitPropertyWriteHits(ctx, idx); ok {
		return hits
	}
	recv := file.FlatFirstChild(idx)
	selector := denySelectorNode(file, idx)
	if recv == 0 || selector == 0 {
		return nil
	}
	if denyIsConstantName(file.FlatNodeText(selector)) {
		if msg, ok := denyAllFieldOwners[denyClassFQN(ctx.Resolver, file, file.FlatNodeText(recv))]; ok {
			return []denyHit{{slackDenyListedAPI, msg, idx}}
		}
		return nil
	}
	if file.Language != scanner.LangKotlin {
		return nil
	}
	owner := denyReceiverType(ctx, recv)
	if msg, ok := denyAllMemberOwners[owner]; ok && denyDeclaresProperty(owner, file.FlatNodeText(selector)) {
		return []denyHit{{slackDenyListedAPI, msg, selector}}
	}
	return nil
}

// denyImplicitPropertyWriteHits matches an unqualified Kotlin property write, `timeInMillis = t` inside
// `cal.apply { }`, against the implicit receiver's listed setters; ok is false when idx is not one. A local or
// parameter of that name is what the write assigns instead.
func denyImplicitPropertyWriteHits(ctx *api.Context, idx uint32) ([]denyHit, bool) {
	file := ctx.File
	if file.Language != scanner.LangKotlin || file.FlatType(idx) != "directly_assignable_expression" || file.FlatNamedChildCount(idx) != 1 {
		return nil, false
	}
	id := file.FlatFirstChild(idx)
	if file.FlatType(id) != "simple_identifier" {
		return nil, false
	}
	name := file.FlatNodeText(id)
	if slackLocallyShadowed(file, idx, name) {
		return nil, true
	}
	if owner, found := denyImplicitMemberOwner(ctx, idx, name, true); found && owner != "" {
		return []denyHit{{slackDenyListedAPI, denyAllMemberOwners[owner], id}}, true
	}
	return nil, true
}

// denyImplicitPropertyNames are the Kotlin property names of denyAllMemberOwners' getters and setters (`time`,
// `timeInMillis`, `isLenient`), the only unqualified identifiers denyImplicitPropertyReadHits looks at.
var denyImplicitPropertyNames = func() map[string]bool {
	m := map[string]bool{}
	for owner := range denyAllMemberOwners {
		for method := range denyDeclaredMethods[owner] {
			for _, prefix := range []string{"get", "set"} {
				if rest, ok := strings.CutPrefix(method, prefix); ok && rest != "" && rest[0] >= 'A' && rest[0] <= 'Z' {
					m[strings.ToLower(rest[:1])+rest[1:]] = true
				}
			}
			if strings.HasPrefix(method, "is") {
				m[method] = true
			}
		}
	}
	return m
}()

// denyImplicitPropertyReads matches the unqualified property reads in the body of a scope-function lambda or an
// extension function, the declarations that bring an implicit receiver a listed getter can belong to. A nested
// lambda or function that brings its own receiver is visited on its own, and a nested class's body is not this
// receiver's; each identifier is still resolved through every receiver in scope at it.
func denyImplicitPropertyReads(ctx *api.Context, decl uint32) []denyHit {
	file := ctx.File
	if file.Language != scanner.LangKotlin || !denyMentionsAllMemberOwner(file) || !denyBringsReceiver(file, decl) {
		return nil
	}
	var hits []denyHit
	var walk func(n uint32)
	walk = func(n uint32) {
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "simple_identifier":
				hits = append(hits, denyImplicitPropertyReadHits(ctx, c)...)
				continue
			case "lambda_literal", "function_declaration":
				if denyBringsReceiver(file, c) {
					continue
				}
			case "class_declaration", "object_declaration", "object_literal", "companion_object":
				continue
			}
			walk(c)
		}
	}
	walk(decl)
	return hits
}

// denyBringsReceiver reports a scope-function lambda (`x.apply { }`, `x.run { }`, `with(x) { }`) or an extension
// function.
func denyBringsReceiver(file *scanner.File, n uint32) bool {
	switch file.FlatType(n) {
	case "lambda_literal":
		return denyScopeReceiver(file, n) != 0
	case "function_declaration":
		return denyExtensionReceiverText(file, n) != ""
	}
	return false
}

// denyImplicitPropertyReadHits matches an unqualified Kotlin property read, `timeInMillis` inside `cal.run { }`,
// against the implicit receiver's listed getters. A local or parameter of that name, a declaration's own name, a
// selector after a dot, a callee, a named argument's label and an assignment target are not reads of it.
func denyImplicitPropertyReadHits(ctx *api.Context, idx uint32) []denyHit {
	file := ctx.File
	if file.Language != scanner.LangKotlin || !denyImplicitPropertyNames[string(file.FlatNodeBytes(idx))] || !denyMentionsAllMemberOwner(file) {
		return nil
	}
	name := file.FlatNodeText(idx)
	parent, ok := file.FlatParent(idx)
	if !ok {
		return nil
	}
	switch file.FlatType(parent) {
	case "navigation_suffix", "directly_assignable_expression", "variable_declaration", "parameter", "class_parameter",
		"function_declaration", "class_declaration", "object_declaration", "identifier", "type_alias", "enum_entry",
		"callable_reference", "label", "import_alias", "annotated_lambda", "infix_expression":
		return nil
	case "call_expression":
		if file.FlatFirstChild(parent) == idx {
			return nil
		}
	case "value_argument":
		if next := file.FlatNextSib(idx); next != 0 && file.FlatType(next) == "=" {
			return nil
		}
	}
	if slackLocallyShadowed(file, idx, name) {
		return nil
	}
	if owner, found := denyImplicitMemberOwner(ctx, idx, name, true); found && owner != "" {
		return []denyHit{{slackDenyListedAPI, denyAllMemberOwners[owner], idx}}
	}
	return nil
}

// denyDeclaredMethods are the public methods each of denyAllMemberOwners declares (JDK 17). Lint matches the class
// that declares the resolved method, so an inherited Object method or a Kotlin extension (`date.let {}`) is not
// reported, and a SimpleDateFormat call of a DateFormat method is reported as DateFormat's.
var denyDeclaredMethods = map[string]map[string]bool{
	"java.util.Date": denyNameSet("after before clone compareTo equals from getDate getDay getHours getMinutes getMonth " +
		"getSeconds getTime getTimezoneOffset getYear hashCode parse setDate setHours setMinutes setMonth setSeconds setTime " +
		"setYear toGMTString toInstant toLocaleString toString UTC"),
	"java.util.Calendar": denyNameSet("add after before clear clone compareTo equals get getActualMaximum getActualMinimum " +
		"getAvailableCalendarTypes getAvailableLocales getCalendarType getDisplayName getDisplayNames getFirstDayOfWeek " +
		"getGreatestMinimum getInstance getLeastMaximum getMaximum getMinimalDaysInFirstWeek getMinimum getTime " +
		"getTimeInMillis getTimeZone getWeeksInWeekYear getWeekYear hashCode isLenient isSet isWeekDateSupported roll set " +
		"setFirstDayOfWeek setLenient setMinimalDaysInFirstWeek setTime setTimeInMillis setTimeZone setWeekDate toInstant toString"),
	"java.text.DateFormat": denyNameSet("clone equals format getAvailableLocales getCalendar getDateInstance " +
		"getDateTimeInstance getInstance getNumberFormat getTimeInstance getTimeZone hashCode isLenient parse parseObject " +
		"setCalendar setLenient setNumberFormat setTimeZone"),
	"java.text.SimpleDateFormat": denyNameSet("applyLocalizedPattern applyPattern clone equals format " +
		"formatToCharacterIterator get2DigitYearStart getDateFormatSymbols hashCode parse set2DigitYearStart " +
		"setDateFormatSymbols toLocalizedPattern toPattern"),
}

func denyNameSet(names string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}

// denyDeclares reports whether a method called name on owner resolves to one of the listed classes: owner itself,
// or for SimpleDateFormat its superclass DateFormat.
func denyDeclares(owner, name string) bool {
	if denyDeclaredMethods[owner][name] {
		return true
	}
	return owner == "java.text.SimpleDateFormat" && denyDeclaredMethods["java.text.DateFormat"][name]
}

// denyHasMember reports whether name is a member of owner that krit knows: one of its declared methods, or a listed
// non-top-level entry.
func denyHasMember(owner, name string) bool {
	if denyDeclares(owner, name) {
		return true
	}
	for _, e := range denyEntries {
		if !e.topLevel && e.owner == owner && e.member == name {
			return true
		}
	}
	return false
}

// denyDeclaresProperty reports whether a Kotlin property of owner is one of its listed getters or setters.
func denyDeclaresProperty(owner, name string) bool {
	if name == "" {
		return false
	}
	// A Boolean getter keeps its name (`isLenient`); others drop `get` (`time` is getTime and setTime).
	if strings.HasPrefix(name, "is") && denyDeclares(owner, name) {
		return true
	}
	capital := strings.ToUpper(name[:1]) + name[1:]
	return denyDeclares(owner, "get"+capital) || denyDeclares(owner, "set"+capital)
}

// denyImportHits reports an import of a listed static field (`import java.util.Calendar.YEAR`).
func denyImportHits(file *scanner.File, idx uint32) []denyHit {
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(file.FlatNodeText(idx)), "import"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "static "))
	text = strings.TrimSpace(strings.TrimSuffix(text, ";"))
	if i := strings.Index(text, " as "); i >= 0 {
		text = text[:i]
	}
	text = strings.Join(strings.Fields(text), "")
	dot := strings.LastIndexByte(text, '.')
	if dot < 0 {
		return nil
	}
	if msg, ok := denyAllFieldOwners[text[:dot]]; ok && denyIsConstantName(text[dot+1:]) {
		return []denyHit{{slackDenyListedAPI, msg, idx}}
	}
	return nil
}

func denyIsConstantName(s string) bool {
	return s != "" && s[0] >= 'A' && s[0] <= 'Z' && strings.ToUpper(s) == s
}

// denyClassFQN resolves the name of a listed class written in file: in full, through an import or through an
// on-demand import of its package. It returns "" for anything else.
func denyClassFQN(res typeinfer.TypeResolver, file *scanner.File, text string) string {
	fqn := denyAnyClassFQN(res, file, text)
	if _, ok := denyKnownClasses[fqn]; ok {
		return fqn
	}
	return ""
}

// denyAnyClassFQN resolves a class name through the file's imports; a name with no import resolves to a class of
// the file's package the resolver knows, to a listed class of an on-demand-imported package, or to itself.
func denyAnyClassFQN(res typeinfer.TypeResolver, file *scanner.File, text string) string {
	text = strings.TrimSuffix(strings.Join(strings.Fields(text), ""), "?")
	if i := strings.IndexByte(text, '<'); i >= 0 {
		text = text[:i]
	}
	if text == "" {
		return ""
	}
	imp := lintImportsOf(file)
	head, rest, nested := strings.Cut(text, ".")
	if full, ok := imp.bySimple[head]; ok {
		if nested {
			return full + "." + rest
		}
		return full
	}
	if !nested {
		// A class of the file's own package (in any file) wins over an on-demand import, in Kotlin and Java.
		if pkg := moshiFilePackage(file); res != nil && pkg != "" {
			if info := res.ClassHierarchy(pkg + "." + text); info != nil && info.FQN == pkg+"."+text {
				return info.FQN
			}
		}
		for _, star := range imp.stars {
			if _, ok := denyKnownClasses[star+"."+text]; ok {
				return star + "." + text
			}
		}
	}
	return text
}

// denyEnclosingJavaSuperclass returns the listed class a Java class enclosing idx directly extends, whose methods an
// unqualified call can reach, or "".
func denyEnclosingJavaSuperclass(res typeinfer.TypeResolver, file *scanner.File, idx uint32) string {
	for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
		if file.FlatType(p) != "class_declaration" {
			continue
		}
		if sc, ok := file.FlatFindChild(p, "superclass"); ok {
			for c := file.FlatFirstChild(sc); c != 0; c = file.FlatNextSib(c) {
				if fqn := denyClassFQN(res, file, file.FlatNodeText(c)); fqn != "" && file.FlatIsNamed(c) {
					return fqn
				}
			}
		}
		return ""
	}
	return ""
}

// denySelectorNode returns the member name of a Kotlin navigation_expression or Java field_access, or 0.
func denySelectorNode(file *scanner.File, nav uint32) uint32 {
	var last uint32
	for c := file.FlatFirstChild(nav); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "navigation_suffix":
			if id, ok := file.FlatFindChild(c, "simple_identifier"); ok {
				last = id
			}
		case "identifier":
			last = c
		}
	}
	if last == file.FlatFirstChild(nav) {
		return 0
	}
	return last
}

// denyVariableTypeText returns the declared type of the Kotlin or Java variable or parameter a name refers to, or,
// for a Kotlin property without a type, the listed class its initializer creates; "" when neither is shown.
func denyVariableTypeText(res typeinfer.TypeResolver, file *scanner.File, use uint32) string {
	name := file.FlatNodeText(use)
	child := use
	for parent, ok := file.FlatParent(use); ok; parent, ok = file.FlatParent(parent) {
		switch file.FlatType(parent) {
		case "statements", "block", "class_body", "source_file":
			for sib, found := file.FlatPrevSibling(child); found; sib, found = file.FlatPrevSibling(sib) {
				if t, matched := denyDeclarationType(res, file, sib, name); matched {
					return t
				}
			}
			if file.FlatType(parent) == "class_body" {
				for sib, found := file.FlatNextSibling(child); found; sib, found = file.FlatNextSibling(sib) {
					if t, matched := denyDeclarationType(res, file, sib, name); matched {
						return t
					}
				}
			}
		case "function_declaration", "method_declaration", "constructor_declaration", "secondary_constructor":
			for c := file.FlatFirstChild(parent); c != 0; c = file.FlatNextSib(c) {
				if file.FlatType(c) != "function_value_parameters" && file.FlatType(c) != "formal_parameters" {
					continue
				}
				for p := file.FlatFirstChild(c); p != 0; p = file.FlatNextSib(p) {
					if t, matched := denyParameterType(file, p, name); matched {
						return t
					}
				}
			}
		case "lambda_literal":
			if params, ok := file.FlatFindChild(parent, "lambda_parameters"); ok && lintParamsDeclare(file, params, name) {
				return ""
			}
		case "class_declaration":
			if ctor, ok := file.FlatFindChild(parent, "primary_constructor"); ok {
				if params, ok := file.FlatFindChild(ctor, "class_parameters"); ok {
					ctor = params
				}
				for p := file.FlatFirstChild(ctor); p != 0; p = file.FlatNextSib(p) {
					if t, matched := denyParameterType(file, p, name); matched {
						return t
					}
				}
			}
		}
		child = parent
	}
	return ""
}

func denyParameterType(file *scanner.File, p uint32, name string) (string, bool) {
	switch file.FlatType(p) {
	case "parameter", "class_parameter":
		if extractIdentifierFlat(file, p) == name {
			return denyKotlinTypeText(file, slackDeclaredTypeAfterColon(file, p)), true
		}
	case "formal_parameter":
		if id, ok := file.FlatFindChild(p, "identifier"); ok && file.FlatNodeText(id) == name {
			return denyJavaTypeText(file, p), true
		}
	}
	return "", false
}

func denyDeclarationType(res typeinfer.TypeResolver, file *scanner.File, decl uint32, name string) (string, bool) {
	switch file.FlatType(decl) {
	case "property_declaration":
		v, ok := file.FlatFindChild(decl, "variable_declaration")
		if !ok || extractIdentifierFlat(file, v) != name {
			return "", false
		}
		if t := denyKotlinTypeText(file, slackDeclaredTypeAfterColon(file, v)); t != "" {
			return t, true
		}
		if init := lintInitializerAfterEquals(file, decl); file.FlatType(init) == "call_expression" {
			return denyCallResultClass(res, file, init), true
		}
		return "", true
	case "local_variable_declaration", "field_declaration":
		for d := file.FlatFirstChild(decl); d != 0; d = file.FlatNextSib(d) {
			if file.FlatType(d) == "variable_declarator" {
				if id, ok := file.FlatFindChild(d, "identifier"); ok && file.FlatNodeText(id) == name {
					return denyJavaTypeText(file, decl), true
				}
			}
		}
	}
	return "", false
}

// denyKotlinTypeText returns the (possibly qualified) name of a Kotlin user type, with a `?` suffix when it is
// nullable, or "".
func denyKotlinTypeText(file *scanner.File, typ uint32) string {
	suffix := ""
	if file.FlatType(typ) == "nullable_type" {
		typ = file.FlatFirstChild(typ)
		suffix = "?"
	}
	if typ == 0 || file.FlatType(typ) != "user_type" {
		return ""
	}
	var parts []string
	for c := file.FlatFirstChild(typ); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "type_identifier" {
			parts = append(parts, file.FlatNodeText(c))
		}
	}
	return strings.Join(parts, ".") + suffix
}

// denyJavaTypeText returns the type name (without type arguments) of a Java declaration or parameter, or "".
func denyJavaTypeText(file *scanner.File, decl uint32) string {
	for c := file.FlatFirstChild(decl); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "type_identifier", "scoped_type_identifier", "generic_type":
			text := strings.Join(strings.Fields(file.FlatNodeText(c)), "")
			if i := strings.IndexByte(text, '<'); i >= 0 {
				text = text[:i]
			}
			return text
		}
	}
	return ""
}

// denyImplicitReceiver is one implicit receiver in scope at an unqualified Kotlin call: typ is its class's FQN, ""
// when krit cannot type it, and decl is the class declaration for `this@Class`, 0 otherwise.
type denyImplicitReceiver struct {
	typ  string
	decl uint32
}

// denyImplicitReceivers returns the implicit receivers in scope at idx, innermost first, as Kotlin ranks them: the
// receiver a scope-function lambda binds (`x.apply { }`, `x.run { }`, `with(x) { }`), an extension function's
// receiver, and `this` of the enclosing class or object, then of each class an `inner` class is nested in. A lambda
// that binds no receiver (`xs.forEach { }`) adds none.
func denyImplicitReceivers(ctx *api.Context, idx uint32) []denyImplicitReceiver {
	file := ctx.File
	var out []denyImplicitReceiver
	for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "lambda_literal":
			if recv := denyScopeReceiver(file, p); recv != 0 {
				out = append(out, denyImplicitReceiver{typ: denyReceiverType(ctx, recv)})
			}
		case "function_declaration":
			if text := denyExtensionReceiverText(file, p); text != "" {
				out = append(out, denyImplicitReceiver{typ: denyAnyClassFQN(ctx.Resolver, file, text)})
			}
		case "class_declaration", "object_declaration":
			pkg := moshiFilePackage(file)
			owner, _ := slackDeclOwner(file, p, pkg)
			name := extractIdentifierFlat(file, p)
			switch {
			case owner != "":
				name = owner + "." + name
			case pkg != "":
				name = pkg + "." + name
			}
			// The source index keys a nested class by package and simple name; SourceClass maps the nested FQN
			// to its entry, so the class's supertypes can be followed.
			if finder, ok := ctx.Resolver.(typeinfer.SourceClassFinder); ok && owner != "" {
				if info := finder.SourceClass(name); info != nil && info.FQN != "" {
					name = info.FQN
				}
			}
			out = append(out, denyImplicitReceiver{typ: name, decl: p})
			// Only an inner class sees its outer class's `this`.
			if file.FlatType(p) == "object_declaration" || !file.FlatHasModifier(p, "inner") {
				return out
			}
		}
	}
	return out
}

// denyImplicitMemberOwner returns the listed owner of the function (or, with property set, the property) called name
// that an unqualified Kotlin reference at idx reaches through its implicit receivers, innermost first. found with an
// empty owner means a receiver krit can see declares the member itself, so nothing listed is reached. found is false
// when no receiver is proven to have or to lack it: krit then stops looking outward, so a receiver it cannot type
// never lets the search reach a listed member of an outer one.
func denyImplicitMemberOwner(ctx *api.Context, idx uint32, name string, property bool) (owner string, found bool) {
	for _, r := range denyImplicitReceivers(ctx, idx) {
		if r.decl != 0 && denyClassBodyDeclares(ctx.File, r.decl, name, property) {
			return "", true
		}
		if r.typ == "" {
			return "", false
		}
		o := denyMethodOwner(ctx, r.typ)
		if property {
			if _, listed := denyAllMemberOwners[o]; listed && denyDeclaresProperty(o, name) {
				return o, true
			}
		} else if denyHasMember(o, name) {
			return o, true
		}
		if !denyReceiverLacks(ctx, r.typ, name, property, map[string]bool{}) {
			return "", false
		}
	}
	return "", false
}

// denyClassBodyDeclares reports whether a Kotlin class or object declares a function (or, with property set, a
// property, constructor properties included) called name in its body.
func denyClassBodyDeclares(file *scanner.File, decl uint32, name string, property bool) bool {
	if property {
		if ctor, ok := file.FlatFindChild(decl, "primary_constructor"); ok {
			for p := file.FlatFirstChild(ctor); p != 0; p = file.FlatNextSib(p) {
				if file.FlatType(p) == "class_parameter" && extractIdentifierFlat(file, p) == name {
					if _, isProperty := file.FlatFindChild(p, "binding_pattern_kind"); isProperty {
						return true
					}
				}
			}
		}
	}
	body, ok := file.FlatFindChild(decl, "class_body")
	if !ok {
		return false
	}
	for m := file.FlatFirstChild(body); m != 0; m = file.FlatNextSib(m) {
		switch file.FlatType(m) {
		case "function_declaration":
			if !property && extractIdentifierFlat(file, m) == name {
				return true
			}
		case "property_declaration":
			if v, ok := file.FlatFindChild(m, "variable_declaration"); property && ok && extractIdentifierFlat(file, v) == name {
				return true
			}
		}
	}
	return false
}

// denyReceiverLacks reports whether krit can prove that the class fqn has no member called name, so an unqualified
// reference passes it by: a listed class whose methods krit knows in full, or a source class that declares no such
// member and whose supertypes all lack it too. A property lookup also reads a same-file class's constructor
// properties, which the resolver does not record.
func denyReceiverLacks(ctx *api.Context, fqn, name string, property bool, seen map[string]bool) bool {
	switch {
	case fqn == "kotlin.Any" || fqn == "java.lang.Object":
		return true
	case denyDeclaredMethods[fqn] != nil:
		return !denyDeclares(fqn, name) && !denyDeclaresProperty(fqn, name)
	case ctx.Resolver == nil || seen[fqn]:
		return seen[fqn]
	}
	seen[fqn] = true
	info := ctx.Resolver.ClassHierarchy(fqn)
	if info == nil || info.FQN != fqn || info.File == "" {
		return false
	}
	for _, m := range info.Members {
		if m.Name == name {
			return false
		}
	}
	if property && info.File == ctx.File.Path && denySameFilePropertyType(ctx, info.Name, name) != "" {
		return false
	}
	for _, super := range slackRecordedSupertypes(info) {
		if !denyReceiverLacks(ctx, slackSupertypeFQN(ctx.Resolver, info, super), name, property, seen) {
			return false
		}
	}
	return true
}

// denyScopeReceiver returns the receiver expression a lambda passed to `x.apply { }`, `x.run { }` or `with(x) { }`
// binds as `this`, or 0.
func denyScopeReceiver(file *scanner.File, lambda uint32) uint32 {
	call := lambda
	for call != 0 && file.FlatType(call) != "call_expression" {
		call, _ = file.FlatParent(call)
	}
	if call == 0 {
		return 0
	}
	if inner := file.FlatFirstChild(call); file.FlatType(inner) == "call_expression" {
		if c, ok := lintCallAt(file, inner); ok && c.Name == "with" && c.ReceiverNode == 0 && len(c.Args) == 1 {
			return c.Args[0]
		}
		return 0
	}
	if c, ok := lintCallAt(file, call); ok && (c.Name == "apply" || c.Name == "run") {
		return c.ReceiverNode
	}
	return 0
}

// denyMemberPropertyType returns the FQN of the declared type of a property called name of the source class owner,
// resolved through the declaring file's imports, or "".
func denyMemberPropertyType(ctx *api.Context, owner, name string) string {
	if ctx.Resolver == nil || owner == "" {
		return ""
	}
	info := ctx.Resolver.ClassHierarchy(owner)
	if info == nil {
		return ""
	}
	// The resolver records body members only; a class declared in this file is read for constructor properties.
	if info.File == ctx.File.Path {
		if t := denySameFilePropertyType(ctx, info.Name, name); t != "" {
			return t
		}
	}
	for _, m := range info.Members {
		if m.Name != name || m.Kind != "property" || m.Type == nil || m.Type.Name == "" {
			continue
		}
		if strings.Contains(m.Type.FQN, ".") {
			return m.Type.FQN
		}
		return slackSupertypeFQN(ctx.Resolver, info, m.Type.Name)
	}
	return ""
}

// denySameFilePropertyType returns the FQN of the declared type of a constructor or body property called name of the
// class cls declared in the current file, or "".
func denySameFilePropertyType(ctx *api.Context, cls, name string) string {
	file := ctx.File
	var out string
	file.FlatWalkNodes(0, "class_declaration", func(decl uint32) {
		if id, ok := file.FlatFindChild(decl, "type_identifier"); out != "" || !ok || file.FlatNodeText(id) != cls {
			return
		}
		if ctor, ok := file.FlatFindChild(decl, "primary_constructor"); ok {
			for p := file.FlatFirstChild(ctor); p != 0; p = file.FlatNextSib(p) {
				if file.FlatType(p) == "class_parameter" && extractIdentifierFlat(file, p) == name {
					if _, isProperty := file.FlatFindChild(p, "binding_pattern_kind"); isProperty {
						out = denyAnyClassFQN(ctx.Resolver, file, denyKotlinTypeText(file, slackDeclaredTypeAfterColon(file, p)))
					}
					return
				}
			}
		}
		if body, ok := file.FlatFindChild(decl, "class_body"); ok {
			for m := file.FlatFirstChild(body); m != 0; m = file.FlatNextSib(m) {
				if t, matched := denyDeclarationType(ctx.Resolver, file, m, name); matched {
					out = denyAnyClassFQN(ctx.Resolver, file, t)
					return
				}
			}
		}
	})
	return out
}
