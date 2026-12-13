package rules

import (
	api "github.com/kaeawc/krit/internal/rules/api"
)

func registerAndroidResourceIDsRules() {

	// --- from android_resource_ids.go ---
	{
		r := &UnknownIDResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "UnknownId", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "UnknownId",
			Brief:      "Layout references an id that is not defined anywhere",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DuplicateIDsResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DuplicateIdsResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "DuplicateIds",
			Brief:      "Duplicate android:id in layout",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   7,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &InvalidIDResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "InvalidIdResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "InvalidId",
			Brief:      "Malformed android:id value",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &MissingIDResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "MissingIdResource", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "MissingId",
			Brief:      "Fragments should specify an id or tag",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &IDTypePrefixMismatchResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "IdTypePrefixMismatchResource", RuleSetName: androidRuleSet, Sev: "warning"},
			Brief:      "View id prefix suggests a different view type",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "Krit",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Aliases: []string{"CutPasteIdResource"},
			Needs:   api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &DuplicateIncludedIDsResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "DuplicateIncludedIdsResource", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "DuplicateIncludedIds",
			Brief:      "Duplicate ids across included layouts",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &MissingPrefixResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "MissingPrefixResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "MissingPrefix",
			Brief:      "Attribute missing android: namespace prefix",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &NamespaceTypoResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "NamespaceTypoResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "NamespaceTypo",
			Brief:      "Misspelled namespace URI",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &ResAutoResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "ResAutoResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "ResAuto",
			Brief:      "Namespace used in resource files should be res-auto",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &UnusedNamespaceResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "UnusedNamespaceResource", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "UnusedNamespace",
			Brief:      "Unused namespace",
			Category:   ALCPerformance,
			ALSeverity: ALSWarning,
			Priority:   4,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &RedundantNamespaceResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "RedundantNamespaceResource", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "RedundantNamespace",
			Brief:      "Redundant namespace",
			Category:   ALCPerformance,
			ALSeverity: ALSWarning,
			Priority:   1,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &IllegalResourceRefResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "IllegalResourceRefResource", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:    "IllegalResourceRef",
			Brief:      "Name is not a valid resource reference format",
			Category:   ALCCorrectness,
			ALSeverity: ALSWarning,
			Priority:   8,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &WrongCaseResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "WrongCaseResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "WrongCase",
			Brief:      "Wrong case in view tag",
			Category:   ALCCorrectness,
			ALSeverity: ALSFatal,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &WrongFolderResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "WrongFolderResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "WrongFolder",
			Brief:      "Resource file in the wrong res folder",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &InvalidResourceFolderResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "InvalidResourceFolderResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "InvalidResourceFolder",
			Brief:      "Invalid resource folder name",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   6,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &AppCompatResourceRule{AndroidRule: AndroidRule{
			BaseRule:   BaseRule{RuleName: "AppCompatResource", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:    "AppCompatResource",
			Brief:      "Using android:showAsAction instead of app:showAsAction",
			Category:   ALCCorrectness,
			ALSeverity: ALSError,
			Priority:   5,
			Origin:     "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			Needs: api.NeedsResources, AndroidDeps: uint32(r.AndroidDependencies()), Confidence: r.Confidence(), Implementation: r,
			NeedsLibraryFacts: true,
			Check:             r.check,
		})
	}
}

func init() { registerAndroidResourceIDsRules() }
