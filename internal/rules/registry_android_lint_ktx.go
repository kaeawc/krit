package rules

// registerAndroidLintKtxChecks registers the Android Lint 32.4.1 UseKtx check.
func registerAndroidLintKtxChecks() {
	ktx := &UseKtxRule{AndroidRule: lintAndroidRule("UseKtx", "Use KTX extension function", ALCProductivity, ALSWarning, 6)}
	registerLintRule(ktx.AndroidRule, ktx, ktx.Confidence(), ktx.check, useKtxNodeTypes, 0, nil)
}

func init() { registerAndroidLintKtxChecks() }
