package com.example.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity
import dev.jasonpearson.krit.api.SymbolOrigin
import org.jetbrains.kotlin.psi.KtCallExpression
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid

/**
 * Annotation example: flag calls to anything annotated with one of
 * `annotations`, wherever the callee is declared. The annotation sits on
 * the *resolved target* (in the samples, a JDK constructor), so it is not
 * in the scanned source at all; the rule reads it
 * from `Resolver.resolveCall`, together with the annotation's arguments.
 *
 * Options (`krit.yml`, under `pluginRules: example.AnnotatedCall: options:`):
 *
 * - `annotations`: annotation FQNs to flag. Default `kotlin.Deprecated`,
 *   which also covers Java's `@java.lang.Deprecated` (the compiler reads
 *   it as `kotlin.Deprecated`).
 */
@KritRuleInfo(
    id = "example.AnnotatedCall",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_RESOLVER],
)
class AnnotatedCallRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val resolver = ctx.resolver ?: return emptyList()
        val banned = ctx.stringListOption("annotations").ifEmpty { DEFAULT_ANNOTATIONS }.toSet()
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitCallExpression(expression: KtCallExpression) {
                super.visitCallExpression(expression)
                val target = resolver.resolveCall(expression)?.target ?: return
                val annotation = target.annotations.firstOrNull { it.fqName in banned } ?: return
                val where = if (target.origin == SymbolOrigin.LIBRARY) "library" else "source"
                val level = annotation.arguments["level"]?.let { " (level $it)" }.orEmpty()
                findings += findingAt(
                    ktFile,
                    expression,
                    "`${target.fqName}` ($where) is annotated @${annotation.fqName}$level",
                )
            }
        })
        return findings
    }

    private companion object {
        val DEFAULT_ANNOTATIONS = listOf("kotlin.Deprecated")
    }
}
