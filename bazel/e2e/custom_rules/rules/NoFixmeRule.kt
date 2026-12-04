package e2e.rules

import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.Maturity
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity

// A file-scope rule: it reads one file's text.
@KritRuleInfo(
    id = "e2e.NoFixme",
    category = "custom",
    severity = Severity.WARNING,
    maturity = Maturity.STABLE,
)
class NoFixmeRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> =
        file.text.lineSequence().mapIndexedNotNull { index, line ->
            val column = line.indexOf("FIXME")
            if (column < 0) null else Finding(message = "FIXME left in source", line = index + 1, column = column + 1)
        }.toList()
}
