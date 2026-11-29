package rules

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules/api"
)

// Port of Android Lint 32.4.1's ViewBindingTypeDetector (ViewBindingType): misuse of the View Binding
// tools:viewBindingType attribute in layouts.

// ViewBindingTypeRule mirrors Lint's ViewBindingType.
type ViewBindingTypeRule struct {
	LayoutResourceBase
	AndroidRule
}

// Confidence reports a high base confidence: the layouts are read as Lint reads them, and a class is judged only when
// the SDK's view hierarchy knows it.
func (r *ViewBindingTypeRule) Confidence() float64 { return api.ConfidenceHigh }

const (
	toolsURI            = "http://schemas.android.com/tools"
	viewBindingTypeAttr = "viewBindingType"
	androidViewFQN      = "android.view.View"
)

func (r *ViewBindingTypeRule) check(ctx *api.Context) {
	layouts := ctx.ResourceIndex.AllLayouts()
	// The index has parsed every layout; only the ones using the attribute are read again, for exact positions.
	var paths []string
	for _, l := range layouts {
		if l.RootView != nil && viewTreeUsesBindingType(l.RootView, nil) {
			paths = append(paths, l.FilePath)
		}
	}
	if len(paths) == 0 {
		return
	}
	variants := newViewBindingVariants(layouts)
	sort.Strings(paths)
	for _, path := range paths {
		doc := resXMLDocAt(path)
		if doc == nil {
			continue
		}
		dataBinding := doc.root.Tag == "layout"
		var visit func(n *android.XMLNode, ns resPrefixes)
		visit = func(n *android.XMLNode, ns resPrefixes) {
			ns = ns.with(n)
			if attr, ok := ns.attrNS(n, toolsURI, viewBindingTypeAttr); ok {
				if msg, onElement := viewBindingTypeProblem(doc, n, ns, attr, dataBinding, variants); msg != "" {
					at := int(attr.StartByte)
					if onElement {
						at = int(n.StartByte)
					}
					ctx.Emit(doc.finding(at, msg))
				}
			}
			for _, c := range n.Children {
				visit(c, ns)
			}
		}
		visit(doc.root, nil)
	}
}

// resXMLDocAt reads and parses one resource XML file, or returns nil.
func resXMLDocAt(path string) *resXMLDoc {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	root, err := android.ParseXMLAST(context.Background(), data)
	if err != nil || root == nil {
		return nil
	}
	return &resXMLDoc{path: path, data: data, root: root, lineStarts: resLineStarts(data)}
}

// viewTreeUsesBindingType reports a view in the tree with a tools:viewBindingType attribute. prefixes maps each
// namespace prefix declared above the view to its URI.
func viewTreeUsesBindingType(v *android.View, prefixes map[string]string) bool {
	prefixes = viewNamespaces(v, prefixes)
	if _, ok := viewToolsBindingType(v, prefixes); ok {
		return true
	}
	for _, c := range v.Children {
		if viewTreeUsesBindingType(c, prefixes) {
			return true
		}
	}
	return false
}

// viewNamespaces adds the view's xmlns declarations to the prefix → URI map.
func viewNamespaces(v *android.View, prefixes map[string]string) map[string]string {
	var out map[string]string
	for name, value := range v.Attributes {
		if !strings.HasPrefix(name, "xmlns:") {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(prefixes)+1)
			for k, x := range prefixes {
				out[k] = x
			}
		}
		out[strings.TrimPrefix(name, "xmlns:")] = value
	}
	if out == nil {
		return prefixes
	}
	return out
}

// viewToolsBindingType returns the view's tools:viewBindingType value.
func viewToolsBindingType(v *android.View, prefixes map[string]string) (string, bool) {
	for name, value := range v.Attributes {
		if prefix, local, ok := strings.Cut(name, ":"); ok && local == viewBindingTypeAttr && prefixes[prefix] == toolsURI {
			return value, true
		}
	}
	return "", false
}

// viewBindingTypeProblem returns the message Lint reports for the attribute, or "", and whether Lint reports it at the
// element rather than the attribute. A class krit's SDK view table does not know (a library or project view) is not
// judged.
func viewBindingTypeProblem(doc *resXMLDoc, n *android.XMLNode, ns resPrefixes, attr android.XMLAttribute, dataBinding bool,
	variants *viewBindingVariants) (string, bool) {
	switch {
	case dataBinding:
		return "`tools:viewBindingType` is not applicable in data binding layouts.", false
	case n.Tag == "include":
		return "`tools:viewBindingType` is not applicable on `<include>` tags.", false
	}
	typeTag := attr.Value
	notView := "`tools:viewBindingType` (`" + typeTag + "`) must refer to a class that inherits from `android.view.View`"
	typeClass, typeKnown := viewClassForTag(typeTag)
	switch {
	case !typeKnown && viewClassUnknownIsNotView(typeTag):
		return notView, false
	case !typeKnown:
		return "", false
	case !viewClassExtends(typeClass, androidViewFQN):
		return notView, false
	}
	id, ok := ns.attrNS(n, resAndroidURI, "id")
	if !ok {
		return "`tools:viewBindingType` should be defined on a tag that also defines an `android:id`. Otherwise, its value won't have any effect.", false
	}
	tagView := viewTagOrClass(n)
	if tagClass, known := viewClassForTag(tagView); known && !viewClassExtends(tagClass, typeClass) {
		return "`tools:viewBindingType` (`" + typeTag + "`) is not compatible (i.e. a match or superclass) with its tag (`" + tagView + "`).", false
	}
	return variants.inconsistency(doc, id), true
}

// viewClassForTag resolves a layout tag or class name as Lint's findViewForTag does: a simple name in
// android.widget, android.view or android.webkit, otherwise the qualified name. known is false when the class is not
// in the SDK's view table (nor android.view.View itself).
func viewClassForTag(tag string) (string, bool) {
	candidates := []string{tag}
	if !strings.Contains(tag, ".") {
		candidates = []string{"android.widget." + tag, "android.view." + tag, "android.webkit." + tag}
	}
	for _, c := range candidates {
		if _, ok := lintViewSuperclass[c]; ok || c == androidViewFQN {
			return c, true
		}
	}
	return "", false
}

// viewClassUnknownIsNotView reports a type that is surely no View: a simple name no view package has, or a class of
// the java and kotlin packages. Lint cannot find the first and finds the second outside View's hierarchy.
func viewClassUnknownIsNotView(tag string) bool {
	if !strings.Contains(tag, ".") {
		return true
	}
	for _, pkg := range []string{"java.", "javax.", "kotlin."} {
		if strings.HasPrefix(tag, pkg) {
			return true
		}
	}
	// An SDK class that is not a view.
	return strings.HasPrefix(tag, "android.") && !strings.HasPrefix(tag, "android.support.")
}

// viewClassExtends reports whether the SDK view cls is ancestor or cls itself.
func viewClassExtends(cls, ancestor string) bool {
	for seen := 0; cls != "" && seen < 32; seen++ {
		if cls == ancestor {
			return true
		}
		cls = lintViewSuperclass[cls]
	}
	return false
}

// viewTagOrClass returns the element's view class as Lint's toTagOrClass does: the class attribute of a <view> tag,
// otherwise the tag.
func viewTagOrClass(n *android.XMLNode) string {
	if n.Tag != "view" {
		return n.Tag
	}
	for _, a := range n.Attrs {
		if a.Name == "class" && a.Value != "" {
			return a.Value
		}
	}
	return androidViewFQN
}

// viewBindingVariants holds the binding types of every variant of each layout (layout, layout-land, ...), as Lint's
// checkConsistentAcrossLayouts reads them through the resource repository.
type viewBindingVariants struct {
	byName map[string][]map[string][]string // layout name → one id → binding types map per variant file
	idDocs map[string]int                   // id → the number of layout files declaring it, any layout name
}

// newViewBindingVariants reads each layout's ids and binding types: the tools:viewBindingType value, or the view's
// tag (the class of a <view>) where there is none.
func newViewBindingVariants(layouts []*android.Layout) *viewBindingVariants {
	v := &viewBindingVariants{byName: map[string][]map[string][]string{}, idDocs: map[string]int{}}
	for _, l := range layouts {
		if l.RootView == nil {
			continue
		}
		types := map[string][]string{}
		var visit func(view *android.View, prefixes map[string]string)
		visit = func(view *android.View, prefixes map[string]string) {
			prefixes = viewNamespaces(view, prefixes)
			if view.ID != "" {
				binding := view.Type
				if binding == "view" {
					binding = androidViewFQN
					if cls := view.Attributes["class"]; cls != "" {
						binding = cls
					}
				}
				if b, ok := viewToolsBindingType(view, prefixes); ok {
					binding = b
				}
				key := resStripIDPrefix(view.ID)
				if binding != "" && !slices.Contains(types[key], binding) {
					types[key] = append(types[key], binding)
				}
			}
			for _, c := range view.Children {
				visit(c, prefixes)
			}
		}
		visit(l.RootView, nil)
		for id := range types {
			v.idDocs[id]++
		}
		name := strings.TrimSuffix(filepath.Base(l.FilePath), ".xml")
		v.byName[name] = append(v.byName[name], types)
	}
	return v
}

// inconsistency returns Lint's message when the variants of the doc's layout bind the id to more than one type.
func (v *viewBindingVariants) inconsistency(doc *resXMLDoc, id android.XMLAttribute) string {
	url, ok := parseResourceURL(id.Value)
	if !ok || url.typ != "id" || strings.HasPrefix(id.Value, "@android:") {
		return ""
	}
	name := strings.TrimSuffix(filepath.Base(doc.path), ".xml")
	if v.idDocs[url.name] < 2 {
		return ""
	}
	set := map[string]bool{}
	for _, types := range v.byName[name] {
		for _, b := range types[url.name] {
			set[b] = true
		}
	}
	if len(set) < 2 {
		return ""
	}
	resolved := map[string]bool{}
	for b := range set {
		if cls, ok := viewClassForTag(b); ok {
			b = cls
		}
		resolved[b] = true
	}
	// `TextView` and `android.widget.TextView` are one type; Lint compares the written names and reports a
	// "conflict" naming one type (a recorded divergence).
	if len(resolved) < 2 {
		return ""
	}
	views := make([]string, 0, len(resolved))
	for b := range resolved {
		views = append(views, "`"+b+"`")
	}
	sort.Strings(views)
	return "`tools:viewBindingType` is not defined consistently, with the following types resolved across layouts: " +
		strings.Join(views, ", ")
}
