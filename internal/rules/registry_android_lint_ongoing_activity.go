package rules

import "github.com/kaeawc/krit/internal/rules/api"

// registerAndroidLintOngoingActivityChecks registers Android Lint 32.4.1's ActivityIconColor check. It runs once per
// res directory group with the project's parsed Kotlin and Java sources, so its findings land both in the sources (a
// bitmap icon) and in the drawable XML (a colored vector).
func registerAndroidLintOngoingActivityChecks() {
	icon := &ActivityIconColorRule{AndroidRule: lintAndroidRule("ActivityIconColor", "Ongoing activity icon is not white",
		ALCIcons, ALSWarning, 6)}
	api.Register(&api.Rule{
		ID: icon.RuleName, Category: icon.RuleSetName, Description: icon.Description(), Sev: api.Severity(icon.Sev),
		Needs: api.NeedsResources | api.NeedsParsedFiles, AndroidDeps: uint32(icon.AndroidDependencies()),
		Confidence: icon.Confidence(), Implementation: icon, Check: icon.check, NeedsLibraryFacts: true,
	})
}

func init() { registerAndroidLintOngoingActivityChecks() }
