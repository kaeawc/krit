package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/lazyre"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// AllCapsRule mirrors Lint's AllCaps: android:textAllCaps="true" on a view whose android:text names a string with
// markup. The caps transform calls toString on the CharSequence, which drops the markup.
type AllCapsRule struct {
	LayoutResourceBase
	AndroidRule
}

// Confidence reports a high base confidence: the check reads literal layout attributes and the string's own XML.
func (r *AllCapsRule) Confidence() float64 { return api.ConfidenceHigh }

// AndroidDependencies adds the string values, so the referenced string's markup is known.
func (AllCapsRule) AndroidDependencies() AndroidDataDependency {
	return AndroidDepLayout | AndroidDepValuesStrings
}

// allCapsStringRefRe matches @string/name and @pkg:string/name, capturing the package and the name.
var allCapsStringRefRe = lazyre.New(`^@(?:([A-Za-z0-9_.]+):)?string/([A-Za-z0-9_.]+)$`)

func (r *AllCapsRule) check(ctx *api.Context) {
	idx := ctx.ResourceIndex
	for _, layout := range idx.AllLayouts() {
		walkViewsWithParentUnlessIgnored(layout.RootView, nil, []string{"AllCaps"}, func(v, _ *android.View) {
			// Lint compares the attribute value with "true" exactly.
			if v.Attributes["android:textAllCaps"] != "true" {
				return
			}
			name, ok := allCapsStringName(v.Attributes["android:text"])
			if !ok || !allCapsStringHasMarkup(idx, name) {
				return
			}
			line, col := v.PosOf("android:textAllCaps")
			ctx.Emit(scanner.Finding{File: layout.FilePath, Line: line, Col: col,
				Message: "Using `textAllCaps` with a string (`" + name + "`) that contains markup; " +
					"the markup will be dropped by the caps conversion"})
		})
	}
}

// allCapsStringName returns the string name an @string/ or @pkg:string/ reference names. Lint looks every package
// but the framework up in the project's own resources, so only @android:string/ is skipped.
func allCapsStringName(text string) (string, bool) {
	m := allCapsStringRefRe.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil || m[1] == "android" {
		return "", false
	}
	return m[2], true
}

// allCapsStringHasMarkup reports whether the definition that wins for name, the one Strings and StringsLocation
// describe, has styling markup. A plain override of a styled string in another source set clears it, and a
// translation standing in for a missing default is not read.
func allCapsStringHasMarkup(idx *android.ResourceIndex, name string) bool {
	loc, ok := idx.StringsLocation[name]
	if !ok || android.IsTranslationValuesPath(loc.FilePath) {
		return false
	}
	for i := range idx.StringDefinitions {
		def := &idx.StringDefinitions[i]
		if def.Name == name && def.FilePath == loc.FilePath && def.Line == loc.Line {
			return def.HasMarkup
		}
	}
	return false
}
