package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *MissingOnPlayFromSearchRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "MissingOnPlayFromSearch", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The car application <meta-data> is read from the manifest of the res directory's source set and the module's main manifest, not from the merged manifest; the descriptor it names must be in the same res directory.",
			"The MediaSession.Callback or MediaSessionCompat.Callback superclass is resolved from imports, wildcard imports, qualified names and classes declared in the project sources. A superclass from a library, or one only type information could prove, is a known false negative.",
			"onPlayFromSearch parameters are matched by their written types (String and Bundle, simple or qualified); a type alias for either is not followed.",
		},
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported,
			Fixtures: []string{"tests/fixtures/android-lint/MissingOnPlayFromSearch/positive"}}},
	}
}
