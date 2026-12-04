package e2e.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.Maturity
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity

private val MARKER = Regex("""class (\w+Marker)\b""")

// A project-scope rule (NEEDS_CROSS_FILE): a `*Marker` class no other file
// references is reported, so the answer depends on files in other targets.
@KritRuleInfo(
    id = "e2e.UnusedMarker",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_CROSS_FILE],
    maturity = Maturity.STABLE,
)
class UnusedMarkerRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val crossFile = ctx.crossFile ?: return emptyList()
        return file.text.lineSequence().mapIndexedNotNull { index, line ->
            val name = MARKER.find(line)?.groupValues?.get(1) ?: return@mapIndexedNotNull null
            val users = crossFile.referenceFiles(name).filter { !it.endsWith(file.path.substringAfterLast('/')) }
            if (users.isNotEmpty()) null else Finding(message = "$name is not used by another file", line = index + 1)
        }.toList()
    }
}
