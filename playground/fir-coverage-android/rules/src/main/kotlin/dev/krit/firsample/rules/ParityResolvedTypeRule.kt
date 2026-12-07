package dev.krit.firsample.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.Maturity
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity
import org.jetbrains.kotlin.psi.KtDotQualifiedExpression
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid

private const val MARKER = "parity" + "-marker"
private const val RECEIVER = "profile"

// A NEEDS_RESOLVER rule: it flags each `profile.<member>` access whose type
// resolves. Profile comes from :model, a dependency, so without the target's
// classpath the type is an error type and the rule reports nothing.
@KritRuleInfo(
    id = "firsample.ParityResolvedType",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_RESOLVER],
    maturity = Maturity.STABLE,
)
class ParityResolvedTypeRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val resolver = ctx.resolver ?: return emptyList()
        if (MARKER !in file.text) return emptyList()
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitDotQualifiedExpression(expression: KtDotQualifiedExpression) {
                super.visitDotQualifiedExpression(expression)
                if (expression.receiverExpression.text != RECEIVER) return
                val type = resolver.expressionType(expression) ?: return
                if ("<error>" in type) return
                val offset = expression.textRange.startOffset
                val line = file.text.substring(0, offset).count { it == '\n' } + 1
                findings.add(Finding(message = "${expression.text} is $type", line = line))
            }
        })
        return findings
    }
}
