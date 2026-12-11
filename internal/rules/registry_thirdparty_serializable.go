package rules

import (
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func registerThirdPartySerializableRules() {
	r := &SerializableUsageRule{BaseRule: BaseRule{RuleName: slackSerializableUsage, RuleSetName: moshiRuleSet,
		Sev: string(api.SeverityError), Desc: "Don't use Serializable (Effective Java, Item 85): implement Parcelable or use a safer serialization " +
			"mechanism."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.SeverityError,
		// Kotlin class, interface and enum declarations, objects and companion objects; Java class, record and
		// interface declarations. Kotlin enums and annotation classes are skipped in the check; Java enums and
		// annotation types have node types the rule does not visit. Anonymous objects and classes are not checked.
		NodeTypes: []string{"class_declaration", "object_declaration", "companion_object", "record_declaration",
			"interface_declaration"},
		Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava},
		// The resolver places supertypes declared in other files, so a class extending a project class is reported
		// only when that class's supertypes are proven not to be Parcelable.
		Needs:          api.NeedsResolver,
		FileGate:       serializableFileGate,
		Confidence:     r.Confidence(),
		Implementation: r,
		Check:          r.check,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported,
			Evidence: []string{"tests/fixtures/positive/slack-lint/SerializableUsage.java",
				"tests/fixtures/negative/slack-lint/SerializableUsage.java"}}},
		RelatedRules:  []string{"SerialVersionUIDInSerializableClass"},
		LintIssue:     true,
		DefaultActive: false,
		OptInReason:   api.OptInReasonDomainSpecific,
		Maturity:      api.MaturityExperimental,
	})
}

func init() { registerThirdPartySerializableRules() }
