package rules

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/manifest"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// MissingIntentFilterForMediaSearchRule ports Android Lint's MissingIntentFilterForMediaSearch
// (AndroidAutoDetector): an app whose manifest registers an Android Auto descriptor through
// <meta-data android:name="com.google.android.gms.car.application" android:resource="@xml/NAME"/>, where
// res/xml*/NAME.xml declares <automotiveApp><uses name="media"/></automotiveApp>, must declare an
// <intent-filter> with the android.media.action.MEDIA_PLAY_FROM_SEARCH action somewhere in the manifest so voice
// searches on Android Auto reach it. Like Lint it reports at <application>, skips library and test modules, and
// only reads the first car-application meta-data that names an @xml resource.
type MissingIntentFilterForMediaSearchRule struct {
	ManifestBase
	AndroidRule
}

// Confidence reports a high base confidence: the check reads literal manifest and resource XML.
func (r *MissingIntentFilterForMediaSearchRule) Confidence() float64 { return api.ConfidenceHigh }

const (
	carApplicationMetadataName   = "com.google.android.gms.car.application"
	actionMediaPlayFromSearch    = "android.media.action.MEDIA_PLAY_FROM_SEARCH"
	missingMediaSearchFilterText = "Missing `intent-filter` for action `" + actionMediaPlayFromSearch + "`."
)

func (r *MissingIntentFilterForMediaSearchRule) check(ctx *api.Context) {
	m := ctx.Manifest
	if m == nil || m.Root == nil || m.Path == "" || manifestIsLibrary(m) {
		return
	}
	app := m.Root.Find("application")
	if app == nil {
		return
	}
	descriptor := autoDescriptorFileName(m.Root)
	if descriptor == "" || manifestHasIntentFilterAction(m.Root, actionMediaPlayFromSearch) {
		return
	}
	if !autoDescriptorUsesMedia(ctx, m.Path, descriptor) {
		return
	}
	emitManifestAtNode(ctx, app, missingMediaSearchFilterText)
}

// autoDescriptorFileName returns the file name ("automotive_app_desc.xml") of the Android Auto descriptor the first
// car-application <meta-data> names through an @xml/ resource, or "" when there is none.
func autoDescriptorFileName(n *manifest.Node) string {
	if n == nil {
		return ""
	}
	if n.Tag == "meta-data" && n.AttrValue("android:name") == carApplicationMetadataName {
		if res := n.AttrValue("android:resource"); strings.HasPrefix(res, "@xml/") {
			return strings.TrimPrefix(res, "@xml/") + ".xml"
		}
	}
	for _, c := range n.Children {
		if name := autoDescriptorFileName(c); name != "" {
			return name
		}
	}
	return ""
}

// manifestHasIntentFilterAction reports whether any <intent-filter> in the manifest has a direct <action> child
// with the given android:name.
func manifestHasIntentFilterAction(n *manifest.Node, action string) bool {
	if n == nil {
		return false
	}
	if n.Tag == "intent-filter" {
		for _, a := range n.ChildrenByTag("action") {
			if a.AttrValue("android:name") == action {
				return true
			}
		}
	}
	for _, c := range n.Children {
		if manifestHasIntentFilterAction(c, action) {
			return true
		}
	}
	return false
}

// autoDescriptorUsesMedia reports whether a res/xml* file named fileName beside the manifest has an <automotiveApp>
// element with a direct <uses name="media"/> child.
func autoDescriptorUsesMedia(ctx *api.Context, manifestPath, fileName string) bool {
	for _, path := range nscConfigFiles(ctx, manifestPath) {
		if filepath.Base(path) != fileName {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("automotiveApp")) {
			continue
		}
		root, err := android.ParseXMLAST(context.Background(), data)
		if err != nil {
			continue
		}
		if automotiveAppUsesMedia(root) {
			return true
		}
	}
	return false
}

func automotiveAppUsesMedia(n *android.XMLNode) bool {
	if n == nil {
		return false
	}
	if n.Tag == "automotiveApp" {
		for _, uses := range n.Children {
			if uses.Tag != "uses" {
				continue
			}
			for _, attr := range uses.Attrs {
				if attr.Name == "name" && attr.Value == "media" {
					return true
				}
			}
		}
	}
	for _, c := range n.Children {
		if automotiveAppUsesMedia(c) {
			return true
		}
	}
	return false
}
