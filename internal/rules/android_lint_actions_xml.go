package rules

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules/api"
)

// Port of Android Lint 32.4.1's ActionsXmlDetector (ValidActionsXml): the App Actions `<actions>` descriptor in
// res/xml.

// ValidActionsXMLRule mirrors Lint's ValidActionsXml: a malformed actions.xml descriptor, or a well-formed one that
// the app's manifest does not register.
type ValidActionsXMLRule struct {
	ValuesResourceBase
	AndroidRule
}

// Confidence reports a high base confidence: the checks read the resource XML as Lint does.
func (r *ValidActionsXMLRule) Confidence() float64 { return api.ConfidenceHigh }

// ResourceBuildInfoReads: the registration check reads whether the module is a library (readModuleIdentity: its
// build script, through catalog aliases too) and the module's manifests.
func (r *ValidActionsXMLRule) ResourceBuildInfoReads(resDir string) ResourceBuildInfoReads {
	module := resModuleDir(resDir)
	return ResourceBuildInfoReads{
		Lookups: []string{moduleDirLookup(module)},
		Files:   append(moduleBuildScripts(module), moduleIdentityManifests(resDir)...),
	}
}

// ResourceBuildInfoReadsAreLocal: it reads the res directory's own module and manifests.
func (r *ValidActionsXMLRule) ResourceBuildInfoReadsAreLocal() {}

const (
	actionsTagActions            = "actions"
	actionsTagAction             = "action"
	actionsTagActionDisplay      = "action-display"
	actionsTagParameter          = "parameter"
	actionsTagFulfillment        = "fulfillment"
	actionsTagParameterMapping   = "parameter-mapping"
	actionsTagEntitySetReference = "entity-set-reference"
	actionsAttrURLTemplate       = "urlTemplate"
	actionsVarURL                = "url"
	actionsMetaDataName          = "com.google.android.actions"
)

func (r *ValidActionsXMLRule) check(ctx *api.Context) {
	for _, doc := range resFolderFiles(ctx.ResourceIndex, "xml", []byte("<action")) {
		// resFolderFiles reads <resDir>/<folder>/<file>.xml.
		r.checkDocument(ctx, filepath.Dir(filepath.Dir(doc.path)), doc)
	}
}

func (r *ValidActionsXMLRule) checkDocument(ctx *api.Context, resDir string, doc *resXMLDoc) {
	v := &actionsValidator{ctx: ctx, doc: doc}
	root := doc.root
	if root.Tag != actionsTagActions {
		if root.Tag == actionsTagAction {
			v.wrongParent(root, actionsTagActions)
		}
		return
	}
	v.actions(root)
	// Lint under Gradle runs partial analysis: the registration check reports only for a document without other
	// problems, and only when the module is an app whose merged manifest lacks the <meta-data>.
	if v.foundProblem {
		return
	}
	name := filepath.Base(doc.path)
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		name = name[:dot]
	}
	if moduleIdentityForRes(resDir).library || !actionsMissingFromManifest(resDir, name) {
		return
	}
	ctx.Emit(doc.finding(doc.elementOffset(root), "This action resource should be registered in the manifest under the "+
		"`<application>` tag as `<meta-data android:name=\"com.google.android.actions\" "+
		"android:resource=\"@xml/"+name+"\" />`"))
}

// actionsMissingFromManifest reports whether the module's manifests (the res directory's source set and main) have
// an <application> with child elements but no <meta-data android:name="com.google.android.actions"> naming the
// resource. Lint reads the merged manifest; an <application> without children there is not checked.
func actionsMissingFromManifest(resDir, resourceName string) bool {
	checked := false
	seen := map[string]bool{}
	for _, path := range moduleIdentityManifests(resDir) {
		if seen[path] {
			continue
		}
		seen[path] = true
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		root, err := android.ParseXMLAST(context.Background(), data)
		if err != nil || root == nil || root.Tag != "manifest" {
			continue
		}
		ns := resPrefixes(nil).with(root)
		for _, app := range root.Children {
			if app.Tag != "application" {
				continue
			}
			ans := ns.with(app)
			if len(app.Children) > 0 {
				checked = true
			}
			for _, meta := range app.Children {
				if meta.Tag != "meta-data" {
					continue
				}
				mns := ans.with(meta)
				name, _ := mns.attrNS(meta, resAndroidURI, "name")
				if name.Value != actionsMetaDataName {
					continue
				}
				res, _ := mns.attrNS(meta, resAndroidURI, "resource")
				if url, ok := parseResourceURL(res.Value); ok && url.name == resourceName {
					return false
				}
			}
			break
		}
	}
	return checked
}

type actionsValidator struct {
	ctx          *api.Context
	doc          *resXMLDoc
	foundProblem bool
	// parents maps each visited element to its parent, for checkParent.
	parents map[*android.XMLNode]*android.XMLNode
}

func (v *actionsValidator) report(offset int, msg string) {
	v.foundProblem = true
	v.ctx.Emit(v.doc.finding(offset, msg))
}

func (v *actionsValidator) parentOf(n *android.XMLNode) *android.XMLNode { return v.parents[n] }

// childrenOf returns the child elements of n and records n as their parent.
func (v *actionsValidator) childrenOf(n *android.XMLNode) []*android.XMLNode {
	if v.parents == nil {
		v.parents = map[*android.XMLNode]*android.XMLNode{}
	}
	for _, c := range n.Children {
		v.parents[c] = n
	}
	return n.Children
}

// attr returns the attribute with the exact (unprefixed) name, as Element.getAttribute does.
func actionsAttr(n *android.XMLNode, name string) (android.XMLAttribute, bool) {
	for _, a := range n.Attrs {
		if a.Name == name {
			return a, true
		}
	}
	return android.XMLAttribute{}, false
}

func (v *actionsValidator) actions(actions *android.XMLNode) {
	for _, action := range v.childrenOf(actions) {
		if !v.checkParent(action) {
			return
		}
		if action.Tag == actionsTagAction {
			v.action(action)
		}
	}
	locales, ok := actionsAttr(actions, "supportedLocales")
	if !ok {
		return
	}
	index := 0
	for _, locale := range strings.Split(locales.Value, ",") {
		bcp := strings.ReplaceAll(strings.TrimSpace(locale), "-", "+")
		language, _, _ := strings.Cut(bcp, "+")
		if n := len([]rune(language)); n < 2 || n > 3 {
			start := v.doc.valueOffset(locales)
			v.report(start+resByteDelta(v.doc.data, start, index), fmt.Sprintf("Invalid BCP-47 locale qualifier `%s`", locale))
			return
		}
		index += len([]rune(locale)) + 1
	}
}

// checkParent reports an element whose parent is not the one its tag requires; false means a problem was reported.
func (v *actionsValidator) checkParent(el *android.XMLNode) bool {
	var expected string
	switch el.Tag {
	case actionsTagAction:
		expected = actionsTagActions
	case actionsTagActionDisplay, actionsTagParameter, actionsTagFulfillment:
		expected = actionsTagAction
	case actionsTagParameterMapping:
		expected = actionsTagFulfillment
	case actionsTagEntitySetReference:
		expected = actionsTagParameter
	default:
		return true
	}
	parent := v.parentOf(el)
	if parent == nil {
		return true
	}
	if parent.Tag != expected {
		v.wrongParent(el, expected)
		return false
	}
	return true
}

func (v *actionsValidator) wrongParent(el *android.XMLNode, expected string) {
	v.report(v.doc.nameOffset(el), fmt.Sprintf("`<%s>` must be inside `<%s>`", el.Tag, expected))
}

func (v *actionsValidator) nestingNotAllowed(el *android.XMLNode) {
	v.report(v.doc.nameOffset(el), fmt.Sprintf("Nesting `<%s>` is not allowed", el.Tag))
}

// required returns the attribute's value, reporting it when missing or blank; allowReference false also reports a
// value that is a resource reference (and still returns it).
func (v *actionsValidator) required(el *android.XMLNode, name string, allowReference bool) (string, bool) {
	a, ok := actionsAttr(el, name)
	if ok && strings.TrimSpace(a.Value) != "" {
		if !allowReference && strings.HasPrefix(a.Value, "@") {
			v.report(int(a.StartByte), fmt.Sprintf("`%s` must be a value, not a reference", name))
		}
		return a.Value, true
	}
	v.report(v.doc.elementOffset(el), fmt.Sprintf("Missing required attribute `%s`", name))
	return "", false
}

// notAlreadyPresent records name in names, reporting a duplicate; false means it was one.
func (v *actionsValidator) notAlreadyPresent(name, nameAttr string, names map[string]bool, el *android.XMLNode, parentTag string) bool {
	if !names[name] {
		names[name] = true
		return true
	}
	a, _ := actionsAttr(el, nameAttr)
	v.report(int(a.StartByte), fmt.Sprintf("`<%s>` contains two `<%s>` elements with the same %s, `%s`", parentTag, el.Tag, nameAttr, name))
	return false
}

func (v *actionsValidator) action(action *android.XMLNode) {
	if !v.checkParent(action) {
		return
	}
	if _, ok := v.required(action, "intentName", true); !ok {
		return
	}
	var fulfillment, entitySetReference, nonRequiredTemplate bool
	paramNames := map[string]bool{}
	for _, child := range v.childrenOf(action) {
		if child.Tag == actionsTagAction {
			v.nestingNotAllowed(child)
			return
		}
		if !v.checkParent(child) {
			return
		}
		switch child.Tag {
		case actionsTagParameter:
			if v.parameter(child, paramNames) {
				entitySetReference = true
			}
		case actionsTagFulfillment:
			v.fulfillment(child)
			fulfillment = true
			if !actionsTemplateRequiresParameters(child) {
				nonRequiredTemplate = true
			}
		}
	}
	switch {
	case !fulfillment && !entitySetReference:
		v.report(v.doc.elementOffset(action), "`<action>` must declare a `<fulfillment>` or a `<parameter>` with an `<entity-set-reference>`")
	case fulfillment && !nonRequiredTemplate:
		v.report(v.doc.elementOffset(action), "At least one <fulfillment> `urlTemplate` must not be required")
	}
}

func actionsTemplateRequiresParameters(fulfillment *android.XMLNode) bool {
	for _, child := range fulfillment.Children {
		if child.Tag == actionsTagParameterMapping {
			if a, ok := actionsAttr(child, "required"); ok && a.Value == "true" {
				return true
			}
		}
	}
	return false
}

// parameter checks a <parameter> and reports whether it holds an <entity-set-reference>.
func (v *actionsValidator) parameter(param *android.XMLNode, names map[string]bool) bool {
	if !v.checkParent(param) {
		return false
	}
	name, ok := v.required(param, "name", true)
	if !ok {
		return false
	}
	v.notAlreadyPresent(name, "name", names, param, actionsTagAction)
	hasRef := false
	for _, child := range v.childrenOf(param) {
		if child.Tag == actionsTagParameter {
			v.nestingNotAllowed(child)
			return false
		}
		if !v.checkParent(child) {
			return false
		}
		if child.Tag == actionsTagEntitySetReference {
			v.required(child, "urlFilter", true)
			hasRef = true
		}
	}
	return hasRef
}

func (v *actionsValidator) fulfillment(f *android.XMLNode) {
	if !v.checkParent(f) {
		return
	}
	template, ok := v.required(f, actionsAttrURLTemplate, false)
	if !ok {
		return
	}
	templateParams := actionsURITemplateParameters(template)
	inTemplate := map[string]bool{}
	for _, p := range templateParams {
		inTemplate[p] = true
	}
	intentParams := map[string]bool{}
	urlParams := map[string]bool{}
	for _, child := range v.childrenOf(f) {
		if child.Tag == actionsTagFulfillment {
			v.nestingNotAllowed(child)
			return
		}
		if !v.checkParent(child) {
			return
		}
		if child.Tag != actionsTagParameterMapping {
			continue
		}
		param, ok := v.parameterMapping(child, intentParams, urlParams)
		if ok && !inTemplate[param] && !strings.HasPrefix(param, "@") && param != actionsVarURL {
			v.report(v.doc.elementOffset(child), fmt.Sprintf("The parameter `%s` is not present in the `urlTemplate`", param))
		}
	}
	if inTemplate[actionsVarURL] && !urlParams[actionsVarURL] && actionsHasEntitySetReference(v.parentOf(f)) {
		urlParams[actionsVarURL] = true
	}
	var missing []string
	for _, p := range templateParams {
		if !urlParams[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return
	}
	attr, _ := actionsAttr(f, actionsAttrURLTemplate)
	msg := fmt.Sprintf("The parameter %s is not defined as a `<parameter-mapping>` element below", missing[0])
	if len(missing) > 1 {
		msg = fmt.Sprintf("The parameters %s are not defined as `<parameter-mapping>` elements below", strings.Join(missing, " and "))
	}
	v.report(v.doc.valueOffset(attr), msg)
}

func actionsHasEntitySetReference(action *android.XMLNode) bool {
	if action == nil {
		return false
	}
	for _, p := range action.Children {
		if p.Tag != actionsTagParameter {
			continue
		}
		for _, c := range p.Children {
			if c.Tag == actionsTagEntitySetReference {
				return true
			}
		}
	}
	return false
}

// parameterMapping checks a <parameter-mapping> and returns its urlParameter; false when it is missing or another
// problem was found.
func (v *actionsValidator) parameterMapping(m *android.XMLNode, intentParams, urlParams map[string]bool) (string, bool) {
	intentParam, ok := v.required(m, "intentParameter", false)
	if !ok || !v.checkParent(m) {
		return "", false
	}
	urlParam, ok := v.required(m, "urlParameter", false)
	if !ok {
		return "", false
	}
	urlParams[urlParam] = true
	if !v.notAlreadyPresent(intentParam, "intentParameter", intentParams, m, actionsTagFulfillment) {
		return "", false
	}
	return urlParam, true
}

// actionsURITemplateParameters ports getUriTemplateParameters: the variable names of an RFC 6570 URL template, in
// first-seen order.
func actionsURITemplateParameters(template string) []string {
	s := []rune(template)
	var vars []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			vars = append(vars, name)
		}
	}
	for begin, c := range s {
		if c != '{' {
			continue
		}
		end := -1
		for j := begin + 1; j < len(s); j++ {
			if s[j] == '}' {
				end = j
				break
			}
		}
		if end != -1 {
			actionsAddVariables(add, s, begin, end+1)
		}
	}
	return vars
}

// actionsAddVariables ports addVariables: the varspecs of the expression s[from:to], `{` through `}`.
func actionsAddVariables(add func(string), s []rune, from, to int) {
	if from > to-2 {
		return
	}
	offset := from + 1
	if strings.ContainsRune("+#./;?&=,!@|", s[from+1]) {
		offset = from + 2
	}
	for offset < to {
		begin := offset
		end := begin
		variableEnd := -1
		for end < to {
			c := s[end]
			if c == ',' || c == '}' {
				if variableEnd == -1 {
					variableEnd = end
				}
				break
			} else if c == ':' || c == '*' {
				variableEnd = end
			}
			end++
		}
		if variableEnd > begin {
			add(string(s[begin:variableEnd]))
		}
		offset = end + 1
	}
}
