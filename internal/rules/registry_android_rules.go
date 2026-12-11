package rules

import (
	"fmt"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func registerAndroidRules() {

	// --- from android.go ---
	{
		r := &ContentDescriptionRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "ContentDescription", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "ContentDescription", Brief: "Image without contentDescription",
			Category: ALCAccessibility, ALSeverity: ALSWarning, Priority: 3,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				name := flatCallExpressionName(file, idx)
				if name != "Image" && name != "Icon" {
					return
				}
				// Only the Compose Image and Icon composables, not same-named project functions.
				if !composeContentDescriptionImported(file, name) {
					return
				}
				navExpr, args := flatCallExpressionParts(file, idx)
				if navExpr != 0 {
					return
				}
				if flatNamedValueArgument(file, args, "contentDescription") != 0 {
					return
				}
				// contentDescription is the second positional parameter of both composables.
				if second := flatPositionalValueArgument(file, args, 1); second != 0 && flatValueArgumentLabel(file, second) == "" {
					return
				}
				ctx.EmitAt(callLine(file, idx), callCol(file, idx),
					"Image/Icon without contentDescription. Provide a description for accessibility.")
			},
		})
	}
	{
		r := &ObsoleteLayoutParamsRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "ObsoleteLayoutParam", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "ObsoleteLayoutParam", Brief: "Obsolete layout params",
			Category: ALCPerformance, ALSeverity: ALSWarning, Priority: 6,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			NodeTypes:  []string{"call_expression"},
			Needs:      api.NeedsTypeInfo | api.NeedsOracleCallTargets,
			Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				name, replacement, ok := obsoleteComposeModifierCall(ctx, idx)
				if !ok {
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Obsolete Compose layout modifier '"+name+"' was renamed to '"+replacement+"' in Compose 1.0.")
			},
		})
	}
	{
		r := &ViewHolderRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "ViewHolder", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "ViewHolder", Brief: "Unconditional layout inflation in Adapter.getView",
			Category: ALCPerformance, ALSeverity: ALSWarning, Priority: 5,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: checkViewHolder,
		})
	}
	{
		r := &HardcodedTextRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "HardcodedText", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "HardcodedText", Brief: "Hardcoded text",
			Category: ALCCorrectness, ALSeverity: ALSWarning, Priority: 5,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &LogDetectorRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "LogConditional", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "LogConditional", Brief: "Unconditional logging calls that perform message work",
			Category: ALCPerformance, ALSeverity: ALSWarning, Priority: 5,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes:  []string{"call_expression"},
			Needs:      api.NeedsTypeInfo,
			Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				// Test sources frequently log without guards on purpose
				// (debugging assertion failures, JUnit/Robolectric output).
				// Skip them to match user expectations and AOSP lint behavior.
				if isProjectTestFile(ctx, file.Path) {
					return
				}
				if !logCallIsAndroidLog(ctx, idx) {
					return
				}
				if !logMessageDoesWorkFlat(ctx, idx) || logCallIsConditionalFlat(file, idx) {
					return
				}
				ctx.EmitAt(calleeLine(file, idx), calleeCol(file, idx),
					fmt.Sprintf("The log call Log.%s(...) should be conditional: surround with `if (Log.isLoggable(...))` or `if (BuildConfig.DEBUG) { ... }`", flatCallExpressionName(file, idx)))
			},
		})
	}
	{
		r := &SdCardPathRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "SdCardPath", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "SdCardPath", Brief: "Hardcoded reference to /sdcard",
			Category: ALCCorrectness, ALSeverity: ALSWarning, Priority: 6,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev),
			NodeTypes: []string{"string_literal"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava},
			Check:     func(ctx *api.Context) { checkSdCardPath(ctx) },
		})
	}
	{
		r := &WakelockRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "Wakelock", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "Wakelock", Brief: "Incorrect WakeLock usage",
			Category: ALCPerformance, ALSeverity: ALSWarning, Priority: 9,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes:  []string{"call_expression"},
			Needs:      api.NeedsTypeInfo | api.NeedsOracleCallTargets,
			Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				// Lint does not analyze test sources, where acquire() is a mock verification.
				if isProjectTestFile(ctx, file.Path) {
					return
				}
				if wakeLockReleaseInActivityOnDestroy(ctx, idx) {
					ctx.EmitAt(calleeLine(file, idx), calleeCol(file, idx),
						"Wakelocks should be released in `onPause`, not `onDestroy`")
					return
				}
				if !wakeLockAcquireCall(ctx, idx) {
					return
				}
				// acquire(timeout) releases itself when the timeout expires.
				if _, args := flatCallExpressionParts(file, idx); args != 0 && file.FlatNamedChildCount(args) > 0 {
					return
				}
				fn, ok := flatEnclosingFunction(file, idx)
				if !ok {
					return
				}
				// A lock reached through a parameter is the caller's to release.
				if wakeLockReceiverIsParameter(file, idx) {
					return
				}
				foundRelease := false
				scope := wakeLockReleaseScope(file, idx, fn)
				classWide := scope != fn
				file.FlatWalkNodes(scope, "call_expression", func(call uint32) {
					if foundRelease || call == idx {
						return
					}
					// Across methods, a release of a same-named local is a different lock.
					if wakeLockReleaseCallOnSameReceiver(ctx, idx, call) && (!classWide || !wakeLockReleaseNamesShadow(file, call)) {
						foundRelease = true
					}
				})
				if foundRelease {
					return
				}
				ctx.EmitAt(calleeLine(file, idx), calleeCol(file, idx),
					"WakeLock acquired without release. Ensure WakeLock.release() is called.")
			},
		})
	}
	{
		r := &SetJavaScriptEnabledRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "SetJavaScriptEnabled", RuleSetName: androidRuleSet, Sev: "warning"},
			IssueID:  "SetJavaScriptEnabled", Brief: "Using setJavaScriptEnabled",
			Category: ALCSecurity, ALSeverity: ALSWarning, Priority: 6,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"call_expression", "method_invocation", "assignment"},
			Needs:     api.NeedsTypeInfo | api.NeedsOracleCallTargets,
			Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava}, Confidence: api.ConfidenceHigher, Implementation: r,
			JavaFacts:         &api.JavaFactProfile{ReceiverTypesForCallees: []string{"setJavaScriptEnabled"}},
			NeedsLibraryFacts: true,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				switch file.FlatType(idx) {
				case "call_expression":
					if !setJavaScriptEnabledCall(ctx, idx) {
						return
					}
					args := flatCallKeyArguments(file, idx)
					firstArg := flatPositionalValueArgument(file, args, 0)
					if firstArg == 0 {
						return
					}
					// Lint's ConstantEvaluator folds the value: a constant or `!false` enables JavaScript too.
					if on, known := lintEvalBool(file, flatValueArgumentExpression(file, firstArg)); !known || !on {
						return
					}
				case "method_invocation":
					if !setJavaScriptEnabledJavaCall(ctx, idx) {
						return
					}
				case "assignment":
					if !webSettingsAssignmentTarget(ctx, idx) {
						return
					}
					if on, known := lintEvalBool(file, assignmentRHS(file, idx)); !known || !on {
						return
					}
				default:
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Using `setJavaScriptEnabled` can introduce XSS vulnerabilities into your application, review carefully")
			},
		})
	}
	{
		r := &PrivateKeyRule{AndroidRule: AndroidRule{
			BaseRule: BaseRule{RuleName: "PackagedPrivateKey", RuleSetName: androidRuleSet, Sev: "error"},
			IssueID:  "PackagedPrivateKey", Brief: "Packaged private key",
			Category: ALCSecurity, ALSeverity: ALSFatal, Priority: 8,
			Origin: "AOSP Android Lint",
		}}
		api.Register(&api.Rule{ID: r.RuleName, Category: r.RuleSetName, Description: r.Description(), Sev: api.Severity(r.Sev), Needs: api.NeedsLinePass, Confidence: r.Confidence(), Implementation: r, Check: r.check})
	}
}

func init() { registerAndroidRules() }

// composeContentDescriptionImported reports whether the file imports the Compose Image or Icon composable named name.
func composeContentDescriptionImported(file *scanner.File, name string) bool {
	candidates := []string{"androidx.compose.foundation.Image"}
	if name == "Icon" {
		candidates = []string{"androidx.compose.material.Icon", "androidx.compose.material3.Icon"}
	}
	for _, fqn := range candidates {
		if fileFactsCache().Imports(file).HasFQN(fqn) {
			return true
		}
	}
	return false
}
