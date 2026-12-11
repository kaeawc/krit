package rules

import (
	api "github.com/kaeawc/krit/internal/rules/api"
)

func registerAndroidManifestSecurityRules() {

	// --- from android_manifest_security.go ---
	{
		r := &GrantAllUrisRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GrantAllUris", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GrantAllUris",
			Brief:      "Content provider shares everything",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   7,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &AllowBackupManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "AllowBackupManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "AllowBackup",
			Brief:      "Missing or true allowBackup attribute",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   3,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DebuggableManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DebuggableManifest", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "HardcodedDebugMode",
			Brief:      "Hardcoded value of android:debuggable in manifest",
			Category:   ALCSecurity,
			ALSeverity: ALSFatal,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DeepLinkMissingAutoVerifyRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DeepLinkMissingAutoVerify", RuleSetName: "security", Sev: "warning"},
			IssueID:    "DeepLinkMissingAutoVerify",
			Brief:      "Deep link intent filter missing autoVerify",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   7,
			Origin:     "Krit",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExportedWithoutPermissionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExportedWithoutPermission", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ExportedWithoutPermission",
			Brief:      "Exported component without required permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &MissingExportedFlagRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "MissingExportedFlag", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "IntentFilterExportedReceiver",
			Brief:      "Component with intent-filter missing android:exported (API 31+)",
			Category:   ALCSecurity,
			ALSeverity: ALSError,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExportedServiceManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExportedServiceManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ExportedService",
			Brief:      "Exported service does not require permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExportedReceiverManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExportedReceiverManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ExportedReceiver",
			Brief:      "Exported receiver does not require permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExportedContentProviderManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExportedContentProviderManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ExportedContentProvider",
			Brief:      "Exported content provider does not require permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &IllegalResourceRefManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "IllegalResourceRefManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "IllegalResourceRef",
			Brief:      "Name and version must be integer or string, not resource",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DeprecatedManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DeprecatedManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "Deprecated",
			Brief:      "Using deprecated resources",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   2,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExportedPreferenceActivityManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExportedPreferenceActivityManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ExportedPreferenceActivity",
			Brief:      "Exported PreferenceActivity is vulnerable to fragment injection",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &CleartextTrafficRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "CleartextTraffic", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "CleartextTraffic",
			Brief:      "usesCleartextTraffic enabled",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &BackupRulesRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "BackupRules", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "BackupRules",
			Brief:      "Missing backup configuration",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &InsecureBaseConfigurationManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "InsecureBaseConfigurationManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "InsecureBaseConfiguration",
			Brief:      "Missing networkSecurityConfig on API 28+",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &NetworkSecurityConfigDebugOverridesRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "NetworkSecurityConfigDebugOverrides", RuleSetName: "security", Sev: "warning"},
			IssueID:    "NetworkSecurityConfigDebugOverrides",
			Brief:      "Debug overrides in release network security config",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   7,
			Origin:     "Krit",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &UnprotectedSMSBroadcastReceiverManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "UnprotectedSMSBroadcastReceiverManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "UnprotectedSMSBroadcastReceiver",
			Brief:      "SMS receiver without permission protection",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &UnsafeProtectedBroadcastReceiverManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "UnsafeProtectedBroadcastReceiverManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "UnsafeProtectedBroadcastReceiver",
			Brief:      "Exported receiver for protected broadcast without permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &UseCheckPermissionManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "UseCheckPermissionManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "UseCheckPermission",
			Brief:      "Exported service with sensitive action but no permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ProtectedPermissionsManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ProtectedPermissionsManifest", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "ProtectedPermissions",
			Brief:      "Using system app permission",
			Category:   ALCSecurity,
			ALSeverity: ALSError,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ServiceExportedManifestRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ServiceExportedManifest", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "ServiceExported",
			Brief:      "Exported service does not require permission",
			Category:   ALCSecurity,
			ALSeverity: ALSWarning,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsManifest, AndroidDeps: uint32(AndroidDepManifest), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
}

func init() { registerAndroidManifestSecurityRules() }
