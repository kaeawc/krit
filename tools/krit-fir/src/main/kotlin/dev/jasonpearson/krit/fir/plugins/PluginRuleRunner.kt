package dev.jasonpearson.krit.fir.plugins

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.CrossFileContext
import dev.jasonpearson.krit.api.Finding
import dev.jasonpearson.krit.api.FixSafety
import dev.jasonpearson.krit.api.GradleContext
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.api.ManifestContext
import dev.jasonpearson.krit.api.ModuleIndexContext
import dev.jasonpearson.krit.api.Resolver
import dev.jasonpearson.krit.api.ResourcesContext
import dev.jasonpearson.krit.api.RuleContext

/**
 * Driver for the `analyzeFile` RPC. Wires loaded plugin rules
 * ([PluginRuleRegistry]) through the [RuleContext] / [Finding]
 * surface that lives in `krit-rule-api`, then produces the wire-shape
 * response the Go-side plugin client decodes.
 *
 * A FIR-backed [Resolver] is supplied to rules that declared
 * [Capability.NEEDS_RESOLVER]; rules that didn't opt in see
 * `RuleContext.resolver` as null even when a resolver is available
 * (opt-in semantics).
 *
 * The project-scope payload contexts (`gradle`, `manifest`,
 * `resources`, `moduleIndex`, `crossFile`) still ride as null —
 * request parsers for them land in a follow-up.
 */
internal object PluginRuleRunner {

    /**
     * Execute the selected plugin rules against [file] and return both
     * the emitted findings and any per-rule execution failures
     * (caught Throwables) keyed by rule ID. Pass [resolver] = null
     * (the default) for callers that don't want to provide one —
     * rules declaring [Capability.NEEDS_RESOLVER] then see
     * `RuleContext.resolver` as null.
     */
    fun run(
        file: KritFile,
        ruleIds: List<String>?,
        ruleConfigs: Map<String, Map<String, Any?>>?,
        resolver: Resolver? = null,
        projectPayloads: ProjectPayloads = ProjectPayloads.EMPTY,
    ): RunResult =
        run(file, PluginRuleRegistry.selected(ruleIds), ruleConfigs, resolver, ProjectContexts.of(projectPayloads))

    /**
     * Runs [rules] against [file] with project contexts built beforehand, so a
     * batch of files shares one set of contexts and their lazily built indexes.
     */
    fun run(
        file: KritFile,
        rules: List<LoadedPluginRule>,
        ruleConfigs: Map<String, Map<String, Any?>>?,
        resolver: Resolver?,
        contexts: ProjectContexts,
    ): RunResult {
        val findings = mutableListOf<PluginFinding>()
        val errors = linkedMapOf<String, String>()
        for (loaded in rules) {
            val options = ruleConfigs?.get(loaded.descriptor.ruleId).orEmpty()
            val needs = loaded.descriptor.needs
            val ctx = RuleContext(
                ruleId = loaded.descriptor.ruleId,
                config = options,
                resolver = resolver.takeIf { needs.contains(Capability.NEEDS_RESOLVER.name) },
                gradle = contexts.gradle.takeIf { needs.contains(Capability.NEEDS_GRADLE.name) },
                manifest = contexts.manifest.takeIf { needs.contains(Capability.NEEDS_MANIFEST.name) },
                resources = contexts.resources.takeIf { needs.contains(Capability.NEEDS_RESOURCES.name) },
                moduleIndex = contexts.moduleIndex.takeIf { needs.contains(Capability.NEEDS_MODULE_INDEX.name) },
                crossFile = contexts.crossFile.takeIf { needs.contains(Capability.NEEDS_CROSS_FILE.name) },
            )
            try {
                for (finding in loaded.rule.check(file, ctx)) {
                    findings.add(toPluginFinding(file.path, loaded.descriptor, finding))
                }
            } catch (t: Throwable) {
                errors[loaded.descriptor.ruleId] = t.message ?: "rule failed"
            }
        }
        return RunResult(findings, errors)
    }

    /**
     * The rule-facing project contexts built from one request's payloads. Their
     * lookup indexes are built lazily and thread-safely, so files checked on
     * several threads share them.
     */
    class ProjectContexts(
        val gradle: GradleContext?,
        val manifest: ManifestContext?,
        val resources: ResourcesContext?,
        val moduleIndex: ModuleIndexContext?,
        val crossFile: CrossFileContext?,
    ) {
        companion object {
            fun of(payloads: ProjectPayloads): ProjectContexts = ProjectContexts(
                gradle = payloads.gradle?.let(::PayloadGradleContext),
                manifest = payloads.manifest?.let(::PayloadManifestContext),
                resources = payloads.resources?.let(::PayloadResourcesContext),
                moduleIndex = payloads.moduleIndex?.let(::PayloadModuleIndexContext),
                crossFile = payloads.crossFile?.let(::PayloadCrossFileContext),
            )
        }
    }

    data class RunResult(
        val findings: List<PluginFinding>,
        val errors: Map<String, String>,
    )

    /**
     * Wire representation of a finding emitted by a plugin rule.
     * Shape matches the struct the Go-side client unmarshals.
     */
    data class PluginFinding(
        val file: String,
        val line: Int,
        val column: Int,
        val startByte: Int,
        val endByte: Int,
        val ruleSet: String,
        val ruleId: String,
        val severity: String,
        val message: String,
        val confidence: Double,
        val fix: PluginFix?,
    )

    data class PluginFix(
        val startLine: Int,
        val endLine: Int,
        val replacement: String,
        val safety: String,
    )

    private fun toPluginFinding(
        path: String,
        descriptor: PluginRuleDescriptor,
        finding: Finding,
    ): PluginFinding = PluginFinding(
        file = path,
        line = finding.line,
        column = finding.column,
        startByte = finding.startByte,
        endByte = finding.endByte,
        ruleSet = descriptor.category,
        ruleId = descriptor.ruleId,
        severity = descriptor.severity,
        message = finding.message,
        confidence = finding.confidence,
        fix = finding.fix?.let {
            PluginFix(
                startLine = it.startLine,
                endLine = it.endLine,
                replacement = it.replacement,
                safety = when (it.safety) {
                    FixSafety.COSMETIC -> "cosmetic"
                    FixSafety.IDIOMATIC -> "idiomatic"
                    FixSafety.SEMANTIC -> "semantic"
                },
            )
        },
    )
}
