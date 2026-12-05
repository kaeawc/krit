package dev.jasonpearson.krit.fir.plugins

import java.util.concurrent.atomic.AtomicLong

/**
 * What `openPluginSession` uploads once per scan (#2141): the rule selection,
 * their options and the project contexts, which every `analyzePluginFiles`
 * batch of the scan reuses instead of carrying them again.
 */
internal class PluginSession(
    val ruleIds: List<String>?,
    val ruleConfigs: Map<String, Map<String, Any?>>,
    val contexts: PluginRuleRunner.ProjectContexts,
)

/**
 * The daemon's open plugin sessions. Only the newest [MAX_SESSIONS] are kept,
 * so a client that exits without closing its session leaks nothing for long; a
 * batch naming a dropped session gets an `Unknown plugin session` error and
 * the client opens a new one.
 */
internal object PluginSessions {
    internal const val MAX_SESSIONS = 8

    private val nextId = AtomicLong()
    private val sessions = LinkedHashMap<String, PluginSession>()

    @Synchronized
    fun open(session: PluginSession): String {
        val id = "plugin-session-${nextId.incrementAndGet()}"
        sessions[id] = session
        while (sessions.size > MAX_SESSIONS) {
            sessions.remove(sessions.keys.first())
        }
        return id
    }

    @Synchronized
    fun get(id: String): PluginSession? = sessions[id]

    @Synchronized
    fun close(id: String): Boolean = sessions.remove(id) != null

    @Synchronized
    internal fun resetForTesting() {
        sessions.clear()
    }
}
