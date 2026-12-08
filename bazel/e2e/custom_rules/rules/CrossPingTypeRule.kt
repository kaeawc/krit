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

// A project-scope resolver rule (NEEDS_CROSS_FILE and NEEDS_RESOLVER): krit_project_report runs it,
// and the type of a `crossPing()` call comes from the classpath of the target the file belongs to.
@KritRuleInfo(
    id = "e2e.CrossPingType",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_CROSS_FILE, Capability.NEEDS_RESOLVER],
    maturity = Maturity.STABLE,
)
class CrossPingTypeRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitCallExpression(expression: KtCallExpression) {
                super.visitCallExpression(expression)
                if (expression.calleeExpression?.text != "crossPing") return
                val type = ctx.resolver?.expressionType(expression) ?: "unresolved"
                val offset = expression.textRange.startOffset
                val line = file.text.substring(0, offset).count { it == '\n' } + 1
                findings.add(Finding(message = "crossPing() returns $type", line = line))
            }
        })
        return findings
    }
}
