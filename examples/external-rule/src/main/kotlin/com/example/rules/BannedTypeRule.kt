package com.example.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid
import org.jetbrains.kotlin.psi.KtTypeReference

/**
 * Type-reference example: flag every type reference that denotes one of
 * `types`, however the source spells it: by its simple name through a
 * star import, through a `typealias`, or nested in a type argument
 * (`List<Vector<Int>>`). Matching the written text would miss the first
 * two; `Resolver.resolveType` returns the type with aliases expanded.
 *
 * Options (`krit.yml`, under `pluginRules: example.BannedType: options:`):
 *
 * - `types`: banned class FQNs. Default `java.util.Vector`.
 */
@KritRuleInfo(
    id = "example.BannedType",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_RESOLVER],
)
class BannedTypeRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val resolver = ctx.resolver ?: return emptyList()
        val banned = ctx.stringListOption("types").ifEmpty { listOf("java.util.Vector") }.toSet()
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitTypeReference(typeReference: KtTypeReference) {
                super.visitTypeReference(typeReference)
                val type = resolver.resolveType(typeReference) ?: return
                val fqName = type.fqName ?: return
                if (fqName !in banned) return
                val via = type.typeAliasFqName?.let { " (through typealias `$it`)" }.orEmpty()
                findings += findingAt(ktFile, typeReference, "Banned type `$fqName`$via")
            }
        })
        return findings
    }
}
