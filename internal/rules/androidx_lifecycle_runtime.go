package rules

import (
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// Ports of NonNullableMutableLiveDataDetector (androidx.lifecycle:lifecycle-livedata-core) and LifecycleWhenChecks
// (androidx.lifecycle:lifecycle-runtime) from androidx.lifecycle 2.11.1. Both are Kotlin-only, production-source
// checks (Lint's JAVA_FILE_SCOPE).

const axlLivedataPackage = "androidx.lifecycle"

// NullSafeMutableLiveDataRule ports NullSafeMutableLiveData: null, or a nullable value, set on a LiveData whose type
// argument is non-nullable.
type NullSafeMutableLiveDataRule struct {
	FlatDispatchBase
	BaseRule
}

// UnsafeLifecycleWhenUsageRule ports UnsafeLifecycleWhenUsage: View access in the finally block of a try that
// suspends inside Lifecycle.whenStarted/whenCreated/whenResumed, which may run after the Lifecycle left the state.
type UnsafeLifecycleWhenUsageRule struct {
	FlatDispatchBase
	BaseRule
}

func (r *NullSafeMutableLiveDataRule) fileMentions() []string { return []string{"LiveData"} }
func (r *UnsafeLifecycleWhenUsageRule) fileMentions() []string {
	return []string{"androidx.lifecycle", "when"}
}

// Confidence is medium: nullability and LiveData types are proven from same-file declarations.
func (r *NullSafeMutableLiveDataRule) Confidence() float64 { return api.ConfidenceMedium }

// Confidence is medium: suspend calls and View receivers are proven from same-file declarations and known APIs.
func (r *UnsafeLifecycleWhenUsageRule) Confidence() float64 { return api.ConfidenceMedium }

func (r *NullSafeMutableLiveDataRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "NullSafeMutableLiveData", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The LiveData's type argument comes from a same-file declaration (declared type, MutableLiveData<T>() " +
				"initializer, or a same-file subclass); a nullable value is a name declared nullable, or a call of a " +
				"same-file function with a nullable return type.",
			"A nullable name is skipped when a smart cast may apply: the then branch of an if whose condition is a " +
				"conjunction with a non-null test of it (`!= null`, `is`, `!isNullOrEmpty()`), the else branch of one " +
				"whose condition is a disjunction with a null test, a when branch after such a test or `null ->`, the " +
				"lambda of a safe call on it, or an earlier statement in an enclosing block (`!!`, `?: return`, " +
				"`?: error()`, requireNotNull/require(x != null), `if (x == null || ...) return`, a when entry " +
				"`x == null -> return`) that runs whenever its statement completes (not in a lambda, local function, " +
				"branch or loop body, short-circuited operand or try clause with a catch), for the declaration the value " +
				"reads, unless that declaration is assigned between the proof and the value (an assignment of a value " +
				"that is not provably nullable keeps the smart cast). Lint follows the exact smart cast, so a proof " +
				"outside these shapes is reported; an error() or TODO() declared in another file of the package, " +
				"star-imported, or inherited, is still taken for Kotlin's.",
			"Lint's quick fixes are not ported.",
		}}
}

func (r *UnsafeLifecycleWhenUsageRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnsafeLifecycleWhenUsage", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Suspend calls are calls of same-file suspend functions the call can reach (receiverless calls of " +
				"functions in an enclosing scope or inherited from a same-file supertype, calls on a value declared as " +
				"that same-file class, and same-file extensions; a receiverless call inside `with(other) { }` or " +
				"`other.run { }` is not attributed to `other`), of the kotlinx.coroutines top-level suspend " +
				"functions, and of suspend members (await, first, collect, send, ...) on a value declared as a " +
				"kotlinx.coroutines Flow, Channel, Deferred or Job; " +
				"View access is a call or property on a value declared as an android.view.View subclass. Calls are " +
				"followed into same-file functions three levels deep, as Lint does.",
			"As in the detector, only finally blocks are checked, and a Lifecycle.State.isAtLeast guard does not " +
				"count (the detector looks for an isAtLeast on Lifecycle itself).",
		}}
}

// check mirrors NonNullableMutableLiveDataDetector for `live.value = x`, `live.setValue(x)` and `live.postValue(x)`.
func (r *NullSafeMutableLiveDataRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if scanner.IsTestFile(projectPath(ctx, file.Path)) {
		return
	}
	var receiver, arg uint32
	switch file.FlatType(node) {
	case "assignment":
		target := file.FlatFirstChild(node)
		if target == 0 || file.FlatType(target) != "directly_assignable_expression" {
			return
		}
		suffix := flatLastNamedChild(file, target)
		first := file.FlatFirstChild(target)
		if suffix == 0 || file.FlatType(suffix) != "navigation_suffix" || first == suffix ||
			!file.FlatNodeTextEquals(file.FlatNamedChild(suffix, 0), "value") {
			return
		}
		receiver, arg = first, axlLastChild(file, node)
		if file.FlatNextSib(first) != suffix {
			return // a.b.value: only a simple receiver is resolved
		}
	case "call_expression":
		if acrIsInnerCallOfTrailingLambda(file, node) {
			return
		}
		name, _, hasReceiver := acrCallCallee(file, node)
		if (name != "setValue" && name != "postValue") || !hasReceiver {
			return
		}
		args := flatCallKeyArguments(file, node)
		var only uint32
		n := 0
		for a := file.FlatFirstChild(args); args != 0 && a != 0; a = file.FlatNextSib(a) {
			if file.FlatType(a) == "value_argument" {
				only = a
				n++
			}
		}
		if n != 1 {
			return
		}
		receiver, arg = file.FlatFirstChild(acrCalleeExpression(file, node)), axlLastChild(file, only)
	default:
		return
	}
	if receiver == 0 || arg == 0 || file.FlatType(receiver) != "simple_identifier" {
		return
	}
	typeArg, ok := axlLiveDataTypeArgument(file, receiver)
	if !ok || strings.HasSuffix(typeArg, "?") || axlIsTypeParameter(file, node, typeArg) {
		return
	}
	switch {
	case file.FlatNodeTextEquals(arg, "null"):
		ctx.EmitAtNode(arg, "Cannot set non-nullable LiveData value to `null`")
	case axlExprIsNullable(file, arg):
		ctx.EmitAtNode(arg, "Expected non-nullable value")
	}
}

// axlLiveDataTypeArgument returns the written type argument T of the LiveData a receiver name holds: its declared
// type (LiveData<T>, MutableLiveData<T>, MediatorLiveData<T>), a MutableLiveData<T>(...) initializer, or the
// MutableLiveData<T> supertype of a same-file class it is declared as.
func axlLiveDataTypeArgument(file *scanner.File, receiver uint32) (string, bool) {
	decl := acrValueDeclaration(file, receiver, file.FlatNodeText(receiver))
	if decl == 0 {
		return "", false
	}
	if t := acrDeclaredType(file, decl); t != 0 {
		if acrTypeNameIs(file, t, axlLivedataPackage, "LiveData", "MutableLiveData", "MediatorLiveData") {
			return axlSingleTypeArgument(file, file.FlatNodeText(t))
		}
		if class := acrSameFileClass(file, t); class != 0 {
			return axlLiveDataSupertypeArgument(file, class)
		}
		return "", false
	}
	init := acrInitializer(file, decl)
	if init == 0 || file.FlatType(init) != "call_expression" {
		return "", false
	}
	name, _, hasReceiver := acrCallCallee(file, init)
	if hasReceiver || (!acrSimpleNameRefersTo(file, name, axlLivedataPackage, "MutableLiveData") &&
		!acrSimpleNameRefersTo(file, name, axlLivedataPackage, "MediatorLiveData")) {
		return "", false
	}
	return axlSingleTypeArgument(file, file.FlatNodeText(acrCalleeExpression(file, init))+recyclerCallTypeArgumentText(file, init))
}

// axlLiveDataSupertypeArgument returns the type argument of a same-file class's direct androidx.lifecycle LiveData
// supertype (not a nested class's).
func axlLiveDataSupertypeArgument(file *scanner.File, class uint32) (string, bool) {
	for child := file.FlatFirstChild(class); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "delegation_specifier" {
			continue
		}
		if t := acrDelegationSpecifierType(file, child); acrTypeNameIs(file, t, axlLivedataPackage, "LiveData",
			"MutableLiveData", "MediatorLiveData") {
			return axlSingleTypeArgument(file, file.FlatNodeText(t))
		}
	}
	return "", false
}

// recyclerCallTypeArgumentText returns `<T>` for a call with one explicit type argument, or "".
func recyclerCallTypeArgumentText(file *scanner.File, call uint32) string {
	if t := recyclerCallTypeArgument(file, call); t != "" {
		return "<" + t + ">"
	}
	return ""
}

// axlSingleTypeArgument returns the single type argument written in a type text such as `MutableLiveData<String?>`.
func axlSingleTypeArgument(_ *scanner.File, text string) (string, bool) {
	text = strings.Join(strings.Fields(text), "")
	lt, gt := strings.Index(text, "<"), strings.LastIndex(text, ">")
	if lt < 0 || gt <= lt {
		return "", false
	}
	arg := text[lt+1 : gt]
	if arg == "" || strings.Contains(arg, ",") || arg == "*" {
		return "", false
	}
	return arg, true
}

// axlIsTypeParameter reports whether name is a type parameter of an enclosing function or class.
func axlIsTypeParameter(file *scanner.File, node uint32, name string) bool {
	name = strings.TrimSuffix(name, "?")
	for p, ok := file.FlatParent(node); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration", "class_declaration":
			if tps, ok := file.FlatFindChild(p, "type_parameters"); ok {
				for tp := file.FlatFirstChild(tps); tp != 0; tp = file.FlatNextSib(tp) {
					if file.FlatType(tp) == "type_parameter" && strings.Trim(file.FlatChildTextOrEmpty(tp, "type_identifier"), "`") == name {
						return true
					}
				}
			}
		}
	}
	return false
}

// axlExprIsNullable reports whether an argument is provably nullable: a name declared with a nullable type that the
// enclosing function never null-checks, or a call of a same-file function declared to return a nullable type.
func axlExprIsNullable(file *scanner.File, expr uint32) bool {
	expr = acrUnwrapParens(file, expr)
	switch file.FlatType(expr) {
	case "simple_identifier":
		name := file.FlatNodeText(expr)
		decl := acrValueDeclaration(file, expr, name)
		if decl == 0 {
			return false
		}
		t := acrDeclaredType(file, decl)
		if t == 0 || file.FlatType(t) != "nullable_type" {
			return false
		}
		return !axlNameNullChecked(file, expr, name)
	case "call_expression":
		name, _, hasReceiver := acrCallCallee(file, expr)
		if hasReceiver {
			return false
		}
		fn := acrSingleTopLevelFunction(file, name)
		if fn == 0 {
			if decls := acrFunctionDecls(file, name); len(decls) == 1 {
				fn = decls[0]
			}
		}
		if fn == 0 {
			return false
		}
		rt := acrFunctionReturnType(file, fn)
		return rt != 0 && file.FlatType(rt) == "nullable_type"
	}
	return false
}

// axlNameNullChecked reports whether a smart cast may make name non-null at node: the then branch of an enclosing if
// whose condition is a conjunction with a non-null test of name, the else branch of one whose condition is a
// disjunction with a null test of it, a when branch after its non-null test or after `null ->`, the lambda of a safe
// call on it (`name?.let { }`), or an earlier statement of an enclosing block that proves it non-null (see
// axlStatementProof). A proof counts only for the declaration node reads, declared before the proof, and no
// longer holds once that declaration is assigned between the proof and node (#1838).
func axlNameNullChecked(file *scanner.File, node uint32, name string) bool {
	decl := acrValueDeclaration(file, node, name)
	child := node
	for p, ok := file.FlatParent(node); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration", "class_body", "source_file":
			return false
		}
		if proof := axlProofAt(file, p, child, decl, name); proof != 0 && !axlAssignedBetween(file, node, decl, name, proof) {
			return true
		}
		child = p
	}
	return false
}

// axlProofAt returns where the proof that ancestor p gives name in its child ends, or 0, for the declaration decl
// (any declaration of name when decl is 0), which must be declared before the proof.
func axlProofAt(file *scanner.File, p, child, decl uint32, name string) uint32 {
	declared := func(at uint32) bool { return decl == 0 || file.FlatStartByte(decl) < at }
	switch file.FlatType(p) {
	case "if_expression":
		cond := flatFirstNamedChild(file, p)
		if cond == 0 || cond == child || !declared(file.FlatStartByte(cond)) {
			return 0
		}
		if axlIsThenBranch(file, p, child) {
			return axlConditionProof(file, cond, name)
		}
		if axlIsElseBranch(file, p, child) {
			return axlNullTestTerm(file, cond, name)
		}
	case "when_entry":
		if !declared(file.FlatStartByte(p)) {
			return 0
		}
		if cond := flatFirstNamedChild(file, p); cond != 0 && cond != child && file.FlatType(cond) == "when_condition" {
			if proof := axlWhenConditionProof(file, p, name); proof != 0 {
				return proof
			}
		}
		// In `when (name) { null -> …; else -> … }` the entries after the null entry see name non-null.
		if axlWhenEntryAfterNull(file, p, name) {
			return file.FlatStartByte(p)
		}
	case "lambda_literal":
		// The lambda of `name?.f { }` only runs when name is non-null.
		if arg, ok := acrLambdaArgumentOf(file, p); ok && declared(file.FlatStartByte(p)) &&
			strings.HasPrefix(axlCompactText(file, acrCalleeExpression(file, arg.Call)), name+"?.") {
			return file.FlatStartByte(p)
		}
	case "statements":
		if proof, start := axlLastProofBefore(file, p, name, file.FlatStartByte(child)); proof != 0 && declared(start) {
			return proof
		}
	}
	return 0
}

// axlProof is a statement of a block that proves a name non-null: where the statement starts and ends, and where the
// proof itself ends (a write to the name after it, in the same statement too, undoes it).
type axlProof struct {
	start, end, at uint32
}

// axlLastProofBefore returns where the proof of the last statement of block ending before offset that proves name
// non-null ends, and where that statement starts; 0 when there is none. The proving statements of a block are found
// once per name and searched by offset, so many uses of one name check each statement once (#1838).
func axlLastProofBefore(file *scanner.File, block uint32, name string, offset uint32) (proof, start uint32) {
	proofs := filefacts.NodeFact(fileFactsCache(), file, block, slotAxlBlockProofs+name, func() []axlProof {
		var out []axlProof
		for st := file.FlatFirstChild(block); st != 0; st = file.FlatNextSib(st) {
			if at := axlStatementProof(file, st, name); at != 0 {
				out = append(out, axlProof{start: file.FlatStartByte(st), end: file.FlatEndByte(st), at: at})
			}
		}
		return out
	})
	i := sort.Search(len(proofs), func(i int) bool { return proofs[i].end > offset })
	if i == 0 {
		return 0, 0
	}
	return proofs[i-1].at, proofs[i-1].start
}

const slotAxlBlockProofs = "axlBlockProofs:"

// axlAssignedBetween reports whether the declaration decl of name (any declaration of it when decl is 0) is
// assigned (`name = …`, in a lambda too) in the function holding node, after offset from and before node. An
// assignment to another declaration of the name, such as a lambda's own local, does not count.
func axlAssignedBetween(file *scanner.File, node, decl uint32, name string, from uint32) bool {
	scope := uint32(0)
	for p, ok := file.FlatParent(node); ok; p, ok = file.FlatParent(p) {
		if t := file.FlatType(p); t == "function_declaration" || t == "anonymous_function" {
			scope = p
			break
		}
	}
	targets := filefacts.NodeFact(fileFactsCache(), file, scope, slotAxlAssignments+name, func() []uint32 {
		var out []uint32
		file.FlatWalkNodes(scope, "assignment", func(a uint32) {
			target := file.FlatFirstChild(a)
			if target != 0 && file.FlatType(target) == "directly_assignable_expression" && axlCompactText(file, target) == name {
				out = append(out, target)
			}
		})
		return out
	})
	to := file.FlatStartByte(node)
	for _, target := range targets {
		if at := file.FlatStartByte(target); at > from && at < to {
			if id := flatFirstNamedChild(file, target); decl == 0 || id == 0 || acrValueDeclaration(file, id, name) == decl {
				if axlAssignmentKeepsSmartCast(file, target, node) {
					continue
				}
				return true
			}
		}
	}
	return false
}

// axlAssignmentKeepsSmartCast reports whether the assignment target belongs to leaves its variable non-null: after
// `x = rhs` Kotlin types x as rhs's type, so a right side that is provably non-null leaves a smart cast in place
// (`if (x != null) { x = "a"; live.value = x }`). Any other right side ends it: the `null` literal, a nullable
// value, and every shape this check cannot type (an index, a member call, an elvis, a safe call). An assignment
// whose right side contains node is skipped (it keeps the cast): node is then being asked about as part of that
// very right side, and `x = x` would otherwise ask whether x is null-checked while answering that question.
func axlAssignmentKeepsSmartCast(file *scanner.File, target, node uint32) bool {
	assignment, ok := file.FlatParent(target)
	if !ok || file.FlatType(assignment) != "assignment" {
		return false
	}
	rhs := flatLastNamedChild(file, assignment)
	if rhs == 0 || rhs == target {
		return false
	}
	if flatNodeContains(file, rhs, node) {
		return true
	}
	return axlExprProvablyNonNull(file, rhs)
}

// axlExprProvablyNonNull reports whether an expression is provably non-null from source: a literal or string
// template, `e!!`, a name declared with a non-nullable type (or a nullable one a null check still covers there), or a
// call of a same-file function declared to return a non-nullable type.
func axlExprProvablyNonNull(file *scanner.File, expr uint32) bool {
	expr = acrUnwrapParens(file, expr)
	switch file.FlatType(expr) {
	case "string_literal", "integer_literal", "real_literal", "boolean_literal", "character_literal", "long_literal",
		"hex_literal", "bin_literal":
		return true
	case "postfix_expression":
		return strings.HasSuffix(strings.TrimSpace(file.FlatNodeText(expr)), "!!")
	case "simple_identifier":
		decl := acrValueDeclaration(file, expr, file.FlatNodeText(expr))
		if decl == 0 {
			return false
		}
		t := acrDeclaredType(file, decl)
		if t == 0 {
			return false
		}
		// A nullable name is non-null where a null check still holds.
		return file.FlatType(t) != "nullable_type" || axlNameNullChecked(file, expr, file.FlatNodeText(expr))
	case "call_expression":
		name, _, hasReceiver := acrCallCallee(file, expr)
		if hasReceiver {
			return false
		}
		fn := acrSingleTopLevelFunction(file, name)
		if fn == 0 {
			if decls := acrFunctionDecls(file, name); len(decls) == 1 {
				fn = decls[0]
			}
		}
		if fn == 0 {
			return false
		}
		rt := acrFunctionReturnType(file, fn)
		return rt != 0 && file.FlatType(rt) != "nullable_type"
	}
	return false
}

const slotAxlAssignments = "axlAssignments:"

// axlStatementProof returns where a statement's proof that name is non-null ends, or 0: `name!!`, `name ?: return|
// throw|break|continue`, `name ?: error(…)|TODO()`, `name ?: run { …; exit }`, requireNotNull/checkNotNull(name),
// require/check(name != null) (Kotlin's functions, not lookalikes), or an early exit taken when name is null:
// `if (name == null || ...) return` (also `name.isNullOrEmpty()`/`isNullOrBlank()`), or a subject-less when whose
// entries up to a `name == null -> return` entry all exit. Only code that runs whenever the statement completes
// counts: not lambdas, local functions or classes, branch and loop bodies, a short-circuited operand, an elvis's
// right side or a try clause that has a catch (#1838).
func axlStatementProof(file *scanner.File, st uint32, name string) uint32 {
	if at := axlSubtreeProof(file, st, name); at != 0 {
		return at
	}
	switch file.FlatType(st) {
	case "if_expression":
		cond := flatFirstNamedChild(file, st)
		body, _ := file.FlatFindChild(st, "control_structure_body")
		if axlNullTestDisjunction(file, cond, name) && axlBodyExits(file, body) {
			return file.FlatEndByte(st)
		}
	case "when_expression":
		if _, hasSubject := file.FlatFindChild(st, "when_subject"); hasSubject {
			return 0
		}
		for entry := file.FlatFirstChild(st); entry != 0; entry = file.FlatNextSib(entry) {
			if file.FlatType(entry) != "when_entry" {
				continue
			}
			body, _ := file.FlatFindChild(entry, "control_structure_body")
			if !axlBodyExits(file, body) {
				return 0
			}
			if cond, ok := file.FlatFindChild(entry, "when_condition"); ok && axlNullTestDisjunction(file, cond, name) {
				return file.FlatEndByte(st)
			}
		}
	}
	return 0
}

// axlSubtreeProof looks for a proof expression in n that runs whenever n completes, and returns where it ends.
func axlSubtreeProof(file *scanner.File, n uint32, name string) uint32 {
	switch file.FlatType(n) {
	case "lambda_literal", "anonymous_function", "function_declaration", "class_declaration", "object_literal",
		"object_declaration", "when_entry", "catch_block":
		return 0
	case "control_structure_body":
		// A branch or loop body may not run; a do-while body runs at least once.
		if p, ok := file.FlatParent(n); !ok || file.FlatType(p) != "do_while_statement" {
			return 0
		}
	case "conjunction_expression", "disjunction_expression":
		// Only the left operand always runs.
		return axlSubtreeProof(file, flatFirstNamedChild(file, n), name)
	case "try_expression":
		if _, hasCatch := file.FlatFindChild(n, "catch_block"); hasCatch {
			// An exception in the try clause, `name!!` included, may be caught; only the finally block always runs.
			if fin, ok := file.FlatFindChild(n, "finally_block"); ok {
				return axlSubtreeProof(file, fin, name)
			}
			return 0
		}
	case "postfix_expression":
		if operand := flatFirstNamedChild(file, n); axlCompactText(file, operand) == name &&
			strings.HasSuffix(axlCompactText(file, n), "!!") && file.FlatType(operand) == "simple_identifier" {
			return file.FlatEndByte(n)
		}
	case "elvis_expression":
		if file.FlatNamedChildCount(n) == 2 && axlCompactText(file, file.FlatNamedChild(n, 0)) == name &&
			axlExpressionExits(file, file.FlatNamedChild(n, 1)) {
			return file.FlatEndByte(n)
		}
		// The right side runs only when the left is null.
		return axlSubtreeProof(file, file.FlatNamedChild(n, 0), name)
	case "call_expression":
		callee, _, hasReceiver := acrCallCallee(file, n)
		if !hasReceiver && axlIsKotlinFunction(file, callee) {
			first := acrCallValueArgument(file, n, 0, "")
			switch callee {
			case "requireNotNull", "checkNotNull":
				if first != 0 && axlCompactText(file, first) == name {
					return file.FlatEndByte(n)
				}
			case "require", "check":
				if first != 0 && axlConditionProof(file, first, name) != 0 {
					return file.FlatEndByte(n)
				}
			}
		}
	}
	for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
		if at := axlSubtreeProof(file, c, name); at != 0 {
			return at
		}
	}
	return 0
}

// axlIsKotlinFunction reports whether a receiverless call of name reaches the Kotlin standard library function:
// neither a same-file function nor an explicit import (`import com.example.util.run`) names another one.
func axlIsKotlinFunction(file *scanner.File, name string) bool {
	if len(acrFunctionDecls(file, name)) != 0 {
		return false
	}
	imported, ok := lintImportsOf(file).bySimple[name]
	return !ok || imported == "kotlin."+name
}

// axlExpressionExits reports whether the right side of an elvis never completes normally: a jump (return, throw,
// break, continue), a call of Kotlin's Nothing-returning error() or TODO(), or `run { …; exit }`.
func axlExpressionExits(file *scanner.File, e uint32) bool {
	e = acrUnwrapParens(file, e)
	switch file.FlatType(e) {
	case "jump_expression":
		return true
	case "call_expression":
		return axlIsNothingCall(file, e) || axlRunExits(file, e)
	}
	return false
}

// axlIsNothingCall reports a receiverless call of Kotlin's error() or TODO(): neither a same-file function nor an
// explicitly imported one of that name (`import com.example.util.error`) replaces them.
func axlIsNothingCall(file *scanner.File, call uint32) bool {
	name, _, hasReceiver := acrCallCallee(file, call)
	return !hasReceiver && (name == "error" || name == "TODO") && axlIsKotlinFunction(file, name)
}

// axlConditionProof returns where the first top-level `&&` term of a condition that is false whenever name is null
// ends, or 0: `name != null`, `null != name`, `name is T` (T not nullable), `!name.isNullOrEmpty()` or
// `!name.isNullOrBlank()`. A write to name in a later term undoes it, so callers check for writes from there.
func axlConditionProof(file *scanner.File, cond uint32, name string) uint32 {
	for _, term := range axlBooleanTerms(file, cond, "conjunction_expression") {
		proves := false
		switch file.FlatType(term) {
		case "equality_expression":
			proves = axlNullComparison(file, term, name, "!=")
		case "check_expression":
			proves = file.FlatNamedChildCount(term) == 2 && axlCompactText(file, file.FlatNamedChild(term, 0)) == name &&
				!strings.Contains(axlCompactText(file, term), "!is") && file.FlatType(file.FlatNamedChild(term, 1)) != "nullable_type"
		default:
			switch axlCompactText(file, term) {
			case "!" + name + ".isNullOrEmpty()", "!" + name + ".isNullOrBlank()":
				proves = true
			}
		}
		if proves {
			return file.FlatEndByte(term)
		}
	}
	return 0
}

// axlNullTestDisjunction reports whether a condition is true whenever name is null (see axlNullTestTerm).
func axlNullTestDisjunction(file *scanner.File, cond uint32, name string) bool {
	return axlNullTestTerm(file, cond, name) != 0
}

// axlNullTestTerm returns where the first top-level `||` term of a condition that is true whenever name is null ends,
// or 0: `name == null`, `null == name`, `name.isNullOrEmpty()` or `name.isNullOrBlank()`.
func axlNullTestTerm(file *scanner.File, cond uint32, name string) uint32 {
	if cond == 0 {
		return 0
	}
	if file.FlatType(cond) == "when_condition" {
		cond = flatFirstNamedChild(file, cond)
	}
	for _, term := range axlBooleanTerms(file, cond, "disjunction_expression") {
		if file.FlatType(term) == "equality_expression" && axlNullComparison(file, term, name, "==") {
			return file.FlatEndByte(term)
		}
		switch axlCompactText(file, term) {
		case name + ".isNullOrEmpty()", name + ".isNullOrBlank()":
			return file.FlatEndByte(term)
		}
	}
	return 0
}

// axlBooleanTerms splits a condition into the terms an operator node kind (conjunction_expression for &&,
// disjunction_expression for ||) joins, through parentheses.
func axlBooleanTerms(file *scanner.File, cond uint32, kind string) []uint32 {
	cond = acrUnwrapParens(file, cond)
	if cond == 0 {
		return nil
	}
	if file.FlatType(cond) != kind {
		return []uint32{cond}
	}
	var out []uint32
	for c := file.FlatFirstChild(cond); c != 0; c = file.FlatNextSib(c) {
		if file.FlatIsNamed(c) {
			out = append(out, axlBooleanTerms(file, c, kind)...)
		}
	}
	return out
}

// axlNullComparison reports `name op null` or `null op name` for an equality expression.
func axlNullComparison(file *scanner.File, eq uint32, name, op string) bool {
	text := axlCompactText(file, eq)
	return text == name+op+"null" || text == "null"+op+name
}

// axlWhenConditionProof returns where the proof ends when a when entry with one condition sees name non-null in its
// body, or 0: a subject-less when whose condition proves it, or `when (name) { is T -> }` with T not nullable.
func axlWhenConditionProof(file *scanner.File, entry uint32, name string) uint32 {
	var conds []uint32
	for c := file.FlatFirstChild(entry); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "when_condition" {
			conds = append(conds, c)
		}
	}
	if len(conds) != 1 {
		return 0
	}
	expr := flatFirstNamedChild(file, conds[0])
	when, ok := file.FlatParent(entry)
	if !ok {
		return 0
	}
	if subject, ok := file.FlatFindChild(when, "when_subject"); ok {
		if strings.Trim(axlCompactText(file, subject), "()") != name || file.FlatType(expr) != "type_test" {
			return 0
		}
		if text := axlCompactText(file, expr); strings.HasPrefix(text, "is") && !strings.HasSuffix(text, "?") {
			return file.FlatEndByte(conds[0])
		}
		return 0
	}
	return axlConditionProof(file, expr, name)
}

// axlIsThenBranch reports whether child is the body an if_expression runs when its condition holds.
func axlIsThenBranch(file *scanner.File, ifExpr, child uint32) bool {
	for c := file.FlatFirstChild(ifExpr); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "else":
			return false
		case "control_structure_body":
			return c == child
		}
	}
	return false
}

// axlBodyExits reports whether an if/when body ends in return, throw, break or continue, or a call of Kotlin's
// Nothing-returning error() or TODO().
func axlBodyExits(file *scanner.File, body uint32) bool {
	if body == 0 {
		return false
	}
	last := flatFirstNamedChild(file, body)
	if file.FlatType(last) == "statements" {
		last = flatLastNamedChild(file, last)
	}
	switch file.FlatType(last) {
	case "jump_expression":
		return true
	case "call_expression":
		return axlIsNothingCall(file, last)
	}
	return false
}

// axlRunExits reports whether a call is a receiverless `run { …; exit }` (not a same-file lookalike) whose lambda
// ends in an exit. `return@run` only leaves the lambda, so it is not an exit.
func axlRunExits(file *scanner.File, call uint32) bool {
	// An imported `run` lookalike still counts: Lint 32.4.1 stays silent on `x ?: run { throw … }` with a project run
	// imported (recorded in androidx_lifecycle_runtime/nullsafe_review), so only a same-file one is excluded.
	callee, _, hasReceiver := acrCallCallee(file, call)
	if callee != "run" || hasReceiver || len(acrFunctionDecls(file, "run")) != 0 {
		return false
	}
	lambda := axlTrailingLambda(file, call)
	body, ok := file.FlatFindChild(lambda, "statements")
	if lambda == 0 || !ok {
		return false
	}
	if last := flatLastNamedChild(file, body); strings.HasPrefix(axlCompactText(file, last), "return@run") {
		return false
	}
	return axlBodyExits(file, lambda)
}

// axlIsElseBranch reports whether child is the else body of an if_expression.
func axlIsElseBranch(file *scanner.File, ifExpr, child uint32) bool {
	afterElse := false
	for c := file.FlatFirstChild(ifExpr); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "else" {
			afterElse = true
		} else if c == child {
			return afterElse
		}
	}
	return false
}

// axlWhenEntryAfterNull reports whether entry follows a `null ->` entry of a `when (name)` expression.
func axlWhenEntryAfterNull(file *scanner.File, entry uint32, name string) bool {
	when, ok := file.FlatParent(entry)
	if !ok || file.FlatType(when) != "when_expression" {
		return false
	}
	subject, ok := file.FlatFindChild(when, "when_subject")
	if !ok || strings.Trim(axlCompactText(file, subject), "()") != name {
		return false
	}
	for e := file.FlatFirstChild(when); e != 0 && e != entry; e = file.FlatNextSib(e) {
		if file.FlatType(e) != "when_entry" {
			continue
		}
		for c := file.FlatFirstChild(e); c != 0; c = file.FlatNextSib(c) {
			if file.FlatType(c) == "when_condition" && axlCompactText(file, c) == "null" {
				return true
			}
		}
	}
	return false
}

func axlCompactText(file *scanner.File, n uint32) string {
	if n == 0 {
		return ""
	}
	return strings.Join(strings.Fields(file.FlatNodeText(n)), "")
}

// axlLastChild returns the last child of a node, named or not (a `null` literal is an unnamed keyword).
func axlLastChild(file *scanner.File, node uint32) uint32 {
	var last uint32
	for c := file.FlatFirstChild(node); c != 0; c = file.FlatNextSib(c) {
		last = c
	}
	return last
}

// axlTopLevelSuspendFunctions are the top-level suspend functions a receiverless call is proven to call, by package.
var axlTopLevelSuspendFunctions = map[string]string{
	"delay": "kotlinx.coroutines", "withContext": "kotlinx.coroutines", "yield": "kotlinx.coroutines",
	"coroutineScope": "kotlinx.coroutines", "supervisorScope": "kotlinx.coroutines", "withTimeout": "kotlinx.coroutines",
	"withTimeoutOrNull": "kotlinx.coroutines", "suspendCancellableCoroutine": "kotlinx.coroutines",
	"awaitAll": "kotlinx.coroutines", "joinAll": "kotlinx.coroutines", "suspendCoroutine": "kotlin.coroutines",
}

// axlSuspendMembers are suspend members and extensions of the kotlinx.coroutines types in axlCoroutineTypes. The
// names are also ordinary List/Sequence/Thread APIs, so a call counts only on a receiver declared as one of those types.
var axlSuspendMembers = map[string]bool{
	"await": true, "join": true, "collect": true, "collectLatest": true, "first": true, "firstOrNull": true,
	"single": true, "singleOrNull": true, "toList": true, "emit": true, "send": true, "receive": true,
}

// axlCoroutineTypes are the kotlinx.coroutines types whose axlSuspendMembers suspend, by package.
var axlCoroutineTypes = map[string][]string{
	"kotlinx.coroutines":          {"Deferred", "Job", "CompletableDeferred", "CompletableJob"},
	"kotlinx.coroutines.flow":     {"Flow", "StateFlow", "SharedFlow", "MutableStateFlow", "MutableSharedFlow", "FlowCollector"},
	"kotlinx.coroutines.channels": {"Channel", "SendChannel", "ReceiveChannel"},
}

// axlSuspendLambdaFunctions take a suspend lambda, which LifecycleWhenVisitor does not enter.
var axlSuspendLambdaFunctions = map[string]bool{
	"launch": true, "async": true, "coroutineScope": true, "supervisorScope": true, "withContext": true,
	"withTimeout": true, "withTimeoutOrNull": true, "flow": true, "channelFlow": true, "callbackFlow": true,
	"produce": true, "runBlocking": true, "whenCreated": true, "whenStarted": true, "whenResumed": true,
}

// check mirrors LifecycleWhenChecks on `lifecycle.whenStarted { }` (one lambda argument, an androidx.lifecycle
// import, possibly aliased): a try whose try clause makes a suspend call has its finally block checked for View
// access, at the call. Like LifecycleWhenVisitor, the search skips suspend lambdas and nested declarations.
func (r *UnsafeLifecycleWhenUsageRule) check(ctx *api.Context) {
	file, node := ctx.File, ctx.Idx
	if scanner.IsTestFile(projectPath(ctx, file.Path)) || acrIsInnerCallOfTrailingLambda(file, node) {
		return
	}
	written, _, hasReceiver := acrCallCallee(file, node)
	if !hasReceiver {
		return
	}
	name := ""
	for _, method := range []string{"whenCreated", "whenStarted", "whenResumed"} {
		if acrSimpleNameRefersTo(file, written, axlLivedataPackage, method) {
			name = method
		}
	}
	if name == "" {
		return
	}
	lambda := axlCallTrailingLambda(file, node)
	if lambda == 0 || acrCallValueArgument(file, node, 0, "") != 0 {
		return
	}
	msg := "Unsafe View access from finally/catch block inside of `Lifecycle." + name + "` scope"
	file.FlatWalkNodes(lambda, "try_expression", func(try uint32) {
		if axlInSuspendLambdaOrDeclaration(file, try, lambda) {
			return
		}
		block, finally := uint32(0), uint32(0)
		for c := file.FlatFirstChild(try); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "statements":
				if block == 0 {
					block = c
				}
			case "finally_block":
				finally = c
			}
		}
		if block == 0 || finally == 0 || !axlBlockSuspends(ctx, block) {
			return
		}
		file.FlatWalkNodes(finally, "call_expression", func(call uint32) {
			if !axlInSuspendLambdaOrDeclaration(file, call, finally) && axlCallAccessesView(ctx, call, 0, map[uint32]bool{}) {
				ctx.EmitAtNode(call, msg)
			}
		})
		file.FlatWalkNodes(finally, "assignment", func(a uint32) {
			if !axlInSuspendLambdaOrDeclaration(file, a, finally) && axlAssignmentAccessesView(ctx, a) {
				ctx.EmitAtNode(a, msg)
			}
		})
	})
}

// axlInSuspendLambdaOrDeclaration reports whether node sits, below root, in what LifecycleWhenVisitor does not
// enter: a suspend lambda (the lambda of a coroutine builder or a nested whenX), or a declaration (its
// visitDeclaration skips functions, classes and local variables with their initializers).
func axlInSuspendLambdaOrDeclaration(file *scanner.File, node, root uint32) bool {
	for p, ok := file.FlatParent(node); ok && p != root; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration", "class_declaration", "object_literal", "anonymous_function",
			"property_declaration":
			return true
		case "lambda_literal":
			if arg, ok := acrLambdaArgumentOf(file, p); ok {
				if name, _, _ := acrCallCallee(file, arg.Call); axlSuspendLambdaFunctions[name] {
					return true
				}
			}
		}
	}
	return false
}

// axlBlockSuspends reports whether a try clause calls a suspend function outside suspend lambdas and nested
// declarations: a same-file suspend function, a kotlinx.coroutines top-level suspend function, or a suspend member
// on a value declared as a kotlinx.coroutines type.
func axlBlockSuspends(ctx *api.Context, block uint32) bool {
	file := ctx.File
	found := false
	file.FlatWalkNodes(block, "call_expression", func(call uint32) {
		if found || acrIsInnerCallOfTrailingLambda(file, call) || axlInSuspendLambdaOrDeclaration(file, call, block) {
			return
		}
		name, _, hasReceiver := acrCallCallee(file, call)
		decls := axlCalledSameFileFunctions(file, call, name, hasReceiver)
		for _, fn := range decls {
			if acrFunctionHasModifier(file, fn, "suspend") {
				found = true
				return
			}
		}
		if len(decls) > 0 {
			return
		}
		if !hasReceiver {
			if pkg, ok := axlTopLevelSuspendFunctions[name]; ok && acrNameResolvesTo(file, pkg, name) {
				found = true
			}
			return
		}
		found = axlSuspendMembers[name] && axlExprIsCoroutineType(file, file.FlatFirstChild(acrCalleeExpression(file, call)))
	})
	return found
}

// axlCalledSameFileFunctions returns the same-file functions called name that a call can reach (#1838): for a
// receiverless call, those declared in a scope holding the call (the file, an enclosing class or block); for a call
// on a name declared as a same-file class, that class's members; and same-file extension functions for any receiver.
// A same-named member of an unrelated class is not the callee, so `items.first()` on a List does not count as a
// class's `suspend fun first()`, nor does a class's non-suspend `fun delay()` hide kotlinx.coroutines.delay.
func axlCalledSameFileFunctions(file *scanner.File, call uint32, name string, hasReceiver bool) []uint32 {
	all := acrFunctionDecls(file, name)
	if len(all) == 0 {
		return nil
	}
	var receiverClassBody uint32
	receiverType := "" // the simple name of the receiver's declared type, when krit knows it
	if hasReceiver {
		recv := acrUnwrapParens(file, file.FlatFirstChild(acrCalleeExpression(file, call)))
		if text := axlCompactText(file, recv); text == "this" || strings.HasPrefix(text, "this@") {
			// `this@Outer.f()` calls a member of an enclosing scope, as a receiverless call does (#2114 review).
			hasReceiver = false
		} else if recv != 0 && file.FlatType(recv) == "simple_identifier" {
			if decl := acrValueDeclaration(file, recv, file.FlatNodeText(recv)); decl != 0 {
				t := acrDeclaredType(file, decl)
				receiverType = acrTypeNodeName(file, t)
				if class := acrSameFileClass(file, t); class != 0 {
					receiverClassBody, _ = file.FlatFindChild(class, "class_body")
				}
			}
		}
	}
	var out []uint32
	var inherited map[uint32]bool // class bodies of the same-file supertypes of the classes holding the call
	for _, fn := range all {
		container, ok := file.FlatParent(fn)
		if !ok {
			continue
		}
		if !hasReceiver && !axlIsExtensionFunction(file, fn) && !flatNodeContains(file, container, call) {
			// A member the enclosing class inherits from a same-file superclass or interface (#2125).
			if inherited == nil {
				inherited = axlInheritedClassBodies(file, call)
			}
			if inherited[container] && !acrFunctionHasModifier(file, fn, "private") {
				out = append(out, fn)
				continue
			}
		}
		switch {
		case axlIsExtensionFunction(file, fn):
			// An extension of another type is not the callee: `items.first()` on a List is not `Worker.first()`.
			if hasReceiver && (receiverType == "" || axlSimpleTypeName(axlExtensionReceiverType(file, fn)) == axlSimpleTypeName(receiverType)) {
				out = append(out, fn)
			}
		case hasReceiver:
			if receiverClassBody != 0 && container == receiverClassBody {
				out = append(out, fn)
			}
		case flatNodeContains(file, container, call):
			out = append(out, fn)
		}
	}
	return out
}

// axlInheritedClassBodies returns the class bodies of the same-file supertypes, as far as eight levels up, of every
// class that holds node: the members a receiverless call inside those classes can reach without declaring them.
func axlInheritedClassBodies(file *scanner.File, node uint32) map[uint32]bool {
	bodies := map[uint32]bool{}
	seen := map[uint32]bool{}
	var level []uint32
	for p, ok := file.FlatParent(node); ok; p, ok = file.FlatParent(p) {
		if t := file.FlatType(p); t == "class_declaration" || t == "object_declaration" {
			seen[p] = true
			level = append(level, p)
		}
	}
	for depth := 0; depth < 8 && len(level) > 0; depth++ {
		var next []uint32
		for _, cls := range level {
			for _, st := range returnThisSupertypes(file, cls) {
				decl := lintSameFileClassOrObjectJS(file, st.simple)
				if decl == 0 || seen[decl] {
					continue
				}
				seen[decl] = true
				if body, ok := file.FlatFindChild(decl, "class_body"); ok {
					bodies[body] = true
				}
				next = append(next, decl)
			}
		}
		level = next
	}
	return bodies
}

// axlExtensionReceiverType returns the receiver type an extension function declares, as written.
func axlExtensionReceiverType(file *scanner.File, fn uint32) string {
	for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "user_type", "nullable_type", "parenthesized_type":
			return file.FlatNodeText(c)
		case "simple_identifier", "function_value_parameters":
			return ""
		}
	}
	return ""
}

// axlSimpleTypeName returns a type's simple name without type arguments or nullability.
func axlSimpleTypeName(t string) string {
	t = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "?"))
	if i := strings.Index(t, "<"); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	return strings.Trim(t, "`() ")
}

// axlIsExtensionFunction reports whether a function declaration names a receiver type before its name.
func axlIsExtensionFunction(file *scanner.File, fn uint32) bool {
	for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "user_type", "nullable_type", "parenthesized_type":
			return true
		case "simple_identifier", "function_value_parameters":
			return false
		}
	}
	return false
}

// axlExprIsCoroutineType reports whether a name is declared as one of axlCoroutineTypes.
func axlExprIsCoroutineType(file *scanner.File, expr uint32) bool {
	expr = acrUnwrapParens(file, expr)
	if expr == 0 || file.FlatType(expr) != "simple_identifier" {
		return false
	}
	decl := acrValueDeclaration(file, expr, file.FlatNodeText(expr))
	if decl == 0 {
		return false
	}
	t := acrDeclaredType(file, decl)
	if t == 0 {
		return false
	}
	for pkg, names := range axlCoroutineTypes {
		if acrTypeNameIs(file, t, pkg, names...) {
			return true
		}
	}
	return false
}

// axlCallAccessesView mirrors CheckAccessUiVisitor on a call: its receiver is a View, or it calls a same-file
// function (three levels deep) whose body accesses one.
func axlCallAccessesView(ctx *api.Context, call uint32, depth int, visited map[uint32]bool) bool {
	file := ctx.File
	name, _, hasReceiver := acrCallCallee(file, call)
	if hasReceiver {
		return axlExprIsView(ctx, file.FlatFirstChild(acrCalleeExpression(file, call)))
	}
	if depth >= 3 {
		return false
	}
	for _, fn := range acrFunctionDecls(file, name) {
		if visited[fn] {
			continue
		}
		visited[fn] = true
		body, ok := file.FlatFindChild(fn, "function_body")
		if !ok {
			continue
		}
		hit := false
		file.FlatWalkNodes(body, "call_expression", func(c uint32) {
			if !hit && !axlInLambda(file, c, body) && axlCallAccessesView(ctx, c, depth+1, visited) {
				hit = true
			}
		})
		file.FlatWalkNodes(body, "assignment", func(a uint32) {
			if !hit && !axlInLambda(file, a, body) && axlAssignmentAccessesView(ctx, a) {
				hit = true
			}
		})
		file.FlatWalkNodes(body, "navigation_expression", func(n uint32) {
			if !hit && !axlInLambda(file, n, body) && axlNavigationReadsView(ctx, n) {
				hit = true
			}
		})
		if hit {
			return true
		}
	}
	return false
}

// axlInLambda reports whether node sits in a lambda under root (the UI visitor does not enter lambdas).
func axlInLambda(file *scanner.File, node, root uint32) bool {
	for p, ok := file.FlatParent(node); ok && p != root; p, ok = file.FlatParent(p) {
		if file.FlatType(p) == "lambda_literal" {
			return true
		}
	}
	return false
}

// axlAssignmentAccessesView reports `view.prop = x` (a setter call on a View).
func axlAssignmentAccessesView(ctx *api.Context, a uint32) bool {
	file := ctx.File
	target := file.FlatFirstChild(a)
	if target == 0 || file.FlatType(target) != "directly_assignable_expression" {
		return false
	}
	first := file.FlatFirstChild(target)
	return first != 0 && file.FlatNextSib(first) != 0 && axlExprIsView(ctx, first)
}

// axlNavigationReadsView reports `view.prop` reads (a getter call on a View) outside an assignment target.
func axlNavigationReadsView(ctx *api.Context, n uint32) bool {
	file := ctx.File
	if p, ok := file.FlatParent(n); ok && (file.FlatType(p) == "call_expression" || file.FlatType(p) == "navigation_expression") {
		return false
	}
	return axlExprIsView(ctx, file.FlatFirstChild(n))
}

// axlExprIsView proves an expression is an android.view.View: a name declared with a View subclass type (framework,
// AndroidX widget or same-file class).
func axlExprIsView(ctx *api.Context, expr uint32) bool {
	file := ctx.File
	expr = acrUnwrapParens(file, expr)
	if expr == 0 || file.FlatType(expr) != "simple_identifier" {
		return false
	}
	decl := acrValueDeclaration(file, expr, file.FlatNodeText(expr))
	if decl == 0 {
		return false
	}
	t := acrDeclaredType(file, decl)
	if t == 0 {
		return false
	}
	name := acrTypeNodeName(file, t)
	full := name
	if !strings.Contains(name, ".") {
		if target, ok := fileFactsCache().Imports(file).Aliases[name]; ok {
			full = target
		}
	}
	if full == "android.view.View" {
		return true
	}
	for _, s := range typeinfer.KnownClassHierarchy[full] {
		if s == "android.view.View" {
			return true
		}
	}
	if class := lintSameFileClass(file, name); class != 0 {
		return lintClassExtends(&api.Context{File: file}, class, "android.view.View", nil)
	}
	return false
}

// axlCallTrailingLambda returns the trailing lambda literal of a call, or 0.
func axlCallTrailingLambda(file *scanner.File, call uint32) uint32 {
	if suffix, ok := file.FlatFindChild(call, "call_suffix"); ok {
		if al, ok := file.FlatFindChild(suffix, "annotated_lambda"); ok {
			if l, ok := file.FlatFindChild(al, "lambda_literal"); ok {
				return l
			}
		}
	}
	return 0
}
