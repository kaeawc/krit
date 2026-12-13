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
	name, resource := androidAttrName(m.Root, "name"), androidAttrName(m.Root, "resource")
	var app *manifest.Node
	descriptor := ""
	browserFilter := false
	walkManifestNodes(m.Root, func(n *manifest.Node) {
		switch n.Tag {
		case "application":
			app = n
		case "meta-data":
			if descriptor == "" && n.AttrValue(name) == carApplicationMetadataName {
				if res := n.AttrValue(resource); strings.HasPrefix(res, "@xml/") {
					descriptor = strings.TrimPrefix(res, "@xml/") + ".xml"
				}
			}
		case "service":
			browserFilter = browserFilter || serviceHasMediaBrowserFilter(n, name)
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

// androidAttrName returns local, an attribute of the Android namespace, under the prefix the manifest root binds
// to that namespace (xmlns:a="http://schemas.android.com/apk/res/android" gives "a:name"), or "android:" when the
// root binds none. Lint resolves attributes by namespace, not by prefix.
func androidAttrName(root *manifest.Node, local string) string {
	for _, a := range root.Attrs {
		if prefix, ok := strings.CutPrefix(a.Name, "xmlns:"); ok && a.Value == androidNSURI {
			return prefix + ":" + local
		}
	}
	return "android:" + local
}

func walkManifestNodes(n *manifest.Node, visit func(*manifest.Node)) {
	visit(n)
	for _, c := range n.Children {
		walkManifestNodes(c, visit)
	}
}

// serviceHasMediaBrowserFilter reports whether a <service> has an <intent-filter> child with an <action> for
// android.media.browse.MediaBrowserService. name is the android:name attribute under the manifest's prefix.
func serviceHasMediaBrowserFilter(service *manifest.Node, name string) bool {
	for _, filter := range service.ChildrenByTag("intent-filter") {
		for _, action := range filter.ChildrenByTag("action") {
			if action.AttrValue(name) == actionMediaBrowserService {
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
