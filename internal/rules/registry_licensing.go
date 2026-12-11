package rules

import (
	"fmt"

	api "github.com/kaeawc/krit/internal/rules/api"
)

func registerLicensingRules() {

	// --- from licensing.go ---
	{
		r := &CopyrightYearOutdatedRule{
			BaseRule:         BaseRule{RuleName: "CopyrightYearOutdated", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects stale copyright years in file header comments."},
			RecentYearCutoff: recentCopyrightYearCutoff,
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsLinePass, Fix: api.FixCosmetic, Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &MissingSpdxIdentifierRule{
			BaseRule:       BaseRule{RuleName: "MissingSpdxIdentifier", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects file header comments that are missing a SPDX license identifier."},
			RequiredPrefix: spdxIdentifierPrefix,
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsLinePass, Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &LgplStaticLinkingInApkRule{
			BaseRule: BaseRule{RuleName: "LgplStaticLinkingInApk", RuleSetName: licensingRuleSet, Sev: "warning", Desc: "Detects Android application modules that statically link known-LGPL dependencies into the APK."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &NoticeFileOutOfDateRule{
			BaseRule: BaseRule{RuleName: "NoticeFileOutOfDate", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects projects whose NOTICE file is missing required attribution for declared dependencies."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.StringListOption(api.StringListOptionSpec[NoticeFileOutOfDateRule]{
					Name:        "noticeRequiredArtifacts",
					Default:     []string{},
					Description: "Gradle coordinates (group:name) whose attribution text must appear in NOTICE.",
					Apply:       func(r *NoticeFileOutOfDateRule, v []string) { r.NoticeRequiredArtifacts = v },
				}),
			},
		})
	}
	{
		r := &OssLicensesNotIncludedInAndroidRule{
			BaseRule: BaseRule{RuleName: "OssLicensesNotIncludedInAndroid", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects Android app modules with implementation dependencies but no attribution surface (oss-licenses-plugin or LICENSE file)."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &DependencyLicenseIncompatibleRule{
			BaseRule: BaseRule{RuleName: "DependencyLicenseIncompatible", RuleSetName: licensingRuleSet, Sev: "warning", Desc: "Detects external dependencies whose license is incompatible with the project's declared license."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.StringOption(api.StringOptionSpec[DependencyLicenseIncompatibleRule]{
					Name:        "projectLicense",
					Default:     "",
					Description: "SPDX license identifier for the project; dependencies with licenses incompatible with this are flagged.",
					Apply:       func(r *DependencyLicenseIncompatibleRule, v string) { r.ProjectLicense = v },
				}),
			},
		})
	}
	{
		r := &OptInMarkerNotRecognisedRule{
			BaseRule: BaseRule{RuleName: "OptInMarkerNotRecognised", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects @OptIn marker classes not in the embedded well-known markers list."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"annotation"}, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.StringListOption(api.StringListOptionSpec[OptInMarkerNotRecognisedRule]{
					Name:        "additionalMarkers",
					Default:     []string{},
					Description: "Additional OptIn marker class names (simple or fully-qualified) to treat as recognised.",
					Apply:       func(r *OptInMarkerNotRecognisedRule, v []string) { r.AdditionalMarkers = v },
				}),
			},
		})
	}
	{
		r := &OptInMarkerExposedPubliclyRule{
			BaseRule: BaseRule{RuleName: "OptInMarkerExposedPublicly", RuleSetName: "libraries", Sev: "warning", Desc: "Detects public API declarations annotated directly with an opt-in marker, which propagates the opt-in requirement to callers."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"annotation"}, Confidence: r.Confidence(), Implementation: r,
			LanguageSupport: map[string]api.LanguageSupport{JavaLanguageSupportKey: {Status: api.LanguageSupportNotApplicable, Reason: "@OptIn is a Kotlin-only construct; Java has no equivalent annotation."}},
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				name := annotationFinalName(file, idx)
				// @OptIn(...) CONSUMES the requirement locally and does NOT
				// propagate; it is the mechanism for NOT exposing the marker.
				// Only a propagating marker applied DIRECTLY to a public
				// declaration exposes the requirement to callers. The embedded
				// well-known set covers library markers; `additionalMarkers`
				// lets a project register its own @RequiresOptIn markers.
				if !isPropagatingOptInMarkerName(name) && !r.markerInAdditional(name) {
					return
				}
				if isProjectTestFile(ctx, file.Path) {
					return
				}
				// The library that defines a well-known marker applies it to
				// its own public API on purpose.
				if !r.markerInAdditional(name) && optInMarkerOwnedByFile(file, name) {
					return
				}
				decl, ok := optInAnnotationTarget(file, idx)
				if !ok {
					return
				}
				// A member of a private or internal class is not reachable by callers outside the module.
				if !libraryEffectivelyPublic(file, decl) {
					return
				}
				if optInMarkerIsAcknowledged(file, decl, name) {
					return
				}
				ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					fmt.Sprintf("@%s on a public declaration propagates the opt-in requirement to callers. Restrict the declaration's visibility or wrap the experimental usage behind a non-experimental API.", name)))
			},
			DefaultActive: true,
			Options: []api.ConfigOption{
				api.StringListOption(api.StringListOptionSpec[OptInMarkerExposedPubliclyRule]{
					Name:        "additionalMarkers",
					Default:     []string{},
					Description: "Additional propagating opt-in marker class names (simple or fully-qualified) — e.g. a project's own @RequiresOptIn markers — to flag when exposed on public API.",
					Apply:       func(r *OptInMarkerExposedPubliclyRule, v []string) { r.AdditionalMarkers = v },
				}),
			},
		})
	}
	{
		r := &OptInWithoutJustificationRule{
			BaseRule: BaseRule{RuleName: "OptInWithoutJustification", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects @OptIn annotations whose declaration has no preceding KDoc explaining why opting in is safe."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"annotation"}, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &SuppressedWarningWithoutJustificationRule{
			BaseRule: BaseRule{RuleName: "SuppressedWarningWithoutJustification", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects @Suppress annotations whose declaration has no preceding KDoc explaining why silencing the warning is safe."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"annotation"}, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &RequiresOptInWithoutMessageRule{
			BaseRule: BaseRule{RuleName: "RequiresOptInWithoutMessage", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects @RequiresOptIn annotations that omit a message argument explaining why callers must opt in."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"annotation"}, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &RequiresOptInWithoutLevelRule{
			BaseRule: BaseRule{RuleName: "RequiresOptInWithoutLevel", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects custom @RequiresOptIn annotation classes that omit an explicit level = WARNING|ERROR argument."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration"}, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
		})
	}
	{
		r := &SpdxIdentifierMismatchWithProjectRule{
			BaseRule: BaseRule{RuleName: "SpdxIdentifierMismatchWithProject", RuleSetName: licensingRuleSet, Sev: "warning", Desc: "Detects file SPDX identifiers that disagree with the project's configured license."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsLinePass, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.StringOption(api.StringOptionSpec[SpdxIdentifierMismatchWithProjectRule]{
					Name:        "projectLicense",
					Default:     "",
					Description: "SPDX license identifier for the project; file headers whose SPDX id differs from this are flagged.",
					Apply:       func(r *SpdxIdentifierMismatchWithProjectRule, v string) { r.ProjectLicense = v },
				}),
			},
		})
	}
	{
		r := &SpdxIdentifierInvalidRule{
			BaseRule: BaseRule{RuleName: "SpdxIdentifierInvalid", RuleSetName: licensingRuleSet, Sev: "warning", Desc: "Detects file header SPDX-License-Identifier values that are not recognised SPDX short IDs."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsLinePass, Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.StringListOption(api.StringListOptionSpec[SpdxIdentifierInvalidRule]{
					Name:        "additionalIdentifiers",
					Default:     []string{},
					Description: "Additional SPDX identifiers (or exceptions) to treat as recognised.",
					Apply:       func(r *SpdxIdentifierInvalidRule, v []string) { r.AdditionalIdentifiers = v },
				}),
			},
		})
	}
	{
		r := &DependencyLicenseUnknownRule{
			BaseRule: BaseRule{RuleName: "DependencyLicenseUnknown", RuleSetName: licensingRuleSet, Sev: "info", Desc: "Detects external dependencies not present in the embedded license registry."},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsGradle, AndroidDeps: uint32(AndroidDepGradle), Confidence: r.Confidence(), Implementation: r,
			Check:         r.check,
			DefaultActive: false,
			OptInReason:   api.OptInReasonDomainSpecific,
			Options: []api.ConfigOption{
				api.BoolOption(api.BoolOptionSpec[DependencyLicenseUnknownRule]{
					Name:        "requireVerification",
					Default:     false,
					Description: "Require external dependencies to exist in the embedded license api.",
					Apply:       func(r *DependencyLicenseUnknownRule, v bool) { r.RequireVerification = v },
				}),
			},
		})
	}
}

func init() { registerLicensingRules() }
