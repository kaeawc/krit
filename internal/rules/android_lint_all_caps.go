package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/android"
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

func (r *AllCapsRule) check(ctx *api.Context) {
	idx := ctx.ResourceIndex
	for _, layout := range idx.AllLayouts() {
		walkViewsWithParentUnlessIgnored(layout.RootView, nil, []string{"AllCaps"}, func(v, _ *android.View) {
			// Lint compares the attribute value with "true" exactly.
			if v.Attributes["android:textAllCaps"] != "true" {
				return
			}
			name, ok := allCapsStringName(v.Attributes["android:text"])
			if !ok || !idx.StringsWithMarkup[name] {
				return
			}
			line, col := v.PosOf("android:textAllCaps")
			ctx.Emit(scanner.Finding{File: layout.FilePath, Line: line, Col: col,
				Message: "Using `textAllCaps` with a string (`" + name + "`) that contains markup; " +
					"the markup will be dropped by the caps conversion"})
		})
	}
}

// allCapsStringName returns the name a project @string/ reference names. Framework strings (@android:string/) are
// skipped, as in Lint.
func allCapsStringName(text string) (string, bool) {
	name, ok := strings.CutPrefix(strings.TrimSpace(text), "@string/")
	if !ok || name == "" {
		return "", false
	}
	return name, true
}
