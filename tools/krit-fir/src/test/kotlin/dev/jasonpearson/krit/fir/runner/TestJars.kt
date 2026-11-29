package dev.jasonpearson.krit.fir.runner

import java.io.File

/**
 * Jars the AnalysisSession tests compile their sources against. tools/krit-fir/build.gradle.kts resolves them and
 * hands their paths to the test JVM. A missing jar fails the test instead of skipping it: walking a Gradle cache found
 * nothing when GRADLE_USER_HOME was elsewhere, and six classes skipped every test while the run passed (#2057).
 */
internal object TestJars {
    val kotlinStdlib: String by lazy { jar("krit.fir.test.kotlinStdlib") }
    val kotlinTest: String by lazy { jar("krit.fir.test.kotlinTest") }
    val junit4: String by lazy { jar("krit.fir.test.junit4") }

    private fun jar(property: String): String {
        val path = System.getProperty(property)
        require(path != null && File(path).isFile) {
            "-D$property is ${path?.let { "'$it', not a file" } ?: "not set"}; run the tests through Gradle (./gradlew test), " +
                "which resolves the jar, or pass -D$property=<jar>"
        }
        return File(path).absolutePath
    }
}
