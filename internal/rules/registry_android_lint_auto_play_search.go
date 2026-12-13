package rules

import "github.com/kaeawc/krit/internal/rules/api"

// registerAndroidLintAutoPlaySearchChecks registers Android Lint 32.4.1's MissingOnPlayFromSearch check. It runs once
// per res directory group with the project's parsed Kotlin and Java sources: the Android Auto descriptor in res/xml
// gates it, and its findings land in the sources.
func registerAndroidLintAutoPlaySearchChecks() {
	search := &MissingOnPlayFromSearchRule{AndroidRule: lintAndroidRule("MissingOnPlayFromSearch",
		"Missing `onPlayFromSearch`", ALCCorrectness, ALSError, 6)}
	api.Register(&api.Rule{
		ID: search.RuleName, Category: search.RuleSetName, Description: search.Description(), Sev: api.Severity(search.Sev),
		Needs: api.NeedsResources | api.NeedsParsedFiles, AndroidDeps: uint32(search.AndroidDependencies()),
		Confidence: search.Confidence(), Implementation: search, Check: search.check,
	})
}

func init() { registerAndroidLintAutoPlaySearchChecks() }
