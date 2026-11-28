package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *RequiresFeatureRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "RequiresFeature", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The annotated APIs are androidx.webkit 1.18.0's (read only when the module depends on androidx.webkit, as Lint reads them from the AAR) and @RequiresFeature methods declared in the same file. An API declared in another project file or another library is not known.",
			"Checks that count, as in Lint: an enclosing if, when entry, ternary or && / || whose condition calls the enforcement method with the feature's name (a literal, a WebViewFeature constant or a same-file constant), negations, an earlier `if (!check) return` in the function, a same-file helper whose single expression is a check (taking the name as its one parameter or none), and a lambda passed to a same-file function that runs it inside a check. A lambda passed to a function declared elsewhere, other than a standard-library one, is treated as checked. Like Lint, a Boolean local holding a check does not count.",
		}}
}

func (r *RequiresWindowSdkRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "RequiresWindowSdk", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The annotated APIs are androidx.window 1.5.1's, read only when the module depends on androidx.window. The receiver must be proven in source: a declared type, a constructor or a getInstance / getOrCreate factory.",
			"Levels come from the nearest enclosing @RequiresWindowSdkExtension declaration, if branch or && / || on a WindowSdkExtensions extension-version comparison, as in Lint; when entries and early returns do not count. Unlike Lint 32.4.1, which does not resolve it, Kotlin's `extensionVersion` property counts like Java's getExtensionVersion(). An upper-bound check (`< N`) around the use is not reported.",
		}}
}

func (r *HalfFloatRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "HalfFloat", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Half-float values are android.util.Half's members and the @HalfFloat parameters, functions, properties and fields declared in the same file. Lint reports a use as often as it visits it, so a half-float argument of a Half method can be reported twice at one place.",
			"Widening is reported only where each enclosing expression's type is known from source: arithmetic, unary minus, string concatenation and templates, Kotlin number conversions, hashCode / compareTo / toString, returns, Java array initializers and calls of android.util.Half or same-file functions. Kotlin local declarations, assignments, if / when branches, lambdas and calls of other functions (println, listOf, Math.abs) are not followed, though Lint reports some of them through UAST types.",
		}}
}
