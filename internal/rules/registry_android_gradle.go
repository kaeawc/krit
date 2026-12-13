package rules

import (
	api "github.com/kaeawc/krit/internal/rules/api"
)

func registerAndroidGradleRules() {

	// --- from android_gradle.go ---
	{
		r := &GradlePluginCompatibilityRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradlePluginCompatibility", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "GradleCompatibility",
			Brief:      "AGP version incompatible with Gradle version",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &StringIntegerRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "StringInteger", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "StringInteger",
			Brief:      "String should be int",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &RemoteVersionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "RemoteVersion", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "RemoteVersion",
			Brief:      "Non-deterministic dependency version (+ or latest)",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DynamicVersionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DynamicVersion", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "DynamicVersion",
			Brief:      "Dynamic dependency version with partial wildcard",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradleOldTargetAPIRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "OldTargetApi", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "OldTargetApi",
			Brief:      "targetSdkVersion below recommended minimum",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}, Threshold: 33}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ExpiredTargetSdkVersionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ExpiredTargetSdkVersion", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "ExpiredTargetSdkVersion",
			Brief:      "targetSdkVersion below enforced compliance floor",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}, Floor: defaultExpiredTargetSdkFloor}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DeprecatedDependencyRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DeprecatedDependency", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "DeprecatedDependency",
			Brief:      "Deprecated library dependency",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DuplicatePlatformClassesRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DuplicatePlatformClasses", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "DuplicatePlatformClasses",
			Brief:      "Dependency duplicates classes provided by the Android platform",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &MavenLocalRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "MavenLocal", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "MavenLocal",
			Brief:      "mavenLocal() causes unreproducible builds",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &MinSdkTooLowRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "MinSdkTooLow", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "MinSdkTooLow",
			Brief:      "minSdkVersion below recommended minimum",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}, Threshold: 21}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradleDeprecatedRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleDeprecated", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GradleDeprecated",
			Brief:      "Deprecated Gradle construct",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradleGetterRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleGetter", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "GradleGetter",
			Brief:      "Gradle implicit getter call",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GroovySetterInKotlinDslRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GroovySetterInKotlinDsl", RuleSetName: androidRuleSet, Sev: "error"},
			Brief:      "Groovy-style setter in a Kotlin DSL script",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "Krit",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradlePathRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradlePath", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GradlePath",
			Brief:      "Gradle path issues",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradleOverridesRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleOverrides", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GradleOverrides",
			Brief:      "Value overridden by Gradle build script",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ApplyPluginInKotlinDslRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ApplyPluginInKotlinDsl", RuleSetName: androidRuleSet, Sev: "error"},
			Brief:      "Legacy apply plugin in a Kotlin DSL script",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   7,
			Origin:     "Krit",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Aliases: []string{"GradleIdeError"},
			Needs:   api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &AndroidGradlePluginVersionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "AndroidGradlePluginVersion", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "AndroidGradlePluginVersion",
			Brief:      "AGP version too old",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &NewerVersionAvailableRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "NewerVersionAvailable", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "NewerVersionAvailable",
			Brief:      "Newer library version available",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &StringIntegerRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "StringShouldBeInt", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "StringShouldBeInt",
			Brief:      "String should be int",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &GradlePluginCompatibilityRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleCompatible", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "GradleCompatible",
			Brief:      "Incompatible Gradle versions",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &NewerVersionAvailableRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleDependency", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GradleDependency",
			Brief:      "Obsolete Gradle dependency",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DynamicVersionRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "GradleDynamicVersion", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "GradleDynamicVersion",
			Brief:      "Gradle dynamic version",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
}

func init() { registerAndroidGradleRules() }
