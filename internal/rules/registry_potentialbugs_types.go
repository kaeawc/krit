package rules

import (
	"fmt"
	"strings"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func registerPotentialbugsTypesRules() {

	// --- from potentialbugs_types.go ---
	{
		r := &AvoidReferentialEqualityRule{
			BaseRule:              BaseRule{RuleName: "AvoidReferentialEquality", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects usage of referential equality operators === or !== which compare object identity instead of value."},
			ForbiddenTypePatterns: []string{"kotlin.String"},
		}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"equality_expression"}, Confidence: api.ConfidenceMedium, Fix: api.FixSemantic, Implementation: r,
			Needs: api.NeedsResolver,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				left, op, right := equalityOperands(file, idx)
				if op == 0 {
					return
				}
				opType := file.FlatType(op)
				if opType != "===" && opType != "!==" {
					return
				}
				if left == 0 || right == 0 {
					return
				}
				// Skip null checks (referential against null is intentional).
				if file.FlatType(referentialEqualityUnwrapParentheses(file, left)) == "null" || file.FlatType(referentialEqualityUnwrapParentheses(file, right)) == "null" {
					return
				}
				// `this === other` inside equals() is idiomatic identity shortcut.
				if file.FlatType(left) == "this_expression" && isInsideEqualsMethodFlatType(file, idx) {
					return
				}
				// Same-instance short circuits (`x === this`, `x === original`, `f(x) === x`) check for "unchanged".
				if looksLikeSameInstanceShortCircuit(file, left, right) {
					return
				}
				// Under a boolean expression that already calls an equals-family
				// method, the referential compare is the short-circuit fast path.
				if enclosingBoolExprHasEqualsCall(file, idx, equalsFamilyCallNames) {
					return
				}
				// Comparator/Comparable implementations commonly short-circuit
				// identical object references before doing deeper ordering work.
				if isComparatorIdentityFastPath(file, idx) {
					return
				}
				// Enum constants — the identity compare is correct.
				if looksLikeEnumConstantRef(file.FlatNodeText(left)) || looksLikeEnumConstantRef(file.FlatNodeText(right)) {
					return
				}
				// Sentinel singleton objects are intentionally compared by identity.
				if looksLikeSentinelObjectRef(file, left) || looksLikeSentinelObjectRef(file, right) {
					return
				}
				// Android view identity checks are intentional even when type
				// information is unavailable.
				if looksLikeViewIdentityCheck(file, left, right) {
					return
				}
				// Local aliases to singleton sentinels are still identity
				// checks against the sentinel instance.
				if looksLikeSentinelAliasRef(file, left) || looksLikeSentinelAliasRef(file, right) {
					return
				}
				// Delegate/state fields are often compared by identity against
				// the active local/parameter instance.
				if looksLikeThisFieldIdentityCheck(file, left, right) {
					return
				}
				// Iteration lambdas sometimes use identity to find the current
				// object instance, not an equal value.
				if looksLikeIterationIdentityCheck(file, idx, left, right) {
					return
				}
				// Indexed buffers, singleton companion objects, and cleanup guards
				// intentionally rely on object identity.
				if looksLikeArrayElementIdentityCheck(file, left, right) ||
					looksLikeSingletonTypeIdentityCheck(file, left, right) ||
					looksLikeResourceCleanupIdentityGuard(file, idx, opType) {
					return
				}
				compiled := r.compiledPatterns()
				if len(compiled) == 0 {
					return
				}
				leftFQN, rightFQN := "", ""
				leftNullable, rightNullable := false, false
				if ctx.Resolver != nil {
					leftType := ctx.Resolver.ResolveFlatNode(left, file)
					rightType := ctx.Resolver.ResolveFlatNode(right, file)
					leftFQN = referentialEqualityResolvedFQN(leftType)
					rightFQN = referentialEqualityResolvedFQN(rightType)
					leftNullable = leftType != nil && leftType.IsNullable()
					rightNullable = rightType != nil && rightType.IsNullable()
					if referentialEqualityUntrustedTopLevelBinding(ctx.Resolver, file, left) {
						leftFQN = ""
					}
					if referentialEqualityUntrustedTopLevelBinding(ctx.Resolver, file, right) {
						rightFQN = ""
					}
				}
				matches := func(operand uint32, fqn string, nullable bool) bool {
					if referentialEqualityVarargOperand(file, operand) {
						fqn = referentialEqualityVarargFQN(fqn, nullable)
					}
					if fqn == "kotlin.String" && !referentialEqualityKnownString(file, operand) && !referentialEqualityUnshadowedStringType(file) {
						return false
					}
					return referentialEqualityFQNMatchesAny(fqn, compiled)
				}
				if leftFQN != "" || rightFQN != "" {
					if !matches(left, leftFQN, leftNullable) && !matches(right, rightFQN, rightNullable) {
						return
					}
				} else if (!referentialEqualityKnownString(file, left) && !referentialEqualityKnownString(file, right)) || !referentialEqualityFQNMatchesAny("kotlin.String", compiled) {
					return
				}
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Referential equality (===, !==) should be avoided. Use structural equality (==, !=) instead.")
				repl := "=="
				if opType == "!==" {
					repl = "!="
				}
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   int(file.FlatStartByte(op)),
					EndByte:     int(file.FlatEndByte(op)),
					Replacement: repl,
				}
				ctx.Emit(f)
			},
		})
	}
	{
		r := &DoubleMutabilityForCollectionRule{OnlyValCandidates: true, BaseRule: BaseRule{RuleName: "DoubleMutabilityForCollection", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects var declarations with mutable collection types, creating double mutability."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceMedium, Fix: api.FixSemantic, Implementation: r,
			OptionalResolver: true, TypeInfo: api.TypeInfoHint{PreferBackend: api.PreferResolver, Required: true},
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if r.OnlyValCandidates && isProjectTestFile(ctx, file.Path) {
					return
				}
				if !propertyDeclarationIsVar(file, idx) {
					return
				}
				mutableTypes := r.configuredMutableTypes()
				varDecl, _ := file.FlatFindChild(idx, "variable_declaration")
				if varDecl == 0 {
					return
				}
				isCandidate := !isProjectTestFile(ctx, file.Path) && doubleMutabilityVarIsCandidate(file, idx, varDecl)
				useCandidates := r.OnlyValCandidates || ctx.Resolver == nil
				if useCandidates && !isCandidate {
					return
				}
				if !r.OnlyValCandidates {
					if !r.hasConfiguredResolvedType(ctx, idx, varDecl) {
						return
					}
				} else if !doubleMutabilityHasExplicitMutableType(file, varDecl, mutableTypes) {
					if !doubleMutabilityInitializerLooksLikeMutableFactory(file, idx) {
						return
					}
				}
				f := r.Finding(file, declLine(file, idx), declCol(file, idx),
					"Variable with mutable collection type creates double mutability. Use val with a mutable collection or var with an immutable collection.")
				var varKeyword uint32
				file.FlatForEachChild(idx, func(ch uint32) {
					if file.FlatNodeTextEquals(ch, "var") {
						varKeyword = ch
					}
				})
				if varKeyword != 0 && isCandidate {
					f.Fix = &scanner.Fix{
						ByteMode:    true,
						StartByte:   int(file.FlatStartByte(varKeyword)),
						EndByte:     int(file.FlatEndByte(varKeyword)),
						Replacement: "val",
					}
				}
				ctx.Emit(f)
			},
		})
	}
	{
		r := &EqualsAlwaysReturnsTrueOrFalseRule{BaseRule: BaseRule{RuleName: "EqualsAlwaysReturnsTrueOrFalse", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects equals() implementations that always return true or always return false."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !isDetektEqualsOverride(file, idx) {
					return
				}
				body, _ := file.FlatFindChild(idx, "function_body")
				if body == 0 {
					return
				}
				bodyText := file.FlatNodeText(body)
				trimmed := strings.TrimSpace(bodyText)
				if trimmed == "= true" || trimmed == "= false" {
					ctx.EmitAt(declLine(file, idx), declCol(file, idx),
						"equals() always returns the same value. This is likely a bug.")
					return
				}
				allTrue := true
				allFalse := true
				returnCount := 0
				file.FlatWalkNodes(body, "jump_expression", func(jmp uint32) {
					jmpText := strings.TrimSpace(file.FlatNodeText(jmp))
					if !strings.HasPrefix(jmpText, "return") {
						return
					}
					returnCount++
					val := strings.TrimSpace(strings.TrimPrefix(jmpText, "return"))
					if val != "true" {
						allTrue = false
					}
					if val != "false" {
						allFalse = false
					}
				})
				if returnCount > 0 && (allTrue || allFalse) {
					ctx.EmitAt(declLine(file, idx), declCol(file, idx),
						"equals() always returns the same value. This is likely a bug.")
				}
			},
		})
	}
	{
		r := &EqualsWithHashCodeExistRule{BaseRule: BaseRule{RuleName: "EqualsWithHashCodeExist", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects classes that override equals() without hashCode() or vice versa."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration", "object_declaration", "companion_object"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				// The compiler generates both members for these, so overriding one is complete.
				if file.FlatHasModifier(idx, "data") || file.FlatHasModifier(idx, "value") || file.FlatHasModifier(idx, "inline") {
					return
				}
				body, _ := file.FlatFindChild(idx, "class_body")
				if body == 0 {
					return
				}
				hasEquals := false
				hasHashCode := false
				walkFlatClassMembers(file, body, func(child uint32) {
					if hasEquals && hasHashCode {
						return
					}
					if file.FlatType(child) != "function_declaration" {
						return
					}
					if isDetektEqualsOverride(file, child) {
						hasEquals = true
					}
					if isDetektHashCodeOverride(file, child) {
						hasHashCode = true
					}
				})
				if hasEquals && !hasHashCode {
					ctx.EmitAt(declLine(file, idx), declCol(file, idx),
						"Class overrides equals() but not hashCode().")
				} else if !hasEquals && hasHashCode {
					ctx.EmitAt(declLine(file, idx), declCol(file, idx),
						"Class overrides hashCode() but not equals().")
				}
			},
		})
	}
	{
		r := &WrongEqualsTypeParameterRule{BaseRule: BaseRule{RuleName: "WrongEqualsTypeParameter", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects equals() with a parameter type other than Any?, which does not properly override the contract."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceHigh, Fix: api.FixSemantic, Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &CharArrayToStringCallRule{BaseRule: BaseRule{RuleName: "CharArrayToStringCall", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects charArray.toString() calls that return the array's address instead of its content."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"call_expression"}, Fix: api.FixIdiomatic, Implementation: r,
			Needs: api.NeedsResolver,
			Check: r.check,
		})
	}
	{
		r := &DontDowncastCollectionTypesRule{BaseRule: BaseRule{RuleName: "DontDowncastCollectionTypes", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects downcasting read-only collection types to mutable variants like 'as MutableList'."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"as_expression", "check_expression"}, Fix: api.FixSemantic, Implementation: r,
			Needs: api.NeedsResolver,
			Check: r.check,
		})
	}
	{
		r := &ImplicitUnitReturnTypeRule{BaseRule: BaseRule{RuleName: "ImplicitUnitReturnType", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects expression-body functions without a declared return type whose body evaluates to Unit, so changing the callee changes the function's return type."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Fix: api.FixIdiomatic, Implementation: r,
			Needs: api.NeedsResolver,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if isProjectTestFile(ctx, file.Path) || file.FlatHasModifier(idx, "override") || ctx.Resolver == nil {
					return
				}
				body, _ := file.FlatFindChild(idx, "function_body")
				if body == 0 || !flatFunctionHasExpressionBody(file, idx) {
					return
				}
				params, ok := file.FlatFindChild(idx, "function_value_parameters")
				if !ok {
					return
				}
				// A declared return type sits between the parameter list and the body.
				for c := file.FlatNextSib(params); c != 0 && c != body; c = file.FlatNextSib(c) {
					switch file.FlatType(c) {
					case "user_type", "nullable_type", "type_identifier", ":", "function_type", "parenthesized_type":
						return
					}
				}
				var expr uint32
				for c := file.FlatFirstChild(body); c != 0; c = file.FlatNextSib(c) {
					if file.FlatIsNamed(c) {
						expr = c
					}
				}
				if expr == 0 || (file.FlatType(expr) == "simple_identifier" && file.FlatNodeText(expr) == "Unit") {
					return
				}
				if !implicitUnitExpression(ctx, expr) {
					return
				}
				f := r.Finding(file, declLine(file, idx), declCol(file, idx),
					"Function with an expression body has an implicit Unit return type. Declare ': Unit' so a change to the callee does not change this function's type.")
				insertAt := int(file.FlatEndByte(params))
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   insertAt,
					EndByte:     insertAt,
					Replacement: ": Unit",
				}
				ctx.Emit(f)
			},
		})
	}
	{
		r := &NoElseInWhenSealedRule{BaseRule: BaseRule{RuleName: "NoElseInWhenSealed", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects when expressions on sealed classes or enums that are missing variants and have no else branch."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"when_expression"}, Confidence: api.ConfidenceHigher, Implementation: r,
			Needs: api.NeedsResolver,
			Tags:  []string{"precompile"},
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if ctx.Resolver == nil {
					return
				}
				if whenHasElseBranchFlat(file, idx) {
					return
				}
				if _, ok := file.FlatFindChild(idx, "when_subject"); !ok {
					return
				}
				kind, subjectName, missing := missingWhenSealedOrEnumVariants(file, idx, ctx.Resolver)
				if kind == "" || len(missing) == 0 {
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					fmt.Sprintf("'when' on %s '%s' is not exhaustive: missing %s. Add the missing branches or an 'else' clause.",
						kind, subjectName, strings.Join(missing, ", ")))
			},
		})
	}
	{
		r := &NonExhaustiveWhenRule{BaseRule: BaseRule{RuleName: "NonExhaustiveWhen", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects 'when' used as an expression on a sealed/enum/Boolean subject without an else branch and missing one or more variants."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"when_expression"}, Confidence: api.ConfidenceHigher, Implementation: r,
			Needs: api.NeedsResolver,
			Tags:  []string{"precompile"},
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if ctx.Resolver == nil {
					return
				}
				if whenHasElseBranchFlat(file, idx) {
					return
				}
				if _, ok := file.FlatFindChild(idx, "when_subject"); !ok {
					return
				}
				if !whenIsUsedAsExpression(file, idx) {
					return
				}
				// Boolean subject: must cover both `true` and `false`.
				if whenSubjectResolvesToBoolean(file, idx, ctx.Resolver) {
					hasTrue, hasFalse := collectBooleanCoveredLiterals(file, idx)
					if hasTrue && hasFalse {
						return
					}
					var missing []string
					if !hasTrue {
						missing = append(missing, "true")
					}
					if !hasFalse {
						missing = append(missing, "false")
					}
					ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
						fmt.Sprintf("'when' used as an expression on Boolean is not exhaustive: missing %s. Add the missing branches or an 'else' clause.",
							strings.Join(missing, ", ")))
					return
				}
				kind, subjectName, missing := missingWhenSealedOrEnumVariants(file, idx, ctx.Resolver)
				if kind == "" || len(missing) == 0 {
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					fmt.Sprintf("'when' used as an expression on %s '%s' is not exhaustive: missing %s. Add the missing branches or an 'else' clause.",
						kind, subjectName, strings.Join(missing, ", ")))
			},
		})
	}
	{
		r := &ElseCaseInsteadOfExhaustiveWhenRule{BaseRule: BaseRule{RuleName: "ElseCaseInsteadOfExhaustiveWhen", RuleSetName: "potential-bugs", Sev: "warning", Desc: "Detects when expressions on sealed classes, enums or Booleans that use an else branch although every case is already covered."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"when_expression"}, Confidence: api.ConfidenceMedium, Fix: api.FixNone, Implementation: r,
			Needs: api.NeedsResolver,
			Tags:  []string{"precompile"},
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !whenHasElseBranchFlat(file, idx) {
					return
				}
				if _, ok := file.FlatFindChild(idx, "when_subject"); !ok {
					return
				}
				if whenElseBranchTerminatesFlat(file, idx) {
					return
				}
				if ctx.Resolver == nil {
					return
				}
				kind, subjectTypeName, variants := whenSubjectExhaustiveKindFlat(file, idx, ctx.Resolver)
				if whenSubjectIsIgnored(file, idx, ctx.Resolver, r.IgnoredSubjectTypes) {
					return
				}
				var subjectKind string
				switch {
				case kind == "sealed" && len(variants) > 0 && whenSubjectTypeIsSealed(ctx.Resolver, subjectTypeName):
					// Only a declared sealed type is closed; the resolver also lists subtypes of plain interfaces and open classes.
					subjectKind = "sealed class"
				case kind == "enum" && len(variants) > 0:
					subjectKind = "enum class"
				case kind == "" && whenSubjectResolvesToBoolean(file, idx, ctx.Resolver):
					subjectKind = "boolean"
				default:
					return
				}
				// A nullable subject needs `else` unless a `null ->` branch exists.
				if whenSubjectIsNullableFlat(file, idx, ctx.Resolver) && !whenHasNullBranchFlat(file, idx) {
					return
				}
				switch subjectKind {
				case "sealed class":
					coveredTypes := whenUnguardedTypeTests(file, idx)
					whenAddUnguardedObjectBranches(file, idx, ctx.Resolver, coveredTypes)
					if len(coveredTypes) == 0 || !whenSealedFullyCovered(file, ctx.Resolver, subjectTypeName, variants, coveredTypes, 0) {
						return
					}
				case "enum class":
					_, entryNames := collectWhenCoveredVariants(file, idx)
					if len(missingEnumEntries(entryNames, variants)) != 0 {
						return
					}
				case "boolean":
					hasTrue, hasFalse := collectBooleanCoveredLiterals(file, idx)
					if !hasTrue || !hasFalse {
						return
					}
				}
				// No auto-fix: dropping `else` leaves the when open to new subtypes, which the author may want.
				ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"When expression with "+subjectKind+" subject should not contain an `else` case."))
			},
		})
	}
}

func init() { registerPotentialbugsTypesRules() }

func looksLikeViewIdentityCheck(file *scanner.File, left uint32, right uint32) bool {
	return looksLikeViewIdentityOperand(file.FlatNodeText(left)) ||
		looksLikeViewIdentityOperand(file.FlatNodeText(right))
}

func looksLikeViewIdentityOperand(text string) bool {
	text = strings.TrimSpace(text)
	for strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")") && len(text) > 1 {
		text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(text, ")"), "("))
	}
	switch text {
	case "view", "itemView":
		return true
	}
	if strings.HasPrefix(text, "binding.") || strings.Contains(text, ".binding.") {
		return true
	}
	if strings.HasPrefix(text, "holder.") &&
		(strings.Contains(text, "View") || strings.Contains(text, ".view") || strings.Contains(text, ".binding.")) {
		return true
	}
	return strings.HasSuffix(text, "View")
}
