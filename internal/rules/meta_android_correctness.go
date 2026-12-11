// Descriptor metadata for internal/rules/android_correctness.go.

package rules

import api "github.com/kaeawc/krit/internal/rules/api"

func (r *AssertRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "Assert",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *CheckResultRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "CheckResult",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/android_correctness_test.go"}}},
	}
}

func (r *CommitPrefEditsRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "CommitPrefEdits",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/android_correctness_test.go"}}},
	}
}

func (r *CommitTransactionRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "CommitTransaction",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/android_correctness_test.go"}}},
	}
}

func (r *DefaultLocaleRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "DefaultLocale",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/android_correctness_test.go"}}},
	}
}

func (r *RegisteredRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "Registered",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *SQLiteStringRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "SQLiteString",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *ScrollViewCountRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "ScrollViewCount",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *SetTextI18nRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "SetTextI18n",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportPending, Reason: "Kotlin call_expression coverage only; Java method_invocation parity for TextView/Button receivers still needs implementation."}},
	}
}

func (r *ShiftFlagsRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "ShiftFlags",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *SimpleDateFormatRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "SimpleDateFormat",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"internal/rules/android_correctness_test.go"}}},
	}
}

func (r *StopShipRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "StopShip",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *UniqueConstantsRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            "UniqueConstants",
		RuleSet:       "android-lint",
		DefaultActive: false,
		OptInReason:   api.OptInReasonAndroidOnly,
	}
}

func (r *WrongCallRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "WrongCall",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportPending, Reason: "Kotlin call_expression coverage only; Java method_invocation parity for View subclass receivers still needs implementation."}},
	}
}

func (r *WrongThreadRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:              "WrongThread",
		RuleSet:         "android-lint",
		DefaultActive:   false,
		OptInReason:     api.OptInReasonAndroidOnly,
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportPending, Reason: "Kotlin function_declaration coverage only; Java method_declaration parity for thread annotations still needs implementation."}},
	}
}
