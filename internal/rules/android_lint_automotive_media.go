package rules

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/manifest"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's AndroidAutoDetector MissingMediaBrowserServiceIntentFilter.

// MissingMediaBrowserServiceIntentFilterRule mirrors Lint's MissingMediaBrowserServiceIntentFilter: an app whose
// manifest registers an Android Auto descriptor (<meta-data android:name="com.google.android.gms.car.application"
// android:resource="@xml/NAME">) that declares <uses name="media"/>, while no <service> in the manifest has an
// intent-filter for android.media.browse.MediaBrowserService. Like Lint it reports on the <application> element and
// never in a library module.
type MissingMediaBrowserServiceIntentFilterRule struct {
	ManifestBase
	AndroidRule
}

// Confidence reports a high base confidence: the check reads the manifest and the descriptor it names, as Lint does.
func (r *MissingMediaBrowserServiceIntentFilterRule) Confidence() float64 { return api.ConfidenceHigh }

const (
	actionMediaBrowserService  = "android.media.browse.MediaBrowserService"
	missingMediaBrowserMessage = "Missing `intent-filter` for action `android.media.browse.MediaBrowserService` " +
		"that is required for android auto support"
)

func (r *MissingMediaBrowserServiceIntentFilterRule) check(ctx *api.Context) {
	m := ctx.Manifest
	if m == nil || m.Root == nil || isNonMainManifestPath(projectPath(ctx, m.Path)) {
		return
	}
	// Lint keeps the last <application> it visits and remembers the first car-application meta-data, anywhere in
	// the manifest, whose resource is an @xml/ reference.
	var app *manifest.Node
	descriptor := ""
	browserFilter := false
	walkManifestAndroidNodes(m.Root, nil, func(n *manifest.Node, ns map[string]bool) {
		switch n.Tag {
		case "application":
			app = n
		case "meta-data":
			if descriptor == "" && manifestAndroidAttr(n, ns, "name") == carApplicationMetadataName {
				if res := manifestAndroidAttr(n, ns, "resource"); strings.HasPrefix(res, "@xml/") {
					descriptor = strings.TrimPrefix(res, "@xml/") + ".xml"
				}
			}
		case "service":
			browserFilter = browserFilter || serviceHasMediaBrowserFilter(n, ns)
		}
	})
	if app == nil || descriptor == "" || browserFilter || isLibraryOrTestModuleManifest(m.Path) {
		return
	}
	if !automotiveDescriptorUsesMedia(m.Path, descriptor) {
		return
	}
	ctx.Emit(baseFindingAt(m.Path, app.Line, app.Col, r.BaseRule, missingMediaBrowserMessage))
}

// androidScope returns the prefixes bound to the Android namespace on n, given those bound on its parent, so each
// attribute resolves by the namespace bindings in scope, as Lint's getAttributeNS(ANDROID_URI, ...) does, whatever
// the prefix is called and wherever it is declared.
func androidScope(n *manifest.Node, parent map[string]bool) map[string]bool {
	scope := parent
	copied := false
	for _, a := range n.Attrs {
		prefix, ok := strings.CutPrefix(a.Name, "xmlns:")
		if !ok {
			continue
		}
		if !copied {
			scope = make(map[string]bool, len(parent)+1)
			for k, v := range parent {
				scope[k] = v
			}
			copied = true
		}
		if a.Value == androidNSURI {
			scope[prefix] = true
		} else {
			delete(scope, prefix)
		}
	}
	return scope
}

// walkManifestAndroidNodes visits every element with its Android-namespace prefixes (androidScope).
func walkManifestAndroidNodes(n *manifest.Node, parent map[string]bool, visit func(*manifest.Node, map[string]bool)) {
	scope := androidScope(n, parent)
	visit(n, scope)
	for _, c := range n.Children {
		walkManifestAndroidNodes(c, scope, visit)
	}
}

// manifestAndroidAttr returns the value of the Android-namespace attribute local on n, or "". ns holds the prefixes
// bound to the Android namespace in n's scope, n's own declarations included.
func manifestAndroidAttr(n *manifest.Node, ns map[string]bool, local string) string {
	for _, a := range n.Attrs {
		if prefix, name, ok := strings.Cut(a.Name, ":"); ok && name == local && ns[prefix] {
			return a.Value
		}
	}
	return ""
}

// serviceHasMediaBrowserFilter reports whether a <service> (whose Android prefixes are scope) has an <intent-filter>
// child with an <action> for android.media.browse.MediaBrowserService.
func serviceHasMediaBrowserFilter(service *manifest.Node, scope map[string]bool) bool {
	for _, filter := range service.ChildrenByTag("intent-filter") {
		filterScope := androidScope(filter, scope)
		for _, action := range filter.ChildrenByTag("action") {
			if manifestAndroidAttr(action, androidScope(action, filterScope), "name") == actionMediaBrowserService {
				return true
			}
		}
	}
	return false
}

// automotiveDescriptorUsesMedia reports whether an XML resource file named descriptor (in an xml or xml-* folder of
// one of the module's non-test source sets) has an <automotiveApp> element with a <uses name="media"> child. Lint
// matches the resource by its file name alone, in every XML resource folder it checks. The files read are the ones
// ManifestResXMLFiles lists (res* folders included, which ManifestModuleResDirs does not cover), which the manifest
// cache key covers for this rule (manifestResXMLRuleIDs).
func automotiveDescriptorUsesMedia(manifestPath, descriptor string) bool {
	for _, path := range ManifestResXMLFiles(manifestPath) {
		if filepath.Base(path) != descriptor || isTestSourceSetResXML(path) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("automotiveApp")) {
			continue
		}
		root, err := android.ParseXMLAST(context.Background(), data)
		if err != nil || root == nil {
			continue
		}
		if automotiveAppUsesMedia(root) {
			return true
		}
	}
	return false
}

// isTestSourceSetResXML reports whether path, <src>/<sourceSet>/res*/xml*/<file>.xml, belongs to a test source set,
// whose resources are not part of the app variant Lint analyzes.
func isTestSourceSetResXML(path string) bool {
	return scanner.IsTestSourceSetName(filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))))
}
