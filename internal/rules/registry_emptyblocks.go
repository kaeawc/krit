package rules

import (
	"bytes"
	"strings"

	"github.com/kaeawc/krit/internal/lazyre"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func registerEmptyblocksRules() {
	registerEmptyblocksEmptyCatchBlock()
	registerEmptyblocksEmptyClassBlock()
	registerEmptyblocksEmptyDefaultConstructor()
	registerEmptyblocksEmptyDoWhileBlock()
	registerEmptyblocksEmptyElseBlock()
	registerEmptyblocksEmptyFinallyBlock()
	registerEmptyblocksEmptyForBlock()
	registerEmptyblocksEmptyFunctionBlock()
	registerEmptyblocksEmptyIfBlock()
	registerEmptyblocksEmptyInitBlock()
	registerEmptyblocksEmptyKotlinFile()
	registerEmptyblocksEmptySecondaryConstructor()
	registerEmptyblocksEmptyTryBlock()
	registerEmptyblocksEmptyWhenBlock()
	registerEmptyblocksEmptyWhileBlock()
}

func init() { registerEmptyblocksRules() }

func registerEmptyblocksEmptyCatchBlock() {
	r := &EmptyCatchBlockRule{BaseRule: BaseRule{RuleName: "EmptyCatchBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects catch blocks with an empty body that silently swallow exceptions."}}
	// Fix neutered: the previous autofix inserted a `// TODO: handle
	// exception` comment, which is FixSemantic-shaped but does not
	// actually handle the exception — the catch still silently swallows
	// every Throwable. The rule still reports the finding so the
	// developer can write a real handler.
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"catch_block", "catch_clause"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !isBlockEmptyFlat(file, idx) {
				return
			}
			if blockHasCommentFlat(file, idx) {
				return
			}
			if r.AllowedExceptionNameRegex != nil {
				caughtVar := extractCaughtVarNameFlat(file, idx)
				if caughtVar != "" && r.AllowedExceptionNameRegex.MatchString(caughtVar) {
					return
				}
			}
			at := braceNode(file, idx)
			ctx.Emit(r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty catch block detected. Empty catch blocks should be avoided."))
		},
	})
}

func registerEmptyblocksEmptyClassBlock() {
	r := &EmptyClassBlockRule{BaseRule: BaseRule{RuleName: "EmptyClassBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects class declarations with an empty body that can have their braces removed."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"class_body", "enum_class_body"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if isProjectTestFile(ctx, file.Path) {
				return
			}
			// detekt reports every class, interface, enum, object and companion; an anonymous object is not one.
			if parent, ok := file.FlatParent(idx); !ok {
				return
			} else if t := file.FlatType(parent); t != "class_declaration" && t != "object_declaration" && t != "companion_object" {
				return
			}
			text := file.FlatNodeText(idx)
			inner := strings.TrimSpace(text)
			if len(inner) >= 2 && inner[0] == '{' && inner[len(inner)-1] == '}' {
				body := strings.TrimSpace(inner[1 : len(inner)-1])
				// A comment in the block documents intent, so the block is not empty.
				if strings.Contains(body, "//") || strings.Contains(body, "/*") {
					return
				}
				cleaned := stripComments(body)
				if strings.TrimSpace(cleaned) == "" {
					f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
						"Empty class body detected. Consider removing the empty braces.")
					startByte := int(file.FlatStartByte(idx))
					for startByte > 0 && (file.Content[startByte-1] == ' ' || file.Content[startByte-1] == '\t') {
						startByte--
					}
					f.Fix = &scanner.Fix{
						ByteMode:    true,
						StartByte:   startByte,
						EndByte:     int(file.FlatEndByte(idx)),
						Replacement: "",
					}
					ctx.Emit(f)
				}
			}
		},
	})
}

var (
	emptyCtorKeywordRe = lazyre.New(`constructor\s*\(\s*\)`)
	emptyParenRe       = lazyre.New(`^\s*\(\s*\)\s*$`)
)

func registerEmptyblocksEmptyDefaultConstructor() {
	r := &EmptyDefaultConstructorRule{BaseRule: BaseRule{RuleName: "EmptyDefaultConstructor", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects explicit empty default constructors that are redundant and can be removed."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"class_declaration"}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.FlatHasModifier(idx, "annotation") {
				return
			}
			ctor, _ := file.FlatFindChild(idx, "primary_constructor")
			if ctor == 0 {
				return
			}
			ctorText := file.FlatNodeText(ctor)
			if !emptyCtorKeywordRe.MatchString(ctorText) && !emptyParenRe.MatchString(ctorText) {
				return
			}
			if file.FlatHasModifier(ctor, "private") ||
				file.FlatHasModifier(ctor, "internal") ||
				file.FlatHasModifier(ctor, "protected") ||
				file.FlatHasModifier(ctor, "public") {
				return
			}
			if mods, ok := file.FlatFindChild(ctor, "modifiers"); ok && file.FlatHasChildOfType(mods, "annotation") {
				return
			}
			if deadCodeDeclarationHasDIAnnotation(file, idx) {
				return
			}
			// Secondary constructors that delegate with `: this(...)` need the explicit primary constructor.
			if body, ok := file.FlatFindChild(idx, "class_body"); ok && file.FlatHasChildOfType(body, "secondary_constructor") {
				return
			}
			f := r.Finding(file, file.FlatRow(ctor)+1, file.FlatCol(ctor)+1,
				"Empty default constructor detected. It can be removed.")
			startByte := int(file.FlatStartByte(ctor))
			for startByte > 0 && (file.Content[startByte-1] == ' ' || file.Content[startByte-1] == '\t') {
				startByte--
			}
			f.Fix = &scanner.Fix{
				ByteMode:    true,
				StartByte:   startByte,
				EndByte:     int(file.FlatEndByte(ctor)),
				Replacement: "",
			}
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyDoWhileBlock() {
	r := &EmptyDoWhileBlockRule{BaseRule: BaseRule{RuleName: "EmptyDoWhileBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects do-while loops with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"do_while_statement", "do_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			at := idx
			if body, ok := file.FlatFindChild(idx, "control_structure_body"); ok {
				// Kotlin: the braces belong to the loop body, not to a lambda in the condition.
				if !directBraceBodyIsEmpty(file, body) {
					return
				}
				at = braceNode(file, body)
			} else if !isBlockEmptyFlat(file, idx) || blockHasCommentFlat(file, idx) {
				return
			}
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty do-while block detected.")
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyElseBlock() {
	r := &EmptyElseBlockRule{BaseRule: BaseRule{RuleName: "EmptyElseBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects else blocks with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"if_expression", "if_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.Language == scanner.LangJava {
				text := file.FlatNodeText(idx)
				elseIdx := strings.LastIndex(text, "else")
				if elseIdx < 0 {
					return
				}
				afterElse := text[elseIdx+len("else"):]
				braceStart := strings.Index(afterElse, "{")
				braceEnd := strings.LastIndex(afterElse, "}")
				if braceStart < 0 || braceEnd <= braceStart {
					return
				}
				// A comment inside the block makes it intentional.
				if strings.TrimSpace(afterElse[braceStart+1:braceEnd]) != "" {
					return
				}
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Empty else block detected.")
				startByte := int(file.FlatStartByte(idx)) + elseIdx
				for startByte > 0 && (file.Content[startByte-1] == ' ' || file.Content[startByte-1] == '\t' || file.Content[startByte-1] == '\n' || file.Content[startByte-1] == '\r') {
					startByte--
				}
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   startByte,
					EndByte:     int(file.FlatStartByte(idx)) + elseIdx + len("else") + braceEnd + 1,
					Replacement: "",
				}
				ctx.Emit(f)
				return
			}
			// Find the `else` token and its companion control_structure_body.
			var elseTok, elseBody uint32
			sawElse := false
			for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
				if file.FlatType(child) == "else" {
					elseTok = child
					sawElse = true
					continue
				}
				if sawElse && file.FlatType(child) == "control_structure_body" {
					elseBody = child
					break
				}
			}
			if elseBody == 0 {
				// detekt reports an if without else when a ';' directly follows it.
				if !sawElse && ifStatementEndsWithSemicolon(file, idx) {
					ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1, "Empty else block detected."))
				}
				return
			}
			// Must be a braced body — `else expr` form is never "empty".
			if !controlBodyHasBraces(file, elseBody) {
				return
			}
			// Empty iff the braces hold only whitespace. Read the text, because a soft keyword used
			// as an identifier (`{ internal }`) parses without a `statements` node.
			if !bracedBodyTextIsEmpty(file, elseBody) || blockHasCommentFlat(file, elseBody) {
				return
			}
			elseBrace := braceNode(file, elseBody)
			f := r.Finding(file, file.FlatRow(elseBrace)+1, file.FlatCol(elseBrace)+1,
				"Empty else block detected.")
			elseByteStart := int(file.FlatStartByte(elseTok))
			for elseByteStart > 0 && (file.Content[elseByteStart-1] == ' ' || file.Content[elseByteStart-1] == '\t' || file.Content[elseByteStart-1] == '\n' || file.Content[elseByteStart-1] == '\r') {
				elseByteStart--
			}
			f.Fix = &scanner.Fix{
				ByteMode:    true,
				StartByte:   elseByteStart,
				EndByte:     int(file.FlatEndByte(elseBody)),
				Replacement: "",
			}
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyFinallyBlock() {
	r := &EmptyFinallyBlockRule{BaseRule: BaseRule{RuleName: "EmptyFinallyBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects finally blocks with an empty body that serve no purpose."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"finally_block", "finally_clause"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !isBlockEmptyFlat(file, idx) || blockHasCommentFlat(file, idx) {
				return
			}
			at := braceNode(file, idx)
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty finally block detected.")
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyForBlock() {
	r := &EmptyForBlockRule{BaseRule: BaseRule{RuleName: "EmptyForBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects for loops with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"for_statement", "enhanced_for_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.Language == scanner.LangJava {
				// Only a braced body with no statements or comments is empty.
				block, _ := file.FlatFindChild(idx, "block")
				if block == 0 || !isBlockEmptyFlat(file, block) || blockHasCommentFlat(file, block) {
					return
				}
				ctx.Emit(r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1, "Empty for block detected."))
				return
			}
			body, _ := file.FlatFindChild(idx, "control_structure_body")
			if body == 0 || !kotlinBracedBodyIsEmpty(file, body) {
				return
			}
			at := braceNode(file, body)
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty for block detected.")
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyFunctionBlock() {
	r := &EmptyFunctionBlockRule{BaseRule: BaseRule{RuleName: "EmptyFunctionBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects function declarations with an empty body."}, IgnoreOverridden: false}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"function_declaration", "method_declaration", "anonymous_function"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.Language == scanner.LangJava {
				nodeText := file.FlatNodeText(idx)
				if !strings.Contains(nodeText, "{") || !isBlockEmptyFlat(file, idx) {
					return
				}
				// `@Override public void foo() {}` is an intentional no-op
				// required by a supertype contract, mirroring the Kotlin
				// `override` skip. Detect the annotation via the AST
				// (modifiers > marker_annotation > Override), not a text scan
				// that would also match `@Override` inside strings/comments.
				if javaMethodHasOverrideAnnotation(file, idx) {
					return
				}
				// A Java body whose only content is a comment documents an
				// intentional no-op. isBlockEmptyFlat strips comments, so it
				// reports such a body as empty; the AST tells us a comment
				// node lives inside the `block`, so treat it as non-empty.
				if block, ok := file.FlatFindChild(idx, "block"); ok && blockHasCommentFlat(file, block) {
					return
				}
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Empty function body detected.")
				braceStart := strings.Index(nodeText, "{")
				braceEnd := strings.LastIndex(nodeText, "}")
				if braceStart >= 0 && braceEnd > braceStart {
					indent := detectIndent(file.Content, int(file.FlatStartByte(idx)))
					f.Fix = &scanner.Fix{
						ByteMode:    true,
						StartByte:   int(file.FlatStartByte(idx)) + braceStart,
						EndByte:     int(file.FlatStartByte(idx)) + braceEnd + 1,
						Replacement: "{\n" + indent + "    // TODO: implement\n" + indent + "}",
					}
				}
				ctx.Emit(f)
				return
			}
			if file.FlatHasModifier(idx, "open") {
				return
			}
			// An `override fun foo() {}` is almost always an intentional
			// no-op required by a framework/interface contract (e.g.
			// TextWatcher.afterTextChanged, AnimatorListener.onAnimationEnd),
			// not a forgotten implementation, so skipping overrides by
			// default removes the dominant false-positive source. The
			// `override` soft-keyword is an AST node under
			// `modifiers > member_modifier`, so this is a structural check
			// rather than a text scan. Users who want the aggressive
			// behavior (e.g. to catch an empty X509TrustManager override
			// that disables certificate checks) can set
			// `ignoreOverridden: false`.
			if r.IgnoreOverridden && file.FlatHasModifier(idx, "override") {
				return
			}
			for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
				if file.FlatType(p) == "class_declaration" {
					break
				}
				if file.FlatType(p) == "interface" {
					return
				}
			}
			for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
				if file.FlatType(p) != "class_declaration" {
					continue
				}
				for i := 0; i < file.FlatChildCount(p); i++ {
					if file.FlatType(file.FlatChild(p, i)) == "interface" {
						return
					}
				}
				break
			}
			body, _ := file.FlatFindChild(idx, "function_body")
			if body == 0 {
				return
			}
			bodyText := file.FlatNodeText(body)
			// Expression bodies (`= foo {}`) are not blocks, even when they end in a lambda.
			if !strings.HasPrefix(strings.TrimSpace(bodyText), "{") {
				return
			}
			if !isBlockEmptyFlat(file, body) || flatSubtreeHasNodeType(file, body, "statements") {
				return
			}
			// Whether the body holds any comment is a lexical question
			// the AST answers directly: a `// TODO` or `/* TODO */` is a
			// `line_comment` / `block_comment` node. A bare text scan for
			// "//" / "/*" / "TODO" would also match those tokens when
			// they appear inside string literals or identifiers, which is
			// the kind of false positive the rule guardrails call out.
			if blockHasCommentFlat(file, body) {
				return
			}
			f := r.Finding(file, file.FlatRow(body)+1, file.FlatCol(body)+1,
				"Empty function body detected.")
			braceStart := strings.Index(bodyText, "{")
			braceEnd := strings.LastIndex(bodyText, "}")
			if braceStart >= 0 && braceEnd > braceStart {
				indent := detectIndent(file.Content, int(file.FlatStartByte(body)))
				f.Fix = &scanner.Fix{
					ByteMode:  true,
					StartByte: int(file.FlatStartByte(body)) + braceStart,
					EndByte:   int(file.FlatStartByte(body)) + braceEnd + 1,
					// A comment keeps the no-op behaviour; TODO() would throw at runtime.
					Replacement: "{\n" + indent + "    // TODO: implement\n" + indent + "}",
				}
			}
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyIfBlock() {
	r := &EmptyIfBlockRule{BaseRule: BaseRule{RuleName: "EmptyIfBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects if blocks with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"if_expression", "if_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.Language != scanner.LangJava {
				// Only a braced then-body counts; `if (c) Modifier.foo {} else x` has a lambda, not an if body.
				body, _ := file.FlatFindChild(idx, "control_structure_body")
				if body != 0 && kotlinBracedBodyIsEmpty(file, body) {
					at := braceNode(file, body)
					ctx.Emit(r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1, "Empty if block detected."))
				}
				return
			}
			text := file.FlatNodeText(idx)
			condEnd := strings.Index(text, ")")
			if condEnd < 0 {
				return
			}
			rest := text[condEnd+1:]
			elseIdx := strings.Index(rest, "else")
			ifPart := rest
			if elseIdx >= 0 {
				ifPart = rest[:elseIdx]
			}
			braceStart := strings.Index(ifPart, "{")
			if braceStart < 0 {
				return
			}
			braceEnd := strings.LastIndex(ifPart, "}")
			if braceEnd <= braceStart {
				return
			}
			// A comment inside the block makes it intentional, so only whitespace counts as empty.
			if strings.TrimSpace(ifPart[braceStart+1:braceEnd]) == "" {
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Empty if block detected.")
				ctx.Emit(f)
			}
		},
	})
}

func registerEmptyblocksEmptyInitBlock() {
	r := &EmptyInitBlockRule{BaseRule: BaseRule{RuleName: "EmptyInitBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects init blocks with an empty body that can be removed."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"anonymous_initializer"}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !directBraceBodyIsEmpty(file, idx) {
				return
			}
			at := braceNode(file, idx)
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty init block detected.")
			initS, initE := nodeLineRange(file.Content, int(file.FlatStartByte(idx)), int(file.FlatEndByte(idx)))
			f.Fix = &scanner.Fix{
				ByteMode:    true,
				StartByte:   initS,
				EndByte:     initE,
				Replacement: "",
			}
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyKotlinFile() {
	r := &EmptyKotlinFileRule{BaseRule: BaseRule{RuleName: "EmptyKotlinFile", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects Kotlin files with no meaningful code beyond package and import declarations."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		Needs: api.NeedsLinePass, Implementation: r,
		Check: r.check,
	})
}

func registerEmptyblocksEmptySecondaryConstructor() {
	r := &EmptySecondaryConstructorRule{BaseRule: BaseRule{RuleName: "EmptySecondaryConstructor", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects secondary constructors with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"secondary_constructor"}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixSemantic, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			nodeText := file.FlatNodeText(idx)
			if !directBraceBodyIsEmpty(file, idx) {
				return
			}
			at := braceNode(file, idx)
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty secondary constructor detected.")
			braceStart := strings.LastIndex(nodeText, "{")
			if braceStart >= 0 {
				removStart := int(file.FlatStartByte(idx)) + braceStart
				for removStart > int(file.FlatStartByte(idx)) && (file.Content[removStart-1] == ' ' || file.Content[removStart-1] == '\t') {
					removStart--
				}
				f.Fix = &scanner.Fix{
					ByteMode:    true,
					StartByte:   removStart,
					EndByte:     int(file.FlatEndByte(idx)),
					Replacement: "",
				}
			}
			ctx.Emit(f)
		},
	})
}

func registerEmptyblocksEmptyTryBlock() {
	r := &EmptyTryBlockRule{BaseRule: BaseRule{RuleName: "EmptyTryBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects try blocks with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"try_expression", "try_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if file.Language == scanner.LangKotlin {
				if directBraceBodyIsEmpty(file, idx) {
					at := braceNode(file, idx)
					ctx.Emit(r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1, "Empty try block detected."))
				}
				return
			}
			text := file.FlatNodeText(idx)
			tryIdx := strings.Index(text, "try")
			if tryIdx < 0 {
				return
			}
			afterTry := text[tryIdx+3:]
			braceStart := strings.Index(afterTry, "{")
			if braceStart < 0 {
				return
			}
			depth := 0
			braceEnd := -1
			for i := braceStart; i < len(afterTry); i++ {
				if afterTry[i] == '{' {
					depth++
				} else if afterTry[i] == '}' {
					depth--
					if depth == 0 {
						braceEnd = i
						break
					}
				}
			}
			if braceEnd < 0 {
				return
			}
			body := afterTry[braceStart+1 : braceEnd]
			cleaned := stripComments(body)
			if strings.TrimSpace(cleaned) == "" {
				f := r.Finding(file, file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					"Empty try block detected.")
				ctx.Emit(f)
			}
		},
	})
}

func registerEmptyblocksEmptyWhenBlock() {
	r := &EmptyWhenBlockRule{BaseRule: BaseRule{RuleName: "EmptyWhenBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects when expressions with no entries."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"when_expression"}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			hasEntries := false
			for i := 0; i < file.FlatChildCount(idx); i++ {
				if file.FlatType(file.FlatChild(idx, i)) == "when_entry" {
					hasEntries = true
					break
				}
			}
			if hasEntries {
				return
			}
			if directBraceBodyIsEmpty(file, idx) {
				at := braceNode(file, idx)
				f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
					"Empty when block detected.")
				ctx.Emit(f)
			}
		},
	})
}

func registerEmptyblocksEmptyWhileBlock() {
	r := &EmptyWhileBlockRule{BaseRule: BaseRule{RuleName: "EmptyWhileBlock", RuleSetName: "empty-blocks", Sev: "warning", Desc: "Detects while loops with an empty body."}}
	api.Register(&api.Rule{
		ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
		NodeTypes: []string{"while_statement"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: api.ConfidenceVeryHigh, Fix: api.FixNone, Implementation: r,
		Check: func(ctx *api.Context) {
			idx, file := ctx.Idx, ctx.File
			if !isWhileBodyEmpty(file.FlatNodeText(idx)) {
				return
			}
			at := idx
			if body, ok := file.FlatFindChild(idx, "control_structure_body"); ok {
				at = braceNode(file, body)
			}
			f := r.Finding(file, file.FlatRow(at)+1, file.FlatCol(at)+1,
				"Empty while block detected.")
			ctx.Emit(f)
		},
	})
}

// ifStatementEndsWithSemicolon reports an if statement in a statement list whose next byte is ';'.
func ifStatementEndsWithSemicolon(file *scanner.File, ifIdx uint32) bool {
	parent, ok := file.FlatParent(ifIdx)
	if !ok || file.FlatType(parent) != "statements" && file.FlatType(parent) != "source_file" {
		return false
	}
	end := int(file.FlatEndByte(ifIdx))
	if end >= len(file.Content) || file.Content[end] != ';' {
		return false
	}
	// `if (c) a; else b` has an else the grammar can attach after the ';'.
	rest := bytes.TrimLeft(file.Content[end+1:], " \t\r\n")
	return !bytes.HasPrefix(rest, []byte("else")) || len(rest) > 4 && isIdentByte(rest[4])
}
