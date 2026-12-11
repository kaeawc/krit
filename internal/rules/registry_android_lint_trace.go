package rules

// registerAndroidLintTraceChecks registers the Android Lint 32.4.1 UnclosedTrace check.
func registerAndroidLintTraceChecks() {
	trace := &UnclosedTraceRule{AndroidRule: lintAndroidRule("UnclosedTrace", "Incorrect trace section usage",
		ALCCorrectness, ALSWarning, 2)}
	registerLintRule(trace.AndroidRule, trace, trace.Confidence(), trace.check, lintCallNodeTypes[:2], 0, nil)
}

func init() { registerAndroidLintTraceChecks() }
