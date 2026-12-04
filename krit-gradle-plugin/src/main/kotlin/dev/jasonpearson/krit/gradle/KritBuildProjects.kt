package dev.jasonpearson.krit.gradle

import org.gradle.api.provider.SetProperty
import org.gradle.api.services.BuildService
import org.gradle.api.services.BuildServiceParameters
import java.security.MessageDigest

/**
 * Holds the model file names of every project in one build, so the build stores the set once instead of once per
 * `kritExportModel` task (#2165). Each task takes only [fingerprint] of the set as an input.
 */
abstract class KritBuildProjects : BuildService<KritBuildProjects.Params> {
    interface Params : BuildServiceParameters {
        /** Model file names (`_root.json`, `feature__login.json`) of every project in the build. */
        val modelFiles: SetProperty<String>
    }

    internal companion object {
        /** One service per build root, so an included build never reads the set of another build. */
        fun serviceName(rootPath: String): String = "kritBuildProjects-" + sha256(rootPath).take(12)

        /** A short value that changes whenever the set of [modelFiles] changes. */
        fun fingerprint(modelFiles: Set<String>): String =
            "${modelFiles.size}:" + sha256(modelFiles.sorted().joinToString("\n"))

        private fun sha256(text: String): String =
            MessageDigest.getInstance("SHA-256").digest(text.toByteArray()).joinToString("") { "%02x".format(it) }
    }
}
