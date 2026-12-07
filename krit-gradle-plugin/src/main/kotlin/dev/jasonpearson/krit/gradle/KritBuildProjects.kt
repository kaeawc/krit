package dev.jasonpearson.krit.gradle

import groovy.json.JsonSlurper
import org.gradle.api.provider.Property
import org.gradle.api.provider.SetProperty
import org.gradle.api.services.BuildService
import org.gradle.api.services.BuildServiceParameters
import org.gradle.build.event.BuildEventsListenerRegistry
import org.gradle.tooling.events.FinishEvent
import org.gradle.tooling.events.OperationCompletionListener
import org.gradle.tooling.events.task.TaskFinishEvent
import org.gradle.tooling.events.task.TaskSuccessResult
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.ConcurrentHashMap
import javax.inject.Inject

/**
 * Holds the model file names of every project in one build, so the build stores the set once instead of once per
 * `kritExportModel` task (#2165). Each task takes only [fingerprint] of the set as an input.
 *
 * It also listens for the build's `kritExportModel` tasks. A task that runs leaves [PARTIAL_EXPORT] in the model
 * directory; when the build ends, the service removes it if every model of this build in the directory was exported
 * or found up to date by this build, so `krit gradle-model key --write` can stamp the directory only after a full
 * export (#2108).
 */
abstract class KritBuildProjects : BuildService<KritBuildProjects.Params>, OperationCompletionListener, AutoCloseable {
    interface Params : BuildServiceParameters {
        /** Model file names (`_root.json`, `feature__login.json`) of every project in the build. */
        val modelFiles: SetProperty<String>
        /** The build's root directory, as the models record it. */
        val rootDir: Property<String>
        /**
         * The build's path in the build tree: "" for the root build, ":shared" for an included build. Task finish
         * events name tasks by that path, and the service hears every build's tasks. Unset when unknown, and then no
         * task confirms a model.
         */
        val buildPath: Property<String>
    }

    /** Paths of the projects whose `kritExportModel` succeeded or was up to date in this build. */
    private val confirmed = ConcurrentHashMap.newKeySet<String>()

    override fun onFinish(event: FinishEvent) {
        if (event !is TaskFinishEvent || event.result !is TaskSuccessResult) return
        val prefix = parameters.buildPath.orNull ?: return
        var path = event.descriptor.taskPath
        if (!path.endsWith(":$EXPORT_TASK")) return
        if (prefix.isNotEmpty()) {
            if (!path.startsWith("$prefix:")) return
            path = path.removePrefix(prefix)
        }
        confirmed += path.removeSuffix(":$EXPORT_TASK").ifEmpty { ":" }
    }

    override fun close() {
        val root = parameters.rootDir.orNull ?: return
        val dir = File(root, MODEL_DIR)
        val marker = File(dir, PARTIAL_EXPORT)
        if (!marker.isFile) return
        val models = dir.listFiles { file -> file.isFile && file.name.endsWith(".json") } ?: return
        val full = models.all { file ->
            val model = runCatching { JsonSlurper().parse(file) as? Map<*, *> }.getOrNull() ?: return@all false
            if (model["rootDir"] != root) return@all false
            val paths = (model["projects"] as? List<*>)?.mapNotNull { (it as? Map<*, *>)?.get("path") as? String }
            !paths.isNullOrEmpty() && paths.all { it in confirmed }
        }
        if (full) marker.delete()
    }

    internal companion object {
        const val EXPORT_TASK = "kritExportModel"
        const val MODEL_DIR = ".krit/gradle-model"

        /** One service per build root, so an included build never reads the set of another build. */
        fun serviceName(rootPath: String): String = "kritBuildProjects-" + sha256(rootPath).take(12)

        /** A short value that changes whenever the set of [modelFiles] changes. */
        fun fingerprint(modelFiles: Set<String>): String =
            "${modelFiles.size}:" + sha256(modelFiles.sorted().joinToString("\n"))

        private fun sha256(text: String): String =
            MessageDigest.getInstance("SHA-256").digest(text.toByteArray()).joinToString("") { "%02x".format(it) }
    }
}

/** Gives the plugin the build's event registry, which only injection provides. */
internal abstract class KritBuildEvents {
    @get:Inject abstract val registry: BuildEventsListenerRegistry
}
