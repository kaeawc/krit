package rules

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/oracle"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/rules/coroutines"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

func registerCoroutinesRules() {
	registerCoroutinesCollectInOnCreateWithoutLifecycle()
	registerCoroutinesGlobalCoroutineUsage()
	registerCoroutinesInjectDispatcher()
	registerCoroutinesRedundantSuspendModifier()
	registerCoroutinesSleepInsteadOfDelay()
	registerCoroutinesCoroutineLaunchedInTestWithoutRunTest()
	registerCoroutinesSuspendFunInFinallySection()
	registerCoroutinesSuspendFunSwallowedCancellation()
	registerCoroutinesSuspendFunWithCoroutineScopeReceiver()
	registerCoroutinesChannelReceiveWithoutClose()
	registerCoroutinesCollectionsSynchronizedListIteration()
	registerCoroutinesConcurrentModificationIteration()
	registerCoroutinesCoroutineScopeCreatedButNeverCancelled()
	registerCoroutinesDeferredAwaitInFinally()
	registerCoroutinesFlowWithoutFlowOn()
	registerCoroutinesSynchronizedOnString()
	registerCoroutinesSynchronizedOnBoxedPrimitive()
	registerCoroutinesSynchronizedOnNonFinal()
	registerCoroutinesVolatileMissingOnDcl()
	registerCoroutinesMutableStateInObject()
	registerCoroutinesStateFlowMutableLeak()
	registerCoroutinesSharedFlowWithoutReplay()
	registerCoroutinesStateFlowCompareByReference()
	registerCoroutinesGlobalScopeLaunchInViewModel()
	registerCoroutinesSupervisorScopeInEventHandler()
	registerCoroutinesWithContextInSuspendFunctionNoop()
	registerCoroutinesLaunchWithoutCoroutineExceptionHandler()
	registerCoroutinesMainDispatcherInLibraryCode()
}

func init() { registerCoroutinesRules() }

func registerCoroutinesCollectInOnCreateWithoutLifecycle() {
	r := &CollectInOnCreateWithoutLifecycleRule{BaseRule: BaseRule{RuleName: "CollectInOnCreateWithoutLifecycle", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects Flow.collect calls in lifecycle callbacks that are not wrapped by repeatOnLifecycle."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Needs: api.NeedsTypeInfo | api.NeedsOracleCallTargets,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			navExpr, _ := flatCallExpressionParts(file, idx)
			if navExpr == 0 || flatNavigationExpressionLastIdentifier(file, navExpr) != "collect" {
				return
			}
			fn, ok := flatEnclosingFunction(file, idx)
			if !ok || !lifecycleCollectCallbacks[extractIdentifierFlat(file, fn)] {
				return
			}
			// repeatOnLifecycle, or a project wrapper that may call it, stops the collection.
			if collectInOnCreateHasLifecycleAwareWrapper(file, idx) {
				return
			}
			// flowWithLifecycle upstream stops the collection below its state, as repeatOnLifecycle does.
			if collectionChainHasReceiverCallNamedFlat(file, idx, collectInOnCreateLifecycleAwareOps) {
				return
			}
			// Gate on resolved call-target FQN; falls back to AST evidence only without an oracle.
			var oracleLookup oracle.Lookup
			if cr, ok := ctx.Resolver.(*oracle.CompositeResolver); ok {
				oracleLookup = cr.Oracle()
			}
			if !collectInOnCreateOracleConfirmed(oracleLookup, file, idx) {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"Flow.collect inside onCreate/onStart/onViewCreated should be wrapped in repeatOnLifecycle to stop collecting when the lifecycle is stopped.")
		},
	})
}

// collectInOnCreateOracleConfirmed accepts the call only when no
// oracle is available or it resolves the `collect` callee to a
// real Flow-ish callable. The token match alone fires on any
// `something.collect { ... }` (e.g. project-local collect on a
// List), which the oracle gate filters out. When the oracle is
// available but cannot resolve the call, stay silent (do not treat as confirmed).
func collectInOnCreateOracleConfirmed(lookup oracle.Lookup, file *scanner.File, idx uint32) bool {
	if lookup == nil {
		return true
	}
	target := oracleLookupCallTargetFlat(lookup, file, idx)
	if target == "" {
		return false
	}
	return strings.HasPrefix(target, collectInOnCreateFlowPackage)
}

// collectInOnCreateFlowPackage prefixes every `collect` the rule cares
// about: a member of a Flow-family type (`Flow.collect`,
// `SharedFlow.collect`, `MutableStateFlow.collect`) or the package-level
// extension, spelled `kotlinx.coroutines.flow.collect` by krit-fir. The
// krit-fir checker draws the same line. Project-local `collect` methods on unrelated
// types resolve outside the package and are filtered out.
const collectInOnCreateFlowPackage = "kotlinx.coroutines.flow."

// importsSimpleNameFromElsewhere reports whether the file imports a
// declaration named simple from somewhere other than fqn, so the name in the
// source is not fqn even when the import does not resolve.
func importsSimpleNameFromElsewhere(file *scanner.File, simple, fqn string) bool {
	imported, ok := fileFactsCache().Imports(file).Aliases[simple]
	return ok && imported != fqn
}

// collectInOnCreateLifecycleBlindWrappers are the calls a collect may sit in
// and still run for the whole lifecycle: coroutine builders and scope
// functions, and the androidx.lifecycle builders that only suspend the block
// below a state. The krit-fir checker matches the same names.
var collectInOnCreateLifecycleBlindWrappers = map[string]bool{
	"launch": true, "async": true, "withContext": true, "coroutineScope": true, "supervisorScope": true,
	"withTimeout": true, "withTimeoutOrNull": true, "runBlocking": true, "let": true, "run": true,
	"apply": true, "also": true, "with": true, "takeIf": true, "takeUnless": true, "use": true,
	"runCatching": true, "repeat": true, "forEach": true, "synchronized": true,
	"launchWhenCreated": true, "launchWhenStarted": true, "launchWhenResumed": true,
	"whenCreated": true, "whenStarted": true, "whenResumed": true,
}

// collectInOnCreateHasLifecycleAwareWrapper reports whether a call the collect
// is passed into (through its arguments or lambda, not as its receiver), up to
// the enclosing function, is not a known lifecycle-blind builder: repeatOnLifecycle
// or a project wrapper around it.
func collectInOnCreateHasLifecycleAwareWrapper(file *scanner.File, idx uint32) bool {
	child := idx
	for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration":
			return false
		case "call_expression":
			if file.FlatType(child) == "call_suffix" && !collectInOnCreateLifecycleBlindWrappers[flatCallNameAny(file, p)] {
				return true
			}
		}
		child = p
	}
	return false
}

// collectInOnCreateLifecycleAwareOps are Flow operators upstream of a collect
// that already stop the collection with the lifecycle.
var collectInOnCreateLifecycleAwareOps = map[string]bool{"flowWithLifecycle": true}

func registerCoroutinesGlobalCoroutineUsage() {
	r := &GlobalCoroutineUsageRule{BaseRule: BaseRule{RuleName: "GlobalCoroutineUsage", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects GlobalScope.launch/async usage instead of structured concurrency with a proper CoroutineScope."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression", "navigation_expression"}, Confidence: api.ConfidenceMedium, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			switch file.FlatType(idx) {
			case "call_expression":
				if file.FlatChildCount(idx) == 0 {
					return
				}
				nav := file.FlatChild(idx, 0)
				if file.FlatType(nav) != "navigation_expression" {
					return
				}
				if file.FlatChildCount(nav) < 2 {
					return
				}
				receiver := file.FlatNodeText(file.FlatChild(nav, 0))
				if receiver != "GlobalScope" {
					return
				}
				navSuffix := file.FlatChild(nav, file.FlatChildCount(nav)-1)
				callee := ""
				if file.FlatType(navSuffix) == "navigation_suffix" {
					for j := 0; j < file.FlatChildCount(navSuffix); j++ {
						if child := file.FlatChild(navSuffix, j); file.FlatType(child) == "simple_identifier" {
							callee = file.FlatNodeText(child)
							break
						}
					}
				} else {
					callee = file.FlatNodeText(navSuffix)
				}
				if callee != "launch" && callee != "async" {
					return
				}
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"GlobalScope usage detected. Prefer structured concurrency with a proper CoroutineScope.")
				recvStart := int(file.FlatStartByte(file.FlatChild(nav, 0)))
				calleeStart := int(file.FlatStartByte(navSuffix)) + 1
				if file.FlatType(navSuffix) == "navigation_suffix" {
					for j := 0; j < file.FlatChildCount(navSuffix); j++ {
						if child := file.FlatChild(navSuffix, j); file.FlatType(child) == "simple_identifier" {
							calleeStart = int(file.FlatStartByte(child))
							break
						}
					}
				}
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   recvStart,
					EndByte:     calleeStart,
					Replacement: "",
				}
				ctx.Emit(f)
			case "navigation_expression":
				parent, ok := file.FlatParent(idx)
				if ok && file.FlatType(parent) == "call_expression" && file.FlatChild(parent, 0) == idx {
					return
				}
				if file.FlatChildCount(idx) < 2 {
					return
				}
				receiver := file.FlatNodeText(file.FlatChild(idx, 0))
				if receiver != "GlobalScope" {
					return
				}
				// detekt only looks at launch and async; other members, such as coroutineContext, are fine.
				selector := ""
				if suffix := file.FlatChild(idx, file.FlatChildCount(idx)-1); file.FlatType(suffix) == "navigation_suffix" {
					if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
						selector = file.FlatNodeText(id)
					}
				}
				if selector != "launch" && selector != "async" {
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"GlobalScope usage detected. Prefer structured concurrency with a proper CoroutineScope.")
			}
		},
	})
}

func registerCoroutinesInjectDispatcher() {
	r := &InjectDispatcherRule{BaseRule: BaseRule{RuleName: "InjectDispatcher", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects hardcoded Dispatchers.IO/Default/Unconfined passed as arguments instead of injected dispatchers."}, DispatcherNames: []string{"IO", "Default", "Unconfined"}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Needs: api.NeedsTypeInfo | api.NeedsOracleCallTargets,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if isProjectTestFile(ctx, file.Path) {
				return
			}
			if first := file.FlatChild(idx, 0); first != 0 && file.FlatType(first) == "call_expression" {
				return
			}
			args := directCallArgumentsFlat(file, idx)
			if args == 0 {
				return
			}
			operands := findDirectDispatcherArgumentsFlat(file, args, injectDispatcherNames(r.DispatcherNames))
			if len(operands) == 0 {
				return
			}
			// Idiomatic-host filter mirroring the FIR checker. Some
			// call sites accept a dispatcher *as part of their API
			// contract* (e.g. `flowOn`, `shareIn`, `CoroutineScope(...)`,
			// `viewModelScope.launch`, `lifecycleScope.launchWhen*`),
			// where injecting a dispatcher param doesn't help — the
			// call already takes a dispatcher and the surrounding scope
			// is fixed. Don't flag those.
			if injectDispatcherIdiomaticHost(file, idx) {
				return
			}
			// Gate on resolved call-target FQN; falls back to AST evidence when oracle is silent.
			var oracleLookup oracle.Lookup
			if cr, ok := ctx.Resolver.(*oracle.CompositeResolver); ok {
				oracleLookup = cr.Oracle()
			}
			for _, op := range operands {
				// `Main` is exempted because there's no "test main
				// dispatcher" alternative. It doesn't hide the other
				// operands of a combined context (`Main + IO` runs on IO).
				if op.name == "Main" {
					continue
				}
				// Unconfined is a deliberate choice (e.g. with CoroutineStart.UNDISPATCHED), not a swappable default.
				if op.name == "Unconfined" {
					continue
				}
				if !injectDispatcherReferenceConfirmed(file, op.node) {
					continue
				}
				if !injectDispatcherOracleConfirmed(oracleLookup, file, op.node, op.name) {
					continue
				}
				// Only flag when there is an injectable host: a member
				// function of a class/object/companion. Top-level and
				// extension functions have nowhere to inject a dispatcher,
				// so a hardcoded Dispatchers.* there is not actionable.
				// Mirrors the FIR checker's top-level/extension exemption.
				if !injectDispatcherHasInjectableHost(file, op.node) {
					continue
				}
				ctx.EmitAt(file.FlatRow(op.node)+1, file.FlatCol(op.node)+1,
					fmt.Sprintf("Hardcoded Dispatchers.%s. Inject dispatchers for better testability.", op.name))
			}
		},
	})
}

// injectDispatcherOracleConfirmed returns true when either (a) no oracle is
// available, or (b) the oracle cannot resolve the dispatcher reference (empty
// target). The dispatcher is a navigation_expression the oracle does not key
// call-target facts for, so AST evidence is the floor. Returns false only when
// the oracle resolves the reference to a non-`kotlinx.coroutines.Dispatchers`
// FQN (the project-local lookalike case).
func injectDispatcherOracleConfirmed(lookup oracle.Lookup, file *scanner.File, dispatcherNode uint32, dispatcherName string) bool {
	if lookup == nil {
		return true
	}
	// As the left operand of a `+` chain the dispatcher starts where the
	// chain does, so a position lookup returns the chain's own target
	// (CoroutineContext.plus), which says nothing about the dispatcher.
	if injectDispatcherLeadsPlusChain(file, dispatcherNode) {
		return true
	}
	// Likewise as the receiver of `limitedParallelism(n)`.
	if parent, ok := file.FlatParent(dispatcherNode); ok && file.FlatType(parent) == "navigation_expression" {
		return true
	}
	target := oracleLookupCallTargetFlat(lookup, file, dispatcherNode)
	if target == "" {
		return true
	}
	expected := "kotlinx.coroutines.Dispatchers." + dispatcherName
	return target == expected || target == "kotlinx.coroutines.Dispatchers.get"+dispatcherName
}

// injectDispatcherLeadsPlusChain reports whether an enclosing `+` chain
// starts at the same byte as the dispatcher reference.
func injectDispatcherLeadsPlusChain(file *scanner.File, dispatcherNode uint32) bool {
	start := file.FlatStartByte(dispatcherNode)
	for p, ok := file.FlatParent(dispatcherNode); ok && file.FlatStartByte(p) == start; p, ok = file.FlatParent(p) {
		if file.FlatType(p) == "additive_expression" {
			return true
		}
	}
	return false
}

func registerCoroutinesRedundantSuspendModifier() {
	r := &RedundantSuspendModifierRule{BaseRule: BaseRule{RuleName: "RedundantSuspendModifier", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects suspend functions that contain no suspend calls in their body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Fix: api.FixIdiomatic, Implementation: r,
		Needs:  api.NeedsTypeInfo | api.NeedsOracleCallTargets | api.NeedsOracleSuspendMarkers,
		Oracle: &api.OracleFilter{Identifiers: []string{"suspend"}},
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			var oracleLookup oracle.Lookup
			if cr, ok := ctx.Resolver.(*oracle.CompositeResolver); ok {
				oracleLookup = cr.Oracle()
			}
			if !hasSuspendModifierFlat(file, idx) {
				return
			}
			if file.FlatHasModifier(idx, "open") ||
				file.FlatHasModifier(idx, "abstract") ||
				file.FlatHasModifier(idx, "override") ||
				file.FlatHasModifier(idx, "actual") ||
				file.FlatHasModifier(idx, "expect") ||
				file.FlatHasModifier(idx, "external") {
				return
			}
			for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
				if file.FlatType(p) == "class_declaration" {
					for i := 0; i < file.FlatChildCount(p); i++ {
						c := file.FlatChild(p, i)
						if file.FlatType(c) == "interface" {
							return
						}
					}
					break
				}
			}
			body, _ := file.FlatFindChild(idx, "function_body")
			if body == 0 {
				return
			}
			hasSuspendCall := false
			hasUnresolvedCall := false
			locals := suspendFunctionLocalNames(file, idx)
			walkCallsRespectingScope(file, body, func(callIdx uint32) bool {
				if hasSuspendCall {
					return false
				}
				callName := flatCallExpressionName(file, callIdx)
				// A function declared `suspend` anywhere in the project may be what this call resolves to.
				if callName != "" && coroutines.ProjectDeclaresSuspendFunction(ctx.Resolver, callName) {
					hasSuspendCall = true
					return false
				}
				// Chained calls like `flow.first()` or `turbine.awaitItem()` share names with non-suspend overloads,
				// so an oracle verdict is not trusted for them.
				chainMaybeSuspend := suspendCallIsPossibleChain(file, callIdx, callName, locals)
				provenNonSuspend := false
				if oracleLookup != nil {
					if isSuspend, ok := oracleLookupCallTargetSuspendFlat(oracleLookup, file, callIdx); ok {
						if isSuspend {
							hasSuspendCall = true
							return false
						}
						// A static call on a Java class has no overload that could be suspend, and no chain to mix up.
						provenNonSuspend = !chainMaybeSuspend || isStaticJavaCallFlat(file, callIdx, oracleLookupCallTargetFlat(oracleLookup, file, callIdx))
						if provenNonSuspend {
							// The compiler resolved this call to a function that is not suspend, so the coroutines
							// package prefix and the name lists below do not apply.
							return true
						}
					}
					if ct := oracleLookupCallTargetFlat(oracleLookup, file, callIdx); ct != "" {
						if knownSuspendFQNs[ct] {
							hasSuspendCall = true
							return false
						}
						for _, prefix := range suspendFQNPrefixes {
							if strings.HasPrefix(ct, prefix) {
								hasSuspendCall = true
								return false
							}
						}
					}
				}
				callText := file.FlatNodeText(callIdx)
				for name := range knownSuspendFunctions {
					if strings.HasPrefix(callText, name+"(") || strings.HasPrefix(callText, name+" ") ||
						strings.HasPrefix(callText, name+"{") || strings.HasPrefix(callText, name+"<") ||
						strings.Contains(callText, "."+name+"(") {
						hasSuspendCall = true
						return false
					}
				}
				if ctx.Resolver != nil {
					resolvedType := ctx.Resolver.ResolveFlatNode(callIdx, file)
					if resolvedType.Kind != typeinfer.TypeUnknown {
						callName := resolvedType.Name
						if callName != "" && knownSuspendFunctions[callName] {
							hasSuspendCall = true
							return false
						}
					}
					funcIdent, _ := file.FlatFindChild(callIdx, "simple_identifier")
					if funcIdent != 0 {
						funcName := file.FlatNodeText(funcIdent)
						resolvedByName := ctx.Resolver.ResolveByNameFlat(funcName, funcIdent, file)
						if resolvedByName != nil && resolvedByName.Kind != typeinfer.TypeUnknown {
							if strings.Contains(resolvedByName.FQN, "kotlinx.coroutines") {
								hasSuspendCall = true
								return false
							}
						}
					}
				}
				if chainMaybeSuspend {
					hasUnresolvedCall = true
				}
				if !provenNonSuspend && file.FlatChildCount(callIdx) > 0 {
					// Member calls, invoke on a value and other callee shapes may be suspend; only bare allow-listed names are safe.
					first := file.FlatChild(callIdx, 0)
					if first == 0 || file.FlatType(first) != "simple_identifier" || !commonNonSuspendCallees[file.FlatNodeText(first)] {
						hasUnresolvedCall = true
					}
				}
				return true
			})
			// Reading `coroutineContext` is a suspend intrinsic with no call expression.
			if !hasSuspendCall && readsSuspendCoroutineContextFlat(file, body) {
				hasSuspendCall = true
			}
			// `for (x in channel)` calls the suspend `hasNext` without a call expression.
			if !hasSuspendCall {
				switch forLoopSuspendVerdict(ctx, body) {
				case forLoopSuspends:
					hasSuspendCall = true
				case forLoopUnknown:
					hasUnresolvedCall = true
				}
			}
			if !hasSuspendCall && hasUnresolvedCall {
				return
			}
			if !hasSuspendCall {
				name := extractIdentifierFlat(file, idx)
				suspendNode := file.FlatFindModifierNode(idx, "suspend")
				// Point at the `suspend` keyword, which can follow other modifiers.
				anchor := anchorOr(suspendNode, idx)
				f := r.Finding(file, file.FlatRow(anchor)+1, file.FlatCol(anchor)+1,
					fmt.Sprintf("Function '%s' has a redundant suspend modifier. No suspend calls found inside.", name))
				if suspendNode != 0 {
					endByte := int(file.FlatEndByte(suspendNode))
					if endByte < len(file.Content) && file.Content[endByte] == ' ' {
						endByte++
					}
					f.Fix = &scanner.Fix{
						ByteMode:    true,
						StartByte:   int(file.FlatStartByte(suspendNode)),
						EndByte:     endByte,
						Replacement: "",
					}
				}
				ctx.Emit(f)
			}
		},
	})
}

// sleepInsteadOfDelayMessage is detekt's finding message for SleepInsteadOfDelay.
const sleepInsteadOfDelayMessage = "This use of Thread.sleep() inside a suspend function should be replaced by delay()."

// isThreadSleepSpelling reports whether the receiver-and-name text, with its whitespace removed, names
// java.lang.Thread.sleep as `Thread.sleep` or by its qualified name.
func isThreadSleepSpelling(text, separator string) bool {
	text = strings.Join(strings.Fields(text), "")
	return text == "Thread"+separator+"sleep" || text == "java.lang.Thread"+separator+"sleep"
}

func registerCoroutinesSleepInsteadOfDelay() {
	r := &SleepInsteadOfDelayRule{BaseRule: BaseRule{RuleName: "SleepInsteadOfDelay", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects Thread.sleep() usage inside suspend functions or coroutine builder lambdas instead of delay()."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression", "callable_reference"}, Confidence: api.ConfidenceMedium, Fix: api.FixIdiomatic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.FlatType(idx) == "callable_reference" {
				// detekt also reports a reference passed as an argument, such as `run(Thread::sleep)`, not a stored one.
				if !isThreadSleepSpelling(file.FlatNodeText(idx), "::") || !isCallArgumentFlat(file, idx) || !isInsideRealTimeSuspendContextFlat(file, idx) {
					return
				}
				ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1, sleepInsteadOfDelayMessage))
				return
			}
			if file.FlatChildCount(idx) == 0 {
				return
			}
			callee := file.FlatChild(idx, 0)
			if file.FlatType(callee) != "navigation_expression" {
				return
			}
			if !isThreadSleepSpelling(file.FlatNodeText(callee), ".") {
				return
			}
			if !isInsideRealTimeSuspendContextFlat(file, idx) {
				return
			}
			f := r.Finding(file, callLine(file, idx), callCol(file, idx), sleepInsteadOfDelayMessage)
			// `delay(ms)` needs the import and takes a single argument; `Thread.sleep(ms, nanos)` has no equivalent.
			args := directCallArgumentsFlat(file, idx)
			if args == 0 || file.FlatNamedChildCount(args) != 1 || !fileImportsFQN(file, "kotlinx.coroutines.delay") {
				ctx.Emit(f)
				return
			}
			startByte := int(file.FlatStartByte(callee))
			endByte := int(file.FlatEndByte(callee))
			if file.FlatChildCount(idx) > 1 {
				suffix := file.FlatChild(idx, 1)
				suffixText := file.FlatNodeText(suffix)
				if strings.HasPrefix(suffixText, "(") {
					endByte = int(file.FlatStartByte(suffix)) + 1
				}
			}
			f.Fix = &scanner.Fix{
				ByteMode:    true,
				StartByte:   startByte,
				EndByte:     endByte,
				Replacement: "delay(",
			}
			ctx.Emit(f)
		},
	})
}

func registerCoroutinesCoroutineLaunchedInTestWithoutRunTest() {
	r := &CoroutineLaunchedInTestWithoutRunTestRule{BaseRule: BaseRule{RuleName: "CoroutineLaunchedInTestWithoutRunTest", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects launch/async calls in @Test functions that are not wrapped in runTest."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !hasAnnotationFlat(file, idx, "Test") {
				return
			}
			funText := file.FlatNodeText(idx)
			if strings.Contains(funText, "runTest") || strings.Contains(funText, "runBlocking") {
				return
			}
			file.FlatWalkNodes(idx, "call_expression", func(callNode uint32) {
				// Only the bare `launch`/`async` builders, not names that start with them.
				first := file.FlatFirstChild(callNode)
				if first != 0 && file.FlatType(first) == "call_expression" {
					first = file.FlatFirstChild(first)
				}
				if first == 0 || file.FlatType(first) != "simple_identifier" {
					return
				}
				if name := file.FlatNodeText(first); name != "launch" && name != "async" {
					return
				}
				if parent, ok := file.FlatParent(callNode); ok && file.FlatType(parent) == "call_expression" && file.FlatFirstChild(parent) == callNode {
					return
				}
				ctx.EmitAt(file.FlatRow(callNode)+1, file.FlatCol(callNode)+1,
					"Coroutine launched in @Test without runTest. Use runTest { } to properly handle coroutines in tests.")
			})
		},
	})
}

func registerCoroutinesSuspendFunInFinallySection() {
	r := &SuspendFunInFinallySectionRule{BaseRule: BaseRule{RuleName: "SuspendFunInFinallySection", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects suspend function calls inside finally blocks that may not execute if the coroutine is cancelled."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"finally_block"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			file.FlatWalkNodes(idx, "call_expression", func(callNode uint32) {
				// `f(a) { }` nests the call `f(a)` under an outer call_expression; report the outer one only.
				if parent, ok := file.FlatParent(callNode); ok && file.FlatType(parent) == "call_expression" && file.FlatFirstChild(parent) == callNode {
					return
				}
				first := file.FlatFirstChild(callNode)
				if first != 0 && file.FlatType(first) == "call_expression" {
					first = file.FlatFirstChild(first)
				}
				if first == 0 || file.FlatType(first) != "simple_identifier" {
					return
				}
				name := file.FlatNodeText(first)
				if !isSuspendingCallName(name) || suspendCallInNonCancellableBlock(file, callNode, idx) {
					return
				}
				ctx.EmitAt(file.FlatRow(callNode)+1, file.FlatCol(callNode)+1,
					fmt.Sprintf("Suspend function '%s' called in finally block. This may not execute if the coroutine is cancelled.", name))
			})
		},
	})
}

func registerCoroutinesSuspendFunSwallowedCancellation() {
	r := &SuspendFunSwallowedCancellationRule{BaseRule: BaseRule{RuleName: "SuspendFunSwallowedCancellation", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects catch blocks that catch CancellationException without rethrowing, breaking structured concurrency."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"catch_block", "call_expression"}, Confidence: api.ConfidenceMedium, Fix: api.FixSemantic, Implementation: r,
		Needs: api.NeedsTypeInfo |
			api.NeedsOracleCallTargets |
			api.NeedsOracleSuspendMarkers,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.FlatType(idx) == "call_expression" {
				checkRunCatchingWithSuspendCall(ctx, r)
				return
			}
			caughtType := extractCaughtTypeNameFlat(file, idx)
			if caughtType == "" {
				return
			}
			catchesCancellation := false
			if caughtType == "CancellationException" {
				catchesCancellation = true
			} else if ctx.Resolver != nil {
				catchesCancellation = ctx.Resolver.IsExceptionSubtype("CancellationException", caughtType)
			} else {
				catchesCancellation = typeinfer.IsSubtypeOfException("CancellationException", caughtType)
			}
			if !catchesCancellation {
				return
			}
			tryExpr := enclosingTryExpressionFlat(file, idx)
			if tryExpr == 0 || !isInsideSuspendFunctionFlat(file, tryExpr) || !tryBlockHasSuspendCallFlat(file, tryExpr, ctx.Resolver) {
				return
			}
			// An earlier `catch (e: CancellationException)` already handles cancellation for this clause.
			if caughtType != "CancellationException" && earlierCatchHandlesCancellation(file, idx) {
				return
			}
			caughtVar := extractCaughtVarNameFlat(file, idx)
			if !catchBodyRethrowsCaughtException(file, idx, caughtVar) && !catchBodyCallsEnsureActive(file, idx) {
				msg := "CancellationException is caught but not rethrown. This can break structured concurrency."
				if caughtType != "CancellationException" {
					msg = fmt.Sprintf("Catching '%s' swallows CancellationException without rethrowing. This can break structured concurrency.", caughtType)
				}
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1, msg)
				// Appending `throw e` is only right when the clause catches CancellationException itself;
				// for a broader type it would also rethrow every other exception.
				if caughtType == "CancellationException" {
					f.Fix = catchRethrowFix(file, idx, caughtVar)
				}
				ctx.Emit(f)
			}
		},
	})
}

// checkRunCatchingWithSuspendCall is detekt's SuspendFunSwallowedCancellation: kotlin.runCatching whose lambda
// makes a suspend call catches the CancellationException as an ordinary failure.
func checkRunCatchingWithSuspendCall(ctx *api.Context, r *SuspendFunSwallowedCancellationRule) {
	idx, file := ctx.Idx, ctx.File
	if flatCallExpressionName(file, idx) != "runCatching" {
		return
	}
	cr, ok := ctx.Resolver.(*oracle.CompositeResolver)
	if !ok || cr.Oracle() == nil {
		return
	}
	if oracleLookupCallTargetFlat(cr.Oracle(), file, idx) != "kotlin.runCatching" {
		return
	}
	suspends := false
	skipBuilderLambdas := func(call uint32) bool {
		return call != idx && nonInlineScopeBuilders[flatCallExpressionName(file, call)]
	}
	walkCallsRespectingScopeSkipping(file, idx, skipBuilderLambdas, func(call uint32) bool {
		if isSuspend, known := oracleLookupCallTargetSuspendFlat(cr.Oracle(), file, call); known && isSuspend {
			suspends = true
			return false
		}
		return true
	})
	if !suspends {
		return
	}
	ctx.Emit(r.Finding(file, callLine(file, idx), callCol(file, idx),
		"`runCatching` does not propagate `CancellationException`, don't use it with `suspend` lambda blocks."))
}

func registerCoroutinesSuspendFunWithCoroutineScopeReceiver() {
	r := &SuspendFunWithCoroutineScopeReceiverRule{BaseRule: BaseRule{RuleName: "SuspendFunWithCoroutineScopeReceiver", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects functions that are both suspend and extension on CoroutineScope, which should be one or the other."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Fix: api.FixSemantic, Implementation: r,
		// The resolver walks the supertypes of a receiver class.
		Needs: api.NeedsResolver,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !hasSuspendModifierFlat(file, idx) {
				return
			}
			hasCoroutineScopeReceiver := functionReceiverIsCoroutineScope(file.FlatNodeText(idx)) ||
				receiverTypeIsCoroutineScope(ctx, idx)
			if !hasCoroutineScopeReceiver {
				return
			}
			f := r.Finding(file, declLine(file, idx), declCol(file, idx),
				"Suspend function with CoroutineScope receiver. A function should either be suspend or be an extension on CoroutineScope, not both.")
			suspendNode := file.FlatFindModifierNode(idx, "suspend")
			if suspendNode != 0 {
				endByte := int(file.FlatEndByte(suspendNode))
				if endByte < len(file.Content) && file.Content[endByte] == ' ' {
					endByte++
				}
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   int(file.FlatStartByte(suspendNode)),
					EndByte:     endByte,
					Replacement: "",
				}
			}
			ctx.Emit(f)
		},
	})
}

func registerCoroutinesChannelReceiveWithoutClose() {
	r := &ChannelReceiveWithoutCloseRule{BaseRule: BaseRule{RuleName: "ChannelReceiveWithoutClose", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects Channel properties in a class that are never closed, leaking the receiver coroutine."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceHigh, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			// The property's initializer must be a direct call to
			// `Channel(...)`. Previously any occurrence of "Channel<"
			// or "Channel(" in the node text would trip — even in
			// comments or a type annotation like `val x: MyChannel<String>`.
			if propertyInitializerCallCalleeName(file, idx) != "Channel" {
				return
			}
			propName := extractIdentifierFlat(file, idx)
			if propName == "" || !importsCoroutinesChannels(file) {
				return
			}
			classDecl, ok := flatEnclosingAncestor(file, idx, "class_declaration")
			if !ok {
				return
			}
			if classHasCallOn(file, classDecl, propName, channelCloseNames) {
				return
			}
			// Receivers launched in a cancellable scope end with it, and test channels die with the test.
			if isProjectTestFile(ctx, file.Path) || isTestDoubleClassName(file, classDecl) ||
				channelReceivesAllScopeBound(file, 0, propName) {
				return
			}
			ctx.EmitAt(declLine(file, idx), declCol(file, idx),
				fmt.Sprintf("Channel '%s' is never closed. A receiver can wait on it until its scope is cancelled; close the channel from the owner's teardown.", propName))
		},
	})
}

func registerCoroutinesCollectionsSynchronizedListIteration() {
	r := &CollectionsSynchronizedListIterationRule{BaseRule: BaseRule{RuleName: "CollectionsSynchronizedListIteration", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects iteration over Collections.synchronized* wrappers without external synchronization."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"for_statement"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			forText := file.FlatNodeText(idx)
			hasSyncFactory := false
			for name := range synchronizedCollectionFactories {
				if strings.Contains(forText, "Collections."+name) {
					hasSyncFactory = true
					break
				}
			}
			if !hasSyncFactory {
				return
			}
			if importsSimpleNameFromElsewhere(file, "Collections", "java.util.Collections") {
				return
			}
			if hasAncestorCallNamedFlat(file, idx, "synchronized") {
				return
			}
			ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
				"Iterating over a Collections.synchronized* wrapper without external synchronization. The iterator is not thread-safe.")
		},
	})
}

func registerCoroutinesConcurrentModificationIteration() {
	r := &ConcurrentModificationIterationRule{BaseRule: BaseRule{RuleName: "ConcurrentModificationIteration", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects collection mutation inside for loops that causes ConcurrentModificationException."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"for_statement"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			iterableNode := uint32(0)
			for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
				if file.FlatType(child) == "simple_identifier" {
					iterableNode = child
				}
				if file.FlatType(child) == "control_structure_body" || file.FlatType(child) == "statements" {
					break
				}
			}
			if iterableNode == 0 {
				return
			}
			iterableName := file.FlatNodeText(iterableNode)
			if iterableName == "" {
				return
			}
			body, _ := file.FlatFindChild(idx, "control_structure_body")
			if body == 0 {
				return
			}
			if concurrentIterationIterableIsSafe(file, idx, iterableName) {
				return
			}
			file.FlatWalkNodes(body, "call_expression", func(callIdx uint32) {
				receiver := flatReceiverNameFromCall(file, callIdx)
				method := flatCallExpressionName(file, callIdx)
				if receiver == iterableName && mutatingMethods[method] && !mutationFollowedByLoopExit(file, callIdx) {
					ctx.EmitAt(file.FlatRow(callIdx)+1, file.FlatCol(callIdx)+1,
						fmt.Sprintf("Collection '%s' is modified while being iterated. This causes ConcurrentModificationException.", iterableName))
				}
			})
		},
	})
}

func registerCoroutinesCoroutineScopeCreatedButNeverCancelled() {
	r := &CoroutineScopeCreatedButNeverCancelledRule{BaseRule: BaseRule{RuleName: "CoroutineScopeCreatedButNeverCancelled", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects CoroutineScope properties in a class that are never cancelled, leaking coroutines."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceHigh, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			// Initializer must be a direct `CoroutineScope(...)` call.
			// Skip properties whose text merely mentions the type in
			// an annotation or comment.
			if propertyInitializerCallCalleeName(file, idx) != "CoroutineScope" {
				return
			}
			propName := extractIdentifierFlat(file, idx)
			if propName == "" {
				return
			}
			classDecl, ok := flatEnclosingAncestor(file, idx, "class_declaration")
			if !ok {
				return
			}
			if classHasCallOn(file, classDecl, propName, coroutineScopeCancelNames) {
				return
			}
			// A test fake hands its scope out through the interface, so the test owns the cancellation.
			if coroutineScopeEscapesFake(ctx, file, classDecl) {
				return
			}
			if coroutineScopeResetInTeardown(file, classDecl, propName) {
				return
			}
			if coroutineScopeHasParentJob(file, idx) || coroutineScopeCancelledInFile(file, propName) {
				return
			}
			// A DI singleton or a scope handed to another owner lives as long as that owner, not this class.
			if coroutineScopeOwnerIsDISingleton(file, classDecl) || coroutineScopeHandedToConsumer(file, classDecl, propName) {
				return
			}
			ctx.EmitAt(declLine(file, idx), declCol(file, idx),
				fmt.Sprintf("CoroutineScope '%s' is created but never cancelled. Coroutines launched in it can outlive the owner; cancel it from the owner's teardown.", propName))
		},
	})
}

var coroutineFakeClassPrefixes = []string{"Fake", "Test", "Stub", "Dummy", "Noop", "NoOp"}

// coroutineScopeEscapesFake reports a scope property in a class named like a test fake, or in a test
// source or a `test` package. The test owns the cancellation, whatever the property visibility.
func coroutineScopeEscapesFake(ctx *api.Context, file *scanner.File, classDecl uint32) bool {
	if isProjectTestFile(ctx, file.Path) || strings.Contains(filepath.ToSlash(projectPath(ctx, file.Path)), "/test/") {
		return true
	}
	name := extractIdentifierFlat(file, classDecl)
	for _, prefix := range coroutineFakeClassPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func registerCoroutinesDeferredAwaitInFinally() {
	r := &DeferredAwaitInFinallyRule{BaseRule: BaseRule{RuleName: "DeferredAwaitInFinally", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects Deferred.await() calls inside finally blocks that can throw and mask the original exception."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			navExpr, _ := flatCallExpressionParts(file, idx)
			if navExpr == 0 || flatNavigationExpressionLastIdentifier(file, navExpr) != "await" {
				return
			}
			finally, inFinally := flatEnclosingAncestor(file, idx, "finally_block")
			if !inFinally {
				return
			}
			if hasAncestorCallNamedFlat(file, idx, "runCatching") {
				return
			}
			if deferredAwaitCaughtInFinally(file, idx, finally) {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"Deferred.await() in finally block can throw and mask the original exception. Wrap in runCatching.")
		},
	})
}

// deferredAwaitCatchAllTypes are catch parameter types that take any failure
// the await rethrows. Exception is not one: an Error such as AssertionError
// still leaves the catch.
var deferredAwaitCatchAllTypes = map[string]bool{
	"Throwable": true, "kotlin.Throwable": true, "java.lang.Throwable": true,
}

// deferredAwaitCaughtInFinally reports whether the await at idx sits in the try
// block of a try inside finally whose catch takes Throwable and
// throws nothing again, so its failure cannot replace the original exception.
func deferredAwaitCaughtInFinally(file *scanner.File, idx, finally uint32) bool {
	child := idx
	for p, ok := file.FlatParent(idx); ok && p != finally; p, ok = file.FlatParent(p) {
		if file.FlatType(p) == "try_expression" && file.FlatType(child) == "statements" {
			for c := file.FlatFirstChild(p); c != 0; c = file.FlatNextSib(c) {
				if file.FlatType(c) != "catch_block" {
					continue
				}
				if t, ok := file.FlatFindChild(c, "user_type"); ok && deferredAwaitCatchAllTypes[file.FlatNodeText(t)] &&
					!catchBlockThrows(file, c) {
					return true
				}
			}
		}
		child = p
	}
	return false
}

// catchBlockThrows reports a throw anywhere in the catch block: a rethrow, a wrapped failure or a selective
// rethrow lets a failure leave the block.
func catchBlockThrows(file *scanner.File, catch uint32) bool {
	found := false
	file.FlatWalkNodes(catch, "jump_expression", func(jump uint32) {
		if !found && strings.HasPrefix(file.FlatNodeText(jump), "throw") {
			found = true
		}
	})
	return found
}

func registerCoroutinesFlowWithoutFlowOn() {
	r := &FlowWithoutFlowOnRule{BaseRule: BaseRule{RuleName: "FlowWithoutFlowOn", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects flow chains with a terminal operator but no flowOn, risking execution on the wrong dispatcher."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			navExpr, _ := flatCallExpressionParts(file, idx)
			if navExpr == 0 {
				return
			}
			terminalOp := flatNavigationExpressionLastIdentifier(file, navExpr)
			if !flowTerminalOps[terminalOp] {
				return
			}
			chainText := file.FlatNodeText(idx)
			if !strings.Contains(chainText, "flow {") && !strings.Contains(chainText, "flow{") {
				return
			}
			if strings.Contains(chainText, ".flowOn(") {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"Flow chain has a terminal operator without .flowOn(). Blocking operations in the flow builder may run on the wrong dispatcher.")
		},
	})
}

func registerCoroutinesSynchronizedOnString() {
	r := &SynchronizedOnStringRule{BaseRule: BaseRule{RuleName: "SynchronizedOnString", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects synchronized() blocks using a string literal as the lock monitor."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if flatCallExpressionName(file, idx) != "synchronized" {
				return
			}
			args := flatCallKeyArguments(file, idx)
			if args == 0 {
				return
			}
			firstArg := flatPositionalValueArgument(file, args, 0)
			if firstArg == 0 {
				return
			}
			argExpr := flatValueArgumentExpression(file, firstArg)
			if argExpr == 0 {
				return
			}
			if file.FlatType(argExpr) == "string_literal" || file.FlatType(argExpr) == "line_string_literal" {
				ctx.EmitAt(callLine(file, idx), callCol(file, idx),
					"synchronized() on a string literal. Interned strings share a monitor across classloaders. Use a dedicated Any() object.")
			}
		},
	})
}

func registerCoroutinesSynchronizedOnBoxedPrimitive() {
	r := &SynchronizedOnBoxedPrimitiveRule{BaseRule: BaseRule{RuleName: "SynchronizedOnBoxedPrimitive", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects synchronized() blocks using a boxed primitive value as the lock monitor."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if flatCallExpressionName(file, idx) != "synchronized" {
				return
			}
			args := flatCallKeyArguments(file, idx)
			if args == 0 {
				return
			}
			firstArg := flatPositionalValueArgument(file, args, 0)
			if firstArg == 0 {
				return
			}
			argExpr := flatValueArgumentExpression(file, firstArg)
			if argExpr == 0 {
				return
			}
			argType := file.FlatType(argExpr)
			if argType == "integer_literal" || argType == "long_literal" || argType == "boolean_literal" ||
				argType == "real_literal" || argType == "character_literal" {
				ctx.EmitAt(callLine(file, idx), callCol(file, idx),
					"synchronized() on a boxed primitive literal. Boxed primitives have identity-equality surprises. Use a dedicated Any() object.")
				return
			}
			if argType == "simple_identifier" {
				varName := file.FlatNodeText(argExpr)
				propType := resolvePropertyTypeInScope(file, idx, varName)
				if boxedPrimitiveTypes[propType] {
					ctx.EmitAt(callLine(file, idx), callCol(file, idx),
						fmt.Sprintf("synchronized() on a boxed primitive (%s). Boxed primitives have identity-equality surprises. Use a dedicated Any() object.", propType))
				}
			}
		},
	})
}

func registerCoroutinesSynchronizedOnNonFinal() {
	r := &SynchronizedOnNonFinalRule{BaseRule: BaseRule{RuleName: "SynchronizedOnNonFinal", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects synchronized() blocks using a var property as the lock, which can change the monitor object."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if flatCallExpressionName(file, idx) != "synchronized" {
				return
			}
			args := flatCallKeyArguments(file, idx)
			if args == 0 {
				return
			}
			firstArg := flatPositionalValueArgument(file, args, 0)
			if firstArg == 0 {
				return
			}
			argExpr := flatValueArgumentExpression(file, firstArg)
			if argExpr == 0 || file.FlatType(argExpr) != "simple_identifier" {
				return
			}
			varName := file.FlatNodeText(argExpr)
			if isVarPropertyInScope(file, idx, varName) {
				ctx.EmitAt(callLine(file, idx), callCol(file, idx),
					fmt.Sprintf("synchronized() on non-final property '%s'. Reassignment changes the monitor object. Use val instead of var.", varName))
			}
		},
	})
}

func registerCoroutinesVolatileMissingOnDcl() {
	r := &VolatileMissingOnDclRule{BaseRule: BaseRule{RuleName: "VolatileMissingOnDcl", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects double-checked locking patterns on a var property without @Volatile annotation."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			isVar := false
			for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
				if file.FlatNodeTextEquals(child, "var") {
					isVar = true
					break
				}
			}
			if !isVar {
				return
			}
			propName := extractIdentifierFlat(file, idx)
			if propName == "" {
				return
			}
			propText := file.FlatNodeText(idx)
			if !strings.Contains(propText, "null") {
				return
			}
			if hasAnnotationFlat(file, idx, "Volatile") {
				return
			}
			classDecl, ok := flatEnclosingAncestor(file, idx, "class_declaration", "object_declaration")
			if !ok {
				return
			}
			classText := file.FlatNodeText(classDecl)
			if !strings.Contains(classText, "synchronized") {
				return
			}
			// Double-checked locking needs an unsynchronized check plus a re-check under the lock.
			outside, inside := countDclNullChecksSplit(file, classDecl, propName)
			if outside == 0 || inside == 0 {
				return
			}
			ctx.EmitAt(declLine(file, idx), declCol(file, idx),
				fmt.Sprintf("Double-checked locking on '%s' without @Volatile. Add @Volatile or use 'by lazy'.", propName))
		},
	})
}

func registerCoroutinesMutableStateInObject() {
	r := &MutableStateInObjectRule{BaseRule: BaseRule{RuleName: "MutableStateInObject", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects mutable var properties inside object declarations that are shared mutable state without synchronization."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"object_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.FlatType(idx) == "companion_object" {
				return
			}
			file.FlatWalkNodes(idx, "property_declaration", func(propIdx uint32) {
				parent, ok := file.FlatParent(propIdx)
				if !ok {
					return
				}
				parentType := file.FlatType(parent)
				if parentType != "class_body" && parentType != "object_declaration" {
					return
				}
				if parentType == "class_body" {
					gp, ok := file.FlatParent(parent)
					if !ok || gp != idx {
						return
					}
				}
				propText := file.FlatNodeText(propIdx)
				isVar := false
				for child := file.FlatFirstChild(propIdx); child != 0; child = file.FlatNextSib(child) {
					if file.FlatNodeTextEquals(child, "var") {
						isVar = true
						break
					}
				}
				if !isVar {
					return
				}
				propName := extractIdentifierFlat(file, propIdx)
				if mutableStateInObjectShouldSkip(ctx, file, idx, propIdx, propText, propName) {
					return
				}
				ctx.EmitAt(declLine(file, propIdx), declCol(file, propIdx),
					fmt.Sprintf("Mutable 'var %s' in object declaration. Shared mutable state without synchronization is a race condition.", propName))
			})
		},
	})
}

func registerCoroutinesStateFlowMutableLeak() {
	r := &StateFlowMutableLeakRule{BaseRule: BaseRule{RuleName: "StateFlowMutableLeak", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects publicly exposed MutableStateFlow properties that should be private with a read-only StateFlow accessor."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			propText := file.FlatNodeText(idx)
			if !strings.Contains(propText, "MutableStateFlow") {
				return
			}
			if !stateFlowMutableLeakHasKotlinxEvidence(file, propText) {
				return
			}
			if isProjectTestFile(ctx, file.Path) || file.FlatHasAncestorOfType(idx, "function_body") {
				return
			}
			if file.FlatHasModifier(idx, "private") || file.FlatHasModifier(idx, "protected") ||
				file.FlatHasModifier(idx, "internal") {
				return
			}
			if file.FlatHasModifier(idx, "override") {
				return
			}
			if stateFlowMutableLeakInHiddenContainer(file, idx) {
				return
			}
			if stateFlowMutableLeakIsTestSupport(file, idx, r.TestSupportClassNames) || !stateFlowMutableLeakTypeIsMutable(file, idx, propText) {
				return
			}
			propName := extractIdentifierFlat(file, idx)
			ctx.EmitAt(declLine(file, idx), declCol(file, idx),
				fmt.Sprintf("MutableStateFlow '%s' is publicly exposed. %s", propName, stateFlowLeakRemedy(file, idx)))
		},
	})
}

func registerCoroutinesSharedFlowWithoutReplay() {
	r := &SharedFlowWithoutReplayRule{BaseRule: BaseRule{RuleName: "SharedFlowWithoutReplay", RuleSetName: "coroutines", Sev: "info", Desc: "Detects MutableSharedFlow() created with default configuration that has no replay or buffer capacity."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			propText := file.FlatNodeText(idx)
			if !strings.Contains(propText, "MutableSharedFlow") {
				return
			}
			if strings.Contains(propText, "MutableSharedFlow(replay") ||
				strings.Contains(propText, "MutableSharedFlow(extraBufferCapacity") ||
				strings.Contains(propText, "MutableSharedFlow(\n") {
				return
			}
			if strings.Contains(propText, "MutableSharedFlow()") ||
				(strings.Contains(propText, "MutableSharedFlow<") && strings.Contains(propText, ">()")) {
				propName := extractIdentifierFlat(file, idx)
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("MutableSharedFlow '%s' created without replay or extraBufferCapacity. Default config is lossy.", propName))
			}
		},
	})
}

func registerCoroutinesStateFlowCompareByReference() {
	r := &StateFlowCompareByReferenceRule{BaseRule: BaseRule{RuleName: "StateFlowCompareByReference", RuleSetName: "coroutines", Sev: "info", Desc: "Detects .distinctUntilChanged() applied directly to a StateFlow, which already conflates equal values and ignores the operator."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			navExpr, _ := flatCallExpressionParts(file, idx)
			if navExpr == 0 || flatNavigationExpressionLastIdentifier(file, navExpr) != "distinctUntilChanged" {
				return
			}
			receiver := file.FlatFirstChild(navExpr)
			if receiver == 0 || !receiverIsStateFlow(ctx, receiver) {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"distinctUntilChanged() on a StateFlow has no effect. A StateFlow already conflates equal values; remove the operator.")
		},
	})
}

// receiverIsStateFlow reports whether expr is statically a StateFlow: a `MutableStateFlow(...)`,
// `.asStateFlow()` or `.stateIn(...)` call, or a name declared in the file with a StateFlow type
// or such an initializer.
func receiverIsStateFlow(ctx *api.Context, expr uint32) bool {
	file := ctx.File
	if file.FlatType(expr) == "call_expression" {
		return stateFlowFactoryCall(file, expr)
	}
	name := ""
	switch file.FlatType(expr) {
	case "simple_identifier":
		name = file.FlatNodeText(expr)
	case "navigation_expression":
		if first := file.FlatFirstChild(expr); first != 0 && file.FlatType(first) == "this_expression" {
			name = flatNavigationExpressionLastIdentifier(file, expr)
		}
	}
	if name == "" {
		return false
	}
	found := false
	for _, nodeType := range []string{"property_declaration", "parameter", "class_parameter"} {
		file.FlatWalkNodes(0, nodeType, func(decl uint32) {
			if found || extractIdentifierFlat(file, decl) != name {
				return
			}
			found = declaredAsStateFlow(file, decl)
		})
	}
	return found
}

func stateFlowFactoryCall(file *scanner.File, call uint32) bool {
	switch flatCallNameAny(file, call) {
	case "MutableStateFlow", "asStateFlow", "stateIn":
		return true
	}
	return false
}

// declaredAsStateFlow reports a declaration whose type is StateFlow or MutableStateFlow, or whose initializer builds one.
func declaredAsStateFlow(file *scanner.File, decl uint32) bool {
	for child := file.FlatFirstChild(decl); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "user_type", "nullable_type":
			base := lastTypeSegment(file.FlatNodeText(child))
			return base == "StateFlow" || base == "MutableStateFlow"
		case "call_expression":
			return stateFlowFactoryCall(file, child)
		}
	}
	return false
}

func registerCoroutinesGlobalScopeLaunchInViewModel() {
	r := &GlobalScopeLaunchInViewModelRule{BaseRule: BaseRule{RuleName: "GlobalScopeLaunchInViewModel", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects GlobalScope.launch/async inside ViewModel or Presenter classes instead of viewModelScope."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			receiver := flatReceiverNameFromCall(file, idx)
			if receiver != "GlobalScope" {
				return
			}
			method := flatCallExpressionName(file, idx)
			if method != "launch" && method != "async" {
				return
			}
			if importsSimpleNameFromElsewhere(file, "GlobalScope", "kotlinx.coroutines.GlobalScope") {
				return
			}
			classDecl, ok := flatEnclosingAncestor(file, idx, "class_declaration")
			if !ok {
				return
			}
			className := extractIdentifierFlat(file, classDecl)
			if !strings.HasSuffix(className, "ViewModel") && !strings.HasSuffix(className, "Presenter") {
				return
			}
			// @OptIn(DelicateCoroutinesApi::class) marks the GlobalScope use as intentional.
			if optsInTo(file, idx, "DelicateCoroutinesApi") {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				fmt.Sprintf("GlobalScope.%s in %s. Use viewModelScope instead for lifecycle-aware cancellation.", method, className))
		},
	})
}

func registerCoroutinesSupervisorScopeInEventHandler() {
	r := &SupervisorScopeInEventHandlerRule{BaseRule: BaseRule{RuleName: "SupervisorScopeInEventHandler", RuleSetName: "coroutines", Sev: "info", Desc: "Detects supervisorScope with a single child operation where supervisor semantics provide no benefit."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if flatCallNameAny(file, idx) != "supervisorScope" {
				return
			}
			lambda := flatCallTrailingLambda(file, idx)
			if lambda == 0 {
				return
			}
			stmts, _ := file.FlatFindChild(lambda, "statements")
			if stmts == 0 {
				return
			}
			stmtCount := 0
			for child := file.FlatFirstChild(stmts); child != 0; child = file.FlatNextSib(child) {
				if file.FlatIsNamed(child) {
					stmtCount++
				}
			}
			if stmtCount > 1 {
				return
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"supervisorScope with a single child operation. Supervisor semantics are only useful with multiple concurrent children.")
		},
	})
}

func registerCoroutinesWithContextInSuspendFunctionNoop() {
	r := &WithContextInSuspendFunctionNoopRule{BaseRule: BaseRule{RuleName: "WithContextInSuspendFunctionNoop", RuleSetName: "coroutines", Sev: "info", Desc: "Detects nested withContext calls using the same dispatcher as the parent, which is redundant."}}
	// Capability narrowing: this rule was previously declared
	// NeedsTypeInfo|NeedsOracleCallTargets for
	// `withContext`. The actual check is entirely source-visible — it relies
	// on the kotlinx.coroutines.withContext import (or wildcard), absence of
	// a local function shadowing the name, the bare-identifier call shape,
	// and a navigation-chain match for Dispatchers.X. No oracle/type-info fact
	// is required, so the rule now declares zero capabilities.
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
		NodeTypes:  []string{"call_expression"},
		Languages:  []scanner.Language{scanner.LangKotlin},
		Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if flatCallExpressionName(file, idx) != "withContext" {
				return
			}
			// The inner call must resolve to kotlinx.coroutines.withContext.
			if !withContextCallResolves(file, idx) {
				return
			}
			dispatcher := extractWithContextDispatcher(ctx, idx)
			if dispatcher == "" {
				return
			}
			parentDispatcher := withContextSameScopeAncestor(ctx, idx, dispatcher)
			if parentDispatcher == "" || parentDispatcher != dispatcher {
				return
			}
			ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
				fmt.Sprintf("Redundant nested withContext(%s). The parent already switches to this dispatcher.", dispatcher))
		},
	})
}

func registerCoroutinesLaunchWithoutCoroutineExceptionHandler() {
	r := &LaunchWithoutCoroutineExceptionHandlerRule{BaseRule: BaseRule{RuleName: "LaunchWithoutCoroutineExceptionHandler", RuleSetName: "coroutines", Sev: "info", Desc: "Detects launch blocks containing throw statements but no CoroutineExceptionHandler to catch uncaught exceptions."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			callee := flatCallNameAny(file, idx)
			if callee != "launch" {
				return
			}
			receiver := flatReceiverNameFromCall(file, idx)
			if receiver != "GlobalScope" && receiver != "" {
				return
			}
			lambda := flatCallTrailingLambda(file, idx)
			if lambda == 0 {
				return
			}
			lambdaText := file.FlatNodeText(lambda)
			if !strings.Contains(lambdaText, "throw ") {
				return
			}
			callText := file.FlatNodeText(idx)
			if strings.Contains(callText, "CoroutineExceptionHandler") {
				return
			}
			fnDecl, ok := flatEnclosingFunction(file, idx)
			if ok {
				fnText := file.FlatNodeText(fnDecl)
				if strings.Contains(fnText, "CoroutineExceptionHandler") {
					return
				}
			}
			ctx.EmitAt(callLine(file, idx), callCol(file, idx),
				"launch{} contains throw but no CoroutineExceptionHandler. Uncaught exceptions will crash the app.")
		},
	})
}

func registerCoroutinesMainDispatcherInLibraryCode() {
	r := &MainDispatcherInLibraryCodeRule{BaseRule: BaseRule{RuleName: "MainDispatcherInLibraryCode", RuleSetName: "coroutines", Sev: "warning", Desc: "Detects Dispatchers.Main usage in library modules that lack the kotlinx-coroutines-android dependency."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		Needs:      api.NeedsModuleIndex | api.NeedsTypeInfo | api.NeedsOracleCallTargets,
		Confidence: r.Confidence(), Implementation: r,
		Check: r.check,
	})
}

// stateFlowLeakRemedy suggests a fix that is legal for the member kind:
// interface and abstract members cannot be private.
func stateFlowLeakRemedy(file *scanner.File, idx uint32) string {
	if file.FlatHasModifier(idx, "abstract") {
		return "Declare it as StateFlow<T> and keep the MutableStateFlow in the implementing class."
	}
	if cls := flatEnclosingClassLike(file, idx); cls != 0 && file.FlatHasChildOfType(cls, "interface") {
		return "Declare it as StateFlow<T> and keep the MutableStateFlow in the implementing class."
	}
	if stateFlowLeakInRecoveredInterfaceBody(file, idx) {
		return "Declare it as StateFlow<T> and keep the MutableStateFlow in the implementing class."
	}
	return "Keep it private and expose as StateFlow<T>."
}

// stateFlowLeakInRecoveredInterfaceBody reports a property that error recovery moved out of an interface body.
// An annotated supertype (`: @Suppress("x") Base {`) ends the interface header early, so its members become
// siblings that follow a body-less interface declaration.
func stateFlowLeakInRecoveredInterfaceBody(file *scanner.File, idx uint32) bool {
	for prev, ok := file.FlatPrevSibling(idx); ok; prev, ok = file.FlatPrevSibling(prev) {
		switch file.FlatType(prev) {
		case "class_declaration":
			return file.FlatHasChildOfType(prev, "interface") && !file.FlatHasChildOfType(prev, "class_body")
		case "property_declaration", "function_declaration", "object_declaration", "ERROR":
			continue
		}
	}
	// Recovery may also leave the interface header in an ERROR node before the member list's class_body.
	body, ok := file.FlatParent(idx)
	if !ok || file.FlatType(body) != "class_body" {
		return false
	}
	for prev, ok := file.FlatPrevSibling(body); ok; prev, ok = file.FlatPrevSibling(prev) {
		if file.FlatType(prev) != "ERROR" {
			continue
		}
		var header uint32
		for child := file.FlatFirstChild(prev); child != 0; child = file.FlatNextSib(child) {
			if file.FlatType(child) == "class_declaration" {
				header = child
			}
		}
		return header != 0 && file.FlatHasChildOfType(header, "interface") && !file.FlatHasChildOfType(header, "class_body")
	}
	return false
}
