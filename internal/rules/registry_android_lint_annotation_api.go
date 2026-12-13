package rules

// registerAndroidLintAnnotationAPIChecks registers the Android Lint 32.4.1 RequiresFeature, RequiresWindowSdk and
// HalfFloat checks.
func registerAndroidLintAnnotationAPIChecks() {
	feature := &RequiresFeatureRule{AndroidRule: lintAndroidRule("RequiresFeature", "Requires Feature", ALCCorrectness, ALSWarning, 6)}
	registerLintRule(feature.AndroidRule, feature, feature.Confidence(), feature.check, annotationAPINodeTypes, 0, nil)

	window := &RequiresWindowSdkRule{AndroidRule: lintAndroidRule("RequiresWindowSdk",
		"API requires a `WindowSdkExtensions.extensionVersion` check", ALCCorrectness, ALSError, 6)}
	registerLintRule(window.AndroidRule, window, window.Confidence(), window.check, annotationAPINodeTypes, 0, nil)

	half := &HalfFloatRule{AndroidRule: lintAndroidRule("HalfFloat", "Incorrect Half Float", ALCCorrectness, ALSError, 3)}
	registerLintRule(half.AndroidRule, half, half.Confidence(), half.check, halfFloatNodeTypes, 0, nil)
}

func init() { registerAndroidLintAnnotationAPIChecks() }
