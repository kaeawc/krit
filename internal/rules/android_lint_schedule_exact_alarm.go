package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/manifest"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// ScheduleExactAlarmRule mirrors Lint's ScheduleExactAlarm (AlarmDetector): an app that targets API 31 or later
// and holds SCHEDULE_EXACT_ALARM, but not USE_EXACT_ALARM, schedules an exact alarm without calling
// canScheduleExactAlarms anywhere and without handling the SecurityException.
//
// It runs in the manifest-source scope, once per scan with every manifest and source file. krit reports only what it
// can prove from source: the receiver must be an android.app.AlarmManager, the call must sit in the module of an
// application manifest that declares the permission, and any canScheduleExactAlarms reference in the scan silences
// every call, as Lint's global check does.
type ScheduleExactAlarmRule struct {
	AndroidRule
}

// Confidence is high: the receiver type, the manifest permissions and the target SDK are all read from source.
func (r *ScheduleExactAlarmRule) Confidence() float64 { return api.ConfidenceHigh }

const (
	permScheduleExactAlarm       = "android.permission.SCHEDULE_EXACT_ALARM"
	scheduleExactAlarmMinTarget  = 31
	scheduleExactAlarmClass      = "android.app.AlarmManager"
	scheduleExactAlarmCheckName  = "canScheduleExactAlarms"
	scheduleExactAlarmSecurityEx = "SecurityException"
	scheduleExactAlarmMessage    = "When scheduling exact alarms, apps should explicitly call " +
		"`AlarmManager#canScheduleExactAlarms` or handle `SecurityException`s"
)

// scheduleExactAlarmMethods are the public AlarmManager methods the platform annotates with
// @RequiresPermission(SCHEDULE_EXACT_ALARM), with the argument counts of their public overloads.
var scheduleExactAlarmMethods = map[string][]int{
	"setExact":                  {3, 5},
	"setExactAndAllowWhileIdle": {3},
	"setAlarmClock":             {2},
}

// scheduleExactAlarmResolvedExceptions are the implicitly visible java.lang exceptions Lint always resolves. A catch or
// throws of one of them does not handle a SecurityException, since the detector does not accept a superclass. Any
// other type that is not SecurityException might fail to resolve in Lint, which then treats it as handled, so krit
// does too.
var scheduleExactAlarmResolvedExceptions = map[string]bool{
	"Exception": true, "Throwable": true, "RuntimeException": true, "Error": true, "IllegalStateException": true,
	"IllegalArgumentException": true, "NullPointerException": true, "UnsupportedOperationException": true,
	"IndexOutOfBoundsException": true, "ClassCastException": true, "ArithmeticException": true,
	"NumberFormatException": true, "InterruptedException": true,
}

func (r *ScheduleExactAlarmRule) check(ctx *api.Context) {
	roots := map[string]string{}
	modules := scheduleExactAlarmModules(ctx, roots)
	if len(modules) == 0 {
		return
	}
	if scheduleExactAlarmChecksPermission(ctx) {
		return
	}
	for _, file := range workProjectFiles(ctx) {
		if !modules[workModuleRoot(file.Path, roots)] || !scheduleExactAlarmMentionsMethod(file) {
			continue
		}
		for _, kind := range []string{"call_expression", "method_invocation"} {
			file.FlatWalkNodes(0, kind, func(idx uint32) {
				if scheduleExactAlarmCallReported(file, idx) {
					ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1, scheduleExactAlarmMessage))
				}
			})
		}
	}
}

// scheduleExactAlarmModules returns the module roots whose application manifest targets API 31 or later and declares
// SCHEDULE_EXACT_ALARM. It returns none when any manifest of the scan declares USE_EXACT_ALARM: that permission can
// reach an app's merged manifest from a library krit cannot tie to it, and Lint reports nothing once it is there. A
// module where any manifest removes SCHEDULE_EXACT_ALARM with tools:node="remove" is left out as well.
func scheduleExactAlarmModules(ctx *api.Context, roots map[string]string) map[string]bool {
	declared := map[string]bool{}
	removed := map[string]bool{}
	for _, m := range ctx.Manifests {
		if m == nil || m.Root == nil {
			continue
		}
		root := workModuleRoot(m.Path, roots)
		for _, p := range m.Root.ChildrenByTag("uses-permission") {
			name := p.AttrValue("android:name")
			remove := p.AttrValue("tools:node") == "remove"
			switch {
			case name == permUseExactAlarm && !remove:
				return nil
			case name == permScheduleExactAlarm && remove:
				removed[root] = true
			case name == permScheduleExactAlarm && scheduleExactAlarmTargets(ctx, m):
				declared[root] = true
			}
		}
	}
	for root := range removed {
		delete(declared, root)
	}
	return declared
}

// scheduleExactAlarmTargets reports whether the manifest belongs to an application proven to target API 31 or later.
func scheduleExactAlarmTargets(ctx *api.Context, m *manifest.Manifest) bool {
	return lintAppTargetSdk(ctx, m) >= scheduleExactAlarmMinTarget
}

// scheduleExactAlarmChecksPermission reports whether any Kotlin or Java file of the scan, test sources included,
// references a member named canScheduleExactAlarms. Lint counts a call to any method of that name
// (AlarmManagerCompat's and project helpers included) and then reports nothing; krit also counts references it cannot
// prove are calls, so it never reports what Lint would not.
func scheduleExactAlarmChecksPermission(ctx *api.Context) bool {
	for _, file := range ctx.ParsedFiles {
		if file == nil || file.FlatTree == nil || (file.Language != scanner.LangKotlin && file.Language != scanner.LangJava) {
			continue
		}
		if !strings.Contains(string(file.Content), scheduleExactAlarmCheckName) {
			continue
		}
		found := false
		for _, kind := range []string{"simple_identifier", "identifier"} {
			file.FlatWalkNodes(0, kind, func(idx uint32) {
				if !found && file.FlatNodeText(idx) == scheduleExactAlarmCheckName {
					found = true
				}
			})
		}
		if found {
			return true
		}
	}
	return false
}

func scheduleExactAlarmMentionsMethod(file *scanner.File) bool {
	content := string(file.Content)
	return strings.Contains(content, "setExact") || strings.Contains(content, "setAlarmClock")
}

// scheduleExactAlarmCallReported reports whether the node is a call of an exact-alarm method on a proven AlarmManager
// that no enclosing try or throws clause handles.
func scheduleExactAlarmCallReported(file *scanner.File, idx uint32) bool {
	call, ok := lintCallAt(file, idx)
	if !ok || call.ReceiverNode == 0 {
		return false
	}
	counts, ok := scheduleExactAlarmMethods[call.Name]
	if !ok || !scheduleExactAlarmArgCount(len(call.Args), counts) {
		return false
	}
	if !scheduleExactAlarmIsAlarmManager(file, call.ReceiverNode, idx, 0) {
		return false
	}
	return !scheduleExactAlarmHandled(file, idx)
}

func scheduleExactAlarmArgCount(n int, counts []int) bool {
	for _, c := range counts {
		if n == c {
			return true
		}
	}
	return false
}

// scheduleExactAlarmIsAlarmManager reports whether the expression is proven to be an android.app.AlarmManager: a name
// declared with that type or initialized with such an expression, a cast to it, or a getSystemService call that names
// the class.
func scheduleExactAlarmIsAlarmManager(file *scanner.File, expr, scope uint32, depth int) bool {
	if expr == 0 || depth > 4 {
		return false
	}
	switch file.FlatType(expr) {
	case "parenthesized_expression":
		return scheduleExactAlarmIsAlarmManager(file, flatUnwrapParenExpr(file, expr), scope, depth+1)
	case "simple_identifier", "identifier":
		name := file.FlatNodeText(expr)
		if typ := lintDeclaredTypeText(file, scope, name); typ != "" {
			return scheduleExactAlarmTypeMatches(file, typ)
		}
		if init := lintInitializerOf(file, scope, name, false); init != 0 {
			return scheduleExactAlarmIsAlarmManager(file, init, init, depth+1)
		}
	case "as_expression", "cast_expression":
		return scheduleExactAlarmCastMatches(file, expr)
	case "call_expression", "method_invocation":
		return scheduleExactAlarmSystemService(file, expr)
	}
	return false
}

func scheduleExactAlarmTypeMatches(file *scanner.File, typ string) bool {
	typ = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(typ), "?"))
	return lintTypeRefMatches(file, typ, scheduleExactAlarmClass)
}

// scheduleExactAlarmCastMatches reports whether a Kotlin `x as AlarmManager` (or `as? AlarmManager`) or a Java
// `(AlarmManager) x` names the class.
func scheduleExactAlarmCastMatches(file *scanner.File, expr uint32) bool {
	for child := file.FlatFirstChild(expr); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "user_type", "nullable_type", "type_identifier", "scoped_type_identifier":
			return scheduleExactAlarmTypeMatches(file, file.FlatNodeText(child))
		}
	}
	return false
}

// scheduleExactAlarmSystemService reports whether the call is getSystemService(AlarmManager::class.java),
// getSystemService(AlarmManager.class), getSystemService<AlarmManager>() or
// ContextCompat.getSystemService(context, AlarmManager::class.java), whose generic return is the named class.
func scheduleExactAlarmSystemService(file *scanner.File, expr uint32) bool {
	call, ok := lintCallAt(file, expr)
	if !ok || call.Name != "getSystemService" {
		return false
	}
	for _, arg := range call.Args {
		text := strings.Join(strings.Fields(file.FlatNodeText(arg)), "")
		for _, suffix := range []string{"::class.java", ".class"} {
			if cls, ok := strings.CutSuffix(text, suffix); ok && scheduleExactAlarmTypeMatches(file, cls) {
				return true
			}
		}
	}
	if len(call.Args) == 0 {
		var found bool
		file.FlatWalkNodes(expr, "type_arguments", func(args uint32) {
			if !found && flatNodeContains(file, expr, args) {
				text := strings.TrimSuffix(strings.TrimPrefix(file.FlatNodeText(args), "<"), ">")
				found = scheduleExactAlarmTypeMatches(file, text)
			}
		})
		return found
	}
	return false
}

// scheduleExactAlarmHandled mirrors PermissionDetector.handlesException with allowSuperClass off: an enclosing try,
// at any depth, catches SecurityException, or an enclosing function declares that it throws one (Java throws or
// Kotlin @Throws).
func scheduleExactAlarmHandled(file *scanner.File, idx uint32) bool {
	for cur, ok := file.FlatParent(idx); ok; cur, ok = file.FlatParent(cur) {
		switch file.FlatType(cur) {
		case "try_expression", "try_statement", "try_with_resources_statement":
			if scheduleExactAlarmTryCatches(file, cur) {
				return true
			}
		case "function_declaration", "method_declaration", "constructor_declaration", "secondary_constructor":
			if scheduleExactAlarmThrows(file, cur) {
				return true
			}
		}
	}
	return false
}

func scheduleExactAlarmTryCatches(file *scanner.File, try uint32) bool {
	for child := file.FlatFirstChild(try); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "catch_block":
			for t := file.FlatFirstChild(child); t != 0; t = file.FlatNextSib(t) {
				if file.FlatType(t) == "user_type" && scheduleExactAlarmExceptionHandles(file, file.FlatNodeText(t)) {
					return true
				}
			}
		case "catch_clause":
			handled := false
			file.FlatWalkNodes(child, "catch_type", func(ct uint32) {
				for t := file.FlatFirstChild(ct); t != 0; t = file.FlatNextSib(t) {
					switch file.FlatType(t) {
					case "type_identifier", "scoped_type_identifier":
						if scheduleExactAlarmExceptionHandles(file, file.FlatNodeText(t)) {
							handled = true
						}
					}
				}
			})
			if handled {
				return true
			}
		}
	}
	return false
}

// scheduleExactAlarmThrows reports whether a Java throws clause or a Kotlin @Throws annotation on the declaration
// names a type that handles the SecurityException.
func scheduleExactAlarmThrows(file *scanner.File, decl uint32) bool {
	for child := file.FlatFirstChild(decl); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "throws":
			for t := file.FlatFirstChild(child); t != 0; t = file.FlatNextSib(t) {
				switch file.FlatType(t) {
				case "type_identifier", "scoped_type_identifier":
					if scheduleExactAlarmExceptionHandles(file, file.FlatNodeText(t)) {
						return true
					}
				}
			}
		case "modifiers":
			for ann := file.FlatFirstChild(child); ann != 0; ann = file.FlatNextSib(ann) {
				if file.FlatType(ann) == "annotation" && scheduleExactAlarmThrowsAnnotation(file, ann) {
					return true
				}
			}
		}
	}
	return false
}

func scheduleExactAlarmThrowsAnnotation(file *scanner.File, ann uint32) bool {
	inv, ok := file.FlatFindChild(ann, "constructor_invocation")
	if !ok {
		return false
	}
	typ, ok := file.FlatFindChild(inv, "user_type")
	if !ok {
		return false
	}
	switch strings.Join(strings.Fields(file.FlatNodeText(typ)), "") {
	case "Throws", "kotlin.jvm.Throws", "kotlin.Throws":
	default:
		return false
	}
	handled := false
	file.FlatWalkNodes(inv, "value_argument", func(arg uint32) {
		text := strings.Join(strings.Fields(file.FlatNodeText(arg)), "")
		if cls, ok := strings.CutSuffix(text, "::class"); ok && scheduleExactAlarmExceptionHandles(file, cls) {
			handled = true
		}
	})
	return handled
}

// scheduleExactAlarmExceptionHandles reports whether Lint would count a caught or thrown type as handling the
// SecurityException: it is SecurityException itself, or a type Lint may fail to resolve. The implicitly visible
// java.lang exceptions always resolve to something else, unless the file imports or declares its own class of that
// name.
func scheduleExactAlarmExceptionHandles(file *scanner.File, text string) bool {
	text = strings.Join(strings.Fields(text), "")
	simple := text
	if strings.HasPrefix(text, "java.lang.") {
		simple = strings.TrimPrefix(text, "java.lang.")
	} else if strings.HasPrefix(text, "kotlin.") {
		simple = strings.TrimPrefix(text, "kotlin.")
	} else if strings.Contains(text, ".") {
		return true
	}
	if simple == scheduleExactAlarmSecurityEx {
		return true
	}
	if !scheduleExactAlarmResolvedExceptions[simple] {
		return true
	}
	if simple == text {
		if _, imported := lintImportsOf(file).bySimple[simple]; imported || lintSameFileClass(file, simple) != 0 {
			return true
		}
	}
	return false
}
