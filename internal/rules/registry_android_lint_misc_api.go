package rules

import (
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// registerAndroidLintMiscAPIChecks registers the Android Lint 32.4.1 ViewBindingType and ImplicitSamInstance checks.
func registerAndroidLintMiscAPIChecks() {
	binding := &ViewBindingTypeRule{AndroidRule: lintAndroidRule("ViewBindingType", "`tools:viewBindingType` issues",
		ALCCorrectness, ALSError, 1)}
	registerLintResourceRule(binding.AndroidRule, binding, binding.Confidence(), binding.check)

	sam := &ImplicitSamInstanceRule{AndroidRule: lintAndroidRule("ImplicitSamInstance", "Implicit SAM Instances",
		ALCCorrectness, ALSWarning, 6)}
	// SamDetector checks Kotlin files only, and like every Lint port here, not test sources.
	api.Register(&api.Rule{
		ID: sam.RuleName, Category: sam.RuleSetName, Description: sam.Description(), Sev: api.Severity(sam.Sev),
		NodeTypes: []string{"call_expression", "callable_reference"}, Languages: []scanner.Language{scanner.LangKotlin},
		Confidence: sam.Confidence(), Implementation: sam, FileGate: lintFileMentionsGate(sam),
		Check: func(ctx *api.Context) {
			if !isProjectTestFile(ctx, ctx.File.Path) {
				sam.check(ctx)
			}
		},
	})
}

func init() { registerAndroidLintMiscAPIChecks() }
