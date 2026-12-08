package dev.jasonpearson.krit.gradle

import org.gradle.testkit.runner.BuildResult
import org.gradle.testkit.runner.GradleRunner
import org.gradle.testkit.runner.TaskOutcome
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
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

    /** Runs with the test sources' fake Android and KMP plugins on the plugin classpath. */
    private fun runWithFakes(root: File, vararg args: String): BuildResult {
        val runner = GradleRunner.create().withPluginClasspath()
        val classes = File(FakeAndroidPlugin::class.java.protectionDomain.codeSource.location.toURI())
        val resources = File(requireNotNull(FakeAndroidPlugin::class.java.classLoader
            .getResource("META-INF/gradle-plugins/com.android.library.properties")).toURI()).parentFile.parentFile.parentFile
        return runner.withProjectDir(root)
            .withPluginClasspath(runner.pluginClasspath + listOf(classes, resources))
            .withEnvironment(System.getenv() - "KRIT_FIR_JAR")
            .withArguments(*args, "--offline", "--stacktrace")
            .build()
    }

    private fun scheduled(result: BuildResult): List<String> =
        result.output.lines().filter { it.endsWith(" SKIPPED") }.map { it.removeSuffix(" SKIPPED") }

    private fun multiProject(name: String, vararg projects: Pair<String, String>): File {
        val root = File(directory, name).also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText(
            "rootProject.name = \"$name\"\ninclude(${projects.joinToString { "\"${it.first}\"" }})\n"
        )
        File(root, "gradle.properties").writeText("org.gradle.vfs.watch=false\n")
        File(root, "build.gradle.kts").writeText("")
        projects.forEach { (project, script) ->
            val dir = File(root, project).also { it.mkdirs() }
            File(dir, "build.gradle.kts").writeText(script)
            File(dir, "android.jar").writeBytes(byteArrayOf())
            File(dir, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        }
        return root
    }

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
    fun `a non-krit project with only a default artifact is not scheduled`() {
        val root = fixture()
        File(root, "settings.gradle.kts").appendText("include(\"bare\")\n")
        File(root, "bare").mkdirs()
        // Only `base` and a `default` artifact: no attributed variants, so `default` is the fallback.
        File(root, "bare/build.gradle.kts").writeText(
            "plugins { base }\n" +
                "val myZip by tasks.registering(Zip::class) { from(\"src\"); archiveFileName.set(\"x.zip\") }\n" +
                "artifacts { add(\"default\", myZip) }\n"
        )
        File(root, "leaf/build.gradle.kts").appendText(
            "dependencies { implementation(project(mapOf(\"path\" to \":bare\", \"configuration\" to \"default\"))) }\n"
        )
        val dry = run(root, ":leaf:kritCheck", "--dry-run")
        assertFalse(dry.output.contains(":bare:myZip"), dry.output)
        // The upstream models are still waited for.
        assertTrue(dry.output.contains(":mid:kritExportModel"), dry.output)
        val result = run(root, ":leaf:kritCheck")
        assertNull(result.task(":bare:myZip"), result.output)
        assertEquals(TaskOutcome.SUCCESS, result.task(":core:kritExportModel")?.outcome, result.output)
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

    @Test
    fun `kritBaseline exports its dependency projects' models first`() {
        val result = run(fixture(), ":leaf:kritBaseline", "--dry-run")
        val tasks = scheduled(result)
        assertTrue(":mid:kritExportModel" in tasks && ":core:kritExportModel" in tasks, result.output)
    }

    @Test
    fun `an upstream project's exportModel false is not overridden`() {
        val root = fixture()
        File(root, "mid/build.gradle.kts").appendText("krit { exportModel = false }\n")
        val tasks = scheduled(run(root, ":leaf:kritCheck", "--dry-run"))
        assertFalse(":mid:kritExportModel" in tasks, tasks.toString())
        assertTrue(":core:kritExportModel" in tasks, tasks.toString())
    }

    // KGP puts a KMP test compilation's main outputs on its classpath as a file dependency built by
    // compileKotlinJvm; waiting for the dependency models must not build it (#1752).
    @Test
    fun `a KMP check compiles neither its own main code nor upstream code`() {
        val kmp = "plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n"
        val root = multiProject("kmp-chain",
            "lib" to kmp,
            "app" to kmp + "dependencies { add(\"jvmMainCompileClasspath\", project(\":lib\")); " +
                "add(\"jvmTestCompileClasspath\", project(\":lib\")) }\n")
        val result = runWithFakes(root, ":app:kritCheck", "--dry-run", "-PfakeOwnOutputs", "-PfakeListedJar")
        val tasks = scheduled(result)
        assertTrue(":lib:kritExportModel" in tasks, result.output)
        assertEquals(emptyList<String>(), tasks.filter { it.substringAfterLast(':').startsWith("compile") },
            result.output)
    }

    // A com.android.test module compiles against its tested app through android.targetProjectPath,
    // not a project dependency on its compile classpath.
    @Test
    fun `a com android test module's check exports the tested app's model first`() {
        val root = multiProject("android-test",
            "app" to "plugins { id(\"com.android.application\"); id(\"dev.jasonpearson.krit\") }\n",
            "benchmark" to "plugins { id(\"com.android.test\"); id(\"dev.jasonpearson.krit\") }\n")
        val result = runWithFakes(root, ":benchmark:kritCheck", "--dry-run",
            "-PfakeTestModules=benchmark", "-PfakeTargetProjectPath=:app")
        assertTrue(":app:kritExportModel" in scheduled(result), result.output)
    }

    // AGP's variants carry build-type and usage attributes the krit model variant does not, so
    // reselecting the model from an Android compile classpath could be ambiguous and, being
    // lenient, drop the wait without a word.
    @Test
    fun `an Android check waits for an Android dependency's model despite AGP's variant attributes`() {
        val attributes = """
            val buildType = Attribute.of("com.android.build.api.attributes.BuildTypeAttr", String::class.java)
            fun AttributeContainer.agp(type: String) {
                attribute(buildType, type)
                attribute(Usage.USAGE_ATTRIBUTE, objects.named(Usage::class.java, Usage.JAVA_API))
            }
        """.trimIndent()
        val header = "import org.gradle.api.attributes.AttributeContainer\n" +
            "plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n$attributes\n"
        val root = multiProject("android-chain",
            "lib" to header + listOf("debug", "release").joinToString("") { type ->
                "configurations.create(\"${type}ApiElements\") { isCanBeConsumed = true; isCanBeResolved = false; attributes.agp(\"$type\") }\n"
            },
            "app" to header + "configurations.named(\"debugCompileClasspath\") { attributes.agp(\"debug\") }\n" +
                "dependencies { add(\"debugCompileClasspath\", project(\":lib\")) }\n")
        val result = runWithFakes(root, ":app:kritCheck", "--dry-run")
        assertTrue(":lib:kritExportModel" in scheduled(result), result.output)
    }
}
