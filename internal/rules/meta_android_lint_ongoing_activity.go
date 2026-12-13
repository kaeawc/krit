package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *ActivityIconColorRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ActivityIconColor", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The setAnimatedIcon or setStaticIcon receiver must be proven an androidx.wear.ongoing.OngoingActivity.Builder from source: a builder constructor (imported, star-imported or qualified), a chain of builder methods on one, a variable declared or initialized as one, or the receiver of an apply, run or with lambda around an unqualified call. A builder that only type information could prove is a known false negative.",
			"The argument must be an R.<type>.<name> reference; a resource ID held in a variable or returned by a function is not followed. Like Lint, the resource is matched by name alone.",
			"Icons are read from the drawable and mipmap folders of the module's res directories. PNG, JPEG and GIF bitmaps are decoded; WebP and other formats, on which Lint's ImageIO has no reader, are skipped.",
		},
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported,
			Fixtures: []string{"tests/fixtures/android-lint/ActivityIconColor/positive"}}},
	}
}
