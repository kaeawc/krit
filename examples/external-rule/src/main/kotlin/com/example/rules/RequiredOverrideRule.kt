package com.example.rules

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.KritRule
import dev.jasonpearson.krit.api.KritRuleInfo
import dev.jasonpearson.krit.api.RuleContext
import dev.jasonpearson.krit.api.Severity
import org.jetbrains.kotlin.lexer.KtTokens
import org.jetbrains.kotlin.psi.KtClass
import org.jetbrains.kotlin.psi.KtNamedFunction
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid

/**
 * Subtype example: a concrete class that extends `baseClass`, directly or
 * through any number of intermediate classes, must override `method`
 * itself.
 *
 * PSI only shows a class's direct supertypes as written; whether
 * `TrackedScreen` (declared in another file, module or jar) extends
 * `BaseScreen` takes the compiler's view, so the rule asks
 * `Resolver.supertypes` for the transitive list and
 * `Resolver.overriddenSymbols` for what the class's own function
 * overrides.
 *
 * Options (`krit.yml`, under `pluginRules: example.RequiredOverride: options:`):
 *
 * - `baseClass`: FQN of the base class. Default `com.example.lifecycle.BaseScreen`.
 * - `method`: name of the method subclasses must override. Default `onDestroy`.
 */
@KritRuleInfo(
    id = "example.RequiredOverride",
    category = "custom",
    severity = Severity.WARNING,
    needs = [Capability.NEEDS_RESOLVER],
)
class RequiredOverrideRule : KritRule {
    override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
        val ktFile = file.ktFile ?: return emptyList()
        val resolver = ctx.resolver ?: return emptyList()
        val baseClass = ctx.stringOption("baseClass", "com.example.lifecycle.BaseScreen")
        val method = ctx.stringOption("method", "onDestroy")
        val findings = mutableListOf<Finding>()
        ktFile.accept(object : KtTreeVisitorVoid() {
            override fun visitClass(klass: KtClass) {
                super.visitClass(klass)
                if (klass.isInterface() || klass.hasModifier(KtTokens.ABSTRACT_KEYWORD)) return
                val supertypes = resolver.supertypes(klass)
                if (baseClass !in supertypes) return
                val overrides = klass.declarations.filterIsInstance<KtNamedFunction>().any { function ->
                    function.name == method && resolver.overriddenSymbols(function).isNotEmpty()
                }
                if (overrides) return
                val anchor = klass.nameIdentifier ?: klass
                findings += findingAt(ktFile, anchor, "`${klass.name}` extends `$baseClass` but does not override `$method`")
            }
        })
        return findings
    }
}
