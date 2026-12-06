package e2e.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.Maturity
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity
import org.jetbrains.kotlin.psi.KtCallExpression
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid

// A resolver rule (NEEDS_RESOLVER): the type of a `ping()` call comes from the
// target's own classpath, so the same source reports a different type per target.
@KritRuleInfo(
    id = "e2e.PingType",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_RESOLVER],
    maturity = Maturity.STABLE,
)
class PingTypeRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitCallExpression(expression: KtCallExpression) {
                super.visitCallExpression(expression)
                if (expression.calleeExpression?.text != "ping") return
                val type = ctx.resolver?.expressionType(expression) ?: "unresolved"
                val offset = expression.textRange.startOffset
                val line = file.text.substring(0, offset).count { it == '\n' } + 1
                findings.add(Finding(message = "ping() returns $type", line = line))
            }
        })
        return findings
    }
}
