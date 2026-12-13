package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *ScopedStorageRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ScopedStorage", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Each AndroidManifest.xml is checked with its own module's target SDK and its own MANAGE_EXTERNAL_STORAGE and requestLegacyExternalStorage declarations; Lint reads the main project's merged manifest.",
		}}
}

func (r *SelectableTextRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "SelectableText", RuleSet: "android-lint", DefaultActive: false, OptInReason: api.OptInReasonAndroidOnly}
}

func (r *CustomSplashScreenRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "CustomSplashScreen", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The supertype chain is followed through same-file classes, the resolver and known framework and AndroidX subclasses of Activity, Fragment and View; a class whose chain leaves those is not reported.",
		},
		LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportSupported, Fixtures: []string{"tests/fixtures/android-lint/CustomSplashScreen/positive"}}},
	}
}

func (r *VectorDrawableCompatRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "VectorDrawableCompat", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"minSdk and vectorDrawables.useSupportLibrary are read from literal values in the module's build script (`useSupportLibrary = true`, Groovy `useSupportLibrary true` or `setUseSupportLibrary(true)`); a module without a literal minSdk, or with a useSupportLibrary value that is not a literal, is not checked. The module path in the message comes from the nearest settings script in or up to seven directories above the module, and is `build.gradle` without one.",
			"A layout is matched only against vector drawables of its own res directory; Lint also finds them in dependency modules and sibling source sets.",
		}}
}

func (r *TranslucentOrientationRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "TranslucentOrientation", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Themes set at runtime with setTheme() in an activity are not followed.",
		}}
}

func (r *MissingMediaBrowserServiceIntentFilterRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "MissingMediaBrowserServiceIntentFilter", RuleSet: "android-lint", DefaultActive: false,
		OptInReason: api.OptInReasonAndroidOnly,
		KnownLimitations: []string{
			"Each main AndroidManifest.xml is checked on its own: a MediaBrowserService intent-filter declared in another source set's manifest or in a dependency's manifest is not seen, as in Lint's per-module analysis.",
		}}
}
