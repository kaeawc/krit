package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *UseRequireInsteadOfGetRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UseRequireInsteadOfGet", RuleSet: "android-lint", DefaultActive: true,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/androidx_fragment_misc_test.go"}}},
	}
}

func (r *UseGetLayoutInflaterRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UseGetLayoutInflater", RuleSet: "android-lint", DefaultActive: true}
}

func (r *DialogFragmentCallbacksDetectorRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "DialogFragmentCallbacksDetector", RuleSet: "android-lint", DefaultActive: true}
}

func (r *DetachAndAttachSameFragmentRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "DetachAndAttachSameFragment", RuleSet: "android-lint", DefaultActive: true}
}
