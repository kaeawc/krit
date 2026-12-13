package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *StringEscapingRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "StringEscaping", RuleSet: "android-lint", DefaultActive: true}
}

func (r *InvalidNavigationRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "InvalidNavigation", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"An included graph is looked up in the res directory being checked; one defined only in another source set or module is skipped (Lint looks across the module's source sets).",
		}}
}

func (r *ValidRestrictionsRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ValidRestrictions", RuleSet: "android-lint", DefaultActive: true}
}

func (r *ValidActionsXMLRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ValidActionsXml", RuleSet: "android-lint", DefaultActive: false,
		OptInReason: api.OptInReasonAndroidOnly,
		KnownLimitations: []string{
			"The registration check reads the module's own manifests (the res directory's source set and main) instead of the merged manifest, so a `<meta-data>` contributed by a library or a variant manifest elsewhere is not seen; an `<application>` without child elements is not checked.",
		}}
}

func (r *RelativeClassResolutionRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "RelativeClassResolution", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The namespace and applicationId come from literal `namespace` / `applicationId` assignments in the module's build script (or the manifest package); values set through variables, flavors or convention plugins are not seen, and the check is skipped without a namespace.",
		}}
}
