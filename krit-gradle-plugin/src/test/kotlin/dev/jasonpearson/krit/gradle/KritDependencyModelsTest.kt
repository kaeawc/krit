package dev.jasonpearson.krit.gradle

import org.gradle.testkit.runner.BuildResult
import org.gradle.testkit.runner.GradleRunner
import org.gradle.testkit.runner.TaskOutcome
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File

/**
 * A project's kritCheck runs after its dependency projects' kritExportModel, so the scan reads their
 * models. Without that, a cold `kritCheck` could scan `:leaf` before `:core`'s and `:mid`'s model
 * files existed, and FIR compiled `:leaf` without their sources (#2140).
 */
class KritDependencyModelsTest {
    @TempDir lateinit var directory: File

    private fun fixture(): File {
        val root = File(directory, "chain").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText(
            "rootProject.name = \"chain\"\ninclude(\"core\", \"mid\", \"leaf\", \"plain\")\n"
        )
        // org.gradle.vfs.watch=false: file-system watching misses edits on some macOS hosts.
        File(root, "gradle.properties").writeText("org.gradle.vfs.watch=false\n")
        val binary = File(root, "fake-krit")
        // Records which model files exist when krit runs, then writes the report.
        binary.writeText(
            """#!/bin/sh
            ls "${root.absolutePath}/.krit/gradle-model" > "${root.absolutePath}/models-seen.txt"
            previous=""
            for arg in "${'$'}@"; do
              if [ "${'$'}previous" = "-o" ]; then printf '{}\n' > "${'$'}arg"; fi
              previous="${'$'}arg"
            done
            """.trimIndent() + "\n"
        )
        binary.setExecutable(true)
        val krit = "krit { advanced { binary.set(file(\"${'$'}{rootDir}/fake-krit\")) } }"
        val deps = mapOf(
            "core" to "",
            "mid" to "api(project(\":core\"))",
            // :plain has no krit plugin, so it has no model to wait for.
            "leaf" to "implementation(project(\":mid\")); implementation(project(\":plain\"))",
        )
        deps.forEach { (name, dependency) ->
            val dir = File(root, name).also { it.mkdirs() }
            File(dir, "build.gradle.kts").writeText(
                "plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n$krit\ndependencies { $dependency }\n"
            )
            val cls = name.replaceFirstChar(Char::uppercase)
            File(dir, "src/main/kotlin/$cls.kt").apply { parentFile.mkdirs(); writeText("class ${cls}Kt\n") }
        }
        File(root, "plain").mkdirs()
        File(root, "plain/build.gradle.kts").writeText("plugins { `java-library` }\n")
        return root
    }

    private fun run(root: File, vararg args: String): BuildResult = GradleRunner.create()
        .withProjectDir(root)
        .withPluginClasspath()
        .withEnvironment(System.getenv() - "KRIT_FIR_JAR")
        .withArguments(*args, "--offline", "--stacktrace")
        .build()

    @Test
    fun `a project's check exports its dependency projects' models first`() {
        val root = fixture()
        val result = run(root, ":leaf:kritCheck")
        assertEquals(TaskOutcome.SUCCESS, result.task(":leaf:kritCheck")?.outcome, result.output)
        // Transitive too: :leaf reaches :core only through :mid's api dependency.
        assertEquals(TaskOutcome.SUCCESS, result.task(":mid:kritExportModel")?.outcome, result.output)
        assertEquals(TaskOutcome.SUCCESS, result.task(":core:kritExportModel")?.outcome, result.output)
        assertEquals(setOf("core.json", "leaf.json", "mid.json"),
            File(root, "models-seen.txt").readLines().filter { it.endsWith(".json") }.toSet())
        // The models are enough: nothing upstream is compiled, and :plain has no model to export.
        assertNull(result.task(":mid:compileKotlin"), result.output)
        assertNull(result.task(":plain:jar"), result.output)
    }

    @Test
    fun `a project with no project dependencies exports only its own model`() {
        val root = fixture()
        val result = run(root, ":core:kritCheck")
        assertEquals(TaskOutcome.SUCCESS, result.task(":core:kritCheck")?.outcome, result.output)
        assertNull(result.task(":mid:kritExportModel"), result.output)
        assertNull(result.task(":leaf:kritExportModel"), result.output)
    }

    @Test
    fun `the wiring works with isolated projects and the configuration cache`() {
        val root = fixture()
        val args = arrayOf(":leaf:kritCheck", "--configuration-cache", "-Dorg.gradle.unsafe.isolated-projects=true")
        val first = run(root, *args)
        assertEquals(TaskOutcome.SUCCESS, first.task(":core:kritExportModel")?.outcome, first.output)
        val second = run(root, *args)
        assertTrue(second.output.contains("Reusing configuration cache"), second.output)
        assertEquals(TaskOutcome.UP_TO_DATE, second.task(":leaf:kritCheck")?.outcome, second.output)
    }
}
