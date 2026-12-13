package dev.jasonpearson.krit.fir

import dev.jasonpearson.krit.api.Capability
import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.fir.oracle.ExpressionPayload
import dev.jasonpearson.krit.fir.oracle.FileOffsetTable
import dev.jasonpearson.krit.fir.oracle.PluginFileFacts
import dev.jasonpearson.krit.fir.plugins.FirOracleResolver
import dev.jasonpearson.krit.fir.plugins.KtFileParser
import dev.jasonpearson.krit.fir.plugins.LoadedPluginRule
import dev.jasonpearson.krit.fir.plugins.PluginResponse
import dev.jasonpearson.krit.fir.plugins.PluginRuleRegistry
import dev.jasonpearson.krit.fir.plugins.PluginRuleRunner
import dev.jasonpearson.krit.fir.plugins.PluginSession
import dev.jasonpearson.krit.fir.plugins.PluginSessions
import dev.jasonpearson.krit.fir.runner.AnalysisSession

/** The error prefix the Go client reads as "open a new session and retry". */
internal const val UNKNOWN_PLUGIN_SESSION = "Unknown plugin session"

/** The most files of one batch checked at once, whatever the request asks for. */
private const val MAX_PLUGIN_BATCH_THREADS = 16

/**
 * `openPluginSession` (#2141): loads the jars and keeps the rule selection,
 * options and project payloads for the scan's `analyzePluginFiles` batches.
 */
internal fun handleOpenPluginSession(request: CheckRequest): String = try {
    PluginRuleRegistry.load(request.pluginJars, request.pluginJarDigests)
    val contexts = PluginRuleRunner.ProjectContexts.of(request.projectPayloads)
    val id = PluginSessions.open(PluginSession(request.ruleIds, request.ruleConfigs, contexts))
    PluginResponse.buildOpenSession(request.id, id)
} catch (@Suppress("TooGenericExceptionCaught") e: Exception) {
    """{"id":${request.id},"error":"${escJson(e.message ?: "openPluginSession failed")}"}"""
}

/** `closePluginSession`: drops the session; closing an unknown one is not an error. */
internal fun handleClosePluginSession(id: Long, raw: String): String {
    val sessionId = pluginParams(raw)["sessionId"] as? String
    val closed = sessionId != null && PluginSessions.close(sessionId)
    return """{"id":$id,"result":{"closed":$closed}}"""
}

/**
 * `analyzePluginFiles`: runs the session's rules on each `{path, source}` of
 * the batch, `threads` files at a time. A rule that throws is reported under
 * `ruleErrors` and a file that cannot be read or parsed under `fileErrors`; the
 * other files still run. Findings keep the order of the requested files: the
 * oracle facts are built before the threads start and only read after, and each
 * file writes its own outcome slot.
 */
internal fun handleAnalyzePluginFiles(id: Long, raw: String, session: AnalysisSession): String {
    val params = pluginParams(raw)
    val sessionId = params["sessionId"] as? String
    val plugin = sessionId?.let(PluginSessions::get)
        ?: return """{"id":$id,"error":"$UNKNOWN_PLUGIN_SESSION: ${escJson(sessionId.orEmpty())}"}"""
    val files = (params["files"] as? List<*>).orEmpty().mapNotNull { entry ->
        val file = entry as? Map<*, *> ?: return@mapNotNull null
        val path = file["path"] as? String ?: return@mapNotNull null
        path to file["source"] as? String
    }
    val threads = ((params["threads"] as? Number)?.toInt() ?: 1).coerceIn(1, MAX_PLUGIN_BATCH_THREADS)
    val rules = PluginRuleRegistry.selected(plugin.ruleIds)
    val oracle = if (rules.any { Capability.NEEDS_RESOLVER.name in it.descriptor.needs }) {
        batchOracleFacts(session, files.map { it.first })
    } else {
        emptyMap()
    }
    val outcomes = arrayOfNulls<FileOutcome>(files.size)
    runConcurrently(files.indices.toList(), threads) { i ->
        val (path, source) = files[i]
        outcomes[i] = checkPluginFile(path, source, rules, plugin, oracle[path])
    }
    val findings = outcomes.flatMap { it?.findings.orEmpty() }
    val ruleErrors = linkedMapOf<String, Map<String, String>>()
    val fileErrors = linkedMapOf<String, String>()
    files.forEachIndexed { i, (path, _) ->
        val outcome = outcomes[i] ?: return@forEachIndexed
        if (outcome.ruleErrors.isNotEmpty()) ruleErrors[path] = outcome.ruleErrors
        outcome.fileError?.let { fileErrors[path] = it }
    }
    return PluginResponse.buildAnalyzeFiles(id, findings, ruleErrors, fileErrors)
}

private class FileOutcome(
    val findings: List<PluginRuleRunner.PluginFinding> = emptyList(),
    val ruleErrors: Map<String, String> = emptyMap(),
    val fileError: String? = null,
)

private class OracleFacts(
    val expressions: Map<String, ExpressionPayload>,
    val lambdaSuspend: Map<String, Boolean>,
    val plugin: PluginFileFacts?,
)

private fun checkPluginFile(
    path: String, source: String?, rules: List<LoadedPluginRule>, plugin: PluginSession, oracle: OracleFacts?,
): FileOutcome {
    // A file the rules cannot see must not stop the rest of the batch.
    @Suppress("TooGenericExceptionCaught")
    return try {
        val text = source ?: java.io.File(path).readText()
        // A blank file has nothing to check; an error here would stop the Go side from caching the run.
        if (text.isBlank()) return FileOutcome()
        val resolver = FirOracleResolver(
            oracle?.expressions.orEmpty(), FileOffsetTable(text), oracle?.lambdaSuspend.orEmpty(), oracle?.plugin,
        )
        KtFileParser.parse(text, pathHint = path).use { parsed ->
            val file = KritFile(path = path, text = text, ktFile = parsed.ktFile)
            val run = PluginRuleRunner.run(file, rules, plugin.ruleConfigs, resolver, plugin.contexts)
            FileOutcome(findings = run.findings, ruleErrors = run.errors)
        }
    } catch (e: Exception) {
        FileOutcome(fileError = e.message ?: e.javaClass.simpleName)
    }
}

/**
 * One K2 oracle pass over the batch for the resolver. A pass that fails on the
 * batch is retried per file, so one file the compiler cannot take leaves the
 * others their facts; a file that fails alone gets an empty resolver, as on
 * `analyzeFile`.
 */
private fun batchOracleFacts(session: AnalysisSession, paths: List<String>): Map<String, OracleFacts> {
    fun analyze(of: List<String>): Map<String, OracleFacts> {
        val result = session.analyzePluginFacts(of)
        return of.mapNotNull { path ->
            val payload = result.files[path] ?: return@mapNotNull null
            path to OracleFacts(payload.expressions, payload.lambdaSuspendByLineCol, payload.pluginFacts)
        }.toMap()
    }
    @Suppress("TooGenericExceptionCaught")
    return try {
        analyze(paths)
    } catch (_: Exception) {
        paths.flatMap { path ->
            try {
                analyze(listOf(path)).entries.map { it.toPair() }
            } catch (_: Exception) {
                emptyList()
            }
        }.toMap()
    }
}

/** The request's `params` object (the Go client's shape), or the request itself. */
private fun pluginParams(raw: String): Map<*, *> {
    val root = ConfigJsonReader(raw, "plugin request").value() as? Map<*, *> ?: return emptyMap<String, Any?>()
    return root["params"] as? Map<*, *> ?: root
}
