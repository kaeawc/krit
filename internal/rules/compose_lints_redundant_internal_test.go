package rules

import (
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// TestComposeLintsTopLevelUsageIgnoresStarImportOrder permutes the classifier's star-import list directly:
// composeLintsWildcardPackages sorts it, so permuting the imports in source cannot reach a different order (#1990,
// #2064 review). topLevelUsage must give the same answer for every order.
func TestComposeLintsTopLevelUsageIgnoresStarImportOrder(t *testing.T) {
	project := parseInlineForInternalTest(t, "package demo.res\n\nfun stringResource(id: Int): String = id.toString()\n")
	other := parseInlineForInternalTest(t, "package demo.other\n\nval unrelated = 1\n")
	label := parseInlineForInternalTest(t, "package demo\n\nfun label(): String = stringResource(1)\n")
	index := scanner.BuildIndex([]*scanner.File{project, other, label}, 1)
	permutations := func(items []string) [][]string {
		var out [][]string
		var permute func(int)
		permute = func(k int) {
			if k == len(items) {
				out = append(out, append([]string(nil), items...))
				return
			}
			for i := k; i < len(items); i++ {
				items[k], items[i] = items[i], items[k]
				permute(k + 1)
				items[k], items[i] = items[i], items[k]
			}
		}
		permute(0)
		return out
	}
	cases := []struct {
		name     string
		packages []string
		want     composeLintsUsage
	}{
		// An unscanned package may declare a better overload: abstain.
		{"unscanned", []string{"androidx.compose.ui.res", "com.squareup.picasso", "demo.other"}, composeLintsUsageUnknown},
		// The project's plain stringResource and the library's read-only one disagree: abstain.
		{"disagreeing", []string{"androidx.compose.ui.res", "demo.res", "demo.other"}, composeLintsUsageUnknown},
		// Only the scanned library declares it: read-only.
		{"scanned only", []string{"androidx.compose.ui.res", "demo.other"}, composeLintsUsageReadOnly},
	}
	for _, c := range cases {
		for _, order := range permutations(c.packages) {
			classifier := newComposeLintsUsageClassifier(index)
			classifier.wildcards[label] = order
			got, found := classifier.topLevelUsage(label, "stringResource", true)
			if !found || got != c.want {
				t.Errorf("%s %v: topLevelUsage = %v (found %v), want %v", c.name, order, got, found, c.want)
			}
		}
	}
}
