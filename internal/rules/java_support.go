package rules

import api "github.com/kaeawc/krit/internal/rules/api"

const JavaLanguageSupportKey = "java"

// JavaSupportMatrix is the Java source support classification: analyzer
// infrastructure, ruleset defaults, and per-rule overrides.
//
// Only the infrastructure entries and ruleset defaults live in this file. A
// rule's own Java classification lives with the rule: the
// LanguageSupport[JavaLanguageSupportKey] entry of its Meta() descriptor, or
// of its api.Rule literal when the rule has no Meta(). JavaSupportReadiness
// derives Rules from the registry, so classifying a rule edits only that
// rule's files (#2196). docs/java-support-readiness.yml is generated from
// this matrix by krit-docgen.
type JavaSupportMatrix struct {
	Version         int                            `yaml:"version"`
	ClosureCriteria []string                       `yaml:"closureCriteria"`
	Infrastructure  map[string]api.LanguageSupport `yaml:"infrastructure"`
	RuleSetDefaults map[string]api.LanguageSupport `yaml:"ruleSetDefaults"`
	Rules           map[string]api.LanguageSupport `yaml:"rules"`
}

// javaSupportShared is the part of the matrix that belongs to no single rule.
// It has no Rules field on purpose: per-rule entries live with each rule (see
// JavaSupportMatrix).
type javaSupportShared struct {
	Version         int
	ClosureCriteria []string
	Infrastructure  map[string]api.LanguageSupport
	RuleSetDefaults map[string]api.LanguageSupport
}

var javaSupportReadiness = javaSupportShared{
	Version: 1,
	ClosureCriteria: []string{
		"Java-only and mixed Java/Kotlin projects parse, dispatch, suppress, cache, report, and apply text fixes without requiring Kotlin files.",
		"Source-visible Java declarations and references participate in cross-file and module indexes.",
		"High-precision Java rules use source facts, the Java type profile, or javac facts instead of broad lexical lookalikes.",
		"Supported Java source rules have positive and local-lookalike coverage.",
		"Pending Java-applicable Kotlin rules explain their remaining design or coverage gap instead of being counted as full support.",
	},
	Infrastructure: map[string]api.LanguageSupport{
		"autofix":       {Status: api.LanguageSupportPartial, Reason: "Java autofix support is intentionally limited to low-risk text fixes until semantic Java fixes have dedicated safety review.", Evidence: []string{"internal/rules/fix_test.go", "cmd/krit/main_test.go"}},
		"pipeline":      {Status: api.LanguageSupportSupported, Evidence: []string{"cmd/krit/java_support_fixture_test.go", "internal/pipeline/parse_test.go", "internal/pipeline/dispatch_test.go"}},
		"semanticFacts": {Status: api.LanguageSupportSupported, Evidence: []string{"internal/javafacts/facts_test.go", "internal/javafacts/helper_test.go", "internal/rules/android_correctness_test.go"}},
		"sourceIndex":   {Status: api.LanguageSupportSupported, Evidence: []string{"internal/scanner/index_test.go", "internal/rules/deadcode_module_test.go"}},
	},
	RuleSetDefaults: map[string]api.LanguageSupport{
		"a11y":                {Status: api.LanguageSupportPending, Reason: "Compose and source accessibility rules need Java/non-Java applicability classification."},
		"accessibility":       {Status: api.LanguageSupportPending, Reason: "Java applicability has not been classified for every source rule in this ruleset."},
		"android-correctness": {Status: api.LanguageSupportPending, Reason: "Several Android correctness source rules are supported, but remaining Kotlin-only or Java-applicable rules still need per-rule classification."},
		"android-gradle":      {Status: api.LanguageSupportSupported, Evidence: []string{"Gradle rules are source-language independent."}},
		"android-icons":       {Status: api.LanguageSupportSupported, Evidence: []string{"Icon/resource rules are source-language independent."}},
		"android-lint":        {Status: api.LanguageSupportPartial, Reason: "Many Android lint compatibility checks are XML/manifest/resource-only, but source-backed checks still need Java parity classification."},
		"android-manifest":    {Status: api.LanguageSupportSupported, Evidence: []string{"Manifest rules are source-language independent."}},
		"android-resource":    {Status: api.LanguageSupportSupported, Evidence: []string{"XML/resource rules are source-language independent."}},
		"architecture":        {Status: api.LanguageSupportSupported, Evidence: []string{"Architecture graph checks are source-language independent or use the mixed source index."}},
		"comments":            {Status: api.LanguageSupportPending, Reason: "Source comment and documentation rules need Java-specific syntax review."},
		"complexity":          {Status: api.LanguageSupportPending, Reason: "Complexity rules need Java AST parity classification before being counted as supported."},
		"compose":             {Status: api.LanguageSupportNotApplicable, Reason: "Compose rules target Kotlin Compose source patterns and are not Java source rules."},
		"coroutines":          {Status: api.LanguageSupportNotApplicable, Reason: "Coroutine rules target Kotlin coroutine syntax and APIs."},
		"database":            {Status: api.LanguageSupportPartial, Reason: "High-value Java database rules are supported, but this ruleset still needs per-rule parity review."},
		"dead-code":           {Status: api.LanguageSupportPartial, Reason: "Mixed Java/Kotlin indexes participate in dead-code analysis, but full Java rule parity is still tracked separately."},
		"di-hygiene":          {Status: api.LanguageSupportPending, Reason: "DI source rules need Java annotation and class-shape coverage before being counted as supported."},
		"empty-blocks":        {Status: api.LanguageSupportPartial, Reason: "Empty-block rules are ported from detekt, which analyzes only Kotlin sources; they do not run on Java."},
		"exceptions":          {Status: api.LanguageSupportPartial, Reason: "Exception rules are ported from detekt, which analyzes only Kotlin sources; they do not run on Java unless a per-rule entry says otherwise."},
		"i18n":                {Status: api.LanguageSupportSupported, Evidence: []string{"Resource and locale project checks are source-language independent unless overridden by per-rule entries."}},
		"library":             {Status: api.LanguageSupportSupported, Evidence: []string{"Dependency and project model checks are source-language independent."}},
		"naming":              {Status: api.LanguageSupportPending, Reason: "Naming rules need Java-specific syntax and convention review."},
		"observability":       {Status: api.LanguageSupportPending, Reason: "Logging source rules need Java receiver/import coverage before being counted as supported."},
		"performance":         {Status: api.LanguageSupportPending, Reason: "Some Java performance/resource rules are supported, but remaining rules need per-rule classification."},
		"potential-bugs":      {Status: api.LanguageSupportPartial, Reason: "The detekt-ported lifecycle and package checks are Kotlin-only; many remaining potential-bugs rules encode Kotlin syntax or type semantics and need per-rule Java classification."},
		"privacy":             {Status: api.LanguageSupportPending, Reason: "Privacy source rules need Java receiver/import coverage before being counted as supported."},
		"release-engineering": {Status: api.LanguageSupportPartial, Reason: "Literal URL checks and project-shape checks have Java support; remaining source rules need Java parity review."},
		"resource-cost":       {Status: api.LanguageSupportPartial, Reason: "High-value Java resource-cost rules are supported, but remaining rules need per-rule parity review."},
		"security":            {Status: api.LanguageSupportPartial, Reason: "High-value Android security and literal credential Java rules are supported; remaining source rules need Java parity review."},
		"slack-lint":          {Status: api.LanguageSupportPartial, Reason: "slack-lints ports run on the languages their detectors check; Kotlin-only detectors (MoshiUsage, import aliases, MustUseNamedParams) do not run on Java, and each Java-capable port is checked against the Lint CLI on Java inputs."},
		"style":               {Status: api.LanguageSupportPartial, Reason: "detekt-ported style rules are Kotlin-only because detekt does not analyze Java; the remaining style rules encode Kotlin syntax or ktlint behavior and require explicit per-rule review."},
		"supply-chain":        {Status: api.LanguageSupportSupported, Evidence: []string{"Supply-chain checks are project and dependency based rather than Kotlin-source specific."}},
		"testing":             {Status: api.LanguageSupportPending, Reason: "Test-source rules need Java test-framework and syntax coverage before being counted as supported."},
		"testing-quality":     {Status: api.LanguageSupportPending, Reason: "Test-source rules need Java test-framework and syntax coverage before being counted as supported."},
	},
}

// JavaSupportReadiness returns the Java source support matrix, with Rules
// derived from the registered rules' own classifications.
func JavaSupportReadiness() JavaSupportMatrix {
	return JavaSupportMatrix{
		Version:         javaSupportReadiness.Version,
		ClosureCriteria: append([]string(nil), javaSupportReadiness.ClosureCriteria...),
		Infrastructure:  cloneLanguageSupportMap(javaSupportReadiness.Infrastructure),
		RuleSetDefaults: cloneLanguageSupportMap(javaSupportReadiness.RuleSetDefaults),
		Rules:           cloneLanguageSupportMap(javaSupportRuleOverrides(api.Registry)),
	}
}

// javaSupportRuleOverrides collects the explicit per-rule Java
// classification of every rule in registry, keyed by rule ID.
func javaSupportRuleOverrides(registry []*api.Rule) map[string]api.LanguageSupport {
	out := make(map[string]api.LanguageSupport)
	for _, r := range registry {
		if support, ok := explicitJavaSupport(r); ok {
			out[r.ID] = support
		}
	}
	return out
}

// explicitJavaSupport returns the rule's own Java classification: the
// api.Rule literal's LanguageSupport entry first (it wins in MetaForRule too),
// then the Meta() descriptor's.
func explicitJavaSupport(r *api.Rule) (api.LanguageSupport, bool) {
	if r == nil {
		return api.LanguageSupport{}, false
	}
	if support, ok := r.LanguageSupport[JavaLanguageSupportKey]; ok {
		return support, true
	}
	if len(r.LanguageSupport) > 0 {
		// MetaForRule ignores the descriptor's LanguageSupport when the
		// rule literal sets any; stay consistent with it.
		return api.LanguageSupport{}, false
	}
	support, ok := metaExtraFor(r).LanguageSupport[JavaLanguageSupportKey]
	return support, ok
}

// JavaSupportForRule returns the rule's own Java support classification,
// falling back to the rule's ruleset default when it has none.
func JavaSupportForRule(r *api.Rule) (api.LanguageSupport, bool) {
	if r == nil {
		return api.LanguageSupport{}, false
	}
	if support, ok := explicitJavaSupport(r); ok {
		return support, true
	}
	if support, ok := javaSupportReadiness.RuleSetDefaults[r.Category]; ok {
		return support, true
	}
	return api.LanguageSupport{}, false
}

func cloneLanguageSupportMap(in map[string]api.LanguageSupport) map[string]api.LanguageSupport {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]api.LanguageSupport, len(in))
	for key, support := range in {
		support.Evidence = append([]string(nil), support.Evidence...)
		support.Fixtures = append([]string(nil), support.Fixtures...)
		out[key] = support
	}
	return out
}
