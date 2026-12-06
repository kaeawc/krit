package rules

// OnClick rule — flags android:onClick handlers in layout XML that have no
// matching `fun name(view: View)` method on the Activity that inflates the
// layout. The handler resolves against the view's Activity context, so
// layouts inflated by fragments, adapters or custom views are not checked. The handler is resolved by reflection at runtime, so
// a missing or wrong-signature method compiles cleanly but throws
// NoSuchMethodException when the user taps the view.
//
// Cross-references the resource index (layout XML attributes) with the
// project's parsed Kotlin files. A class is considered to inflate a layout
// if it calls `setContentView(R.layout.X)` or `inflate(R.layout.X, ...)`.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

type onClickHandlerSite struct {
	method     string
	layoutName string
	layoutPath string
	line       int
	viewType   string
}

type onClickClassSummary struct {
	file     *scanner.File
	classIdx uint32
	name     string
	layouts  map[string]struct{}
	methods  map[string]onClickMethodInfo
	// inheritsHandlers is true when an app-defined superclass could declare handlers this file cannot see.
	inheritsHandlers bool
}

var frameworkActivityBases = map[string]bool{
	"Activity": true, "AppCompatActivity": true, "FragmentActivity": true, "ComponentActivity": true,
}

// onClickSuperclassName returns the simple name of the supertype with a constructor call, or "".
func onClickSuperclassName(file *scanner.File, classIdx uint32) string {
	for child := file.FlatFirstChild(classIdx); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "delegation_specifier" {
			continue
		}
		ctor, ok := file.FlatFindChild(child, "constructor_invocation")
		if !ok {
			continue
		}
		userType, _ := file.FlatFindChild(ctor, "user_type")
		if userType == 0 {
			continue
		}
		if ident := flatLastChildOfType(file, userType, "type_identifier"); ident != 0 {
			return file.FlatNodeText(ident)
		}
	}
	return ""
}

type onClickMethodInfo struct {
	idx          uint32
	isPrivate    bool
	paramCount   int
	hasViewParam bool
}

// ResourceSourceReader is implemented by a resource rule that reads the parsed
// sources (NeedsParsedFiles) to say whether its verdict for one res
// directory's merged index can depend on them at all. Resource caches key on
// the sources only for a directory some active rule reads them for; a rule
// that reads sources without implementing it is taken to always read them.
type ResourceSourceReader interface {
	ReadsSourcesFor(idx *android.ResourceIndex) bool
}

// ReadsSourcesFor reports whether a layout in idx names an android:onClick
// handler: without one, check reports nothing whatever the sources hold.
func (r *OnClickRule) ReadsSourcesFor(idx *android.ResourceIndex) bool {
	return idx != nil && len(collectOnClickHandlerSites(idx)) > 0
}

func (r *OnClickRule) check(ctx *api.Context) {
	if ctx.ResourceIndex == nil || len(ctx.ParsedFiles) == 0 {
		return
	}
	handlersByLayout := collectOnClickHandlerSites(ctx.ResourceIndex)
	if len(handlersByLayout) == 0 {
		return
	}
	// R.layout.X in an Activity names its own module's layout X when there
	// is one, so a layout is checked against the Activities of the module
	// that owns this res directory, not every same-named layout's.
	module := ""
	if ctx.File != nil {
		module = onClickModuleDir(ctx, ctx.File.Path)
	}
	for _, file := range ctx.ParsedFiles {
		if file == nil || file.FlatTree == nil {
			continue
		}
		if module != "" && !onClickSameModule(ctx, file.Path, module) {
			continue
		}
		for idx := range file.FlatTree.Types {
			classIdx := uint32(idx)
			if file.FlatType(classIdx) != "class_declaration" {
				continue
			}
			superclass := onClickSuperclassName(file, classIdx)
			if !strings.HasSuffix(superclass, "Activity") {
				continue
			}
			summary := summarizeOnClickClass(file, classIdx)
			if summary == nil || len(summary.layouts) == 0 {
				continue
			}
			// A handler may be declared on an app-defined base activity.
			summary.inheritsHandlers = !frameworkActivityBases[superclass]
			emitOnClickFindings(ctx, r.BaseRule, summary, handlersByLayout)
		}
	}
}

// onClickModuleDir returns the module directory of a res directory,
// `<module>/src/<set>/res` or `<module>/res`, or "" for a path that is not one. A src/ above the project root
// does not count.
func onClickModuleDir(ctx *api.Context, resDir string) string {
	if resDir == "" || filepath.Base(resDir) != "res" {
		return ""
	}
	set := filepath.Dir(resDir)
	if projectFolderName(ctx, filepath.Dir(set)) == "src" {
		return filepath.Dir(filepath.Dir(set))
	}
	return set
}

// onClickSameModule reports whether the source file belongs to module. A
// file under `<dir>/src/<set>/kotlin|java/` belongs to <dir>, which keeps a
// nested module's Activities out of its parent's; a file in no such tree
// falls back to lying under module.
func onClickSameModule(ctx *api.Context, path, module string) bool {
	if owner := onClickSourceModuleDir(ctx, path); owner != "" {
		return owner == module
	}
	return strings.HasPrefix(path, module+string(filepath.Separator))
}

// onClickSourceModuleDir returns <dir> for the last `<dir>/src/<set>/kotlin`
// or `.../java` inside the project root, or "".
func onClickSourceModuleDir(ctx *api.Context, path string) string {
	prefix, segs := projectSegments(ctx, path)
	for i := len(segs) - 3; i > 0; i-- {
		if segs[i] == "src" && (segs[i+2] == "kotlin" || segs[i+2] == "java") {
			return joinProjectSegments(prefix, segs[:i])
		}
	}
	return ""
}

func collectOnClickHandlerSites(idx *android.ResourceIndex) map[string][]onClickHandlerSite {
	out := make(map[string][]onClickHandlerSite)
	add := func(layout *android.Layout) {
		if layout == nil {
			return
		}
		walkViews(layout.RootView, func(v *android.View) {
			handler := v.Attributes["android:onClick"]
			if handler == "" || !isValidKotlinIdentifier(handler) {
				return
			}
			out[layout.Name] = append(out[layout.Name], onClickHandlerSite{
				method:     handler,
				layoutName: layout.Name,
				layoutPath: layout.FilePath,
				line:       v.Line,
				viewType:   v.Type,
			})
		})
	}
	for _, layout := range idx.AllLayouts() {
		add(layout)
	}
	return out
}

func summarizeOnClickClass(file *scanner.File, classIdx uint32) *onClickClassSummary {
	body, _ := file.FlatFindChild(classIdx, "class_body")
	if body == 0 {
		return nil
	}
	summary := &onClickClassSummary{
		file:     file,
		classIdx: classIdx,
		name:     extractIdentifierFlat(file, classIdx),
		layouts:  make(map[string]struct{}),
		methods:  make(map[string]onClickMethodInfo),
	}
	collectClassMethods(file, body, summary.methods)
	collectClassInflatedLayouts(file, classIdx, summary.layouts)
	return summary
}

func collectClassMethods(file *scanner.File, body uint32, out map[string]onClickMethodInfo) {
	for child := file.FlatFirstChild(body); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "function_declaration" {
			continue
		}
		nameIdx, _ := file.FlatFindChild(child, "simple_identifier")
		if nameIdx == 0 {
			continue
		}
		name := file.FlatNodeText(nameIdx)
		if name == "" {
			continue
		}
		paramCount, hasView := analyzeFunctionViewSignature(file, child)
		out[name] = onClickMethodInfo{
			idx:          child,
			isPrivate:    file.FlatHasModifier(child, "private") || file.FlatHasModifier(child, "protected"),
			paramCount:   paramCount,
			hasViewParam: hasView,
		}
	}
}

func analyzeFunctionViewSignature(file *scanner.File, funcDecl uint32) (paramCount int, hasViewParam bool) {
	params, _ := file.FlatFindChild(funcDecl, "function_value_parameters")
	if params == 0 {
		return 0, false
	}
	for child := file.FlatFirstChild(params); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "parameter" {
			continue
		}
		paramCount++
		if paramCount == 1 && parameterTypeNameIsView(file, child) {
			hasViewParam = true
		}
	}
	return paramCount, hasViewParam
}

func parameterTypeNameIsView(file *scanner.File, parameter uint32) bool {
	userType, _ := file.FlatFindChild(parameter, "user_type")
	if userType == 0 {
		return false
	}
	ident := flatLastChildOfType(file, userType, "type_identifier")
	if ident == 0 {
		return false
	}
	return file.FlatNodeText(ident) == "View"
}

// collectClassInflatedLayouts walks the class subtree once, capturing the
// layout names referenced by setContentView(R.layout.X) and inflate(R.layout.X, ...).
func collectClassInflatedLayouts(file *scanner.File, classIdx uint32, out map[string]struct{}) {
	t := file.FlatTree
	end := t.EndBytes[classIdx]
	for cursor := classIdx + 1; int(cursor) < len(t.Types); cursor++ {
		if t.StartBytes[cursor] >= end {
			break
		}
		if file.FlatType(cursor) != "call_expression" {
			continue
		}
		name := flatCallExpressionName(file, cursor)
		if name != "setContentView" && name != "inflate" {
			continue
		}
		if layout, ok := layoutInflationLayoutName(file, cursor); ok {
			out[layout] = struct{}{}
		}
	}
}

func emitOnClickFindings(ctx *api.Context, rule BaseRule, summary *onClickClassSummary, handlersByLayout map[string][]onClickHandlerSite) {
	for layoutName := range summary.layouts {
		for _, site := range handlersByLayout[layoutName] {
			method, ok := summary.methods[site.method]
			if !ok {
				if summary.inheritsHandlers {
					continue
				}
				ctx.Emit(baseFinding(site.layoutPath, site.line, rule,
					fmt.Sprintf("`android:onClick=\"%s\"` on `%s` has no matching method on `%s`. Declare `fun %s(view: View)` or remove the attribute.",
						site.method, site.viewType, classDisplayName(summary), site.method)))
				continue
			}
			if method.isPrivate || method.paramCount != 1 || !method.hasViewParam {
				ctx.Emit(baseFinding(site.layoutPath, site.line, rule,
					fmt.Sprintf("`android:onClick=\"%s\"` on `%s` requires a public method `fun %s(view: View)` on `%s`. The current signature does not match and will throw NoSuchMethodException at runtime.",
						site.method, site.viewType, site.method, classDisplayName(summary))))
			}
		}
	}
}

func classDisplayName(summary *onClickClassSummary) string {
	if summary == nil || summary.name == "" {
		return "<class>"
	}
	return summary.name
}
