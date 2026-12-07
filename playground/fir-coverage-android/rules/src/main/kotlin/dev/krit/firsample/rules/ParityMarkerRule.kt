package dev.krit.firsample.rules

import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.Maturity
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity

// Built into the parity check's custom rule jar: once by Gradle (kritRuleJar)
// and once by Bazel (krit_rules_library), from this one source.
private const val MARKER = "parity" + "-marker"

// A file-scope rule: it flags each line holding the marker, so the Gradle and
// the Bazel runs must both load the jar to report app/.../ParityProbe.kt.
@KritRuleInfo(
    id = "firsample.ParityMarker",
    category = "custom",
    severity = Severity.WARNING,
    maturity = Maturity.STABLE,
)
class ParityMarkerRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> =
        file.text.lineSequence().mapIndexedNotNull { index, line ->
            val column = line.indexOf(MARKER)
            if (column < 0) null else Finding(message = "parity marker", line = index + 1, column = column + 1)
        }.toList()
}
