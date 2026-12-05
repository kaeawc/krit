package dev.jasonpearson.krit.gradle

import org.gradle.api.Project
import org.gradle.api.artifacts.component.ModuleComponentIdentifier
import org.gradle.api.file.FileCollection
import org.gradle.api.provider.Provider
import org.gradle.api.artifacts.verification.DependencyVerificationMode
import java.io.File
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean

/** The Gradle property that, like [KritExtension.resolvePlainPluginTwins], turns plain twin resolution on or off. */
internal const val RESOLVE_PLAIN_PLUGIN_TWINS_PROPERTY = "krit.resolvePlainPluginTwins"

/** Where Gradle reads dependency verification metadata from, relative to the build tree root. */
private const val VERIFICATION_METADATA = "gradle/verification-metadata.xml"

/**
 * Resolves the plain twins of one project's embeddable compiler plugin jars (#1725), for example
 * `org.jetbrains.kotlin:kotlin-compose-compiler-plugin:<v>` for `kotlin-compose-compiler-plugin-embeddable-<v>.jar`
 * ([plainTwinCoordinates]). One detached configuration per project holds every compilation's twins, so its graph
 * resolves once, and each distinct twin coordinate is read once and shared by the compilations that have it.
 *
 * Twins come from the project's own repositories. A twin that does not resolve (offline or not in the repositories)
 * is left out: it never fails the build. Dependency verification decides the rest, because its metadata would not
 * list a twin that no other configuration resolves:
 * - Strict verification never resolves twins, even with [KritExtension.resolvePlainPluginTwins] true: Gradle keeps a
 *   rejected artifact's failure for the whole build tree, so a later resolution elsewhere in the build would throw.
 * - Lenient verification resolves them only when [KritExtension.resolvePlainPluginTwins] or the
 *   `krit.resolvePlainPluginTwins` Gradle property is true; lenient mode reports an unlisted twin without failing.
 * - Without verification (no metadata, or `--dependency-verification off`) they resolve unless that setting is false.
 *
 * Nothing resolves at configuration time.
 */
internal class KritPlainPluginTwins(project: Project, extension: KritExtension) {
    private val logger = project.logger
    private val handler = project.dependencies
    private val choice: Provider<Boolean> = extension.resolvePlainPluginTwins.orElse(
        project.providers.gradleProperty(RESOLVE_PLAIN_PLUGIN_TWINS_PROPERTY)
            .map { it.trim().equals("true", ignoreCase = true) },
    )
    private val configuration = project.configurations.detachedConfiguration().apply { isTransitive = false }
    private val verification: Verification = dependencyVerification(project)
    private val resolved = ConcurrentHashMap<String, Set<File>>()
    private val noticed = AtomicBoolean()

    /** The resolved twins of the embeddable jars in [plugins], one compilation's compiler plugin classpath. */
    fun of(plugins: Provider<FileCollection>): Provider<Set<File>> {
        val coordinates = plugins.map { files -> files.files.mapNotNull { plainTwinCoordinates(it.name) }.distinct() }
        configuration.dependencies.addAllLater(coordinates.map { list -> list.map { handler.create(it) } })
        return coordinates.map { list ->
            if (list.isEmpty() || !enabled()) emptySet() else list.flatMapTo(LinkedHashSet()) { resolve(it) }
        }
    }

    private fun enabled(): Boolean {
        val chosen = choice.orNull
        return when (verification) {
            Verification.NONE -> chosen ?: true
            Verification.LENIENT -> chosen ?: false.also {
                notice(
                    "krit: dependency verification is on ($VERIFICATION_METADATA), so kritExportModel resolves " +
                        "no plain twins of embeddable compiler plugins; set krit { resolvePlainPluginTwins = true } " +
                        "or -P$RESOLVE_PLAIN_PLUGIN_TWINS_PROPERTY=true to resolve them",
                )
            }
            Verification.STRICT -> false.also {
                if (chosen != false) {
                    notice(
                        "krit: strict dependency verification is on ($VERIFICATION_METADATA), so " +
                            "kritExportModel resolves no plain twins of embeddable compiler plugins; " +
                            "--dependency-verification lenient or off allows them",
                    )
                }
            }
        }
    }

    private fun notice(message: String) {
        if (noticed.compareAndSet(false, true)) logger.info(message)
    }

    // Any resolution failure only means this twin is not used, so the build must never fail on it.
    @Suppress("TooGenericExceptionCaught")
    private fun resolve(coordinate: String): Set<File> = resolved.computeIfAbsent(coordinate) {
        val (group, name, version) = coordinate.split(':')
        try {
            configuration.incoming.artifactView {
                lenient(true)
                componentFilter { id ->
                    id is ModuleComponentIdentifier && id.group == group && id.module == name && id.version == version
                }
            }.files.files
        } catch (e: Exception) {
            // A lenient view absorbs a missing module; strict verification never gets here.
            val cause = generateSequence<Throwable>(e) { it.cause }.last()
            val reason = (cause.message ?: cause.javaClass.name).lineSequence().first()
            logger.info("krit: plain twin {} not used: {}", coordinate, reason)
            emptySet()
        }
    }

    /** How Gradle verifies this build's dependencies. */
    private enum class Verification { NONE, LENIENT, STRICT }

    private companion object {
        /**
         * The build's verification: none when the mode is off or no verification metadata exists at the build tree
         * root. Gradle reads only that one file and applies it to every included build, so an included build's own
         * `gradle/verification-metadata.xml` does not count.
         */
        fun dependencyVerification(project: Project): Verification {
            val mode = project.gradle.startParameter.dependencyVerificationMode
            if (mode == DependencyVerificationMode.OFF) return Verification.NONE
            val root = buildTreeRoot(project) ?: return Verification.STRICT.also {
                project.logger.info(
                    "krit: build tree root not found, so dependency verification counts as strict for plain twins",
                )
            }
            val metadata = project.objects.fileProperty().fileValue(File(root, VERIFICATION_METADATA))
            return when {
                !project.providers.fileContents(metadata).asBytes.isPresent -> Verification.NONE
                mode == DependencyVerificationMode.LENIENT -> Verification.LENIENT
                else -> Verification.STRICT
            }
        }

        /**
         * The root build's settings directory, which Gradle uses as the build tree root, or null when it cannot be
         * found. It repeats Gradle's own settings search from the root build's start directory, so it reads no other
         * project's model (Isolated Projects) and needs no API newer than Gradle 8.0.
         */
        // Any failure, including a missing Gradle API (LinkageError), falls back to strict verification.
        @Suppress("TooGenericExceptionCaught")
        fun buildTreeRoot(project: Project): File? = try {
            var root = project.gradle
            while (true) root = root.parent ?: break
            val start = root.startParameter.let { it.projectDir ?: it.currentDir }.absoluteFile
            // Gradle 8 runs a build with no settings file anywhere above it from its start directory.
            generateSequence(start) { it.parentFile }.firstOrNull { dir ->
                File(dir, "settings.gradle.kts").isFile || File(dir, "settings.gradle").isFile
            } ?: start
        } catch (e: Exception) {
            project.logger.info("krit: build tree root lookup failed", e)
            null
        } catch (e: LinkageError) {
            project.logger.info("krit: build tree root lookup failed", e)
            null
        }
    }
}
