package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	receiverFlagMask = 6
	contextClass     = "android.content.Context"
)

// receiverFlagConsts are the values of the registerReceiver export flags.
var receiverFlagConsts = map[string]int64{
	contextClass + ".RECEIVER_VISIBLE_TO_INSTANT_APPS":          1,
	contextClass + ".RECEIVER_EXPORTED":                         2,
	contextClass + ".RECEIVER_NOT_EXPORTED":                     4,
	"androidx.core.content.ContextCompat.RECEIVER_EXPORTED":     2,
	"androidx.core.content.ContextCompat.RECEIVER_NOT_EXPORTED": 4,
}

// contextSubclassNames are framework and AndroidX classes that extend android.content.Context.
var contextSubclassNames = map[string]bool{
	"Context": true, "ContextWrapper": true, "ContextThemeWrapper": true, "Activity": true, "Service": true, "Application": true,
	"AppCompatActivity": true, "FragmentActivity": true, "ComponentActivity": true, "IntentService": true,
	"JobIntentService": true, "LifecycleService": true, "AccessibilityService": true, "NotificationListenerService": true,
	"MediaBrowserServiceCompat": true, "MediaBrowserService": true, "InputMethodService": true, "VpnService": true,
	"HostApduService": true, "JobService": true, "WallpaperService": true, "ListActivity": true, "PreferenceActivity": true,
	"MultiDexApplication": true, "ActionBarActivity": true, "TvInputService": true, "DreamService": true,
}

// contextAccessors are members that return a Context.
var contextAccessors = map[string]bool{
	"this": true, "context": true, "getContext": true, "requireContext": true, "applicationContext": true,
	"getApplicationContext": true, "baseContext": true, "getBaseContext": true, "activity": true, "getActivity": true,
	"requireActivity": true, "mContext": true, "appContext": true,
}

// UnspecifiedRegisterReceiverFlagRule mirrors Lint's UnspecifiedRegisterReceiverFlag: registerReceiver for non-system
// broadcasts without RECEIVER_EXPORTED or RECEIVER_NOT_EXPORTED.
type UnspecifiedRegisterReceiverFlagRule struct {
	FlatDispatchBase
	AndroidRule
}

// Confidence reports a tier-2 (medium) base confidence: filters are traced within one method.
func (r *UnspecifiedRegisterReceiverFlagRule) Confidence() float64 { return api.ConfidenceMedium }

func (r *UnspecifiedRegisterReceiverFlagRule) check(ctx *api.Context) {
	file := ctx.File
	call, ok := lintCallAt(file, ctx.Idx)
	if !ok {
		return
	}
	filterIndex := 1
	switch call.Name {
	case "registerReceiver", "registerReceiverForAllUsers":
	case "registerReceiverAsUser":
		filterIndex = 2
	default:
		return
	}
	if !receiverIsContext(ctx, call) {
		return
	}
	receiverArg, filterArg := call.Arg(0, "receiver"), call.Arg(filterIndex, "filter")
	if receiverArg == 0 || filterArg == 0 || strings.TrimSpace(file.FlatNodeText(receiverArg)) == "null" {
		return
	}
	if strings.TrimSpace(file.FlatNodeText(filterArg)) == "null" {
		return
	}
	var flagsArg uint32
	switch {
	case call.Name == "registerReceiver" && len(call.Args) == 3:
		flagsArg = call.Arg(2, "flags")
	case call.Name == "registerReceiver" && len(call.Args) == 5:
		flagsArg = call.Arg(4, "flags")
	}
	if flagsArg != 0 {
		flags, known := lintEvalInt(file, flagsArg, receiverFlagConsts)
		if !known || flags&receiverFlagMask != 0 {
			return
		}
	}
	// An action that cannot be evaluated is ignored, as before #1813.
	protected, unprotected, inspected, _ := receiverFilterActions(file, filterArg, ctx.Idx)
	if protected && inspected {
		return
	}
	actions := strings.Join(unprotected, ", ")
	if actions == "" {
		actions = "an IntentFilter that cannot be inspected by lint"
	}
	severity := "warning"
	if sdk := lintTargetSdk(ctx); (sdk == 0 || sdk >= 34) && len(unprotected) > 0 {
		severity = ""
	}
	ctx.Emit(lintFindingAtNode(ctx, ctx.Idx, severity, strings.TrimSpace(file.FlatNodeText(receiverArg))+
		" is missing RECEIVER_EXPORTED or RECEIVER_NOT_EXPORTED flag for unprotected broadcasts registered for "+actions))
}

// receiverIsContext reports whether the call goes to an android.content.Context: a typed receiver, a known accessor,
// or an unqualified call inside a class that extends a Context subclass.
func receiverIsContext(ctx *api.Context, call lintCall) bool {
	file := ctx.File
	if call.ReceiverNode == 0 {
		return lintEnclosingClassIsContext(file, call.Idx, 0)
	}
	text := strings.TrimSpace(call.ReceiverText)
	text = strings.TrimSuffix(strings.TrimSuffix(text, "!!"), "?")
	text = strings.TrimSuffix(strings.TrimPrefix(text, "this."), "()")
	if contextAccessors[text] || contextAccessors[text[strings.LastIndex(text, ".")+1:]] {
		return true
	}
	if lintReceiverIsType(ctx, call, contextClass) {
		return true
	}
	typeText := lintReceiverTypeText(file, call)
	return contextSubclassNames[typeText[strings.LastIndex(typeText, ".")+1:]]
}

func lintEnclosingClassIsContext(file *scanner.File, idx uint32, depth int) bool {
	if depth > 4 {
		return false
	}
	class, ok := flatEnclosingAncestor(file, idx, "class_declaration", "object_literal", "object_creation_expression")
	if !ok {
		return false
	}
	for _, super := range lintSupertypeNames(file, class) {
		simple := super[strings.LastIndex(super, ".")+1:]
		if contextSubclassNames[simple] {
			return true
		}
		if decl := lintSameFileClass(file, simple); decl != 0 && decl != class && lintEnclosingClassIsContext(file, file.FlatFirstChild(decl), depth+1) {
			return true
		}
	}
	return false
}

// receiverFilterActions follows the IntentFilter argument to its construction and collects the actions given to the
// constructor, to addAction calls in the scope function that builds it, and, for a filter held in a variable, to
// addAction calls on the variable before the registration. inspected is false when the filter cannot be traced.
// protected and unprotected cover only the actions that evaluate; unevaluated reports that some action did not, or
// that the filter may hold actions krit does not see: it is a property or field, which other members can change, the
// registration has no enclosing function, constructor or initializer block to read, or the variable is used before
// the registration in a way other than a readable addAction call (passed to a function, given to a scope function or
// `with`, aliased).
func receiverFilterActions(file *scanner.File, filter, call uint32) (protected bool, unprotected []string, inspected, unevaluated bool) {
	construction, blockScope, name := uint32(0), uint32(0), ""
	var callable, local uint32
	var memberActions []uint32
	memberComplete := false
	kind := file.FlatType(filter)
	if member, ok := receiverThisMemberName(file, filter); ok {
		// `this.filter` names a property or field, never a local.
		kind, name = "this", member
	}
	switch kind {
	case "simple_identifier", "identifier", "this":
		var init uint32
		if kind == "this" {
			callable, init = receiverFilterCallable(file, call), lintVariableInitializer(file, call, name)
		} else {
			name = file.FlatNodeText(filter)
			callable, local, init = receiverFilterVariable(file, call, name)
		}
		if init == 0 {
			return false, nil, false, false
		}
		// A property or field may get actions from any member, and a registration outside a callable has no body to
		// read, unless it is a private read-only member whose every use in its class krit sees (#1835).
		if local == 0 {
			var memberInit uint32
			var handedOff bool
			memberInit, memberActions, memberComplete, handedOff = receiverPrivateFilterUses(file, call, name)
			if handedOff {
				// Lint cannot inspect a private member filter that is handed elsewhere.
				return false, nil, false, false
			}
			if memberComplete {
				init = memberInit
			}
		}
		unevaluated = local == 0 && !memberComplete
		construction, blockScope = unwrapFilterConstruction(file, init)
	default:
		construction, blockScope = unwrapFilterConstruction(file, filter)
	}
	if construction == 0 {
		return false, nil, false, false
	}
	var actions []string
	add := func(arg uint32) {
		if v, known := receiverActionValue(file, arg); known {
			actions = append(actions, v)
		} else {
			unevaluated = true
		}
	}
	if inner, ok := lintCallAt(file, construction); ok && len(inner.Args) > 0 {
		add(inner.Args[0])
	}
	// The scope function of an inline filter is inside the registerReceiver call, so its walk takes every addAction
	// on its receiver.
	if blockScope != 0 {
		file.FlatWalkAllNodes(blockScope, func(n uint32) {
			c, ok := lintCallAt(file, n)
			if !ok || c.Name != "addAction" || len(c.Args) == 0 {
				return
			}
			if receiver := strings.TrimSpace(c.ReceiverText); receiver == "" || receiver == "this" || receiver == "it" {
				add(c.Args[0])
			}
		})
	}
	for _, arg := range memberActions {
		add(arg)
	}
	if callable != 0 && !memberComplete && receiverFilterVariableUses(file, callable, local, call, name, add) {
		unevaluated = true
	}
	protected = true
	for _, a := range actions {
		if !lintProtectedBroadcastActions[a] {
			protected = false
			unprotected = append(unprotected, a)
		}
	}
	return protected, unprotected, true, unevaluated
}

// receiverFilterVariable resolves a filter variable registered at call: the callable whose body runs the
// registration (0 when there is none, as in a property initializer), the local declaration of the variable in it (0
// for a property or field), and the initializer (0 when the variable cannot be traced).
func receiverFilterVariable(file *scanner.File, call uint32, name string) (callable, local, init uint32) {
	callable = receiverFilterCallable(file, call)
	if callable != 0 {
		decl, localInit, found := receiverFilterLocal(file, callable, call, name)
		if found {
			return callable, decl, localInit
		}
	}
	return callable, 0, lintVariableInitializer(file, call, name)
}

// receiverFilterVariableUses walks what runs in callable before the registration at call (the filter is copied when
// it is registered) and passes the action of each addAction on the variable to add. For a local it starts after the
// declaration and reports any other use that may add actions krit does not see; `this.name` names a property or
// field, never the local.
func receiverFilterVariableUses(file *scanner.File, callable, local, call uint32, name string, add func(uint32)) (otherUse bool) {
	start, stop := file.FlatStartByte(callable), file.FlatStartByte(call)
	if local != 0 {
		start = file.FlatEndByte(local)
	}
	ix := receiverFilterCallableIndex(file, callable)
	// The calls on name (and, for a property or field, on this.name) and the identifiers spelled name, merged in
	// source order; a call comes before the receiver identifier it starts with, as in a walk of the tree.
	calls := ix.addActions[name]
	if local == 0 {
		calls = mergeFilterAddActions(calls, ix.addActions["this."+name])
	}
	var ids []uint32
	if local != 0 {
		ids = ix.ids[name]
	}
	var receiverEnd uint32
	ci, ii := 0, 0
	for ci < len(calls) || ii < len(ids) {
		if ci < len(calls) && (ii == len(ids) || calls[ci].pos <= file.FlatStartByte(ids[ii])) {
			c := calls[ci]
			ci++
			if c.pos >= stop || c.end <= start {
				continue
			}
			add(c.arg)
			receiverEnd = c.receiverEnd
			continue
		}
		id := ids[ii]
		ii++
		pos := file.FlatStartByte(id)
		if otherUse || pos >= stop || pos < start || pos < receiverEnd {
			continue
		}
		if receiverFilterOtherUse(file, id) {
			otherUse = true
		}
	}
	return otherUse
}

// filterAddAction is an `x.addAction(arg)` call of a callable: its offsets, its first argument and where its
// receiver ends.
type filterAddAction struct {
	pos, end, receiverEnd, arg uint32
	receiver                   uint32 // the receiver node
}

// filterCallableIndex is what the filter walks read of one callable, gathered once (#1835): the addAction calls by
// receiver text, the identifiers by spelling, and the local declarations by name, each in source order.
type filterCallableIndex struct {
	addActions map[string][]filterAddAction
	ids        map[string][]uint32
	locals     map[string][]uint32
}

func receiverFilterCallableIndex(file *scanner.File, callable uint32) *filterCallableIndex {
	return filefacts.NodeFact(fileFactsCache(), file, callable, slotReceiverFilterCallable, func() *filterCallableIndex {
		ix := &filterCallableIndex{addActions: map[string][]filterAddAction{}, ids: map[string][]uint32{}, locals: map[string][]uint32{}}
		file.FlatWalkAllNodes(callable, func(n uint32) {
			switch file.FlatType(n) {
			case "simple_identifier", "identifier":
				text := file.FlatNodeText(n)
				ix.ids[text] = append(ix.ids[text], n)
				return
			case "property_declaration":
				if vd, ok := file.FlatFindChild(n, "variable_declaration"); ok {
					name := lintDeclaredName(file, vd)
					ix.locals[name] = append(ix.locals[name], n)
				}
			case "variable_declarator":
				if id, ok := file.FlatFindChild(n, "identifier"); ok {
					name := file.FlatNodeText(id)
					ix.locals[name] = append(ix.locals[name], n)
				}
			}
			if c, ok := lintCallAt(file, n); ok && c.Name == "addAction" && len(c.Args) > 0 && c.ReceiverNode != 0 {
				receiver := strings.TrimSpace(c.ReceiverText)
				ix.addActions[receiver] = append(ix.addActions[receiver], filterAddAction{pos: file.FlatStartByte(n),
					end: file.FlatEndByte(n), receiverEnd: file.FlatEndByte(c.ReceiverNode), arg: c.Args[0], receiver: c.ReceiverNode})
			}
		})
		return ix
	})
}

const slotReceiverFilterCallable = "receiverFilterCallable"

// mergeFilterAddActions merges two source-ordered lists of addAction calls.
func mergeFilterAddActions(a, b []filterAddAction) []filterAddAction {
	if len(b) == 0 {
		return a
	}
	out := make([]filterAddAction, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if a[0].pos <= b[0].pos {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	return append(append(out, a...), b...)
}

// receiverThisMemberName returns name for a `this.name` expression (Kotlin or Java).
func receiverThisMemberName(file *scanner.File, expr uint32) (string, bool) {
	switch file.FlatType(expr) {
	case "navigation_expression", "field_access":
	default:
		return "", false
	}
	text := strings.Join(strings.Fields(file.FlatNodeText(expr)), "")
	name, ok := strings.CutPrefix(text, "this.")
	return name, ok && lintIdentOnly(name)
}

// receiverPrivateFilterUses reads a filter registered at call that is held in a private Kotlin `val` or Java
// `private final` field of a class enclosing the call: it returns the member's initializer, the action argument of
// every addAction on it (as name or this.name) anywhere in that class, and whether every other use is one that adds
// no action: its declaration, a registerReceiver argument, or an IntentFilter member that adds none. A member that is
// not private and read-only gives complete false; one with a use that hands the filter elsewhere gives handedOff,
// for which Lint 32.4.1 reports a filter that cannot be inspected. Lint sees a complete one's actions and stays
// silent when all are protected (recorded in UnsafeIntentLaunch/property_filter).
func receiverPrivateFilterUses(file *scanner.File, call uint32, name string) (init uint32, actions []uint32, complete, handedOff bool) {
	decl, body, init := receiverPrivateMember(file, call, name)
	if decl == 0 {
		return 0, nil, false, false
	}
	ix := receiverFilterCallableIndex(file, body)
	// A bare `name` that a local, a parameter or a nested class's member of that name binds is another filter.
	var calls []filterAddAction
	for _, c := range mergeFilterAddActions(ix.addActions[name], ix.addActions["this."+name]) {
		if c.receiver != 0 && file.FlatType(c.receiver) != "navigation_expression" && file.FlatType(c.receiver) != "field_access" &&
			receiverNameShadowed(file, c.receiver, name, body, decl) {
			continue
		}
		calls = append(calls, c)
		actions = append(actions, c.arg)
	}
	for _, id := range ix.ids[name] {
		if flatNodeContains(file, decl, id) && !flatNodeContains(file, init, id) {
			continue // the declaration's own name
		}
		if receiverIsBareName(file, id) && receiverNameShadowed(file, id, name, body, decl) {
			continue
		}
		use := id
		if p, ok := file.FlatParent(id); ok {
			switch file.FlatType(p) {
			case "navigation_suffix":
				// `this.name`; another object's member of that name is not this filter.
				expr, ok := file.FlatParent(p)
				if !ok || strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(expr))) != "this" {
					continue
				}
				use = expr
			case "field_access":
				if file.FlatFirstChild(p) != id {
					if strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(p))) != "this" {
						continue
					}
					use = p
				}
			}
		}
		if receiverFilterIsAddActionReceiver(file, calls, use) || receiverFilterIsRegistrationArgument(file, use) {
			continue
		}
		if use != id {
			// `this.name`: an IntentFilter member that adds no action leaves the filter's actions as they were, as
			// it does for a bare name.
			if receiverFilterThisUseAddsActions(file, use) {
				return 0, nil, false, true
			}
			continue
		}
		if receiverFilterOtherUse(file, id) {
			return 0, nil, false, true
		}
	}
	return init, actions, true, false
}

// receiverFilterThisUseAddsActions reports whether the `this.name` expression use may add actions krit does not see:
// anything but a call or read of an IntentFilter member that adds none (`this.filter.countActions()`).
func receiverFilterThisUseAddsActions(file *scanner.File, use uint32) bool {
	next := file.FlatNextSib(use)
	switch file.FlatType(next) {
	case "navigation_suffix":
		if member, ok := file.FlatFindChild(next, "simple_identifier"); ok {
			return !intentFilterMembersWithoutActions[file.FlatNodeText(member)]
		}
	case ".":
		if member := file.FlatNextSib(next); member != 0 && file.FlatType(member) == "identifier" {
			return !intentFilterMembersWithoutActions[file.FlatNodeText(member)]
		}
	}
	return true
}

// receiverIsBareName reports whether the identifier id is a plain name use, not the member part of `a.name` or
// `this.name`.
func receiverIsBareName(file *scanner.File, id uint32) bool {
	p, ok := file.FlatParent(id)
	if !ok {
		return true
	}
	switch file.FlatType(p) {
	case "navigation_suffix":
		return false
	case "field_access":
		return file.FlatFirstChild(p) == id
	}
	return true
}

// receiverNameShadowed reports whether the bare name used at use does not refer to the private member (declared by
// member in the class body body) but to something nearer: a parameter, lambda parameter or loop variable of a
// callable inside the class, a local declared before the use in an enclosing block, or a member of a nested class
// that declares the name itself. Lint resolves each use to its own declaration.
func receiverNameShadowed(file *scanner.File, use uint32, name string, body, member uint32) bool {
	if binder := lintNameBinderAt(file, use, name); binder != 0 && flatNodeContains(file, body, binder) {
		return true
	}
	child := use
	for p, ok := file.FlatParent(use); ok && p != body; child, p = p, parentOrZero(file, p) {
		if p == 0 {
			return false
		}
		switch file.FlatType(p) {
		case "statements", "block":
			// The statement holding the use counts too: it may be the local's own declaration.
			for sib := file.FlatFirstChild(p); sib != 0; sib = file.FlatNextSib(sib) {
				if receiverDeclaresLocal(file, sib, name) {
					return true
				}
				if sib == child {
					break
				}
			}
		case "for_statement":
			// The loop variable's own declaration; the iterable after `in` still reads the member.
			if t := file.FlatType(child); (t == "variable_declaration" || t == "multi_variable_declaration") && lintForDeclares(file, p, name) {
				return true
			}
		case "enhanced_for_statement":
			// Java `for (T name : xs)`: the loop variable's own declaration.
			if file.FlatType(child) == "identifier" && file.FlatNodeText(child) == name && child != lintLastNamedChild(file, p) {
				return true
			}
		case "class_body":
			for m := file.FlatFirstChild(p); m != 0; m = file.FlatNextSib(m) {
				if m != member && receiverDeclaresMember(file, m, name) {
					return true
				}
			}
		}
	}
	return false
}

// receiverDeclaresLocal reports whether a statement declares a local variable called name.
func receiverDeclaresLocal(file *scanner.File, stmt uint32, name string) bool {
	switch file.FlatType(stmt) {
	case "property_declaration":
		if vd, ok := file.FlatFindChild(stmt, "variable_declaration"); ok {
			return lintDeclaredName(file, vd) == name
		}
		// `val (a, b) = pair`
		if multi, ok := file.FlatFindChild(stmt, "multi_variable_declaration"); ok {
			found := false
			file.FlatWalkNodes(multi, "variable_declaration", func(vd uint32) {
				found = found || lintDeclaredName(file, vd) == name
			})
			return found
		}
	case "local_variable_declaration":
		for d := file.FlatFirstChild(stmt); d != 0; d = file.FlatNextSib(d) {
			if file.FlatType(d) == "variable_declarator" {
				if id, ok := file.FlatFindChild(d, "identifier"); ok && file.FlatNodeText(id) == name {
					return true
				}
			}
		}
	}
	return false
}

// receiverDeclaresMember reports whether a class body member declares a property or field called name.
func receiverDeclaresMember(file *scanner.File, member uint32, name string) bool {
	switch file.FlatType(member) {
	case "property_declaration":
		vd, ok := file.FlatFindChild(member, "variable_declaration")
		return ok && lintDeclaredName(file, vd) == name
	case "field_declaration":
		for d := file.FlatFirstChild(member); d != 0; d = file.FlatNextSib(d) {
			if file.FlatType(d) == "variable_declarator" {
				if id, ok := file.FlatFindChild(d, "identifier"); ok && file.FlatNodeText(id) == name {
					return true
				}
			}
		}
	}
	return false
}

// receiverPrivateMember finds the member called name of the classes enclosing call, innermost first, and returns it
// with its class body and initializer when it is a private Kotlin `val` or a Java `private final` field with an
// initializer; 0 when the nearest member of that name is not, or there is none.
func receiverPrivateMember(file *scanner.File, call uint32, name string) (decl, body, init uint32) {
	for b, ok := file.FlatParent(call); ok; b, ok = file.FlatParent(b) {
		if file.FlatType(b) != "class_body" {
			continue
		}
		for m := file.FlatFirstChild(b); m != 0; m = file.FlatNextSib(m) {
			switch file.FlatType(m) {
			case "property_declaration":
				vd, ok := file.FlatFindChild(m, "variable_declaration")
				if !ok || lintDeclaredName(file, vd) != name {
					continue
				}
				kind, _ := file.FlatFindChild(m, "binding_pattern_kind")
				init := lintInitializerAfterEquals(file, m)
				if !file.FlatHasModifier(m, "private") || strings.TrimSpace(file.FlatNodeText(kind)) != "val" || init == 0 {
					return 0, 0, 0
				}
				return m, b, init
			case "field_declaration":
				for d := file.FlatFirstChild(m); d != 0; d = file.FlatNextSib(d) {
					if file.FlatType(d) != "variable_declarator" {
						continue
					}
					if id, ok := file.FlatFindChild(d, "identifier"); !ok || file.FlatNodeText(id) != name {
						continue
					}
					init := lintInitializerAfterEquals(file, d)
					if !file.FlatHasModifier(m, "private") || !file.FlatHasModifier(m, "final") || init == 0 {
						return 0, 0, 0
					}
					return d, b, init
				}
			}
		}
	}
	return 0, 0, 0
}

// receiverFilterIsAddActionReceiver reports whether use is the receiver of one of the addAction calls.
func receiverFilterIsAddActionReceiver(file *scanner.File, calls []filterAddAction, use uint32) bool {
	start, end := file.FlatStartByte(use), file.FlatEndByte(use)
	for _, c := range calls {
		if c.pos == start && c.receiverEnd == end {
			return true
		}
	}
	return false
}

// receiverFilterIsRegistrationArgument reports whether use is an argument of a registerReceiver call.
func receiverFilterIsRegistrationArgument(file *scanner.File, use uint32) bool {
	p, ok := file.FlatParent(use)
	if !ok {
		return false
	}
	switch file.FlatType(p) {
	case "value_argument":
		if p, ok = file.FlatParent(p); !ok || file.FlatType(p) != "value_arguments" {
			return false
		}
		if p, ok = file.FlatParent(p); !ok || file.FlatType(p) != "call_suffix" {
			return false
		}
		p, ok = file.FlatParent(p)
	case "argument_list":
		p, ok = file.FlatParent(p)
	default:
		return false
	}
	if !ok {
		return false
	}
	call, ok := lintCallAt(file, p)
	return ok && call.Name == "registerReceiver"
}

// receiverFilterCallable is the function, constructor, initializer block or accessor whose body runs the
// registration at idx, or 0 when a class body or the file comes first, as in a property initializer.
func receiverFilterCallable(file *scanner.File, idx uint32) uint32 {
	for cur, ok := file.FlatParent(idx); ok; cur, ok = file.FlatParent(cur) {
		switch file.FlatType(cur) {
		case "function_declaration", "method_declaration", "constructor_declaration", "compact_constructor_declaration",
			"secondary_constructor", "anonymous_initializer", "static_initializer", "getter", "setter":
			return cur
		case "block":
			// A Java instance initializer is a block directly in the class body.
			if p, ok := file.FlatParent(cur); ok && (file.FlatType(p) == "class_body" || file.FlatType(p) == "enum_body_declarations") {
				return cur
			}
		case "class_body", "enum_class_body", "enum_body", "interface_body", "source_file", "program":
			return 0
		}
	}
	return 0
}

// receiverFilterLocal finds the last declaration of a local called name in callable before the registration at call
// whose scope encloses the call. A same-name local in an `if` block, a lambda or an anonymous class that does not hold
// the call does not hide the property, field, parameter or outer local the call reads. found reports such a
// declaration; init is 0 when it has no initializer or is a var that is reassigned.
func receiverFilterLocal(file *scanner.File, callable, call uint32, name string) (decl, init uint32, found bool) {
	stop := file.FlatStartByte(call)
	// A Kotlin local's scope is its statements container; a Java local's is the block around its declaration, and
	// for one declared in a switch case group the whole switch block, which later groups fall through into (#1835).
	encloses := func(n uint32) bool {
		scope, ok := file.FlatParent(n)
		if ok && file.FlatType(scope) == "local_variable_declaration" {
			scope, ok = file.FlatParent(scope)
		}
		if ok && file.FlatType(scope) == "switch_block_statement_group" {
			scope, ok = file.FlatParent(scope)
		}
		return ok && file.FlatStartByte(scope) <= stop && file.FlatEndByte(scope) >= file.FlatEndByte(call)
	}
	for _, n := range receiverFilterCallableIndex(file, callable).locals[name] {
		if file.FlatStartByte(n) >= stop {
			break
		}
		if !encloses(n) {
			continue
		}
		decl, init, found = n, lintInitializerAfterEquals(file, n), true
		if file.FlatType(n) == "property_declaration" {
			if kind, _ := file.FlatFindChild(n, "binding_pattern_kind"); strings.TrimSpace(file.FlatNodeText(kind)) == "var" {
				init = 0
			}
		}
	}
	if found && init != 0 && lintNameReassigned(file, callable, name) {
		init = 0
	}
	return decl, init, found
}

// intentFilterMembersWithoutActions are IntentFilter members that neither add an action nor hand the filter on.
var intentFilterMembersWithoutActions = map[string]bool{
	"addCategory": true, "addDataScheme": true, "addDataSchemeSpecificPart": true, "addDataAuthority": true,
	"addDataPath": true, "addDataType": true, "setPriority": true, "priority": true, "getPriority": true,
	"hasAction": true, "hasCategory": true, "countActions": true, "countCategories": true, "getAction": true,
}

// receiverFilterOtherUse reports whether the identifier id, spelled like a local filter, is a use of it that may add
// actions krit does not see: anything but another object's member, a named-argument label, a method name, or a call
// of an IntentFilter member that adds no action.
func receiverFilterOtherUse(file *scanner.File, id uint32) bool {
	parent, ok := file.FlatParent(id)
	if !ok {
		return true
	}
	next := file.FlatNextSib(id)
	switch file.FlatType(parent) {
	case "navigation_suffix":
		return false
	case "value_argument":
		if file.FlatType(next) == "=" {
			return false
		}
	case "field_access":
		if file.FlatFirstChild(parent) != id {
			return false
		}
		if field := file.FlatNamedChild(parent, 1); field != 0 {
			return !intentFilterMembersWithoutActions[file.FlatNodeText(field)]
		}
	case "method_invocation":
		if t := file.FlatType(next); t == "argument_list" || t == "type_arguments" {
			return false
		}
		if file.FlatType(next) == "." {
			if member := file.FlatNextSib(next); member != 0 && file.FlatType(member) == "identifier" {
				return !intentFilterMembersWithoutActions[file.FlatNodeText(member)]
			}
		}
	}
	if file.FlatType(next) == "navigation_suffix" {
		if member, ok := file.FlatFindChild(next, "simple_identifier"); ok {
			return !intentFilterMembersWithoutActions[file.FlatNodeText(member)]
		}
	}
	return true
}

// unwrapFilterConstruction finds the IntentFilter construction behind an expression, looking through Kotlin scope
// functions; blockScope is the lambda whose addAction calls belong to the filter.
func unwrapFilterConstruction(file *scanner.File, expr uint32) (construction, blockScope uint32) {
	call, ok := lintCallAt(file, expr)
	if !ok {
		return 0, 0
	}
	if isIntentFilterConstruction(file, call) {
		return expr, 0
	}
	switch call.Name {
	case "apply", "also", "let", "run":
		if call.ReceiverNode != 0 {
			if inner, ok := lintCallAt(file, call.ReceiverNode); ok && isIntentFilterConstruction(file, inner) {
				return call.ReceiverNode, expr
			}
		}
	case "create":
		if lintTypeRefMatches(file, call.ReceiverText, "android.content.IntentFilter") {
			return expr, 0
		}
	}
	return 0, 0
}

func isIntentFilterConstruction(file *scanner.File, call lintCall) bool {
	return lintTypeRefMatches(file, call.TypeText, "android.content.IntentFilter") && call.Name == "IntentFilter"
}

// lintVariableInitializer returns the initializer of the variable called name visible from scope, even when it is reassigned
// later by addAction-style calls.
func lintVariableInitializer(file *scanner.File, scope uint32, name string) uint32 {
	return lintConstantInitializer(file, scope, name)
}

// receiverActionValue resolves an action argument: a string constant or a framework constant such as Intent.ACTION_VIEW.
func receiverActionValue(file *scanner.File, arg uint32) (string, bool) {
	if v, ok := lintEvalString(file, arg); ok && v != "" {
		return v, true
	}
	text := strings.TrimSpace(file.FlatNodeText(arg))
	parts := strings.Split(text, ".")
	if len(parts) >= 2 {
		if v, ok := lintFrameworkActionConstants[parts[len(parts)-2]+"."+parts[len(parts)-1]]; ok {
			return v, true
		}
	}
	return "", false
}
