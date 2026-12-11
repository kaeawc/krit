package dev.jasonpearson.krit.gradle

import groovy.json.JsonSlurper
import org.gradle.testkit.runner.GradleRunner
import org.gradle.testkit.runner.TaskOutcome
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Assumptions.assumeTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Files
import java.security.MessageDigest
import java.util.jar.JarOutputStream
import java.util.jar.JarEntry

class KritExportModelTest {
    @TempDir lateinit var directory: File

    private fun fixture(): File {
        val root = File(directory, "fixture").also { it.mkdirs() }
        val artifact = File(root, "repo/com/example/testlib/1.0/testlib-1.0.jar")
        artifact.parentFile.mkdirs()
        JarOutputStream(artifact.outputStream()).use { }
        artifact.resolveSibling("testlib-1.0.pom").writeText("""
            <project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId>
            <artifactId>testlib</artifactId><version>1.0</version></project>
        """.trimIndent())
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"fixture\"\ninclude(\"app\", \"lib\", \"plain\")\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"dev.jasonpearson.krit\") }\n")
        File(root, "app").mkdirs()
        File(root, "app/build.gradle.kts").writeText("""
            plugins { `java-library`; id("dev.jasonpearson.krit") }
            repositories { maven { url = uri(rootProject.file("repo")) } }
            dependencies { implementation(project(":lib")); implementation("com.example:testlib:1.0") }
        """.trimIndent())
        File(root, "lib").mkdirs()
        File(root, "lib/build.gradle.kts").writeText("plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n")
        File(root, "plain").mkdirs()
        File(root, "plain/build.gradle.kts").writeText("plugins { id(\"dev.jasonpearson.krit\") }\n")
        return root
    }

    private fun runner(root: File, vararg args: String) = GradleRunner.create()
        .withProjectDir(root)
        .withPluginClasspath()
        .withArguments(*args, "--offline", "--stacktrace")

    private fun run(root: File, vararg args: String) = runner(root, *args).build()

    @Test
    fun `exportTests false exports main only and resolves no test classpath`() {
        val root = fixture()
        File(root, "app/build.gradle.kts").appendText("""

            apply(plugin = "java-test-fixtures")
            krit { exportTests = false }
            configurations.configureEach { incoming.beforeResolve { println("RESOLVED_CLASSPATH:" + name) } }
        """.trimIndent())
        val result = run(root, ":app:kritExportModel")
        val sets = sourceSets(File(root, ".krit/gradle-model/app.json"))
        assertEquals(listOf("main"), sets.map { it["kind"] }, "only production source sets are exported")
        val resolved = Regex("RESOLVED_CLASSPATH:(\\S+)").findAll(result.output).map { it.groupValues[1] }.toSet()
        assertTrue("compileClasspath" in resolved, result.output)
        assertEquals(emptySet<String>(), resolved.filter { it.contains("test", ignoreCase = true) }.toSet(), result.output)
        val defaults = run(root, ":lib:kritExportModel")
        assertEquals(setOf("main", "test"), sourceSets(File(root, ".krit/gradle-model/lib.json")).map { it["kind"] }.toSet(),
            defaults.output)
    }

    // #1663: a re-exported model invalidates `krit gradle-model key --write`'s stamp; an
    // up-to-date export leaves it.
    @Test
    fun `re-exporting a model removes the inputs stamp`() {
        val root = fixture()
        val stamp = File(root, ".krit/gradle-model/inputs.key").apply { parentFile.mkdirs(); writeText("gm1-old\n") }
        // The export would stamp lib.json, the only model, itself (#2277).
        run(root, ":lib:kritExportModel", "-P$WRITE_STAMP=false")
        assertFalse(stamp.exists(), "the export rewrote the model")
        stamp.writeText("gm1-new\n")
        assertEquals(TaskOutcome.UP_TO_DATE, run(root, ":lib:kritExportModel").task(":lib:kritExportModel")?.outcome)
        assertTrue(stamp.isFile, "an up-to-date export keeps the stamp")
    }

    // #2108: a per-project export leaves export.partial, so `krit gradle-model key --write` cannot stamp models older
    // than the build; a build that exports or confirms every model removes it.
    @Test
    fun `a per-project export leaves the partial export marker until a full export`() {
        val root = fixture()
        val marker = File(root, ".krit/gradle-model/export.partial")
        run(root, "kritExportModel")
        assertTrue(File(root, ".krit/gradle-model/app.json").isFile)
        assertFalse(marker.exists(), "a full export confirmed every model")
        File(root, "lib/build.gradle.kts").appendText("\ndependencies { implementation(\"com.example:testlib:1.0\") }\n" +
            "repositories { maven { url = uri(rootProject.file(\"repo\")) } }\n")
        assertEquals(TaskOutcome.SUCCESS, run(root, ":lib:kritExportModel").task(":lib:kritExportModel")?.outcome)
        assertTrue(marker.isFile, "only :lib was exported, so app.json may be older than the build")
        val full = run(root, "kritExportModel")
        assertEquals(TaskOutcome.UP_TO_DATE, full.task(":lib:kritExportModel")?.outcome, full.output)
        assertFalse(marker.exists(), "every model was exported or up to date: ${full.output}")
    }

    // #2108: the listener comes back from the configuration cache, so a reused entry still confirms every model.
    @Test
    fun `a configuration cache hit that finds every model up to date removes the partial export marker`() {
        val root = fixture()
        val marker = File(root, ".krit/gradle-model/export.partial")
        run(root, "kritExportModel", "--configuration-cache")
        assertFalse(marker.exists(), "a full export confirmed every model")
        marker.writeText("")
        val hit = run(root, "kritExportModel", "--configuration-cache")
        assertTrue("Reusing configuration cache" in hit.output, hit.output)
        assertEquals(TaskOutcome.UP_TO_DATE, hit.task(":app:kritExportModel")?.outcome, hit.output)
        assertFalse(marker.exists(), "every model was up to date: ${hit.output}")
    }

    // #2108: @Classpath ignores jar names, so a coordinate change with byte-identical jars must still rerun the export.
    @Test
    fun `a coordinate change with a byte-identical jar reruns the export`() {
        val root = fixture()
        val first = File(root, "repo/com/example/testlib/1.0/testlib-1.0.jar")
        val second = File(root, "repo/com/example/otherlib/1.0/otherlib-1.0.jar")
        second.parentFile.mkdirs()
        first.copyTo(second)
        second.resolveSibling("otherlib-1.0.pom").writeText("""
            <project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId>
            <artifactId>otherlib</artifactId><version>1.0</version></project>
        """.trimIndent())
        run(root, ":app:kritExportModel")
        assertTrue(File(root, ".krit/gradle-model/app.json").readText().contains("testlib-1.0.jar"))
        File(root, "app/build.gradle.kts").writeText(File(root, "app/build.gradle.kts").readText()
            .replace("com.example:testlib:1.0", "com.example:otherlib:1.0"))
        val changed = run(root, ":app:kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, changed.task(":app:kritExportModel")?.outcome, changed.output)
        val json = File(root, ".krit/gradle-model/app.json").readText()
        assertTrue(json.contains("otherlib-1.0.jar") && !json.contains("testlib-1.0.jar"), json)
    }

    // #2108: a failed export confirms nothing, so the marker stays.
    @Test
    fun `a failed export keeps the partial export marker`() {
        val root = fixture()
        val marker = File(root, ".krit/gradle-model/export.partial")
        run(root, "kritExportModel")
        marker.writeText("")
        File(root, "lib/build.gradle.kts").appendText(
            "\ntasks.matching { it.name == \"kritExportModel\" }.configureEach { doFirst { throw GradleException(\"export failed\") } }\n")
        val failed = runner(root, "kritExportModel", "--continue").buildAndFail()
        assertEquals(TaskOutcome.FAILED, failed.task(":lib:kritExportModel")?.outcome, failed.output)
        assertEquals(TaskOutcome.UP_TO_DATE, failed.task(":app:kritExportModel")?.outcome, failed.output)
        assertTrue(marker.isFile, ":lib failed, so lib.json may be older than the build")
    }

    // #2108: each build's service counts only its own build's tasks, named by their build-tree path. The root build's
    // `:app:kritExportModel` is not the included build's `:app`, so exporting the root build and only the included
    // build's :lib keeps the included build's marker.
    @Test
    fun `an included build's marker counts only that build's exports`() {
        val root = fixture()
        File(root, "settings.gradle.kts").appendText("includeBuild(\"shared\")\n")
        File(root, "shared").mkdirs()
        File(root, "shared/settings.gradle.kts").writeText("rootProject.name = \"shared\"\ninclude(\"app\", \"lib\")\n")
        for (name in listOf("app", "lib")) {
            File(root, "shared/$name").mkdirs()
            File(root, "shared/$name/build.gradle.kts").writeText(
                "plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n")
        }
        val rootMarker = File(root, ".krit/gradle-model/export.partial")
        val sharedMarker = File(root, "shared/.krit/gradle-model/export.partial")
        val both = run(root, "kritExportModel", ":shared:app:kritExportModel", ":shared:lib:kritExportModel")
        assertTrue(File(root, "shared/.krit/gradle-model/app.json").isFile, both.output)
        assertTrue(File(root, "shared/.krit/gradle-model/lib.json").isFile, both.output)
        assertFalse(rootMarker.exists(), "the root build exported every model: ${both.output}")
        assertFalse(sharedMarker.exists(), "the included build exported every model: ${both.output}")
        File(root, "shared/lib/build.gradle.kts").appendText(
            "dependencies { implementation(\"com.example:testlib:1.0\") }\n" +
                "repositories { maven { url = uri(file(\"../../repo\")) } }\n")
        val partial = run(root, "kritExportModel", ":shared:lib:kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, partial.task(":shared:lib:kritExportModel")?.outcome, partial.output)
        assertFalse(rootMarker.exists(), "the root build exported every model: ${partial.output}")
        assertTrue(sharedMarker.isFile, "shared's app.json was not exported by this build: ${partial.output}")
    }

    /**
     * A fake `krit` that logs each `gradle-model key --write --root DIR` call to [log] and stamps DIR, refusing like the
     * real command while export.partial is there.
     */
    private fun stampingBinary(root: File, log: File, exit: Int = 0, version: String = "dev"): File {
        val binary = File(root, "fake-krit")
        binary.writeText("""#!/bin/sh
            if [ "${'$'}1" = "--version" ]; then echo "krit $version"; exit 0; fi
            echo "${'$'}*" >> '${log.absolutePath}'
            echo "${'$'}GRADLE_USER_HOME" >> '${log.absolutePath}.home'
            [ ${exit} -ne 0 ] && { echo "stamp broke" >&2; exit ${exit}; }
            dir=""; previous=""
            for arg in "${'$'}@"; do
              if [ "${'$'}previous" = "--root" ]; then dir="${'$'}arg/.krit/gradle-model"; fi
              previous="${'$'}arg"
            done
            if [ -f "${'$'}dir/export.partial" ]; then echo "partial export" >&2; exit 1; fi
            printf 'gm2-fake\n' > "${'$'}dir/inputs.key"
        """.trimIndent() + "\n")
        binary.setExecutable(true)
        for (name in listOf("app", "lib")) {
            File(root, "$name/build.gradle.kts").appendText("\nkrit { advanced { binary.set(file(\"../${binary.name}\")) } }\n")
        }
        return binary
    }

    // #2277: a build that exports every model stamps them with `krit gradle-model key --write`; a per-project export
    // leaves export.partial and so no stamp.
    @Test
    fun `a full export writes the inputs stamp and a per-project export does not`() {
        val root = fixture()
        val log = File(directory, "stamp.log")
        stampingBinary(root, log)
        val stamp = File(root, ".krit/gradle-model/inputs.key")
        val full = run(root, "kritExportModel")
        assertEquals("gm2-fake\n", stamp.readText(), full.output)
        assertEquals(listOf("gradle-model key --write --root ${modelPath(root)}"), log.readLines(), full.output)
        val upToDate = run(root, "kritExportModel")
        assertEquals(TaskOutcome.UP_TO_DATE, upToDate.task(":app:kritExportModel")?.outcome, upToDate.output)
        assertEquals(1, log.readLines().size, "a stamped directory with every model up to date is not stamped again")
        File(root, "lib/build.gradle.kts").appendText("\ndependencies { implementation(\"com.example:testlib:1.0\") }\n" +
            "repositories { maven { url = uri(rootProject.file(\"repo\")) } }\n")
        val partial = run(root, ":lib:kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, partial.task(":lib:kritExportModel")?.outcome, partial.output)
        assertTrue(File(root, ".krit/gradle-model/export.partial").isFile, partial.output)
        assertFalse(stamp.exists(), "app.json may be older than the build: ${partial.output}")
        assertEquals(1, log.readLines().size, "a per-project export does not try to stamp")
        run(root, "kritExportModel")
        assertTrue(stamp.isFile, "the next full export stamps again")
    }

    // #2350: a krit older than `gradle-model key` would read it as a scan path, scan the build and fail with a
    // misleading error; the build says which version it needs instead and never runs it.
    @Test
    fun `an export does not stamp with a krit too old for gradle-model key`() {
        val root = fixture()
        val log = File(directory, "stamp.log")
        stampingBinary(root, log, version = "0.5.0")
        val result = run(root, "kritExportModel")
        assertFalse(log.exists() && log.readLines().isNotEmpty(), "the old binary ran: ${log.takeIf { it.exists() }?.readText()}")
        assertTrue("krit 0.5.0" in result.output && "needs krit 0.6.0 or newer" in result.output, result.output)
        assertFalse(File(root, ".krit/gradle-model/inputs.key").exists(), result.output)
    }

    @Test
    fun `stamping needs krit 0_6_0 or a source build`() {
        for ((version, supported) in listOf(
            "0.5.0" to false, "0.5.9" to false, "v0.5.1" to false, "0.6.0" to true,
            "0.6.0-nightly.20261209" to true, "0.6.0-nightly.20261126" to true, "0.6.0-nightly.20261125" to false,
            "1.0.0" to true, "dev" to true, "" to true, "abc1234" to true,
            "v0.5.0-12-gabc1234" to true, "v0.5.1-3-gabc1234-dirty" to true, "v0.5.0-dirty" to true,
        )) {
            assertEquals(supported, KritBuildProjects.supportsModelStamp(version), version)
        }
    }

    @Test
    fun `the writeStamp property turns the stamp off`() {
        val root = fixture()
        val log = File(directory, "stamp.log")
        stampingBinary(root, log)
        val result = run(root, "kritExportModel", "-P$WRITE_STAMP=false")
        assertFalse(File(root, ".krit/gradle-model/export.partial").exists(), result.output)
        assertFalse(File(root, ".krit/gradle-model/inputs.key").exists(), result.output)
        assertFalse(log.exists(), result.output)
    }

    // #2277: without a krit binary, or when the command fails, the export still succeeds and the model stays unstamped.
    @Test
    fun `an export that cannot stamp warns and succeeds`() {
        val root = fixture()
        for (name in listOf("app", "lib")) {
            File(root, "$name/build.gradle.kts").appendText("\nkrit { advanced { binary.set(file(\"../missing-krit\")) } }\n")
        }
        val missing = run(root, "kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, missing.task(":app:kritExportModel")?.outcome, missing.output)
        assertTrue("was exported but not stamped" in missing.output, missing.output)
        assertTrue("krit gradle-model key --write" in missing.output, missing.output)
        assertFalse(File(root, ".krit/gradle-model/inputs.key").exists())
    }

    /** Puts a fake krit where the resolver caches the `toolVersion` release under [home], as an earlier download would. */
    private fun cachedDefaultBinary(home: File, log: File) {
        val platform = KritBinaryResolver.detectPlatform()
        val version = KritBinaryResolver.normalizeVersion(KritVersion.VERSION)
        val binary = File(home, ".gradle/krit/krit/$version/${platform.id}/${platform.binaryName}")
        binary.parentFile.mkdirs()
        binary.writeText("""#!/bin/sh
            if [ "${'$'}1" = "--version" ]; then echo "krit dev"; exit 0; fi
            echo "${'$'}*" >> '${log.absolutePath}'
            dir=""; previous=""
            for arg in "${'$'}@"; do
              if [ "${'$'}previous" = "--root" ]; then dir="${'$'}arg/.krit/gradle-model"; fi
              previous="${'$'}arg"
            done
            printf 'gm2-cached\n' > "${'$'}dir/inputs.key"
        """.trimIndent() + "\n")
        binary.setExecutable(true)
    }

    // #2277: with no `advanced.binary`, the stamp runs the cached `toolVersion` release.
    @Test
    fun `the default binary path stamps with the cached toolVersion release`() {
        val root = fixture()
        val home = File(directory, "home").also { it.mkdirs() }
        val log = File(directory, "stamp.log")
        cachedDefaultBinary(home, log)
        val result = run(root, "kritExportModel", "-Duser.home=${home.absolutePath}")
        assertEquals("gm2-cached\n", File(root, ".krit/gradle-model/inputs.key").readText(), result.output)
        assertEquals(listOf("gradle-model key --write --root ${modelPath(root)}"), log.readLines(), result.output)
    }

    // #2277: an offline build with nothing cached never downloads; the export succeeds and warns.
    @Test
    fun `an offline export with an empty cache warns and does not stamp`() {
        val root = fixture()
        val home = File(directory, "empty-home").also { it.mkdirs() }
        val result = run(root, "kritExportModel", "-Duser.home=${home.absolutePath}")
        assertEquals(TaskOutcome.SUCCESS, result.task(":app:kritExportModel")?.outcome, result.output)
        assertTrue("was exported but not stamped" in result.output, result.output)
        assertFalse(File(root, ".krit/gradle-model/inputs.key").exists(), result.output)
        assertFalse(File(home, ".gradle/krit").exists(), "an offline build downloads nothing")
    }

    // #2277: the stamp process resolves the same Gradle user home as the export that wrote the model.
    @Test
    fun `the stamp process gets the build's Gradle user home`() {
        val root = fixture()
        val log = File(directory, "stamp.log")
        stampingBinary(root, log)
        val home = Files.createTempDirectory("krit-gradle-home").toFile()
        try {
            val result = run(root, "kritExportModel", "-g", home.absolutePath)
            assertTrue(File(root, ".krit/gradle-model/inputs.key").isFile, result.output)
            val seen = File(log.absolutePath + ".home").readLines().single()
            assertEquals(home.canonicalPath, File(seen).canonicalPath, result.output)
        } finally {
            deleteWithRetries(home)
        }
    }

    // #2277: a build that only confirms the models and cannot repair the missing stamp warns with the manual command.
    @Test
    fun `a repair that cannot stamp warns with the manual command`() {
        val root = fixture()
        for (name in listOf("app", "lib")) {
            File(root, "$name/build.gradle.kts").appendText("\nkrit { advanced { binary.set(file(\"../missing-krit\")) } }\n")
        }
        run(root, "kritExportModel", "-P$WRITE_STAMP=false")
        val repair = run(root, "kritExportModel")
        assertEquals(TaskOutcome.UP_TO_DATE, repair.task(":app:kritExportModel")?.outcome, repair.output)
        assertTrue("was confirmed up to date but not stamped" in repair.output, repair.output)
        assertTrue("krit gradle-model key --write" in repair.output, repair.output)
    }

    @Test
    fun `a stamp command that fails warns with its output and the export succeeds`() {
        val root = fixture()
        stampingBinary(root, File(directory, "stamp.log"), exit = 3)
        val failed = run(root, "kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, failed.task(":app:kritExportModel")?.outcome, failed.output)
        assertTrue("exit 3: stamp broke" in failed.output, failed.output)
        assertFalse(File(root, ".krit/gradle-model/inputs.key").exists())
    }

    // #2277: a configuration cache hit still stamps, and a full build of an unstamped directory heals it.
    @Test
    fun `a configuration cache hit stamps a directory whose stamp is gone`() {
        val root = fixture()
        val log = File(directory, "stamp.log")
        stampingBinary(root, log)
        val stamp = File(root, ".krit/gradle-model/inputs.key")
        run(root, "kritExportModel", "--configuration-cache")
        assertTrue(stamp.isFile)
        stamp.delete()
        val hit = run(root, "kritExportModel", "--configuration-cache")
        assertTrue("Reusing configuration cache" in hit.output, hit.output)
        assertEquals(TaskOutcome.UP_TO_DATE, hit.task(":app:kritExportModel")?.outcome, hit.output)
        assertTrue(stamp.isFile, hit.output)
        assertEquals(2, log.readLines().size)
    }

    // #2277 end to end, with a krit built from this checkout (`go build -o /tmp/krit ./cmd/krit`; KRIT_TEST_BINARY).
    @Test
    fun `a full export stamps the key krit gradle-model key prints`() {
        val krit = File(System.getenv("KRIT_TEST_BINARY").orEmpty())
        assumeTrue(krit.isFile && krit.canExecute(), "KRIT_TEST_BINARY names no krit binary")
        val root = fixture()
        for (name in listOf("app", "lib")) {
            File(root, "$name/build.gradle.kts")
                .appendText("\nkrit { advanced { binary.set(file(\"${krit.absolutePath}\")) } }\n")
        }
        val full = run(root, "kritExportModel")
        val stamp = File(root, ".krit/gradle-model/inputs.key")
        assertTrue(stamp.isFile, full.output)
        val key = ProcessBuilder(krit.absolutePath, "gradle-model", "key", "--root", root.path)
            .redirectErrorStream(true).start().let { it.inputStream.bufferedReader().readText().trim() to it.waitFor() }
        assertEquals(0, key.second, key.first)
        assertEquals(key.first, stamp.readLines().first(), "the stamp is current")
        File(root, "lib/build.gradle.kts").appendText("\ndependencies { implementation(\"com.example:testlib:1.0\") }\n" +
            "repositories { maven { url = uri(rootProject.file(\"repo\")) } }\n")
        run(root, ":lib:kritExportModel")
        assertFalse(stamp.exists())
        val refused = ProcessBuilder(krit.absolutePath, "gradle-model", "key", "--write", "--root", root.path)
            .redirectErrorStream(true).start().let { it.inputStream.bufferedReader().readText() to it.waitFor() }
        assertEquals(1, refused.second, "key --write refuses after a per-project export: ${refused.first}")
        assertFalse(stamp.exists())
    }

    @Test
    fun `model records the Gradle user home its jars come from`() {
        val root = fixture()
        // Keep the home outside @TempDir: its daemon can still write lock files when JUnit cleans up.
        val home = Files.createTempDirectory("krit-gradle-home").toFile()
        try {
            GradleRunner.create().withProjectDir(root).withPluginClasspath()
                .withTestKitDir(home)
                .withArguments(":lib:kritExportModel", "--offline", "--stacktrace").build()
            @Suppress("UNCHECKED_CAST")
            val model = JsonSlurper().parse(File(root, ".krit/gradle-model/lib.json")) as Map<String, Any>
            assertEquals(home.canonicalPath, File(model["gradleUserHome"] as String).canonicalPath)
        } finally {
            deleteWithRetries(home)
        }
    }

    private fun deleteWithRetries(dir: File) {
        repeat(DELETE_ATTEMPTS) {
            if (dir.deleteRecursively() || !dir.exists()) return
            Thread.sleep(DELETE_RETRY_MILLIS)
        }
        assertFalse(dir.exists(), "could not delete $dir")
    }

    @Test
    fun `kritCheck reruns when exported dependency model changes`() {
        val root = fixture()
        val app = File(root, "app")
        val source = File(app, "src/main/kotlin/Example.kt")
        source.parentFile.mkdirs()
        source.writeText("class Example\n")
        val binary = File(root, "fake-krit")
        binary.writeText("""#!/bin/sh
            previous=""
            for arg in "${'$'}@"; do
              if [ "${'$'}previous" = "-o" ]; then printf '{}\n' > "${'$'}arg"; fi
              previous="${'$'}arg"
            done
        """.trimIndent() + "\n")
        binary.setExecutable(true)
        val buildFile = File(app, "build.gradle.kts")
        buildFile.appendText("\nkrit { advanced { binary.set(file(\"../fake-krit\")) }; fir = false }\n")

        val first = run(root, ":app:kritCheck")
        assertEquals(TaskOutcome.SUCCESS, first.task(":app:kritCheck")?.outcome)
        val second = run(root, ":app:kritCheck")
        assertEquals(TaskOutcome.UP_TO_DATE, second.task(":app:kritCheck")?.outcome)
        val before = File(root, ".krit/gradle-model/app.json").readText()

        val artifact = File(root, "repo/com/example/testlib/2.0/testlib-2.0.jar")
        artifact.parentFile.mkdirs()
        JarOutputStream(artifact.outputStream()).use { jar ->
            jar.putNextEntry(JarEntry("com/example/Marker.class"))
            jar.write(byteArrayOf(1, 2, 3))
            jar.closeEntry()
        }
        artifact.resolveSibling("testlib-2.0.pom").writeText("""
            <project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId>
            <artifactId>testlib</artifactId><version>2.0</version></project>
        """.trimIndent())
        buildFile.writeText(buildFile.readText().replace("testlib:1.0", "testlib:2.0"))

        val third = run(root, ":app:kritCheck")
        assertEquals(TaskOutcome.SUCCESS, third.task(":app:kritCheck")?.outcome, third.output)
        val after = File(root, ".krit/gradle-model/app.json").readText()
        assertFalse(before == after)
        assertTrue(after.contains("testlib-2.0.jar"))
    }

    private fun runWithFakePlugin(root: File, pluginClass: Class<*>, descriptorName: String,
                                  vararg args: String): org.gradle.testkit.runner.BuildResult =
        fakePluginRunner(root, pluginClass, descriptorName, *args).build()

    private fun fakePluginRunner(root: File, pluginClass: Class<*>, descriptorName: String,
                                 vararg args: String): GradleRunner {
        val runner = GradleRunner.create().withPluginClasspath()
        val classes = File(pluginClass.protectionDomain.codeSource.location.toURI())
        val descriptor = File(
            requireNotNull(pluginClass.classLoader.getResource(
                "META-INF/gradle-plugins/$descriptorName.properties"
            )).toURI()
        )
        val resources = descriptor.parentFile.parentFile.parentFile
        return runner.withProjectDir(root)
            .withPluginClasspath(runner.pluginClasspath + listOf(classes, resources))
            .withArguments(*args, "--offline", "--stacktrace")
    }

    private fun runWithFakeAndroid(root: File, vararg args: String) =
        runWithFakeAndroidPlugin(root, "com.android.library", *args)

    private fun runWithFakeAndroidPlugin(root: File, pluginId: String, vararg args: String) =
        runWithFakePlugin(root, FakeAndroidPlugin::class.java, pluginId, *args)

    private fun sourceSets(model: File): List<Map<String, Any>> {
        @Suppress("UNCHECKED_CAST")
        val projects = (JsonSlurper().parse(model) as Map<String, Any>)["projects"] as List<Map<String, Any>>
        @Suppress("UNCHECKED_CAST")
        return projects.single()["sourceSets"] as List<Map<String, Any>>
    }

    // #1752 review: only a KMP test compilation drops file dependencies under the build
    // directory (its main outputs). A plain JVM module's jar there is a real dependency.
    @Test
    fun `a non-KMP file dependency under the build directory stays in the model`() {
        val root = File(directory, "jvm-build-jar").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"jvm-build-jar\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { `java-library`; id("dev.jasonpearson.krit") }
            dependencies { implementation(files("build/dependencies/vendor.jar")) }
        """.trimIndent())
        val vendor = File(root, "build/dependencies/vendor.jar").also { it.parentFile.mkdirs() }
        vendor.writeBytes(byteArrayOf())
        run(root, "kritExportModel")
        val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["name"] == "main" }
        assertEquals(listOf(vendor.canonicalPath), main["classpath"], main.toString())
    }

    @Test
    fun `per project exports external artifacts without compiling project dependencies`() {
        val root = fixture()
        val result = run(root, "kritExportModel")
        val json = File(root, ".krit/gradle-model/app.json").readText()
        println("APP MODEL JSON:\n$json")
        @Suppress("UNCHECKED_CAST")
        val projects = (JsonSlurper().parseText(json) as Map<String, Any>)["projects"] as List<Map<String, Any>>
        assertEquals(listOf(":app"), projects.map { it["path"] })
        assertTrue(File(root, ".krit/gradle-model/lib.json").isFile)
        assertFalse(File(root, ".krit/gradle-model/plain.json").exists())
        assertFalse(File(root, ".krit/gradle-model/_root.json").exists())
        @Suppress("UNCHECKED_CAST")
        val appSources = projects.first()["sourceSets"] as List<Map<String, Any>>
        @Suppress("UNCHECKED_CAST")
        val main = appSources.single { it["kind"] == "main" }
        val classpath = main["classpath"] as List<String>
        assertTrue(classpath.any { it.endsWith("testlib-1.0.jar") }, classpath.toString())
        assertFalse(classpath.any { it.contains("/lib/build/") })
        assertEquals(listOf(":lib"), main["projectDeps"])
        assertFalse(result.tasks.any { it.path in listOf(":lib:compileJava", ":lib:jar", ":lib:classes") })
        assertFalse(result.tasks.any { it.path == ":plain:kritExportModel" })

    }

    @Test
    fun `configuration cache is reused`() {
        val root = fixture()
        run(root, "kritExportModel", "--configuration-cache")
        val before = File(root, ".krit/gradle-model/app.json").readBytes()
        val second = run(root, "kritExportModel", "--configuration-cache")
        assertTrue(second.output.contains("Reusing configuration cache."), second.output)
        assertTrue(before.contentEquals(File(root, ".krit/gradle-model/app.json").readBytes()))
    }

    @Test
    fun `project without language plugin has no export task`() {
        val root = fixture()
        val result = run(root, ":plain:tasks", "--all")
        assertFalse(result.output.contains("kritExportModel"), result.output)
    }

    @Test
    fun `android selection and boot paths are deterministic`() {
        assertEquals("debug", pickAndroidVariant(listOf("release", "debug"), "debug"))
        assertEquals("debug", pickAndroidVariant(listOf("release", "debug"), "missing"))
        assertEquals("debug", pickAndroidVariant(listOf("release", "debug", "staging"), "missing"))
        assertEquals(null, pickAndroidVariant(emptyList(), "debug"))
        // #2306: with product flavors no variant is named `debug`; the requested build type picks a
        // flavored debug variant (which has the androidTest component), not the alphabetically first one.
        val flavored = listOf("demoBenchmarkRelease", "demoDebug", "demoRelease", "prodBenchmarkRelease", "prodDebug", "prodRelease")
        assertEquals("demoDebug", pickAndroidVariant(flavored, "debug"))
        assertEquals("prodRelease", pickAndroidVariant(flavored, "prodRelease"))
        assertEquals("demoRelease", pickAndroidVariant(flavored, "release"))
        assertEquals("prodDebug", pickAndroidVariant(flavored, "prod"))
        // A variant of a longer known build type is not of the requested one: `aBenchmarkRelease` is a
        // `benchmarkRelease` build, `bQaRelease` a `release` build of two flavors.
        val twoDimensions = listOf("aBenchmarkRelease", "bQaRelease")
        assertEquals("bQaRelease", pickAndroidVariant(twoDimensions, "release", listOf("debug", "release", "benchmarkRelease")))
        assertEquals("aBenchmarkRelease", pickAndroidVariant(twoDimensions, "release"))
        assertEquals("demoDebug", pickAndroidVariant(flavored, "missing"))
        assertEquals("demoBenchmarkRelease", pickAndroidVariant(listOf("demoBenchmarkRelease", "demoRelease"), "missing"))
        val jar = File(directory, "android.jar")
        assertEquals(listOf(modelPath(jar)), bootClasspathPaths(listOf(jar, jar)))
    }

    @Test
    fun `subproject tasks export with configuration cache and isolated projects`() {
        val root = File(directory, "topology").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"topology\"\ninclude(\"one\", \"two\")\n")
        File(root, "build.gradle.kts").writeText("")
        listOf("one", "two").forEach { name ->
            File(root, name).mkdirs()
            File(root, "$name/build.gradle.kts").writeText("plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n")
        }
        run(root, "kritExportModel", "--configuration-cache")
        assertTrue(File(root, ".krit/gradle-model/one.json").isFile)
        assertTrue(File(root, ".krit/gradle-model/two.json").isFile)
        assertFalse(File(root, ".krit/gradle-model/_root.json").exists())
        val second = run(root, "kritExportModel", "--configuration-cache")
        assertTrue(second.output.contains("Reusing configuration cache."), second.output)
        val isolated = try {
            run(root, "kritExportModel", "--configuration-cache", "-Dorg.gradle.unsafe.isolated-projects=true")
        } catch (error: org.gradle.testkit.runner.UnexpectedBuildFailure) {
            if (error.message.orEmpty().contains("isolated projects", ignoreCase = true) &&
                error.message.orEmpty().contains("not supported", ignoreCase = true)) null else throw error
        }
        if (isolated != null) {
            assertTrue(isolated.tasks.any { it.path == ":one:kritExportModel" })
            assertTrue(isolated.tasks.any { it.path == ":two:kritExportModel" })
        }
    }

    @Test
    fun `Android model discovery waits for Android evaluation regardless of plugin order`() {
        for (pluginId in listOf("com.android.application", "com.android.library")) {
            for (kritFirst in listOf(true, false)) {
                val root = File(directory, "android-order-${pluginId.substringAfterLast('.')}-${kritFirst}").also { it.mkdirs() }
                File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-order\"\n")
                val plugins = if (kritFirst) listOf("dev.jasonpearson.krit", pluginId)
                    else listOf(pluginId, "dev.jasonpearson.krit")
                File(root, "build.gradle.kts").writeText(
                    "plugins { ${plugins.joinToString("; ") { "id(\"$it\")" }} }\n"
                )
                File(root, "android.jar").writeBytes(byteArrayOf())

                val result = runWithFakeAndroidPlugin(root, pluginId, "kritExportModel", "-PdeferAndroidVariants", "--info", "--configuration-cache")
                val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }
                assertEquals("debug", main["variant"])
                assertTrue(result.output.contains("selected Android variant 'debug'"), result.output)
                assertFalse(result.output.contains("zero Android source sets"), result.output)
                val cached = runWithFakeAndroidPlugin(root, pluginId, "kritExportModel", "-PdeferAndroidVariants", "--info", "--configuration-cache")
                assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
            }
        }
    }

    // #1572: com.android.test (instrumentation, benchmark, baseline-profile) and
    // dynamic-feature modules export through the Android path instead of writing no model.
    @Test
    fun `com android test and dynamic feature modules export Android models`() {
        val root = File(directory, "android-test-module").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-test-module\"\ninclude(\"app\", \"benchmark\", \"feature\")\n")
        File(root, "build.gradle.kts").writeText("")
        for ((module, pluginId) in listOf("app" to "com.android.application", "benchmark" to "com.android.test",
            "feature" to "com.android.dynamic-feature")) {
            File(root, module).mkdirs()
            File(root, "$module/android.jar").writeBytes(byteArrayOf())
            File(root, "$module/build.gradle.kts").writeText("plugins { id(\"$pluginId\"); id(\"dev.jasonpearson.krit\") }\n")
        }

        val result = runWithFakePlugin(root, FakeAndroidPlugin::class.java, "com.android.test", "kritExportModel",
            "-PfakeTestModules=benchmark", "-PfakeTargetProjectPath=:app", "--configuration-cache")
        assertFalse(result.output.contains("zero Android source sets"), result.output)

        val benchmark = sourceSets(File(root, ".krit/gradle-model/benchmark.json"))
        assertEquals(listOf("debug"), benchmark.map { it["name"] }, "only main, compiled for the selected build type")
        val main = benchmark.single()
        assertEquals("main", main["kind"])
        assertEquals("android", main["platform"])
        assertTrue((main["bootClasspath"] as List<*>).any { it.toString().endsWith("android.jar") }, main.toString())
        assertEquals(listOf(":app"), main["projectDeps"], "the tested app is a dependency of the test module")
        // The classpath and R jar location are checked against a real AGP build: the fake
        // plugin registers one class for every Android ID, so it also looks like a library.

        val feature = sourceSets(File(root, ".krit/gradle-model/feature.json"))
        assertEquals(setOf("main", "test", "androidTest"), feature.map { it["kind"] }.toSet())

        val cached = runWithFakePlugin(root, FakeAndroidPlugin::class.java, "com.android.test", "kritExportModel",
            "-PfakeTestModules=benchmark", "-PfakeTargetProjectPath=:app", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
    }

    @Test
    fun `com android test module without a target project warns and still exports`() {
        val root = File(directory, "android-test-no-target").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-test-no-target\"\ninclude(\"benchmark\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "benchmark").mkdirs()
        File(root, "benchmark/android.jar").writeBytes(byteArrayOf())
        File(root, "benchmark/build.gradle.kts").writeText("plugins { id(\"com.android.test\"); id(\"dev.jasonpearson.krit\") }\n")
        val result = runWithFakePlugin(root, FakeAndroidPlugin::class.java, "com.android.test", "kritExportModel",
            "-PfakeTestModules=benchmark")
        assertTrue(result.output.contains("com.android.test module :benchmark has no android.targetProjectPath"), result.output)
        val main = sourceSets(File(root, ".krit/gradle-model/benchmark.json")).single()
        assertEquals(emptyList<String>(), main["projectDeps"])
    }

    // #1574: generated roots come from AGP's Variant API (variant.sources.java/kotlin.all), so the
    // model records them, and exportGenerated runs their producers, whatever plugin registered them.
    @Test
    fun `Android Variant API generated roots are recorded and exportGenerated runs their producers`() {
        val root = File(directory, "android-generated").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-generated\"\ninclude(\"app\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "app").mkdirs()
        File(root, "app/android.jar").writeBytes(byteArrayOf())
        val build = File(root, "app/build.gradle.kts")
        build.writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        val generatedRoot = modelPath(File(root, "app/build/generated/source/fake/debug"))

        val declared = runWithFakeAndroid(root, "kritExportModel", "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        val main = sourceSets(File(root, ".krit/gradle-model/app.json")).single { it["kind"] == "main" }
        assertEquals(listOf(generatedRoot), main["generatedSourceDirs"], main.toString())
        assertTrue((main["sourceDirs"] as List<*>).any { it.toString().endsWith("app/src/main/java") }, main.toString())
        assertEquals(null, declared.task(":app:generateDebugFakeSources"), "without exportGenerated no generator runs")
        assertFalse(File(generatedRoot).exists())

        build.appendText("krit { exportGenerated = true }\n")
        val generated = runWithFakeAndroid(root, "kritExportModel", "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        assertEquals(TaskOutcome.SUCCESS, generated.task(":app:generateDebugFakeSources")?.outcome, generated.output)
        assertTrue(File(generatedRoot, "com/example/Generated.kt").isFile)
        val cached = runWithFakeAndroid(root, "kritExportModel", "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        assertEquals(TaskOutcome.UP_TO_DATE, cached.task(":app:generateDebugFakeSources")?.outcome, cached.output)
        // #1586: with FIR on (the default), kritCheck runs it even without exportGenerated.
        build.writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n" +
            "krit { advanced { binary.set(file(\"../fake-krit\")) } }\n")
        fakeKrit(root)
        File(root, "app/build").deleteRecursively()
        val check = runWithFakeAndroid(root, ":app:kritCheck", "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        assertEquals(TaskOutcome.SUCCESS, check.task(":app:generateDebugFakeSources")?.outcome, check.output)
        assertEquals(null, check.task(":app:compileDebugKotlin"), "generators only, never a compile")
        // #1642: so does the per-variant kritCheckDebug, and not with its own fir off.
        File(root, "app/build").deleteRecursively()
        val variant = runWithFakeAndroid(root, ":app:kritCheckDebug",
            "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        assertEquals(TaskOutcome.SUCCESS, variant.task(":app:generateDebugFakeSources")?.outcome, variant.output)
        build.appendText("tasks.withType<dev.jasonpearson.krit.gradle.KritCheckTask>()" +
            ".matching { it.name == \"kritCheckDebug\" }.configureEach { fir = false }\n")
        File(root, "app/build").deleteRecursively()
        val variantNoFir = runWithFakeAndroid(root, ":app:kritCheckDebug",
            "-PfakeGeneratedSources", "-PdeferAndroidVariants", "--configuration-cache")
        assertEquals(null, variantNoFir.task(":app:generateDebugFakeSources"), variantNoFir.output)
    }

    private fun fakeKrit(root: File): File = File(root, "fake-krit").apply {
        writeText("""#!/bin/sh
            previous=""
            for arg in "${'$'}@"; do
              if [ "${'$'}previous" = "-o" ]; then printf '{}\n' > "${'$'}arg"; fi
              previous="${'$'}arg"
            done
        """.trimIndent() + "\n")
        setExecutable(true)
    }

    // #1586: kritCheck runs the producers of the generated roots FIR compiles (here a generator
    // registered with srcDir(taskProvider), as KSP, SQLDelight and Wire do on the JVM), without
    // exportGenerated and without naming the task; with FIR off it does not.
    @Test
    fun `kritCheck runs generated source producers when FIR is on`() {
        val root = File(directory, "jvm-generated").also { it.mkdirs() }
        fakeKrit(root)
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"jvm-generated\"\n")
        val build = File(root, "build.gradle.kts")
        build.writeText("""
            plugins { `java-library`; id("dev.jasonpearson.krit") }
            val generate = tasks.register("generateFakeSources") {
                val out = layout.buildDirectory.dir("generated/fake/main")
                outputs.dir(out)
                doLast { out.get().file("com/example/Gen.java").asFile.apply { parentFile.mkdirs(); writeText("package com.example; class Gen {}") } }
            }
            sourceSets.named("main") { java.srcDir(generate) }
            krit { advanced { binary.set(file("fake-krit")) } }
        """.trimIndent() + "\n")
        val generatedRoot = modelPath(File(root, "build/generated/fake/main"))

        val export = run(root, "kritExportModel", "--configuration-cache")
        assertEquals(null, export.task(":generateFakeSources"), "exportGenerated is off: the export only records the root")
        val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }
        assertEquals(listOf(generatedRoot), main["generatedSourceDirs"], main.toString())

        val check = run(root, "kritCheck", "--configuration-cache")
        assertEquals(TaskOutcome.SUCCESS, check.task(":generateFakeSources")?.outcome, check.output)
        assertTrue(File(generatedRoot, "com/example/Gen.java").isFile)
        // kritBaseline records what kritCheck reports, so it runs them too.
        File(root, "build").deleteRecursively()
        val baseline = run(root, "kritBaseline", "--configuration-cache")
        assertEquals(TaskOutcome.SUCCESS, baseline.task(":generateFakeSources")?.outcome, baseline.output)
        assertTrue(baseline.task(":kritExportModel") != null, baseline.output)

        build.appendText("krit { fir = false }\n")
        File(root, "build").deleteRecursively()
        val noFir = run(root, "kritCheck", "--configuration-cache")
        assertEquals(null, noFir.task(":generateFakeSources"), noFir.output)
    }

    @Test
    fun `Android applied inside afterEvaluate warns once instead of exporting silently`() {
        val root = File(directory, "android-late-application").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-late-application\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("dev.jasonpearson.krit") }
            afterEvaluate { pluginManager.apply("com.android.application") }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())

        val result = runWithFakeAndroidPlugin(root, "com.android.application", "kritExportModel", "-PdeferAndroidVariants")
        val skippedWarning = "kritExportModel skipped Android model for :: missing variant or Android extension"
        assertEquals(1, Regex(Regex.escape(skippedWarning)).findAll(result.output).count(), result.output)
        assertFalse(result.output.contains("zero Android source sets"), result.output)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        assertTrue(sets.isEmpty())
    }

    @Test
    fun `Android applied after KMP model export warns once and preserves KMP model`() {
        val root = File(directory, "kmp-late-android").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-late-android\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("org.jetbrains.kotlin.multiplatform"); id("dev.jasonpearson.krit") }
            afterEvaluate {
                pluginManager.apply("com.android.application")
                pluginManager.apply("com.android.library")
            }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())

        val result = runWithFakePlugin(root, FakeKmpPlugin::class.java,
            "org.jetbrains.kotlin.multiplatform", "kritExportModel", "-PdeferAndroidVariants")
        val warning = "kritExportModel for : was configured before Android was applied"
        assertEquals(1, Regex(Regex.escape(warning)).findAll(result.output).count(), result.output)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        assertEquals(setOf("jvmMain", "jvmTest"), sets.map { it["name"] }.toSet())
        assertFalse(sets.any { it["platform"] == "android" })
    }

    @Test
    fun `Android model warns when no variants produce source sets`() {
        val root = File(directory, "android-empty").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-empty\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        val result = runWithFakeAndroid(root, "kritExportModel", "-PomitAndroidVariants")
        val projectPath = ":"
        val skippedWarning = "kritExportModel skipped Android model for $projectPath: missing variant or Android extension; apply Android in the plugins block"
        assertEquals(1, Regex(Regex.escape(skippedWarning)).findAll(result.output).count(), result.output)
        assertFalse(result.output.contains("zero Android source sets"), result.output)
        assertTrue(sourceSets(File(root, ".krit/gradle-model/_root.json")).isEmpty())
    }

    @Test
    fun `Android model logs fallback from debug to release`() {
        val root = File(directory, "android-fallback").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-fallback\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"dev.jasonpearson.krit\"); id(\"com.android.library\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        val result = runWithFakeAndroid(root, "kritExportModel", "-PdeferAndroidVariants", "-PreleaseOnly", "--info")
        val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }
        assertEquals("release", main["variant"])
        assertTrue(result.output.contains("selected Android variant 'release'; falling back from requested 'debug'"), result.output)
    }

    @Test
    fun `android DSL and configuration names export model and missing components warns`() {
        val root = File(directory, "android").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android\"\ninclude(\"app\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "app").mkdirs()
        File(root, "app/build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "app/android.jar").writeBytes(byteArrayOf())
        runWithFakeAndroid(root, "kritExportModel")
        val model = File(root, ".krit/gradle-model/app.json")
        println("ANDROID MODEL JSON:\n${model.readText()}")
        @Suppress("UNCHECKED_CAST")
        val projects = (JsonSlurper().parse(model) as Map<String, Any>)["projects"] as List<Map<String, Any>>
        @Suppress("UNCHECKED_CAST")
        val sources = projects.single()["sourceSets"] as List<Map<String, Any>>
        val main = sources.single { it["kind"] == "main" }
        assertEquals("debug", main["variant"])
        assertTrue((main["sourceDirs"] as List<*>).any { it.toString().endsWith("src/debug/java") })
        assertTrue((main["bootClasspath"] as List<*>).any { it.toString().endsWith("android.jar") })
        assertTrue((main["generatedClasspath"] as List<*>).any {
            it.toString().endsWith("build/intermediates/compile_r_class_jar/debug/generateDebugRFile/R.jar")
        })
        val missing = runWithFakeAndroid(root, "kritExportModel", "-PomitComponents", "--rerun-tasks")
        assertTrue(missing.output.contains("kritExportModel skipped Android model for :app"), missing.output)
        assertFalse(missing.output.contains("zero Android source sets"), missing.output)
        assertTrue(model.isFile)
    }

    // #2131: AGP's Variant API names each component's namespace, a convention plugin's included, and its res
    // directories; the model lists both, so krit's R stubs need no literal namespace in the build script.
    @Test
    fun `Android components export their namespace and res directories`() {
        val root = File(directory, "android-namespace").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-namespace\"\ninclude(\"app\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "app").mkdirs()
        File(root, "app/build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "app/android.jar").writeBytes(byteArrayOf())

        runWithFakeAndroid(root, "kritExportModel", "-PdeferAndroidVariants", "-PfakeNamespace=com.example.convention", "--configuration-cache")
        val sets = sourceSets(File(root, ".krit/gradle-model/app.json")).associateBy { it["kind"] }
        assertEquals("com.example.convention", sets.getValue("main")["namespace"])
        assertEquals("com.example.convention.test", sets.getValue("androidTest")["namespace"])
        // From `static`: `all` cannot be read before a generator task runs.
        assertEquals(listOf("src/main/res", "src/debug/res").map { modelPath(File(root, "app/$it")) },
            sets.getValue("main")["resDirs"])
        assertEquals(listOf(modelPath(File(root, "app/src/androidTest/res"))), sets.getValue("androidTest")["resDirs"])
        assertFalse("resDirs" in sets.getValue("test"), sets.getValue("test").toString())

        // Without the Variant API's values, the model says nothing rather than guessing.
        runWithFakeAndroid(root, "kritExportModel", "--rerun-tasks")
        val plain = sourceSets(File(root, ".krit/gradle-model/app.json"))
        assertTrue(plain.none { "namespace" in it || "resDirs" in it }, plain.toString())
    }

    // #2306: with product flavors and the default androidVariant, the export takes a debug variant, which has
    // the unit-test and androidTest components, not the alphabetically first variant (demoBenchmarkRelease).
    @Test
    fun `flavored Android module exports its debug variant with test components by default`() {
        val root = File(directory, "flavored-default").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"flavored-default\"\ninclude(\"app\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "app").mkdirs()
        File(root, "app/build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "app/android.jar").writeBytes(byteArrayOf())

        runWithFakeAndroid(root, "kritExportModel", "-PfakeFlavors")
        val sets = sourceSets(File(root, ".krit/gradle-model/app.json"))
        assertEquals(mapOf("main" to "demoDebug", "test" to "demoDebug", "androidTest" to "demoDebug"),
            sets.associate { it["kind"] to it["variant"] }, sets.toString())
        assertEquals(listOf("demoDebug", "demoDebugUnitTest", "demoDebugAndroidTest"), sets.map { it["name"] })

        // Only the Android extension's build types tell that aBenchmarkRelease is not a release build: by name
        // alone it has as few flavor segments as bQaRelease and sorts first.
        File(root, "app/build.gradle.kts").appendText("krit { androidVariant = \"release\" }\n")
        runWithFakeAndroid(root, "kritExportModel", "-PfakeTwoDimensions", "--rerun-tasks")
        val release = sourceSets(File(root, ".krit/gradle-model/app.json")).single { it["kind"] == "main" }
        assertEquals("bQaRelease", release["variant"])

        // #2340: only the declared flavors tell that fooBenchmarkRelease is a release build of the flavor
        // fooBenchmark, not a benchmarkRelease build; without them the export falls back to barDebug.
        runWithFakeAndroid(root, "kritExportModel", "-PfakeBenchmarkFlavor", "--rerun-tasks")
        val flavorRelease = sourceSets(File(root, ".krit/gradle-model/app.json")).single { it["kind"] == "main" }
        assertEquals("fooBenchmarkRelease", flavorRelease["variant"])
    }

    // #2340: a variant of two flavor dimensions merges each flavor's source set and the combination's, not only the
    // name's last camel-case segment and the rest.
    @Test
    fun `android variant names split into declared flavors and build type`() {
        val buildTypes = listOf("debug", "release", "benchmarkRelease")
        val parts = splitAndroidVariant("fullDemoDebug", listOf("full", "demo"), buildTypes)
        assertEquals(AndroidVariantParts(listOf("full", "demo"), "debug"), parts)
        assertEquals(listOf("full", "demo", "fullDemo", "debug"), androidVariantSourceSets("fullDemoDebug", parts))
        assertEquals(listOf("test", "testFull", "testDemo", "testFullDemo", "testDebug", "testFullDemoDebug"),
            androidTestSourceSets("test", "fullDemoDebug", parts))
        assertEquals(listOf("demo", "debug"),
            androidVariantSourceSets("demoDebug", splitAndroidVariant("demoDebug", listOf("demo"), buildTypes)))
        assertEquals(emptyList<String>(),
            androidVariantSourceSets("release", splitAndroidVariant("release", emptyList(), buildTypes)))
        // Flavor fooBenchmark with build type release is a release build although benchmarkRelease exists.
        assertEquals(AndroidVariantParts(listOf("fooBenchmark"), "release"),
            splitAndroidVariant("fooBenchmarkRelease", listOf("fooBenchmark"), buildTypes))
        assertEquals(AndroidVariantParts(listOf("demo"), "benchmarkRelease"),
            splitAndroidVariant("demoBenchmarkRelease", listOf("demo"), buildTypes))
        assertEquals(null, splitAndroidVariant("fullDemoDebug", listOf("full"), buildTypes))
        // Without declarations every run of camel-case words except the whole name, as VariantNameComponents.
        assertEquals(listOf("full", "fullDemo", "demo", "demoDebug", "debug"), androidVariantSourceSets("fullDemoDebug", null))
        assertEquals(emptyList<String>(), androidVariantSourceSets("debug", null))

        val flavored = listOf("fooBenchmarkRelease", "barDebug", "fooBenchmarkDebug")
        assertEquals("fooBenchmarkRelease", pickAndroidVariant(flavored, "release", buildTypes, listOf("fooBenchmark", "bar")))
        // Without the flavors, a name ending in a longer build type is not of the requested one.
        assertEquals("barDebug", pickAndroidVariant(flavored, "release", buildTypes))
    }

    @Test
    fun `two flavor dimensions export every flavor source set from the DSL or the Variant API`() {
        // AGP creates its variants, and runs onVariants callbacks, in an afterEvaluate registered before krit's.
        for (args in listOf(listOf("-PfakeFlavorDimensions"), listOf("-PfakeVariantFlavors", "-PdeferAndroidVariants"))) {
            val property = args.first()
            val root = File(directory, "dimensions${property.removePrefix("-Pfake")}").also { it.mkdirs() }
            File(root, "settings.gradle.kts").writeText("rootProject.name = \"dimensions\"\ninclude(\"app\")\n")
            File(root, "build.gradle.kts").writeText("")
            File(root, "app").mkdirs()
            File(root, "app/build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
            File(root, "app/android.jar").writeBytes(byteArrayOf())

            runWithFakeAndroid(root, "kritExportModel", *args.toTypedArray())
            val sets = sourceSets(File(root, ".krit/gradle-model/app.json")).associateBy { it["kind"] }
            fun dirs(kind: String): List<String> {
                @Suppress("UNCHECKED_CAST")
                return (sets.getValue(kind)["sourceDirs"] as List<String>).map { it.substringAfterLast("/app/") }
            }
            assertEquals("fullDemoDebug", sets.getValue("main")["variant"], property)
            assertEquals(listOf("main", "full", "demo", "fullDemo", "debug", "fullDemoDebug").flatMap {
                listOf("src/$it/java", "src/$it/kotlin")
            }.sorted(), dirs("main"), property)
            assertEquals(listOf("test", "testFull", "testDemo", "testFullDemo", "testDebug", "testFullDemoDebug").flatMap {
                listOf("src/$it/java", "src/$it/kotlin")
            }.sorted(), dirs("test"), property)
            assertTrue(dirs("androidTest").containsAll(listOf("src/androidTestFull/java", "src/androidTestDemo/java",
                "src/androidTestFullDemo/java")), property)
        }
    }

    @Test
    fun `missing optional flavored variant source set preserves Android model`() {
        val root = File(directory, "flavored-android").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"flavored-android\"\ninclude(\"app\")\n")
        File(root, "build.gradle.kts").writeText("")
        File(root, "app").mkdirs()
        File(root, "app/build.gradle.kts").writeText("""
            plugins { id("com.android.library"); id("dev.jasonpearson.krit") }
            krit { androidVariant = "stagingDebug" }
        """.trimIndent())
        File(root, "app/android.jar").writeBytes(byteArrayOf())

        runWithFakeAndroid(root, "kritExportModel")
        val model = File(root, ".krit/gradle-model/app.json")
        @Suppress("UNCHECKED_CAST")
        val projects = (JsonSlurper().parse(model) as Map<String, Any>)["projects"] as List<Map<String, Any>>
        @Suppress("UNCHECKED_CAST")
        val sourceSets = projects.single()["sourceSets"] as List<Map<String, Any>>
        val sourceSet = sourceSets.single { it["kind"] == "main" }
        assertEquals("stagingDebug", sourceSet["variant"])
        assertTrue(sourceSet.containsKey("classpath"), sourceSet.toString())
        @Suppress("UNCHECKED_CAST")
        val bootClasspath = sourceSet["bootClasspath"] as List<String>
        assertTrue(bootClasspath.any { it.endsWith("android.jar") }, bootClasspath.toString())
        @Suppress("UNCHECKED_CAST")
        val sourceDirs = sourceSet["sourceDirs"] as List<String>
        for (name in listOf("main", "debug")) {
            for (language in listOf("java", "kotlin")) {
                assertTrue(sourceDirs.any { it.endsWith("src/$name/$language") }, sourceDirs.toString())
            }
        }
        assertFalse(sourceDirs.any { it.contains("src/stagingDebug/") }, sourceDirs.toString())
        for (kind in listOf("test", "androidTest")) {
            @Suppress("UNCHECKED_CAST")
            val testDirs = sourceSets.single { it["kind"] == kind }["sourceDirs"] as List<String>
            assertTrue(testDirs.any { it.endsWith("src/${kind}Staging/java") }, testDirs.toString())
            assertTrue(testDirs.any { it.endsWith("src/${kind}Debug/java") }, testDirs.toString())
        }
    }

    @Test
    fun `java test fixtures export three kinds and distinct classpaths`() {
        val root = fixture()
        File(root, "app/test-only.jar").writeBytes(byteArrayOf())
        File(root, "app/fixture-only.jar").writeBytes(byteArrayOf())
        File(root, "app/build.gradle.kts").appendText("""

            apply(plugin = "java-test-fixtures")
            dependencies {
                testImplementation(files("test-only.jar"))
                add("testFixturesImplementation", files("fixture-only.jar"))
            }
        """.trimIndent())
        run(root, ":app:kritExportModel")
        val sets = sourceSets(File(root, ".krit/gradle-model/app.json"))
        assertEquals(setOf("main", "test", "testFixtures"), sets.map { it["kind"] }.toSet())
        @Suppress("UNCHECKED_CAST")
        val testPath = sets.single { it["kind"] == "test" }["classpath"] as List<String>
        @Suppress("UNCHECKED_CAST")
        val fixturesPath = sets.single { it["kind"] == "testFixtures" }["classpath"] as List<String>
        assertTrue(testPath.any { it.endsWith("test-only.jar") }, testPath.toString())
        assertTrue(fixturesPath.any { it.endsWith("fixture-only.jar") }, fixturesPath.toString())
    }

    @Test
    fun `build directory sources are partitioned as generated`() {
        val root = fixture()
        File(root, "app/build.gradle.kts").appendText("\nsourceSets.main { java.srcDir(layout.buildDirectory.dir(\"generated/source/example\")) }\n")
        run(root, ":app:kritExportModel")
        val main = sourceSets(File(root, ".krit/gradle-model/app.json")).single { it["kind"] == "main" }
        @Suppress("UNCHECKED_CAST")
        val ordinary = main["sourceDirs"] as List<String>
        @Suppress("UNCHECKED_CAST")
        val generated = main["generatedSourceDirs"] as List<String>
        assertTrue(generated.any { it.endsWith("build/generated/source/example") }, generated.toString())
        assertFalse(ordinary.any { it.endsWith("build/generated/source/example") })
        assertFalse(File(root, "app/build/generated/source/example").exists())
    }

    @Test
    fun `KMP JVM compilations export and JS is omitted`() {
        val root = File(directory, "kmp").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"com.google.devtools.ksp\"); id(\"dev.jasonpearson.krit\") }\nkrit { exportGenerated = true }\n")
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--configuration-cache")
        val cached = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        assertEquals(setOf("jvmMain", "jvmTest"), sets.map { it["name"] }.toSet())
        assertEquals(setOf("main", "test"), sets.map { it["kind"] }.toSet())
        val main = sets.single { it["name"] == "jvmMain" }
        // commonMain is in jvmMain's dependsOn closure, which KGP completes after afterEvaluate (#1752).
        assertTrue((main["sourceDirs"] as List<*>).any { it.toString().endsWith("src/commonMain/kotlin") }, main.toString())
        val test = sets.single { it["name"] == "jvmTest" }
        assertTrue((test["sourceDirs"] as List<*>).any { it.toString().endsWith("src/commonTest/kotlin") }, test.toString())
        assertTrue((main["sourceDirs"] as List<*>).any { it.toString().endsWith("src/jvmMain/kotlin") })
        // The closure is the compilation's own: main takes no test source set, test no main one.
        assertFalse((main["sourceDirs"] as List<*>).any { it.toString().contains("Test/") }, main.toString())
        assertFalse((test["sourceDirs"] as List<*>).any { it.toString().contains("Main/") }, test.toString())
        val graph = runWithFakePlugin(root, FakeKmpPlugin::class.java,
            "org.jetbrains.kotlin.multiplatform", "kritExportModel", "--dry-run")
        assertTrue(graph.output.contains(":kspKotlinJvm SKIPPED"), graph.output)
        assertFalse(graph.output.contains(":kspDebugKotlin SKIPPED"), graph.output)
    }

    // #1752 review: KGP puts a KMP test compilation's main outputs on its classpath as a file
    // dependency built by compileKotlinJvm. Exporting must not compile main code to resolve it, and
    // the model leaves it out; a local jar file dependency stays.
    @Test
    fun `KMP test classpath leaves out the project's own outputs and compiles nothing`() {
        val root = File(directory, "kmp-own-outputs").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-own-outputs\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        val graph = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--dry-run", "-PfakeOwnOutputs")
        assertFalse(Regex(":compile\\w* SKIPPED").containsMatchIn(graph.output), graph.output)
        // A task-built jar under build/ stays, and its producer still runs (#1987).
        assertTrue(graph.output.contains(":vendorJar SKIPPED"), graph.output)
        val expected = listOf(File(root, "build/vendor/vendor.jar").canonicalPath, File(root, "libs/local.jar").canonicalPath)
        // The second run reuses the configuration cache (#1998): the restored classpath and its
        // producers must match the stored one.
        for (run in listOf("store", "reuse")) {
            File(root, ".krit/gradle-model").deleteRecursively()
            val result = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
                "kritExportModel", "-PfakeOwnOutputs", "--configuration-cache")
            assertEquals(run == "reuse", result.output.contains("Reusing configuration cache."), result.output)
            assertFalse(Regex(":compile\\w*").containsMatchIn(result.output.lines().filter { it.startsWith("> Task") }.joinToString("\n")),
                result.output)
            val test = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["name"] == "jvmTest" }
            assertEquals(expected, test["classpath"], "$run: $test")
        }
        assertTrue(File(root, "build/vendor/vendor.jar").isFile)
        assertFalse(File(root, "build/classes/kotlin/jvm/main").exists())
    }

    // #1998: an Android-KMP library's host and device test compilations take the main outputs as a
    // file dependency too, and exporting them compiles nothing.
    @Test
    fun `Android-KMP test classpaths leave out the project's own outputs and compile nothing`() {
        val root = File(directory, "android-kmp-own-outputs").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-kmp-own-outputs\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("org.jetbrains.kotlin.multiplatform"); id("com.android.kotlin.multiplatform.library"); id("dev.jasonpearson.krit") }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        val args = arrayOf("-PfakeAndroidKmpLibrary", "-PfakeAndroidKmpTests", "-PfakeOwnOutputs")
        val graph = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--dry-run", *args)
        assertFalse(Regex(":compile\\w* SKIPPED").containsMatchIn(graph.output), graph.output)
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritExportModel", *args)
        val android = sourceSets(File(root, ".krit/gradle-model/_root.json")).filter { it["platform"] == "android" }
        for (kind in listOf("test", "androidTest")) {
            val classpath = android.single { it["kind"] == kind }["classpath"] as List<*>
            assertFalse(classpath.any { it.toString().contains("classes/kotlin/android/main") }, "$kind: $classpath")
        }
        assertFalse(File(root, "build/classes/kotlin/android/main").exists())
    }

    // #1998: a files() dependency mixing the project's own outputs with a local jar is still own
    // output, so exporting does not compile main code for it; the jar stays on the classpath.
    @Test
    fun `KMP test classpath drops the producer of a mixed own-output collection`() {
        val root = File(directory, "kmp-mixed-own-outputs").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-mixed-own-outputs\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        File(root, "libs/mixed.jar").writeBytes(byteArrayOf())
        val graph = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--dry-run", "-PfakeOwnOutputs", "-PfakeMixedOwnOutputs")
        assertFalse(Regex(":compile\\w* SKIPPED").containsMatchIn(graph.output), graph.output)
        assertTrue(graph.output.contains(":vendorJar SKIPPED"), graph.output)
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "-PfakeOwnOutputs", "-PfakeMixedOwnOutputs")
        val test = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["name"] == "jvmTest" }
        assertTrue((test["classpath"] as List<*>).contains(File(root, "libs/mixed.jar").canonicalPath), test.toString())
        assertFalse(File(root, "build/classes/kotlin/jvm/main").exists())
    }

    // #2049: a file dependency mapped from a task's output cannot be listed before the task ran. The
    // KMP test classpath leaves the project's own outputs out before resolution, so building the task
    // graph lists no files, and the jar is built and exported, as on the main classpath.
    @Test
    fun `KMP test classpath exports a file dependency mapped from a task output`() {
        val root = File(directory, "kmp-listed-jar").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-listed-jar\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        // The runs delete outputs between them, which a file-system watcher can miss.
        val args = arrayOf("-PfakeOwnOutputs", "-PfakeListedJar", "--no-watch-fs")
        val graph = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--dry-run", *args)
        assertFalse(Regex(":compile\\w* SKIPPED").containsMatchIn(graph.output), graph.output)
        assertTrue(graph.output.contains(":listedJar SKIPPED"), graph.output)
        assertTrue(graph.output.contains(":vendorJar SKIPPED"), graph.output)
        for (run in listOf("plain", "store", "reuse", "isolated")) {
            File(root, ".krit/gradle-model").deleteRecursively()
            File(root, "build/listed").deleteRecursively()
            val cc = when (run) {
                "plain" -> emptyArray()
                "isolated" -> arrayOf("--configuration-cache", "-Dorg.gradle.isolated-projects=true")
                else -> arrayOf("--configuration-cache")
            }
            val result = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
                "kritExportModel", *args, *cc)
            assertEquals(run == "reuse", result.output.contains("Reusing configuration cache."), result.output)
            assertFalse(Regex("> Task :compile\\w*").containsMatchIn(result.output), result.output)
            assertTrue(File(root, ".krit/gradle-model/_root.json").isFile, "$run: ${result.output}")
            val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
            val listed = File(root, "build/listed/listed.jar").canonicalPath
            for (name in listOf("jvmTest", "jvmMain")) {
                val classpath = sets.single { it["name"] == name }["classpath"] as List<*>
                assertTrue(classpath.contains(listed), "$run $name: $classpath")
            }
            assertTrue(File(listed).isFile, run)
        }
        assertFalse(File(root, "build/classes/kotlin/jvm/main").exists())
    }

    // #2049 review: KGP adds the stdlib through withDependencies on a parent of the test compile
    // classpath. The copy without own outputs must run that action, or the export misses the stdlib.
    @Test
    fun `KMP test classpath keeps a dependency a parent configuration adds through withDependencies`() {
        val root = File(directory, "kmp-parent-action").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-parent-action\"\n")
        File(root, "build.gradle.kts").writeText(
            "plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n" +
                "repositories { maven { url = uri(\"repo\") } }\n")
        val dir = File(root, "repo/ex/stdlib/1.0").also { it.mkdirs() }
        File(dir, "stdlib-1.0.pom").writeText("<project><modelVersion>4.0.0</modelVersion><groupId>ex</groupId>" +
            "<artifactId>stdlib</artifactId><version>1.0</version></project>")
        File(dir, "stdlib-1.0.jar").writeBytes(byteArrayOf())
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        val stdlib = File(dir, "stdlib-1.0.jar").canonicalPath
        for (cc in listOf(emptyArray(), arrayOf("--configuration-cache"))) {
            File(root, ".krit/gradle-model").deleteRecursively()
            val result = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
                "kritExportModel", "-PfakeOwnOutputs", "-PfakeStdlib", "--no-watch-fs", *cc)
            val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
            val classpath = sets.single { it["name"] == "jvmTest" }["classpath"] as List<*>
            assertTrue(classpath.contains(stdlib), "${cc.toList()}: $classpath\n${result.output}")
        }
    }

    // #2049: leaving own outputs out before resolution exports the same classpaths, in the same order,
    // as leaving them out of the resolved files did. Main classpaths keep their own-output entries.
    @Test
    fun `KMP classpaths match the export from before own outputs were filtered before resolution`() {
        fun export(name: String, vararg args: String): Map<String, List<String>> {
            val root = File(directory, name).also { it.mkdirs() }
            File(root, "settings.gradle.kts").writeText("rootProject.name = \"$name\"\n")
            File(root, "build.gradle.kts").writeText(
                if ("-PfakeAndroidKmpLibrary" in args)
                    "plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"com.android.kotlin.multiplatform.library\"); id(\"dev.jasonpearson.krit\") }\n"
                else "plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n")
            // Module dependencies whose versions a forced version and a constraint decide, so the
            // copy must resolve with the configuration's strategy and constraints.
            File(root, "build.gradle.kts").appendText("""
                repositories { maven { url = uri("repo") } }
                dependencies {
                    "jvmTestCompileClasspath"("ex:alpha:1.0")
                    "jvmTestCompileClasspath"("ex:beta:1.0")
                    constraints { "jvmTestCompileClasspath"("ex:beta:2.0") }
                    "jvmMainCompileClasspath"("ex:alpha:1.0")
                }
                configurations.named("jvmTestCompileClasspath") { resolutionStrategy.force("ex:alpha:2.0") }
            """.trimIndent())
            for (module in listOf("alpha", "beta")) for (version in listOf("1.0", "2.0")) {
                val dir = File(root, "repo/ex/$module/$version").also { it.mkdirs() }
                File(dir, "$module-$version.pom").writeText("<project><modelVersion>4.0.0</modelVersion><groupId>ex</groupId>" +
                    "<artifactId>$module</artifactId><version>$version</version></project>")
                File(dir, "$module-$version.jar").writeBytes(byteArrayOf())
            }
            File(root, "android.jar").writeBytes(byteArrayOf())
            File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
            File(root, "libs/mixed.jar").writeBytes(byteArrayOf())
            runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritExportModel", *args)
            val prefix = root.canonicalPath + File.separator
            return sourceSets(File(root, ".krit/gradle-model/_root.json")).associate { set ->
                "${set["platform"]}:${set["name"]}" to (set["classpath"] as List<*>).map { it.toString().removePrefix(prefix) }
            }
        }
        // Captured from the export at 025902928, which removed own outputs after resolution.
        val main = "jvm:jvmMain" to listOf("repo/ex/alpha/1.0/alpha-1.0.jar")
        val modules = listOf("repo/ex/alpha/2.0/alpha-2.0.jar", "repo/ex/beta/2.0/beta-2.0.jar")
        val test = listOf("build/vendor/vendor.jar", "libs/local.jar") + modules
        assertEquals(mapOf(
            "own" to mapOf(main, "jvm:jvmTest" to test),
            "mixed" to mapOf(main, "jvm:jvmTest" to listOf("build/vendor/vendor.jar", "libs/local.jar", "libs/mixed.jar") + modules),
            "android" to mapOf(main, "jvm:jvmTest" to test,
                "android:androidMain" to emptyList(), "android:androidHostTest" to emptyList(), "android:androidDeviceTest" to emptyList()),
        ), mapOf(
            "own" to export("parity-own", "-PfakeOwnOutputs"),
            "mixed" to export("parity-mixed", "-PfakeOwnOutputs", "-PfakeMixedOwnOutputs"),
            "android" to export("parity-android", "-PfakeAndroidKmpLibrary", "-PfakeAndroidKmpTests", "-PfakeOwnOutputs"),
        ))
    }

    // A KMP test project resolving a module from a local Maven repository, with [buildScript] appended.
    private fun kmpModuleProject(name: String, buildScript: String): File {
        val root = File(directory, name).also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"$name\"\n")
        File(root, "build.gradle.kts").writeText(
            "plugins { id(\"org.jetbrains.kotlin.multiplatform\"); id(\"dev.jasonpearson.krit\") }\n" + buildScript)
        val dir = File(root, "repo/ex/alpha/1.0").also { it.mkdirs() }
        File(dir, "alpha-1.0.pom").writeText("<project><modelVersion>4.0.0</modelVersion><groupId>ex</groupId>" +
            "<artifactId>alpha</artifactId><version>1.0</version></project>")
        File(dir, "alpha-1.0.jar").writeBytes(byteArrayOf())
        File(root, "libs/local.jar").also { it.parentFile.mkdirs() }.writeBytes(byteArrayOf())
        return root
    }

    // #2049 review: lock state is stored under the configuration's name, so a copy of a strictly
    // locked test classpath has none. With locking on, the export resolves the configuration itself.
    @Test
    fun `KMP test classpath exports under strict dependency locking`() {
        val root = kmpModuleProject("kmp-strict-locking", """
            repositories { maven { url = uri("repo") } }
            dependencyLocking { lockMode.set(LockMode.STRICT) }
            dependencies { "jvmTestCompileClasspath"("ex:alpha:1.0") }
            configurations.named("jvmTestCompileClasspath") { resolutionStrategy.activateDependencyLocking() }
        """.trimIndent())
        File(root, "gradle.lockfile").writeText("ex:alpha:1.0=jvmTestCompileClasspath\nempty=\n")
        val alpha = File(root, "repo/ex/alpha/1.0/alpha-1.0.jar").canonicalPath
        val own = File(root, "build/classes/kotlin/jvm/main").canonicalPath
        for (cc in listOf(emptyArray(), arrayOf("--configuration-cache"))) {
            File(root, ".krit/gradle-model").deleteRecursively()
            val result = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
                "kritExportModel", "-PfakeOwnOutputs", "--no-watch-fs", *cc)
            assertFalse(Regex("> Task :compile\\w*").containsMatchIn(result.output), result.output)
            val classpath = sourceSets(File(root, ".krit/gradle-model/_root.json"))
                .single { it["name"] == "jvmTest" }["classpath"] as List<*>
            assertTrue(classpath.contains(alpha), "${cc.toList()}: $classpath\n${result.output}")
            assertFalse(classpath.contains(own), "${cc.toList()}: $classpath")
        }
        assertFalse(File(root, "build/classes/kotlin/jvm/main").exists())
    }

    // #2049: known limit, documented in the README. Without locking, the KMP test export resolves a
    // copy of the configuration under another name, which a repository limited to the original
    // configuration's name does not serve.
    @Test
    fun `KMP test classpath copy is not served by a repository limited to the original configuration`() {
        val root = kmpModuleProject("kmp-only-for-configurations", """
            repositories { maven { url = uri("repo"); content { onlyForConfigurations("jvmTestCompileClasspath") } } }
            dependencies { "jvmTestCompileClasspath"("ex:alpha:1.0") }
        """.trimIndent())
        val result = fakePluginRunner(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "-PfakeOwnOutputs", "--no-watch-fs").buildAndFail()
        assertTrue(result.output.contains("configuration ':jvmTestCompileClasspathCopy'"), result.output)
        assertTrue(result.output.contains("Cannot resolve external dependency ex:alpha:1.0"), result.output)
        // With locking on, the configuration itself resolves, and the repository serves it.
        File(root, "build.gradle.kts").appendText(
            "\nconfigurations.named(\"jvmTestCompileClasspath\") { resolutionStrategy.activateDependencyLocking() }\n")
        File(root, "gradle.lockfile").writeText("ex:alpha:1.0=jvmTestCompileClasspath\nempty=\n")
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "-PfakeOwnOutputs", "--no-watch-fs")
        val classpath = sourceSets(File(root, ".krit/gradle-model/_root.json"))
            .single { it["name"] == "jvmTest" }["classpath"] as List<*>
        assertTrue(classpath.contains(File(root, "repo/ex/alpha/1.0/alpha-1.0.jar").canonicalPath), "$classpath")
    }

    @Test
    fun `KMP Android compilations keep Android model facts without duplicate variants`() {
        val root = File(directory, "kmp-android").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-android\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("com.android.library"); id("org.jetbrains.kotlin.multiplatform"); id("dev.jasonpearson.krit") }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())
        runWithFakePlugin(root, FakeKmpPlugin::class.java,
            "org.jetbrains.kotlin.multiplatform", "kritExportModel", "-PfakeAndroidKmp")
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        val android = sets.filter { it["platform"] == "android" }
        assertEquals(setOf("main", "test", "androidTest"), android.map { it["kind"] }.toSet())
        assertEquals(3, android.size)
        val expected = mapOf(
            "main" to "compile_r_class_jar/debug/generateDebugRFile/R.jar",
            "test" to "compile_and_runtime_not_namespaced_r_class_jar/debugUnitTest/generateDebugUnitTestStubRFile/R.jar",
            "androidTest" to "compile_and_runtime_not_namespaced_r_class_jar/debugAndroidTest/processDebugAndroidTestResources/R.jar",
        )
        android.forEach { entry ->
            assertTrue((entry["bootClasspath"] as List<*>).any { it.toString().endsWith("android.jar") })
            assertEquals("debug", entry["variant"])
            assertEquals(listOf(File(root, "build/intermediates/${expected[entry["kind"]]}").canonicalPath),
                entry["generatedClasspath"])
        }
    }

    // #1643: a KMP Android target's compilation (androidDebug) is AGP's `debug` component, so the
    // generated roots AGP's Variant API registers for it are in the model and run by kritCheck.
    @Test
    fun `KMP Android compilations take the AGP Variant API generated roots`() {
        val root = File(directory, "kmp-android-generated").also { it.mkdirs() }
        fakeKrit(root)
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-android-generated\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("com.android.library"); id("org.jetbrains.kotlin.multiplatform"); id("dev.jasonpearson.krit") }
            krit { advanced { binary.set(file("fake-krit")) } }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())
        val args = arrayOf("-PfakeAndroidKmp", "-PfakeGeneratedSources", "-PdeferAndroidVariants")
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritExportModel", *args)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        val main = sets.single { it["platform"] == "android" && it["kind"] == "main" }
        assertEquals("androidDebug", main["name"])
        assertEquals(listOf(modelPath(File(root, "build/generated/source/fake/debug"))), main["generatedSourceDirs"], main.toString())
        assertEquals(1, sets.count { it["platform"] == "android" && it["kind"] == "main" }, "no duplicate Android spec")
        val check = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritCheck", *args)
        assertEquals(TaskOutcome.SUCCESS, check.task(":generateDebugFakeSources")?.outcome, check.output)
    }

    // #1752: AGP 9's Android-KMP library plugin (`kotlin { android { } }`) has no `android`
    // extension, one `main` Android compilation while tests are off, and creates its variant only
    // after the export is configured. The target still exports with the boot classpath, the
    // commonMain closure and the Variant API's generated roots, and kritCheck runs their producer.
    @Test
    fun `Android-KMP library target exports with commonMain and its Variant API generated roots`() {
        val root = File(directory, "android-kmp-library").also { it.mkdirs() }
        fakeKrit(root)
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-kmp-library\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("org.jetbrains.kotlin.multiplatform"); id("com.android.kotlin.multiplatform.library"); id("dev.jasonpearson.krit") }
            krit { advanced { binary.set(file("fake-krit")) } }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())
        File(root, "src/commonMain/kotlin/Shared.kt").also { it.parentFile.mkdirs() }.writeText("class Shared\n")
        val args = arrayOf("-PfakeAndroidKmpLibrary", "-PfakeGeneratedSources", "--configuration-cache")
        val export = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritExportModel", *args)
        assertFalse(export.output.contains("KMP Android variant absent"), export.output)
        assertFalse(export.output.contains("KMP compilation missing"), export.output)
        assertFalse(export.output.contains("R jar location unavailable"), export.output)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        val main = sets.single { it["platform"] == "android" }
        assertEquals("androidMain", main["name"])
        assertEquals("main", main["kind"])
        assertEquals("androidMain", main["variant"])
        assertTrue((main["bootClasspath"] as List<*>).any { it.toString().endsWith("android.jar") }, main.toString())
        assertEquals(listOf(modelPath(File(root, "src/androidMain/kotlin")), modelPath(File(root, "src/commonMain/kotlin"))),
            main["sourceDirs"], main.toString())
        assertEquals(listOf(modelPath(File(root, "build/generated/ksp/android/androidMain/kotlin"))),
            main["generatedSourceDirs"], main.toString())
        val check = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform", "kritCheck", *args)
        assertEquals(TaskOutcome.SUCCESS, check.task(":kspAndroidMain")?.outcome, check.output)
        // kritCheck's default source is the KMP source sets' roots, not the absent src/main/kotlin.
        assertEquals(TaskOutcome.SUCCESS, check.task(":kritCheck")?.outcome, check.output)
    }

    // #1752 review: the Android-KMP target's test compilations are told apart by AGP's types, a
    // compilation of another type is left out, and the R-jar warning follows androidResources.
    @Test
    fun `Android-KMP host and device tests export by type and the R jar warning follows androidResources`() {
        val root = File(directory, "android-kmp-tests").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-kmp-tests\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("org.jetbrains.kotlin.multiplatform"); id("com.android.kotlin.multiplatform.library"); id("dev.jasonpearson.krit") }
        """.trimIndent())
        File(root, "android.jar").writeBytes(byteArrayOf())
        val off = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "--info", "-PfakeAndroidKmpLibrary", "-PfakeAndroidKmpTests")
        assertFalse(off.output.contains("R jar location unavailable"), off.output)
        assertTrue(off.output.contains("skipped compilation benchmark"), off.output)
        val android = sourceSets(File(root, ".krit/gradle-model/_root.json")).filter { it["platform"] == "android" }
        assertEquals(mapOf("androidMain" to "main", "androidHostTest" to "test", "androidDeviceTest" to "androidTest"),
            android.associate { it["name"] to it["kind"] })
        assertTrue((android.single { it["kind"] == "test" }["sourceDirs"] as List<*>)
            .any { it.toString().endsWith("src/commonTest/kotlin") })
        // The device test's Variant API roots come from getDeviceTests() (#1987).
        assertEquals(listOf(modelPath(File(root, "build/generated/ksp/android/androidDeviceTest/kotlin"))),
            android.single { it["kind"] == "androidTest" }["generatedSourceDirs"], android.toString())
        val on = runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritExportModel", "-PfakeAndroidKmpLibrary", "-PfakeAndroidKmpResources")
        assertTrue(on.output.contains("krit: own Android R jar location unavailable"), on.output)
    }

    // #1752 review: a KMP kritCheck's default source is its source sets' own roots, with generated
    // roots (under the build directory) left out, and a source the build sets is kept.
    @Test
    fun `KMP kritCheck default source leaves out generated roots and keeps a configured source`() {
        val root = File(directory, "kmp-source").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kmp-source\"\n")
        val args = File(root, "krit-args.txt")
        File(root, "fake-krit").apply {
            writeText("""#!/bin/sh
                printf '%s\n' "${'$'}@" > "${args.path}"
                previous=""
                for arg in "${'$'}@"; do
                  if [ "${'$'}previous" = "-o" ]; then printf '{}\n' > "${'$'}arg"; fi
                  previous="${'$'}arg"
                done
            """.trimIndent() + "\n")
            setExecutable(true)
        }
        File(root, "src/commonMain/kotlin/Shared.kt").also { it.parentFile.mkdirs() }.writeText("class Shared\n")
        File(root, "src/jvmTest/kotlin/SharedTest.kt").also { it.parentFile.mkdirs() }.writeText("class SharedTest\n")
        File(root, "build/generated/fake/commonMain/kotlin/Generated.kt").also { it.parentFile.mkdirs() }
            .writeText("class Generated\n")
        File(root, "custom/Custom.kt").also { it.parentFile.mkdirs() }.writeText("class Custom\n")
        val build = File(root, "build.gradle.kts")
        build.writeText("""
            plugins { id("org.jetbrains.kotlin.multiplatform"); id("dev.jasonpearson.krit") }
            krit { fir = false; exportModel = false; advanced { binary.set(file("fake-krit")) } }
        """.trimIndent())
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritCheck", "-PfakeGeneratedCommonRoot")
        val defaults = args.readLines()
        assertTrue(defaults.any { it.endsWith("src/commonMain/kotlin/Shared.kt") }, defaults.toString())
        assertTrue(defaults.any { it.endsWith("src/jvmTest/kotlin/SharedTest.kt") }, defaults.toString())
        assertFalse(defaults.any { it.endsWith("Generated.kt") }, defaults.toString())
        // Set before the KMP plugin is applied, so its default would otherwise replace it.
        build.writeText("""
            plugins { id("dev.jasonpearson.krit") }
            krit { fir = false; exportModel = false; advanced { binary.set(file("fake-krit")); source.setFrom("custom") } }
            apply(plugin = "org.jetbrains.kotlin.multiplatform")
        """.trimIndent())
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritCheck", "-PfakeGeneratedCommonRoot")
        val configured = args.readLines().filter { it.endsWith(".kt") }
        assertEquals(listOf(File(root, "custom/Custom.kt").canonicalPath), configured.map { File(it).canonicalPath })

        // A source the build sets to exactly the non-KMP default is still the build's (#1987).
        File(root, "src/main/kotlin/Main.kt").also { it.parentFile.mkdirs() }.writeText("class Main\n")
        build.writeText("""
            plugins { id("dev.jasonpearson.krit") }
            krit { fir = false; exportModel = false; advanced { binary.set(file("fake-krit")); source.setFrom("src/main/kotlin", "src/test/kotlin") } }
            apply(plugin = "org.jetbrains.kotlin.multiplatform")
        """.trimIndent())
        runWithFakePlugin(root, FakeKmpPlugin::class.java, "org.jetbrains.kotlin.multiplatform",
            "kritCheck", "-PfakeGeneratedCommonRoot")
        val explicitDefault = args.readLines().filter { it.endsWith(".kt") }
        assertEquals(listOf(File(root, "src/main/kotlin/Main.kt").canonicalPath), explicitDefault.map { File(it).canonicalPath })
    }

    @Test
    fun `Android library main R jar is found in task output directory`() {
        val root = File(directory, "library-r-jar").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"library-r-jar\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        runWithFakeAndroid(root, "kritExportModel", "-PfakeRJarKind=main")
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        val jar = File(root, "build/intermediates/compile_r_class_jar/debug/generateDebugRFile/R.jar")
        assertTrue(jar.isFile)
        assertEquals(listOf(jar.canonicalPath), sets.single { it["kind"] == "main" }["generatedClasspath"])
        val predictedTest = File(root,
            "build/intermediates/compile_and_runtime_not_namespaced_r_class_jar/debugUnitTest/generateDebugUnitTestStubRFile/R.jar")
        assertFalse(predictedTest.exists())
        assertEquals(listOf(predictedTest.canonicalPath),
            sets.single { it["kind"] == "test" }["generatedClasspath"])
    }

    @Test
    fun `R jars created after the configuration cache entry keep it reusable`() {
        // #1645: the R jar location is predicted, never listed while configuring, so the first
        // build that runs the R tasks does not invalidate the configuration cache entry.
        val root = File(directory, "r-jar-configuration-cache").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"r-jar-configuration-cache\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        val first = runWithFakeAndroid(root, "kritExportModel", "--configuration-cache")
        assertFalse(first.output.contains("Reusing configuration cache."), first.output)
        val predicted = File(root,
            "build/intermediates/compile_and_runtime_not_namespaced_r_class_jar/debugAndroidTest/processDebugAndroidTestResources/R.jar")
        val model = File(root, ".krit/gradle-model/_root.json")
        assertEquals(listOf(predicted.canonicalPath),
            sourceSets(model).single { it["kind"] == "androidTest" }["generatedClasspath"])
        // What the R tasks write: the predicted jar, and one in AGP's other runtime folder.
        listOf(predicted, File(root,
            "build/intermediates/compile_and_runtime_r_class_jar/debugAndroidTest/customTask/R.jar"),
            File(root, "build/intermediates/compile_r_class_jar/debug/generateDebugRFile/R.jar")).forEach {
            it.parentFile.mkdirs()
            it.writeBytes(byteArrayOf())
        }
        val second = runWithFakeAndroid(root, "kritExportModel", "--configuration-cache")
        assertTrue(second.output.contains("Reusing configuration cache."), second.output)
        assertEquals(listOf(predicted.canonicalPath),
            sourceSets(model).single { it["kind"] == "androidTest" }["generatedClasspath"],
            "the model keeps the prediction; krit finds other jars when it loads the model")
    }

    @Test
    fun `kritCheck reruns when AGP writes the R jar next to the prediction`() {
        val root = File(directory, "r-jar-check-key").also { it.mkdirs() }
        fakeKrit(root)
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"r-jar-check-key\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n" +
            "krit { advanced { binary.set(file(\"fake-krit\")) }; fir = false }\n")
        File(root, "src/main/kotlin/A.kt").apply { parentFile.mkdirs(); writeText("class A\n") }
        assertEquals(TaskOutcome.SUCCESS, runWithFakeAndroid(root, "kritCheck").task(":kritCheck")?.outcome)
        assertEquals(TaskOutcome.UP_TO_DATE, runWithFakeAndroid(root, "kritCheck").task(":kritCheck")?.outcome)
        File(root, "build/intermediates/compile_and_runtime_r_class_jar/debugAndroidTest/customTask/R.jar").apply {
            parentFile.mkdirs()
            writeBytes(byteArrayOf(1))
        }
        val rerun = runWithFakeAndroid(root, "kritCheck")
        assertEquals(TaskOutcome.SUCCESS, rerun.task(":kritCheck")?.outcome, rerun.output)
    }

    @Test
    fun `model registration does not realize compile tasks on help`() {
        val root = File(directory, "lazy-model").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"lazy-model\"\n")
        File(root, "build.gradle.kts").writeText("""
            plugins { id("com.android.library"); id("dev.jasonpearson.krit") }
            tasks.configureEach { if (name.startsWith("compile")) println("REALIZED_COMPILE_TASK:" + name) }
        """.trimIndent())
        val result = runWithFakeAndroid(root, "help")
        assertFalse(result.output.contains("REALIZED_COMPILE_TASK:"), result.output)
    }

    @Test
    fun `Android tests and JVM target export while missing target is empty`() {
        val root = File(directory, "android-tests").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"android-tests\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        runWithFakeAndroid(root, "kritExportModel", "--configuration-cache")
        val cached = runWithFakeAndroid(root, "kritExportModel", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        assertEquals(setOf("main", "test", "androidTest"), sets.map { it["kind"] }.toSet())
        assertEquals("17", sets.single { it["kind"] == "main" }["jvmTarget"])
        assertEquals("", sets.single { it["kind"] == "test" }["jvmTarget"])
        assertTrue((sets.single { it["kind"] == "androidTest" }["sourceDirs"] as List<*>)
            .any { it.toString().endsWith("src/androidTest/java") })
    }

    @Test
    fun `Kotlin compiler settings export per source set and schema is 2`() {
        val root = File(directory, "kotlin-settings").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kotlin-settings\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        runWithFakeAndroid(root, "kritExportModel", "-PfakeKotlinOptions=1", "--configuration-cache")
        val cached = runWithFakeAndroid(root, "kritExportModel", "-PfakeKotlinOptions=1", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        val model = File(root, ".krit/gradle-model/_root.json")
        @Suppress("UNCHECKED_CAST")
        assertEquals(2, (JsonSlurper().parse(model) as Map<String, Any>)["schema"])
        val main = sourceSets(model).single { it["kind"] == "main" }
        @Suppress("UNCHECKED_CAST")
        val kotlin = main["kotlin"] as Map<String, Any>
        assertEquals("1.9", kotlin["languageVersion"])
        assertEquals("1.8", kotlin["apiVersion"])
        assertEquals(listOf("com.example.Experimental", "kotlin.RequiresOptIn"), kotlin["optIn"])
        assertEquals(listOf("-Xcontext-parameters", "-Xexplicit-backing-fields"), kotlin["freeCompilerArgs"])
        assertEquals(true, kotlin["progressiveMode"])
        // The real plugin version, not the overridable coreLibrariesVersion (2.0.0 here).
        assertEquals("2.2.10", kotlin["pluginVersion"])
        // Only the main compilation has a Kotlin compile task in this fixture.
        assertTrue(sourceSets(model).filter { it["kind"] != "main" }.none { "kotlin" in it })
    }

    @Test
    fun `compiler plugin classpath and options export in KGP order`() {
        val root = File(directory, "compiler-plugins").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"compiler-plugins\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        val plugins = File(root, "plugins").also { it.mkdirs() }
        val scripting = File(plugins, "kotlin-scripting-compiler-embeddable-2.4.21.jar").apply { writeBytes(byteArrayOf()) }
        val serialization = File(plugins, "kotlin-serialization-compiler-plugin-embeddable-2.4.21.jar").apply { writeBytes(byteArrayOf()) }
        runWithFakeAndroid(root, "kritExportModel", "-PfakeCompilerPlugins=1", "--configuration-cache")
        val cached = runWithFakeAndroid(root, "kritExportModel", "-PfakeCompilerPlugins=1", "--configuration-cache")
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        @Suppress("UNCHECKED_CAST")
        val kotlin = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }["kotlin"] as Map<String, Any>
        // krit filters KGP's scripting support out; the exporter keeps the task's classpath as is.
        assertEquals(listOf(modelPath(scripting), modelPath(serialization)), kotlin["compilerPluginClasspath"])
        assertEquals(listOf(
            "plugin:org.jetbrains.kotlinx.serialization:disableIntrinsic=true",
            "plugin:org.jetbrains.kotlin.allopen:annotation=a.Open",
            "plugin:org.jetbrains.kotlin.allopen:annotation=b.Open",
        ), kotlin["compilerPluginOptions"])
    }

    /** A project whose fake compile task has the embeddable scripting, serialization and Compose plugins (#1725). */
    private fun embeddablePluginsFixture(name: String, repositoryBlock: String): File {
        val root = File(directory, name).also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"$name\"\n")
        File(root, "build.gradle.kts").writeText(
            "plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n$repositoryBlock\n",
        )
        File(root, "android.jar").writeBytes(byteArrayOf())
        val plugins = File(root, "plugins").also { it.mkdirs() }
        for (jar in listOf("kotlin-scripting-compiler-embeddable", "kotlin-serialization-compiler-plugin-embeddable", "kotlin-compose-compiler-plugin-embeddable")) {
            File(plugins, "$jar-2.4.21.jar").writeBytes(byteArrayOf())
        }
        return root
    }

    /** A file Maven repository under [root] holding `org.jetbrains.kotlin:<artifact>:<version>`. */
    private fun mavenArtifact(root: File, artifact: String, version: String): File {
        val dir = File(root, "repo/org/jetbrains/kotlin/$artifact/$version").also { it.mkdirs() }
        File(dir, "$artifact-$version.pom").writeText("""
            <?xml version="1.0" encoding="UTF-8"?>
            <project xmlns="http://maven.apache.org/POM/4.0.0">
              <modelVersion>4.0.0</modelVersion>
              <groupId>org.jetbrains.kotlin</groupId>
              <artifactId>$artifact</artifactId>
              <version>$version</version>
            </project>
        """.trimIndent())
        return File(dir, "$artifact-$version.jar").apply { writeBytes(byteArrayOf(1, 2, 3)) }
    }

    @Suppress("UNCHECKED_CAST")
    private fun mainKotlin(root: File): Map<String, Any> =
        sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }["kotlin"] as Map<String, Any>

    // The plain twin of the embeddable Compose plugin resolves from the project's repositories and is exported next
    // to the unchanged embeddable list. The serialization twin is not in the repository: it is skipped with an info
    // log, and the scripting support's twin is never asked for (#1725).
    @Test
    fun `plain twins of embeddable compiler plugins export from the project repositories`() {
        val root = embeddablePluginsFixture("plain-twins", "repositories { maven { url = uri(\"repo\") } }")
        val twin = mavenArtifact(root, "kotlin-compose-compiler-plugin", "2.4.21")
        val args = arrayOf("kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1", "--configuration-cache", "--info")
        val first = runWithFakeAndroid(root, *args)
        assertTrue(first.output.contains(
            "krit: no plain twin of kotlin-serialization-compiler-plugin-embeddable-2.4.21.jar resolved " +
                "(org.jetbrains.kotlin:kotlin-serialization-compiler-plugin:2.4.21)",
        ), first.output)
        assertFalse(first.output.contains("kotlin-scripting-compiler:2.4.21"), first.output)
        val cached = runWithFakeAndroid(root, *args)
        assertTrue(cached.output.contains("Reusing configuration cache."), cached.output)
        val kotlin = mainKotlin(root)
        assertEquals(listOf(modelPath(twin)), kotlin["compilerPluginClasspathPlain"])
        assertEquals(listOf(
            "kotlin-scripting-compiler-embeddable-2.4.21.jar",
            "kotlin-serialization-compiler-plugin-embeddable-2.4.21.jar",
            "kotlin-compose-compiler-plugin-embeddable-2.4.21.jar",
        ), (kotlin["compilerPluginClasspath"] as List<*>).map { File(it.toString()).name })
    }

    // Offline (every test build runs with --offline) with no twin in reach, the export still succeeds and writes no twin field, so the model is as before.
    @Test
    fun `unresolvable plain twins are skipped without failing the export`() {
        val root = embeddablePluginsFixture("plain-twins-offline", "repositories { mavenCentral() }")
        val result = runWithFakeAndroid(root, "kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--configuration-cache", "--info")
        assertTrue(result.output.contains(
            "krit: no plain twin of kotlin-compose-compiler-plugin-embeddable-2.4.21.jar resolved",
        ), result.output)
        val kotlin = mainKotlin(root)
        assertFalse("compilerPluginClasspathPlain" in kotlin, kotlin.toString())
        assertEquals(3, (kotlin["compilerPluginClasspath"] as List<*>).size)
    }

    /** `gradle/verification-metadata.xml` verifying every artifact, with [components] as its trusted entries. */
    private fun verificationMetadata(root: File, components: String = "") {
        File(root, "gradle").mkdirs()
        File(root, "gradle/verification-metadata.xml").writeText("""
            <?xml version="1.0" encoding="UTF-8"?>
            <verification-metadata xmlns="https://schema.gradle.org/dependency-verification" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="https://schema.gradle.org/dependency-verification https://schema.gradle.org/dependency-verification/dependency-verification-1.3.xsd">
              <configuration><verify-metadata>true</verify-metadata><verify-signatures>false</verify-signatures></configuration>
              <components>COMPONENTS</components>
            </verification-metadata>
        """.trimIndent().replace("COMPONENTS", components))
    }

    private fun sha256(file: File): String =
        MessageDigest.getInstance("SHA-256").digest(file.readBytes()).joinToString("") { "%02x".format(it) }

    /** The verification metadata entry trusting [jar] and its pom by checksum. */
    private fun trusted(jar: File): String {
        val pom = File(jar.parentFile, jar.name.removeSuffix(".jar") + ".pom")
        val (artifact, version) = jar.parentFile.parentFile.name to jar.parentFile.name
        return """
            <component group="org.jetbrains.kotlin" name="$artifact" version="$version">
              <artifact name="${jar.name}"><sha256 value="${sha256(jar)}"/></artifact>
              <artifact name="${pom.name}"><sha256 value="${sha256(pom)}"/></artifact>
            </component>
        """.trimIndent()
    }

    /**
     * An [embeddablePluginsFixture] with the unlisted Compose twin in its repository, verification metadata that lists
     * only `widget-runtime`, and a `resolveLater` task that resolves `widget-runtime` after the export, as a later
     * compile classpath resolution in the same build would.
     */
    private fun verifiedTwinsBuild(name: String): File {
        val root = embeddablePluginsFixture(name, """
            repositories { maven { url = uri("repo") } }
            val later = configurations.create("later") { isTransitive = false }
            dependencies { add("later", "org.jetbrains.kotlin:widget-runtime:1.0") }
            tasks.register("resolveLater") {
                mustRunAfter("kritExportModel")
                doLast { println("later resolved: " + later.files.map { it.name }) }
            }
        """.trimIndent())
        mavenArtifact(root, "kotlin-compose-compiler-plugin", "2.4.21")
        verificationMetadata(root, trusted(mavenArtifact(root, "widget-runtime", "1.0")))
        return root
    }

    private val strictNotice = "krit: strict dependency verification is on (gradle/verification-metadata.xml), so " +
        "kritExportModel resolves no plain twins of embeddable compiler plugins; --dependency-verification lenient or " +
        "off allows them"

    // Under strict verification a rejected twin's failure stays in Gradle's build-tree-wide state and fails a later
    // resolution, so twins are never resolved there, even opted in; the export and later resolutions pass (#1725).
    @Test
    fun `strict dependency verification never resolves plain twins`() {
        val root = verifiedTwinsBuild("plain-twins-strict")
        val base = arrayOf("kritExportModel", "resolveLater", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1", "--info")
        for (args in listOf(base, base + "-Pkrit.resolvePlainPluginTwins=true")) {
            val result = runWithFakeAndroid(root, *args)
            assertEquals(1, result.output.lines().count { it == strictNotice }, result.output)
            assertTrue(result.output.contains("later resolved: [widget-runtime-1.0.jar]"), result.output)
            assertFalse(result.output.contains("krit: plain twin"), result.output)
            assertFalse(File(root, "build/reports/dependency-verification").exists(), result.output)
            assertFalse("compilerPluginClasspathPlain" in mainKotlin(root), mainKotlin(root).toString())
        }
        val off = runWithFakeAndroid(root, *base, "-Pkrit.resolvePlainPluginTwins=false")
        assertFalse(off.output.contains("krit: strict dependency verification"), off.output)
    }

    // Lenient verification reports an unlisted artifact without failing, so twins resolve there once the build opts
    // in, and a later resolution in the same build still passes; without the opt-in an info line names it (#1725).
    @Test
    fun `lenient dependency verification resolves plain twins only when the build opts in`() {
        val root = verifiedTwinsBuild("plain-twins-lenient")
        val args = arrayOf("kritExportModel", "resolveLater", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--dependency-verification", "lenient", "--info")
        val skipped = runWithFakeAndroid(root, *args)
        assertTrue(skipped.output.contains(
            "krit: dependency verification is on (gradle/verification-metadata.xml), so kritExportModel resolves no plain " +
                "twins of embeddable compiler plugins; set krit { resolvePlainPluginTwins = true } or " +
                "-Pkrit.resolvePlainPluginTwins=true to resolve them",
        ), skipped.output)
        assertFalse("compilerPluginClasspathPlain" in mainKotlin(root), mainKotlin(root).toString())

        val opted = runWithFakeAndroid(root, *args, "-Pkrit.resolvePlainPluginTwins=true")
        assertTrue(opted.output.contains("later resolved: [widget-runtime-1.0.jar]"), opted.output)
        assertFalse(opted.output.contains("krit: strict dependency verification"), opted.output)
        val twin = File(root, "repo/org/jetbrains/kotlin/kotlin-compose-compiler-plugin/2.4.21/kotlin-compose-compiler-plugin-2.4.21.jar")
        assertEquals(listOf(modelPath(twin)), mainKotlin(root)["compilerPluginClasspathPlain"], opted.output)
    }

    // Opted in through the extension under lenient verification, a twin the metadata lists resolves, is exported and
    // is reported to no one.
    @Test
    fun `an opted-in build exports a plain twin its verification metadata lists`() {
        val root = embeddablePluginsFixture("plain-twins-verified-listed",
            "repositories { maven { url = uri(\"repo\") } }\nkrit { resolvePlainPluginTwins = true }")
        val twin = mavenArtifact(root, "kotlin-compose-compiler-plugin", "2.4.21")
        verificationMetadata(root, trusted(twin))
        val result = runWithFakeAndroid(root, "kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--dependency-verification", "lenient", "--configuration-cache", "--info")
        assertEquals(listOf(modelPath(twin)), mainKotlin(root)["compilerPluginClasspathPlain"], result.output)
        assertFalse(File(root, "build/reports/dependency-verification").exists(), result.output)
    }

    /** A composite build whose root includes [inner], an [embeddablePluginsFixture] with the Compose twin in its repository. */
    private fun includedTwinsBuild(name: String): Pair<File, File> {
        val outer = File(directory, name).also { it.mkdirs() }
        File(outer, "settings.gradle.kts").writeText("rootProject.name = \"$name\"\nincludeBuild(\"inner\")\n")
        File(outer, "build.gradle.kts").writeText("")
        val inner = File(outer, "inner")
        val generated = embeddablePluginsFixture("$name-inner", "repositories { maven { url = uri(\"repo\") } }")
        check(generated.renameTo(inner))
        mavenArtifact(inner, "kotlin-compose-compiler-plugin", "2.4.21")
        return outer to inner
    }

    // Gradle reads verification metadata only at the build tree root and applies it to included builds, so an
    // included build with no file of its own still skips twins when the root build has one (#1725).
    @Test
    fun `an included build follows the root build's dependency verification for plain twins`() {
        val (outer, inner) = includedTwinsBuild("plain-twins-included-verified")
        verificationMetadata(outer)
        val result = runWithFakeAndroid(outer, ":inner:kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--configuration-cache", "--info")
        assertTrue(result.output.contains(strictNotice), result.output)
        assertFalse("compilerPluginClasspathPlain" in mainKotlin(inner), mainKotlin(inner).toString())
    }

    // Finding the build tree root from an included build reads no other project's model, so Isolated Projects reports
    // no problem, which would fail the build (#1725).
    @Test
    fun `an included build finds the build tree root without an isolated projects problem`() {
        val (outer, inner) = includedTwinsBuild("plain-twins-included-isolated")
        verificationMetadata(outer)
        val result = runWithFakeAndroid(outer, ":inner:kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--configuration-cache", "-Dorg.gradle.isolated-projects=true", "--info")
        assertTrue(result.output.contains("Isolated Projects is an incubating feature."), result.output)
        assertFalse(result.output.contains("problems were found", ignoreCase = true), result.output)
        assertTrue(result.output.contains(strictNotice), result.output)
        assertFalse("compilerPluginClasspathPlain" in mainKotlin(inner), mainKotlin(inner).toString())
    }

    // Started from a subdirectory, Gradle finds the settings by searching upward, and so does the build tree root
    // lookup, so the root's verification metadata still counts (#1725).
    @Test
    fun `a build started from a subdirectory finds verification metadata at the root`() {
        val root = verifiedTwinsBuild("plain-twins-subdirectory")
        File(root, "settings.gradle.kts").appendText("include(\"lib\")\n")
        val lib = File(root, "lib").also { it.mkdirs() }
        File(lib, "build.gradle.kts").writeText("")
        val result = runWithFakeAndroid(lib, ":kritExportModel", "-PfakeCompilerPlugins=1",
            "-PfakeComposePlugin=1", "--info")
        assertTrue(result.output.contains(strictNotice), result.output)
        assertFalse("compilerPluginClasspathPlain" in mainKotlin(root), mainKotlin(root).toString())
    }

    // An included build's own verification metadata is ignored by Gradle, so it does not stop twins (#1725).
    @Test
    fun `an included build's own verification metadata does not skip plain twins`() {
        val (outer, inner) = includedTwinsBuild("plain-twins-included-own-metadata")
        verificationMetadata(inner)
        val result = runWithFakeAndroid(outer, ":inner:kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1",
            "--configuration-cache", "--info")
        assertFalse(result.output.contains("dependency verification is on"), result.output)
        val twin = File(inner, "repo/org/jetbrains/kotlin/kotlin-compose-compiler-plugin/2.4.21/kotlin-compose-compiler-plugin-2.4.21.jar")
        assertEquals(listOf(modelPath(twin)), mainKotlin(inner)["compilerPluginClasspathPlain"], result.output)
    }

    // Strict locking of every configuration does not reach the detached twin configuration: the twin is not written
    // to the lock state and still resolves once every locked configuration has its state.
    @Test
    fun `dependency locking does not stop plain twins`() {
        val root = embeddablePluginsFixture("plain-twins-locked", "repositories { maven { url = uri(\"repo\") } }\n" +
            "dependencyLocking { lockAllConfigurations(); lockMode.set(LockMode.STRICT) }")
        val twin = mavenArtifact(root, "kotlin-compose-compiler-plugin", "2.4.21")
        val args = arrayOf("kritExportModel", "-PfakeCompilerPlugins=1", "-PfakeComposePlugin=1", "--configuration-cache")
        runWithFakeAndroid(root, *args, "--write-locks")
        assertFalse(File(root, "gradle.lockfile").readText().contains("kotlin-compose-compiler-plugin"))
        val result = runWithFakeAndroid(root, *args, "--rerun", "--info")
        assertEquals(listOf(modelPath(twin)), mainKotlin(root)["compilerPluginClasspathPlain"], result.output)
    }

    // Only plugins JetBrains publishes with a plain build map to org.jetbrains.kotlin (#1725).
    @Test
    fun `only known JetBrains embeddable plugins have plain twin coordinates`() {
        assertEquals("org.jetbrains.kotlin:kotlin-compose-compiler-plugin:2.4.21",
            plainTwinCoordinates("kotlin-compose-compiler-plugin-embeddable-2.4.21.jar"))
        assertEquals("org.jetbrains.kotlin:kotlinx-js-plain-objects-compiler-plugin:2.4.21",
            plainTwinCoordinates("kotlinx-js-plain-objects-compiler-plugin-embeddable-2.4.21.jar"))
        assertEquals("kotlin-noarg-compiler-plugin-2.4.21.jar", plainTwinFileName("kotlin-noarg-compiler-plugin-embeddable-2.4.21.jar"))
        for (jar in listOf("acme-widget-plugin-embeddable-1.0.jar", "kotlin-dataframe-compiler-plugin-embeddable-2.4.21.jar",
            "kotlin-scripting-compiler-embeddable-2.4.21.jar", "kotlin-compiler-embeddable-2.4.21.jar",
            "kotlin-compose-compiler-plugin-2.4.21.jar")) {
            assertEquals(null, plainTwinCoordinates(jar), jar)
        }
    }

    @Test
    fun `plugin version falls back to coreLibrariesVersion when KGP version is unavailable`() {
        val root = File(directory, "kotlin-settings-fallback").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kotlin-settings-fallback\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        runWithFakeAndroid(root, "kritExportModel", "-PfakeKotlinOptions=1", "-PnoKgpVersion=1")
        @Suppress("UNCHECKED_CAST")
        val kotlin = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }["kotlin"] as Map<String, Any>
        assertEquals("2.0.0", kotlin["pluginVersion"])
    }

    @Test
    fun `source sets without a Kotlin compile task export no kotlin object`() {
        val root = fixture()
        run(root, "kritExportModel")
        val sets = sourceSets(File(root, ".krit/gradle-model/app.json"))
        assertTrue(sets.isNotEmpty())
        assertTrue(sets.none { "kotlin" in it }, "Java-only source sets must not export settings: $sets")
    }

    @Test
    fun `Kotlin compiler settings export empty when nothing is configured`() {
        val root = File(directory, "kotlin-settings-unset").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"kotlin-settings-unset\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        File(root, "android.jar").writeBytes(byteArrayOf())
        runWithFakeAndroid(root, "kritExportModel")
        val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }
        @Suppress("UNCHECKED_CAST")
        val kotlin = main["kotlin"] as Map<String, Any>
        assertEquals("", kotlin["languageVersion"])
        assertEquals("", kotlin["apiVersion"])
        assertEquals(emptyList<String>(), kotlin["optIn"])
        assertEquals(emptyList<String>(), kotlin["freeCompilerArgs"])
        assertEquals(false, kotlin["progressiveMode"])
        assertEquals("", kotlin["pluginVersion"])
        assertEquals(emptyList<String>(), kotlin["compilerPluginClasspath"])
        assertEquals(emptyList<String>(), kotlin["compilerPluginOptions"])
    }

    @Test
    fun `generated task dependencies are opt in`() {
        val root = File(directory, "generated-graph").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"generated-graph\"\n")
        val build = File(root, "build.gradle.kts")
        build.writeText("plugins { id(\"com.android.library\"); id(\"com.google.devtools.ksp\"); id(\"dev.jasonpearson.krit\") }\n")
        val default = runWithFakeAndroid(root, "kritExportModel", "--dry-run")
        assertFalse(default.output.contains(":generateDebugRFile SKIPPED"))
        assertFalse(default.output.contains(":processDebugResources SKIPPED"))
        assertFalse(default.output.contains(":kspDebugKotlin SKIPPED"))
        build.appendText("\nkrit { exportGenerated = true }\n")
        val enabled = runWithFakeAndroid(root, "kritExportModel", "--dry-run")
        assertTrue(enabled.output.contains(":generateDebugRFile SKIPPED"), enabled.output)
        // AGP 9.5.3 registers no processDebugResources for a library; an application's R task is that one.
        assertFalse(enabled.output.contains(":processDebugResources SKIPPED"), enabled.output)
        assertTrue(enabled.output.contains(":kspDebugKotlin SKIPPED"), enabled.output)

        val app = File(directory, "generated-graph-app").also { it.mkdirs() }
        File(app, "settings.gradle.kts").writeText("rootProject.name = \"generated-graph-app\"\n")
        File(app, "build.gradle.kts").writeText(
            "plugins { id(\"com.android.application\"); id(\"dev.jasonpearson.krit\") }\nkrit { exportGenerated = true }\n")
        val appEnabled = runWithFakeAndroidPlugin(app, "com.android.application", "kritExportModel", "--dry-run")
        assertTrue(appEnabled.output.contains(":processDebugResources SKIPPED"), appEnabled.output)
    }

    // #1724: the model predicts R jars for the unit-test and androidTest components, so with FIR on
    // the check runs the R tasks that write them, and none when test source sets are not exported.
    // #1992 (owner decision): kritCheck's default source is src/main/kotlin + src/test/kotlin, so it
    // runs the androidTest R task only when its source includes an androidTest root.
    @Test
    fun `kritCheck runs the R tasks of the test components its source reads when FIR is on`() {
        val root = File(directory, "test-r-jars").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"test-r-jars\"\n")
        val build = File(root, "build.gradle.kts")
        build.writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        val unitTestR = ":generateDebugUnitTestStubRFile"
        val androidTestR = ":processDebugAndroidTestResources"

        val check = runWithFakeAndroid(root, "kritCheck", "--dry-run")
        listOf(unitTestR, ":generateDebugRFile").forEach {
            assertTrue(check.output.contains("$it SKIPPED"), "$it\n${check.output}")
        }
        assertFalse(check.output.contains("$androidTestR SKIPPED"), check.output)
        val baseline = runWithFakeAndroid(root, "kritBaseline", "--dry-run")
        assertFalse(baseline.output.contains("$androidTestR SKIPPED"), baseline.output)
        val export = runWithFakeAndroid(root, "kritExportModel", "--dry-run")
        listOf(unitTestR, androidTestR).forEach { assertFalse(export.output.contains("$it SKIPPED"), export.output) }

        val plugins = build.readText()
        File(root, "src/androidTest/kotlin/AT.kt").also { it.parentFile.mkdirs() }.writeText("class AT\n")
        java.nio.file.Files.createSymbolicLink(File(root, "linked").toPath(), File(root, "src/androidTest").toPath())
        File(root, "elsewhere/kotlin/E.kt").also { it.parentFile.mkdirs() }.writeText("class E\n")
        // A source reaching an androidTest root, set on the extension (the root itself, or a parent
        // directory) or on the task, runs that component's R task, for kritCheck and kritBaseline (#2053 review).
        for ((name, script) in listOf(
            "advanced.source" to "krit { advanced { source.from(\"src/androidTest/kotlin\") } }\n",
            "parent directory" to "krit { advanced { source.setFrom(\"src\") } }\n",
            "task setSource" to "tasks.named<dev.jasonpearson.krit.gradle.KritCheckTask>(\"kritCheck\") { setSource(fileTree(\"src/androidTest/kotlin\")) }\n",
            // Go resolves symlinks before matching the scan's paths to the exported roots.
            "symlinked root" to "krit { advanced { source.setFrom(\"linked/kotlin\") } }\n",
            // A scan matching no exported source set compiles the whole model, androidTest included.
            "no exported set" to "krit { advanced { source.setFrom(\"elsewhere/kotlin\") } }\n",
        )) {
            build.writeText(plugins + script)
            val reading = runWithFakeAndroid(root, "kritCheck", "--dry-run")
            assertTrue(reading.output.contains("$androidTestR SKIPPED"), "$name\n${reading.output}")
            if (name == "advanced.source") {
                val baselineReading = runWithFakeAndroid(root, "kritBaseline", "--dry-run")
                assertTrue(baselineReading.output.contains("$androidTestR SKIPPED"), "$name\n${baselineReading.output}")
            }
        }

        // kritCheckAll reads every exported source set, androidTest included.
        build.writeText(plugins.replace("id(\"dev.jasonpearson.krit\")", "id(\"dev.jasonpearson.krit.aggregate\")"))
        val all = runWithFakeAndroid(root, "kritCheckAll", "--dry-run")
        assertTrue(all.output.contains("$androidTestR SKIPPED"), all.output)

        build.writeText(plugins + "krit { exportTests = false }\n")
        val mainOnly = runWithFakeAndroid(root, "kritCheck", "--dry-run")
        listOf(unitTestR, androidTestR).forEach { assertFalse(mainOnly.output.contains("$it SKIPPED"), mainOnly.output) }
        assertTrue(mainOnly.output.contains(":generateDebugRFile SKIPPED"), mainOnly.output)
    }

    // #1993: with unitTests.isIncludeAndroidResources a library's unit tests link their resources with
    // process<Variant>UnitTestResources, whose R jar the model records, and the check schedules that
    // task, not the stub one AGP then does not register.
    @Test
    fun `a library's unit tests with includeAndroidResources take the processed R jar`() {
        val root = File(directory, "lib-include-res").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"lib-include-res\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        runWithFakeAndroid(root, "kritExportModel", "-PfakeIncludeAndroidResources")
        val test = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "test" }
        assertEquals(listOf(File(root, "build/intermediates/compile_and_runtime_not_namespaced_r_class_jar/" +
            "debugUnitTest/processDebugUnitTestResources/R.jar").canonicalPath), test["generatedClasspath"])
        val check = runWithFakeAndroid(root, "kritCheck", "--dry-run", "-PfakeIncludeAndroidResources")
        assertTrue(check.output.contains(":processDebugUnitTestResources SKIPPED"), check.output)
        assertFalse(check.output.contains("StubRFile"), check.output)
    }

    // #1993: a library with its Android resources off has no R class for its production or unit-test
    // components, so the model predicts no R jar for them and the check schedules no R task for them;
    // its androidTest component keeps one.
    @Test
    fun `a library with resources off predicts no main or unit-test R jar`() {
        val root = File(directory, "lib-no-res").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"lib-no-res\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        runWithFakeAndroid(root, "kritExportModel", "-PfakeNoResources")
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        assertEquals(emptyList<Any>(), sets.single { it["kind"] == "main" }["generatedClasspath"])
        assertEquals(emptyList<Any>(), sets.single { it["kind"] == "test" }["generatedClasspath"])
        assertEquals(1, (sets.single { it["kind"] == "androidTest" }["generatedClasspath"] as List<*>).size)
        // A check reading the androidTest root runs that component's R task (#1992).
        File(root, "build.gradle.kts").appendText("krit { advanced { source.from(\"src/androidTest/kotlin\") } }\n")
        val check = runWithFakeAndroid(root, "kritCheck", "--dry-run", "-PfakeNoResources")
        // A library has no processDebugResources task at all (AGP 9.5.3); `generated task
        // dependencies are opt in` pins that, and the application's (#2047).
        assertFalse(check.output.contains("RFile"), check.output)
        assertTrue(check.output.contains(":processDebugAndroidTestResources SKIPPED"), check.output)
        // The check leaves out the production and unit-test R tasks of a resources-off library even when the
        // build registers them (#2059): the tasks exist here, so only the plugin's gate keeps them out.
        val tasks = runWithFakeAndroid(root, "tasks", "--all", "-PfakeNoResources", "-PfakeRTasksWithoutResources")
        assertTrue(tasks.output.contains("generateDebugRFile"), "the fake must register the R task: ${tasks.output}")
        val registered = runWithFakeAndroid(root, "kritCheck", "--dry-run", "-PfakeNoResources", "-PfakeRTasksWithoutResources")
        assertFalse(registered.output.contains(":generateDebugRFile SKIPPED"), registered.output)
        assertFalse(registered.output.contains(":generateDebugUnitTestStubRFile SKIPPED"), registered.output)
        assertTrue(registered.output.contains(":processDebugAndroidTestResources SKIPPED"), registered.output)
    }

    // #2042 review: AGP 8.x has no androidResources { enable }; a library turns its resources off with
    // buildFeatures.androidResources, or leaves it unset and takes the
    // android.library.defaults.buildfeatures.androidresources property. Unset with no property, they are on.
    @Test
    fun `an AGP 8 library's resources setting comes from buildFeatures or the default property`() {
        val off = listOf(
            "buildFeatures" to listOf("-PfakeAgp8Dsl", "-PfakeNoResources"),
            "property" to listOf("-PfakeAgp8Dsl", "-Pandroid.library.defaults.buildfeatures.androidresources=false"),
            // AGP's OptionParsers.parseBoolean lowercases the value first (#2047).
            "property-uppercase" to listOf("-PfakeAgp8Dsl", "-Pandroid.library.defaults.buildfeatures.androidresources=FALSE"),
        )
        for ((name, args) in off) {
            val root = File(directory, "agp8-res-$name").also { it.mkdirs() }
            File(root, "settings.gradle.kts").writeText("rootProject.name = \"agp8-res-$name\"\n")
            File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
            runWithFakeAndroid(root, "kritExportModel", *args.toTypedArray())
            val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
            assertEquals(emptyList<Any>(), sets.single { it["kind"] == "main" }["generatedClasspath"], name)
            assertEquals(emptyList<Any>(), sets.single { it["kind"] == "test" }["generatedClasspath"], name)
            val check = runWithFakeAndroid(root, "kritCheck", "--dry-run", *args.toTypedArray())
            assertFalse(check.output.contains("RFile"), check.output)
        }
        val root = File(directory, "agp8-res-default").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"agp8-res-default\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n")
        runWithFakeAndroid(root, "kritExportModel", "-PfakeAgp8Dsl")
        val main = sourceSets(File(root, ".krit/gradle-model/_root.json")).single { it["kind"] == "main" }
        val rJar = File(root, "build/intermediates/compile_r_class_jar/debug/generateDebugRFile/R.jar").canonicalPath
        assertTrue((main["generatedClasspath"] as List<*>).contains(rJar), main.toString())
    }

    // #2042 review: the settings are read after the build script runs, so values set in its android {}
    // block count, not only the fake's apply-time -P properties.
    @Test
    fun `resources settings from the build script's android block are read`() {
        val dsl = "(extensions.getByName(\"android\") as dev.jasonpearson.krit.gradle.FakeAndroidPlugin.Android)"
        val noResources = File(directory, "script-no-res").also { it.mkdirs() }
        File(noResources, "settings.gradle.kts").writeText("rootProject.name = \"script-no-res\"\n")
        File(noResources, "build.gradle.kts").writeText(
            "plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n" +
                "$dsl.buildFeatures.androidResources = false\n")
        runWithFakeAndroid(noResources, "kritExportModel", "-PdeferAndroidVariants")
        val sets = sourceSets(File(noResources, ".krit/gradle-model/_root.json"))
        assertEquals(emptyList<Any>(), sets.single { it["kind"] == "main" }["generatedClasspath"])
        assertEquals(emptyList<Any>(), sets.single { it["kind"] == "test" }["generatedClasspath"])

        val includeResources = File(directory, "script-include-res").also { it.mkdirs() }
        File(includeResources, "settings.gradle.kts").writeText("rootProject.name = \"script-include-res\"\n")
        File(includeResources, "build.gradle.kts").writeText(
            "plugins { id(\"com.android.library\"); id(\"dev.jasonpearson.krit\") }\n" +
                "$dsl.testOptions.unitTests.isIncludeAndroidResources = true\n")
        runWithFakeAndroid(includeResources, "kritExportModel", "-PdeferAndroidVariants")
        val test = sourceSets(File(includeResources, ".krit/gradle-model/_root.json")).single { it["kind"] == "test" }
        assertEquals(listOf(File(includeResources, "build/intermediates/compile_and_runtime_not_namespaced_r_class_jar/" +
            "debugUnitTest/processDebugUnitTestResources/R.jar").canonicalPath), test["generatedClasspath"])
        val check = runWithFakeAndroid(includeResources, "kritCheck", "--dry-run", "-PdeferAndroidVariants")
        assertTrue(check.output.contains(":processDebugUnitTestResources SKIPPED"), check.output)
        assertFalse(check.output.contains("StubRFile"), check.output)
    }

    // #1989 review: AGP registers generate<Variant>UnitTestStubRFile only for a library. An
    // application's unit tests compile against the tested variant's R jar, so the model records
    // that jar for them, and the check schedules no stub task the build does not have.
    @Test
    fun `an application's unit tests take the tested variant's R jar`() {
        val root = File(directory, "app-unit-test-r").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText("rootProject.name = \"app-unit-test-r\"\n")
        File(root, "build.gradle.kts").writeText("plugins { id(\"com.android.application\"); id(\"dev.jasonpearson.krit\") }\n")
        runWithFakeAndroidPlugin(root, "com.android.application", "kritExportModel")
        val sets = sourceSets(File(root, ".krit/gradle-model/_root.json"))
        val mainJar = sets.single { it["kind"] == "main" }["generatedClasspath"]
        assertEquals(listOf(File(root,
            "build/intermediates/compile_and_runtime_not_namespaced_r_class_jar/debug/processDebugResources/R.jar").canonicalPath),
            mainJar)
        assertEquals(mainJar, sets.single { it["kind"] == "test" }["generatedClasspath"])
        // A check reading the androidTest root runs that component's R task (#1992).
        File(root, "build.gradle.kts").appendText("krit { advanced { source.from(\"src/androidTest/kotlin\") } }\n")
        val check = runWithFakeAndroidPlugin(root, "com.android.application", "kritCheck", "--dry-run")
        assertFalse(check.output.contains("StubRFile"), check.output)
        assertTrue(check.output.contains(":processDebugResources SKIPPED"), check.output)
        assertTrue(check.output.contains(":processDebugAndroidTestResources SKIPPED"), check.output)
    }

    // #2165: a project that left the build (removed from settings, its directory kept or deleted) loses its
    // model file on the next export, even a subset one. Files another build or tool wrote stay.
    private fun prunedFixture(name: String, vararg extra: String): File {
        val root = File(directory, name).also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText(settings(name, "a", "b", *extra))
        File(root, "build.gradle.kts").writeText("")
        listOf("a", "b", *extra).forEach { project ->
            File(root, project).mkdirs()
            File(root, "$project/build.gradle.kts").writeText("plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n")
        }
        return root
    }

    private fun settings(name: String, vararg projects: String) =
        "rootProject.name = \"$name\"\n" + projects.joinToString("") { "include(\"$it\")\n" }

    private fun model(root: File, name: String) = File(root, ".krit/gradle-model/$name.json")

    @Test
    fun `export removes the model of a project that left the build and keeps files it did not write`() {
        val root = prunedFixture("pruned", "kept", "deleted")
        run(root, "kritExportModel")
        listOf("a", "b", "kept", "deleted").forEach { assertTrue(model(root, it).isFile, it) }
        val dir = File(root, ".krit/gradle-model")
        val other = File(dir, "included__lib.json").apply {
            writeText(model(root, "a").readText().replace(Regex("\"rootDir\": \"[^\"]*\""), "\"rootDir\": \"/elsewhere/included\""))
        }
        val unknown = File(dir, "notes.json").apply { writeText("{\"hello\": \"world\"}\n") }
        val broken = File(dir, "broken.json").apply { writeText("not json\n") }

        // Removed from settings, directory kept.
        File(root, "settings.gradle.kts").writeText(settings("pruned", "a", "b", "deleted"))
        run(root, "kritExportModel")
        assertFalse(model(root, "kept").exists(), "the removed project's model is gone")
        listOf("a", "b", "deleted").forEach { assertTrue(model(root, it).isFile, it) }
        assertTrue(other.isFile, "another build's model stays")
        assertTrue(unknown.isFile, "a file krit did not write stays")
        assertTrue(broken.isFile, "an unreadable file stays")

        // Removed from settings and its directory deleted; a subset export prunes it and keeps the rest.
        File(root, "settings.gradle.kts").writeText(settings("pruned", "a", "b"))
        File(root, "deleted").deleteRecursively()
        val subset = run(root, ":a:kritExportModel")
        assertEquals(null, subset.task(":b:kritExportModel"), subset.output)
        assertFalse(model(root, "deleted").exists(), "the deleted project's model is gone")
        assertTrue(model(root, "a").isFile)
        assertTrue(model(root, "b").isFile, "a subset export keeps the other projects' models")
        assertTrue(other.isFile && unknown.isFile && broken.isFile)
    }

    // On a case-insensitive file system a project renamed only in case (`:a` to `:A`) rewrites `a.json` in place, so
    // the listing shows a name that is not the live `A.json`. A file that describes a live project stays, whatever
    // its name (a distinct name here, so the test means the same on every file system).
    @Test
    fun `export keeps a file under another name that describes a project still in the build`() {
        val root = prunedFixture("renamed")
        run(root, "kritExportModel")
        val alias = File(root, ".krit/gradle-model/a-renamed.json").apply { writeText(model(root, "a").readText()) }
        run(root, "kritExportModel", "--rerun-tasks")
        assertTrue(alias.isFile, "a model of the live project :a stays whatever its file name")
    }

    @Test
    fun `a subset export leaves the other projects' models`() {
        val root = prunedFixture("subset")
        run(root, "kritExportModel")
        val before = model(root, "b").readBytes()
        val subset = run(root, ":a:kritExportModel", "--rerun-tasks")
        assertEquals(TaskOutcome.SUCCESS, subset.task(":a:kritExportModel")?.outcome, subset.output)
        assertTrue(before.contentEquals(model(root, "b").readBytes()))
    }

    // File system watching can miss a settings rewrite made right after a build, so the next run reused a stale
    // configuration cache entry; reading the files each build makes the settings change invalidate it.
    private fun runIsolated(root: File, vararg args: String) = run(root, *args,
        "--configuration-cache", "-Dorg.gradle.isolated-projects=true", "--no-watch-fs").also { result ->
        assertTrue(result.output.contains("Isolated Projects is an incubating feature."), result.output)
        assertNoConfigurationCacheProblems(result.output)
    }

    // Gradle's configuration cache report line: "1 problem was found ..." / "2 problems were found ...".
    private fun assertNoConfigurationCacheProblems(output: String) {
        assertFalse(Regex("""\d+ problems? (was|were) found""").containsMatchIn(output), output)
        assertFalse(output.contains("Configuration cache problems"), output)
    }

    @Test
    fun `pruning works with the configuration cache and isolated projects`() {
        val root = prunedFixture("pruned-isolated", "gone")
        runIsolated(root, "kritExportModel")
        assertTrue(model(root, "gone").isFile)
        assertTrue(runIsolated(root, "kritExportModel").output.contains("Reusing configuration cache."))
        File(root, "settings.gradle.kts").writeText(settings("pruned-isolated", "a", "b"))
        runIsolated(root, "kritExportModel")
        assertFalse(model(root, "gone").exists())
        assertTrue(model(root, "a").isFile && model(root, "b").isFile)
    }

    // The plugin applied to every project from an init script, with no settings plugin.
    @Test
    fun `pruning works when an init script applies the plugin`() {
        val root = File(directory, "pruned-init").also { it.mkdirs() }
        File(root, "settings.gradle.kts").writeText(settings("pruned-init", "a", "b", "gone"))
        File(root, "build.gradle.kts").writeText("")
        listOf("a", "b", "gone").forEach { project ->
            File(root, project).mkdirs()
            File(root, "$project/build.gradle.kts").writeText("plugins { `java-library` }\n")
        }
        val metadata = java.util.Properties().apply {
            checkNotNull(KritExportModelTest::class.java.classLoader.getResourceAsStream("plugin-under-test-metadata.properties")).use { load(it) }
        }
        val classpath = metadata.getProperty("implementation-classpath").split(File.pathSeparator)
            .joinToString(", ") { "\"" + it.replace("\\", "/") + "\"" }
        val init = File(directory, "krit.init.gradle.kts").apply {
            writeText("""
                initscript { dependencies { classpath(files($classpath)) } }
                gradle.lifecycle.beforeProject { pluginManager.apply(dev.jasonpearson.krit.gradle.KritPlugin::class.java) }
            """.trimIndent() + "\n")
        }
        val initArgs = arrayOf("--init-script", init.path, "--configuration-cache", "-Dorg.gradle.isolated-projects=true",
            "--no-watch-fs")
        val first = run(root, "kritExportModel", *initArgs)
        assertNoConfigurationCacheProblems(first.output)
        listOf("a", "b", "gone").forEach { assertTrue(model(root, it).isFile, it) }
        File(root, "settings.gradle.kts").writeText(settings("pruned-init", "a", "b"))
        val second = run(root, "kritExportModel", *initArgs)
        assertNoConfigurationCacheProblems(second.output)
        assertFalse(model(root, "gone").exists(), second.output)
        assertTrue(model(root, "a").isFile && model(root, "b").isFile)
    }

    // Each export takes a fixed-size fingerprint of the project set, not the set itself, so the configuration cache
    // and the task fingerprints do not grow with the square of the project count. A join or a leave still reruns it.
    @Test
    fun `the export input is a fingerprint of the project set that a join or leave changes`() {
        val root = prunedFixture("fingerprint")
        File(root, "a/build.gradle.kts").appendText("""
            tasks.withType<dev.jasonpearson.krit.gradle.KritExportModelTask>().configureEach {
                val fingerprint = buildProjectsFingerprint
                doFirst { println("krit-fingerprint=" + fingerprint.get()) }
            }
        """.trimIndent() + "\n")
        val fingerprintOf = { output: String ->
            Regex("krit-fingerprint=(\\S+)").find(output)?.groupValues?.get(1)
        }
        val first = run(root, "kritExportModel")
        val two = checkNotNull(fingerprintOf(first.output)) { first.output }
        assertTrue(Regex("3:[0-9a-f]{64}").matches(two), first.output)
        assertEquals(TaskOutcome.UP_TO_DATE, run(root, "kritExportModel").task(":a:kritExportModel")?.outcome)

        // A new project reruns the other exports and writes its model.
        File(root, "c").mkdirs()
        File(root, "c/build.gradle.kts").writeText("plugins { `java-library`; id(\"dev.jasonpearson.krit\") }\n")
        File(root, "settings.gradle.kts").writeText(settings("fingerprint", "a", "b", "c"))
        val joined = run(root, "kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, joined.task(":a:kritExportModel")?.outcome, joined.output)
        val three = checkNotNull(fingerprintOf(joined.output)) { joined.output }
        assertTrue(three != two && three.length == two.length, joined.output)
        assertTrue(model(root, "c").isFile)

        // The project leaving reruns them again and prunes its model.
        File(root, "settings.gradle.kts").writeText(settings("fingerprint", "a", "b"))
        val left = run(root, "kritExportModel")
        assertEquals(TaskOutcome.SUCCESS, left.task(":b:kritExportModel")?.outcome, left.output)
        assertEquals(two, fingerprintOf(left.output))
        assertFalse(model(root, "c").exists())
    }

    @Test
    fun `the project set fingerprint has a fixed size`() {
        val small = KritBuildProjects.fingerprint(setOf("_root.json", "a.json"))
        val large = KritBuildProjects.fingerprint((1..2000).map { "p$it.json" }.toSet())
        assertEquals(KritBuildProjects.fingerprint(setOf("a.json", "_root.json")), small, "order does not matter")
        assertTrue(large.length <= small.length + 3, large)
    }
}

private const val DELETE_ATTEMPTS = 20
private const val WRITE_STAMP = KritBuildProjects.WRITE_STAMP_PROPERTY
private const val DELETE_RETRY_MILLIS = 500L
