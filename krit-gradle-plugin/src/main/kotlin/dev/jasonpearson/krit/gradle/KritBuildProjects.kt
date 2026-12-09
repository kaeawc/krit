package dev.jasonpearson.krit.gradle

import groovy.json.JsonSlurper
import org.gradle.api.file.RegularFileProperty
import org.gradle.api.logging.Logging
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
import java.util.concurrent.TimeUnit
import javax.inject.Inject

/**
 * Holds the model file names of every project in one build, so the build stores the set once instead of once per
 * `kritExportModel` task (#2165). Each task takes only [fingerprint] of the set as an input.
 *
 * It also listens for the build's `kritExportModel` tasks. A task that runs leaves [PARTIAL_EXPORT] in the model
 * directory; when the build ends, the service removes it if every model of this build in the directory was exported
 * or found up to date by this build, so `krit gradle-model key --write` can stamp the directory only after a full
 * export (#2108). Unless [Params.writeStamp] is false, it then runs that command itself (#2277), also for a build
 * that confirms every model of an unstamped directory without exporting. When the krit binary is not available or
 * the command fails, it warns, naming the manual command, and leaves the models unstamped.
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
        /** Whether a build that confirms every model stamps them; the `krit.exportModel.writeStamp` property. */
        val writeStamp: Property<Boolean>
        /** The krit binary that stamps, when the build sets one (`advanced.binary`). */
        val kritBinary: RegularFileProperty
        /** Resolves the release binary for [toolVersion] when [kritBinary] is unset. */
        val binaryResolver: Property<KritBinaryResolver>
        val toolVersion: Property<String>
        /** The Gradle user home of the build, which the stamp process must resolve the same way the export did. */
        val gradleUserHome: Property<String>
        /** An offline build uses only a binary already downloaded. */
        val offline: Property<Boolean>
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
        if (confirmed.isEmpty()) return
        val dir = File(root, MODEL_DIR)
        val marker = File(dir, PARTIAL_EXPORT)
        val stamp = File(dir, INPUTS_STAMP)
        val stamping = parameters.writeStamp.getOrElse(false)
        if (!marker.isFile && (!stamping || stamp.isFile)) return
        val models = dir.listFiles { file -> file.isFile && file.name.endsWith(".json") } ?: return
        if (models.isEmpty()) return
        val full = models.all { file ->
            val model = runCatching { JsonSlurper().parse(file) as? Map<*, *> }.getOrNull() ?: return@all false
            if (model["rootDir"] != root) return@all false
            val paths = (model["projects"] as? List<*>)?.mapNotNull { (it as? Map<*, *>)?.get("path") as? String }
            !paths.isNullOrEmpty() && paths.all { it in confirmed }
        }
        if (!full) return
        val exported = marker.isFile
        if (exported && !marker.delete()) return
        // A build that confirms every model of an unstamped directory stamps it too, so an earlier failure heals. Only
        // a build that exported downloads a binary or warns about a failure.
        if (stamping && (exported || !stamp.isFile)) writeStamp(root, exported)
    }

    /**
     * Runs `krit gradle-model key --write` for [root]. That command refuses while [PARTIAL_EXPORT] is in the model
     * directory, so it never stamps models older than the build's inputs.
     */
    private fun writeStamp(root: String, exported: Boolean) {
        val logger = Logging.getLogger(KritBuildProjects::class.java)
        var log: File? = null
        val failure = try {
            runCatching {
                val output = File.createTempFile("krit-stamp", ".log").also { log = it }
                val binary = kritExecutable(download = exported && !parameters.offline.getOrElse(false))
                // A krit older than the command reads `gradle-model` as a scan path: it would scan the build and fail
                // with a misleading error (#2350).
                kritVersion(binary)?.takeIf { !supportsModelStamp(it) }?.let { version ->
                    return@runCatching "krit $version at $binary has no `gradle-model key` command; it needs krit " +
                        "$FIRST_STAMPING_VERSION or newer (set advanced.binary or advanced.toolVersion)"
                }
                val builder = ProcessBuilder(binary, "gradle-model", "key", "--write", "--root", root)
                    .directory(File(root))
                    .redirectErrorStream(true)
                    .redirectOutput(output)
                // The export recorded this home, so the stamp must hash the same files.
                parameters.gradleUserHome.orNull?.let { builder.environment()["GRADLE_USER_HOME"] = it }
                val process = builder.start()
                process.outputStream.close()
                if (!process.waitFor(STAMP_TIMEOUT_MINUTES, TimeUnit.MINUTES)) {
                    process.destroyForcibly()
                    return@runCatching "timed out"
                }
                if (process.exitValue() != 0) "exit ${process.exitValue()}: ${output.readText().trim()}" else null
            }.getOrElse { it.message ?: it.toString() }
        } finally {
            log?.delete()
        } ?: return
        val state = if (exported) "was exported" else "was confirmed up to date"
        logger.warn(
            "krit: the Gradle model in $root/$MODEL_DIR $state but not stamped ($failure), so krit keeps its " +
                "project-wide checks; run `krit gradle-model key --write` to stamp it, or set " +
                "$WRITE_STAMP_PROPERTY=false to stop the build from trying",
        )
    }

    /** The version `binary --version` reports (`0.5.0`, `dev`), or null when it does not answer as krit does. */
    private fun kritVersion(binary: String): String? = runCatching {
        val process = ProcessBuilder(binary, "--version").redirectErrorStream(true).start()
        process.outputStream.close()
        if (!process.waitFor(VERSION_TIMEOUT_SECONDS, TimeUnit.SECONDS)) {
            process.destroyForcibly().waitFor(VERSION_TIMEOUT_SECONDS, TimeUnit.SECONDS)
            return null
        }
        val line = process.inputStream.bufferedReader().readLine().orEmpty().trim()
        line.removePrefix("krit ").takeIf { line.startsWith("krit ") && it.isNotBlank() }
    }.getOrNull()

    private fun kritExecutable(download: Boolean): String {
        parameters.kritBinary.orNull?.let { return it.asFile.absolutePath }
        val resolver = parameters.binaryResolver.orNull ?: error("no krit binary is configured")
        val version = parameters.toolVersion.orNull?.takeIf { it.isNotBlank() }
            ?: error("no krit version is configured")
        return resolver.resolve(version, download).absolutePath
    }

    internal companion object {
        const val EXPORT_TASK = "kritExportModel"
        const val MODEL_DIR = ".krit/gradle-model"
        /** Gradle property that turns off the stamp a full export writes. */
        const val WRITE_STAMP_PROPERTY = "krit.exportModel.writeStamp"
        private const val STAMP_TIMEOUT_MINUTES = 5L
        private const val VERSION_TIMEOUT_SECONDS = 30L

        /** The first krit release with `krit gradle-model key` (#1663, #2277). */
        const val FIRST_STAMPING_VERSION = "0.6.0"

        /** The first 0.6.0 nightly with the command: earlier ones were built before it landed. */
        private const val FIRST_STAMPING_NIGHTLY = "20261126"

        /**
         * Whether a krit reporting [version] has `gradle-model key`: [FIRST_STAMPING_VERSION] or later, a 0.6.0 nightly
         * from [FIRST_STAMPING_NIGHTLY] on, or a version that is not exactly a release number (`dev`, a bare hash, or a
         * `git describe` source build such as `v0.5.0-12-gabc1234`), which is taken to be current.
         */
        fun supportsModelStamp(version: String): Boolean {
            val match = RELEASE_VERSION.find(version) ?: return true
            val numbers = match.groupValues.drop(1).take(3).map(String::toInt)
            val first = FIRST_STAMPING_VERSION.split('.').map(String::toInt)
            for (i in 0..2) {
                if (numbers[i] != first[i]) return numbers[i] > first[i]
            }
            val nightly = match.groupValues[4]
            return nightly.isEmpty() || nightly >= FIRST_STAMPING_NIGHTLY
        }

        private val RELEASE_VERSION = Regex("^v?(\\d+)\\.(\\d+)\\.(\\d+)(?:-nightly\\.(\\d{8}))?$")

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
