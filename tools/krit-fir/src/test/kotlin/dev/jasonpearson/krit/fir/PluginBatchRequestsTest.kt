package dev.jasonpearson.krit.fir

import dev.jasonpearson.krit.fir.plugins.PluginRuleRegistry
import dev.jasonpearson.krit.fir.plugins.PluginSessions
import dev.jasonpearson.krit.fir.plugins.SdkCompatibility
import dev.jasonpearson.krit.fir.runner.AnalysisSession
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import java.security.MessageDigest
import java.util.jar.Attributes
import java.util.jar.JarOutputStream
import java.util.jar.Manifest
import java.util.zip.ZipEntry
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/**
 * The batched custom-rule protocol (#2141) through `handleRequestLine`:
 * `openPluginSession` keeps the payloads, `analyzePluginFiles` checks many files
 * against them, and a rule that throws on one file leaves the others' findings.
 */
class PluginBatchRequestsTest {

    @TempDir
    lateinit var tmp: Path

    private val session = AnalysisSession(emptyList(), emptyList())

    @BeforeEach
    fun reset() {
        PluginRuleRegistry.resetForTesting()
        PluginSessions.resetForTesting()
    }

    @AfterEach
    fun cleanUp() {
        PluginRuleRegistry.resetForTesting()
        PluginSessions.resetForTesting()
    }

    @Test
    fun batchReturnsPerFileFindingsAndPerFileRuleErrors() {
        val scanner = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val picky = buildJar("PickyRule", pickyRule("PickyRule"))
        val sessionId = open(listOf(scanner, picky), payloads = "")

        val response = batch(
            sessionId,
            listOf("/src/First.kt" to "val a = WIDGET\n", "/src/Broken.kt" to "val b = 1\n", "/src/Third.kt" to "\nval c = WIDGET\n"),
        )

        assertFalse(""""error":""" in response.substringBefore("\"result\""), response)
        assertEquals(listOf("/src/First.kt", "/src/Third.kt"), findingFiles(response))
        assertTrue(""""ruleErrors":{"/src/Broken.kt":{"PickyRule":"cannot check Broken"}}""" in response, response)
        assertFalse(""""fileErrors"""" in response, response)
    }

    @Test
    fun sessionPayloadIsReusedByEveryBatch() {
        val jar = buildJar("SdkRule", sdkRule("SdkRule"))
        val sessionId = open(listOf(jar), payloads = ""","gradle":{"minSdk":24}""")

        // Neither batch carries the gradle payload; both see the session's.
        for (name in listOf("One", "Two")) {
            val response = batch(sessionId, listOf("/src/$name.kt" to "fun x() {}\n"))
            assertTrue(""""message":"minSdk 24"""" in response, response)
        }
    }

    @Test
    fun concurrentBatchKeepsTheRequestedFileOrder() {
        val jar = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val sessionId = open(listOf(jar), payloads = "")
        val files = (1..40).map { "/src/F$it.kt" to "val v = WIDGET\n" }

        val response = batch(sessionId, files, threads = 8)

        assertEquals(files.map { it.first }, findingFiles(response))
    }

    @Test
    fun severalThreadsAnswerExactlyAsOneThread() {
        val jars = listOf(
            buildJar("WordScanRule", wordScanRule("WordScanRule")),
            buildJar("PickyRule", pickyRule("PickyRule")),
            buildJar("VersionRule", messageRule("VersionRule", "rules v1")),
        )
        val sessionId = open(jars, payloads = "")
        val files = (1..60).map { i ->
            val name = if (i % 7 == 0) "Broken$i" else "F$i"
            "/src/$name.kt" to (1..i % 5).joinToString("") { "val v$it = WIDGET\n" }
        }

        val serial = batch(sessionId, files, threads = 1)
        val parallel = batch(sessionId, files, threads = 4)

        assertTrue(""""ruleErrors":{"/src/Broken7.kt"""" in serial, serial)
        assertEquals(serial, parallel)
    }

    @Test
    fun ruleSharingMutableStateRacesOnlyWhenFilesRunTogether() {
        val jar = buildJar("SharedStateRule", sharedStateRule("SharedStateRule"))
        val sessionId = open(listOf(jar), payloads = "")
        val files = listOf("/src/A.kt" to "val a = 1\n", "/src/B.kt" to "val b = 1\n")

        // Both checks pass the barrier after both wrote the shared field, so both read the last write.
        val messages = findingMessages(batch(sessionId, files, threads = 2))

        assertEquals(2, messages.size, messages.toString())
        assertEquals(messages[0], messages[1])
    }

    @Test
    fun unknownOrClosedSessionAnswersUnknownPluginSession() {
        val jar = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val sessionId = open(listOf(jar), payloads = "")
        val closed = respond("""{"id":5,"method":"closePluginSession","params":{"sessionId":"$sessionId"}}""")
        assertTrue(""""closed":true""" in closed, closed)

        val response = batch(sessionId, listOf("/src/A.kt" to "val a = WIDGET\n"))

        assertTrue(""""error":"$UNKNOWN_PLUGIN_SESSION: $sessionId"""" in response, response)
    }

    @Test
    fun onlyTheNewestSessionsAreKept() {
        val jar = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val first = open(listOf(jar), payloads = "")
        repeat(PluginSessions.MAX_SESSIONS) { open(listOf(jar), payloads = "") }

        assertEquals(null, PluginSessions.get(first))
    }

    @Test
    fun analyzeFileStillAnswersForOlderClients() {
        val jar = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val response = respond(
            """{"id":9,"method":"analyzeFile","params":{"jars":["${jar.absolutePath}"],"path":"/src/A.kt","source":"val a = WIDGET\n"}}""",
        )
        assertEquals(listOf("/src/A.kt"), findingFiles(response))
    }

    @Test
    fun blankFileIsCheckedWithNoFindingsAndNoError() {
        val jar = buildJar("WordScanRule", wordScanRule("WordScanRule"))
        val sessionId = open(listOf(jar), payloads = "")

        val response = batch(sessionId, listOf("/src/Empty.kt" to "", "/src/Spaces.kt" to "  \n\t\n", "/src/A.kt" to "val a = WIDGET\n"))

        assertFalse(""""fileErrors"""" in response, response)
        assertFalse(""""ruleErrors"""" in response, response)
        assertEquals(listOf("/src/A.kt"), findingFiles(response))
    }

    @Test
    fun jarRebuiltAtTheSamePathRunsTheNewRuleInTheNextSession() {
        val jar = buildJar("VersionRule", messageRule("VersionRule", "rules v1"))
        val first = open(listOf(jar), payloads = "")
        assertTrue(""""message":"rules v1"""" in batch(first, listOf("/src/A.kt" to "val a = 1\n")))

        val rebuilt = buildJar("VersionRule", messageRule("VersionRule", "rules v2"))
        assertEquals(jar.canonicalPath, rebuilt.canonicalPath)
        val second = open(listOf(rebuilt), payloads = "")

        val response = batch(second, listOf("/src/A.kt" to "val a = 1\n"))
        assertTrue(""""message":"rules v2"""" in response, response)
        assertFalse("rules v1" in response, response)
        assertEquals(1, PluginRuleRegistry.descriptorsForJars(listOf(jar.absolutePath)).size)
    }

    @Test
    fun duplicateRuleIdGoesToTheLastRequestedJarAfterAReload() {
        val a = buildJar("DupRule", messageRule("DupRule", "from A1"), jarName = "a")
        val b = buildJar("DupRule", messageRule("DupRule", "from B"), jarName = "b")
        val first = open(listOf(a, b), payloads = "")
        assertTrue(""""message":"from B"""" in batch(first, listOf("/src/A.kt" to "val a = 1\n")))

        buildJar("DupRule", messageRule("DupRule", "from A2"), jarName = "a")
        val reloaded = batch(open(listOf(a, b), payloads = ""), listOf("/src/A.kt" to "val a = 1\n"))
        assertTrue(""""message":"from B"""" in reloaded, reloaded)

        PluginRuleRegistry.resetForTesting()
        val cold = batch(open(listOf(a, b), payloads = ""), listOf("/src/A.kt" to "val a = 1\n"))
        assertTrue(""""message":"from B"""" in cold, cold)
        assertEquals(findingMessages(cold), findingMessages(reloaded))
    }

    @Test
    fun jarMatchingTheExpectedDigestOpensASession() {
        val jar = buildJar("VersionRule", messageRule("VersionRule", "rules v1"))
        val sessionId = open(listOf(jar), payloads = "", digests = listOf(sha256(jar)))
        assertTrue(""""message":"rules v1"""" in batch(sessionId, listOf("/src/A.kt" to "val a = 1\n")))
    }

    @Test
    fun jarChangedSinceItWasFingerprintedFailsTheSession() {
        val jar = buildJar("VersionRule", messageRule("VersionRule", "rules v1"))
        val fingerprinted = sha256(jar)
        buildJar("VersionRule", messageRule("VersionRule", "rules v2"))

        val response = respond(openRequest(listOf(jar), payloads = "", digests = listOf(fingerprinted)))

        assertTrue(""""error":"plugin jar changed after krit fingerprinted it""" in response, response)
        assertFalse(""""sessionId"""" in response, response)
        assertEquals(emptyList(), PluginRuleRegistry.descriptorsForJars(listOf(jar.absolutePath)))
    }

    // ── Helpers ──────────────────────────────────────────────────────

    private fun open(jars: List<File>, payloads: String, digests: List<String>? = null): String {
        val response = respond(openRequest(jars, payloads, digests))
        val id = Regex(""""sessionId":"([^"]+)"""").find(response)?.groupValues?.get(1)
        assertNotNull(id, response)
        return id
    }

    private fun openRequest(jars: List<File>, payloads: String, digests: List<String>? = null): String {
        val jarList = jars.joinToString(",") { "\"${it.absolutePath}\"" }
        val digestList = digests?.let { list -> ""","jarDigests":[${list.joinToString(",") { "\"$it\"" }}]""" }.orEmpty()
        return """{"id":1,"method":"openPluginSession","params":{"jars":[$jarList]$digestList$payloads}}"""
    }

    private fun sha256(file: File): String =
        MessageDigest.getInstance("SHA-256").digest(file.readBytes()).joinToString("") { "%02x".format(it) }

    private fun findingMessages(response: String): List<String> =
        Regex(""""message":"([^"]+)"""").findAll(response).map { it.groupValues[1] }.toList()

    private fun batch(sessionId: String, files: List<Pair<String, String>>, threads: Int = 2): String {
        val body = files.joinToString(",") { (path, source) -> """{"path":${jsonStr(path)},"source":${jsonStr(source)}}""" }
        return respond(
            """{"id":2,"method":"analyzePluginFiles","params":{"files":[$body],"sessionId":"$sessionId","threads":$threads}}""",
        )
    }

    private fun respond(request: String): String =
        (handleRequestLine(request, session, startTime = 0L) as RequestResult.Response).json

    private fun findingFiles(response: String): List<String> =
        Regex(""""file":"([^"]+)"""").findAll(response).map { it.groupValues[1] }.toList()

    private fun wordScanRule(id: String) = rule(
        id, needs = "",
        body = """
            val out = mutableListOf<Finding>()
            file.text.split('\n').forEachIndexed { i, line ->
                if ("WIDGET" in line) out += Finding(message = "widget", line = i + 1)
            }
            return out
        """,
    )

    private fun messageRule(id: String, message: String) = rule(
        id, needs = "",
        body = """return listOf(Finding(message = "$message", line = 1))""",
    )

    private fun pickyRule(id: String) = rule(
        id, needs = "",
        body = """
            if ("Broken" in file.path) throw IllegalStateException("cannot check Broken")
            return emptyList()
        """,
    )

    // Not thread-safe on purpose: one field shared by every check, and a barrier that holds two checks together.
    private fun sharedStateRule(id: String) = rule(
        id, needs = "",
        body = """
            current = file.path
            barrier.await(10, java.util.concurrent.TimeUnit.SECONDS)
            return listOf(Finding(message = "saw " + current, line = 1))
        """,
        members = """
            companion object {
                @Volatile var current = ""
                val barrier = java.util.concurrent.CyclicBarrier(2)
            }
        """,
    )

    private fun sdkRule(id: String) = rule(
        id, needs = "Capability.NEEDS_GRADLE",
        body = """
            val sdk = ctx.gradle?.minSdk ?: return emptyList()
            return listOf(Finding(message = "minSdk " + sdk, line = 1))
        """,
    )

    private fun rule(id: String, needs: String, body: String, members: String = "") = """
        package dev.jasonpearson.krit.fir.batchrules

        import dev.jasonpearson.krit.api.Capability
        import dev.jasonpearson.krit.api.Finding
        import dev.jasonpearson.krit.api.KritFile
        import dev.jasonpearson.krit.api.KritRule
        import dev.jasonpearson.krit.api.KritRuleInfo
        import dev.jasonpearson.krit.api.Language
        import dev.jasonpearson.krit.api.Maturity
        import dev.jasonpearson.krit.api.RuleContext
        import dev.jasonpearson.krit.api.Severity

        @KritRuleInfo(
            id = "$id",
            category = "custom",
            severity = Severity.WARNING,
            maturity = Maturity.EXPERIMENTAL,
            languages = [Language.KOTLIN],
            needs = [$needs],
        )
        class $id : KritRule {
            override fun check(file: KritFile, ctx: RuleContext): List<Finding> {
                $body
            }
            $members
        }
    """.trimIndent()

    private fun buildJar(ruleId: String, source: String, jarName: String = ruleId): File {
        val srcDir = tmp.resolve("gen-$ruleId-src").toFile().apply { mkdirs() }
        val outDir = tmp.resolve("gen-$ruleId-out").toFile().apply { mkdirs() }
        val sourceFile = srcDir.resolve("$ruleId.kt").apply { writeText(source) }
        val args = org.jetbrains.kotlin.cli.common.arguments.K2JVMCompilerArguments().apply {
            freeArgs = listOf(sourceFile.absolutePath)
            destination = outDir.absolutePath
            classpath = System.getProperty("java.class.path").orEmpty()
            noStdlib = true
            noReflect = true
        }
        val exit = org.jetbrains.kotlin.cli.jvm.K2JVMCompiler().exec(
            org.jetbrains.kotlin.cli.common.messages.MessageCollector.NONE,
            org.jetbrains.kotlin.config.Services.EMPTY,
            args,
        )
        check(exit.code == 0) { "K2 compilation failed for $ruleId: $exit" }
        val jarFile = tmp.resolve("$jarName.jar").toFile()
        val manifest = Manifest().apply {
            mainAttributes[Attributes.Name.MANIFEST_VERSION] = "1.0"
            mainAttributes.putValue("Krit-SDK-Version", SdkCompatibility.DAEMON_SDK_VERSION)
        }
        JarOutputStream(jarFile.outputStream(), manifest).use { jar ->
            jar.putNextEntry(ZipEntry("META-INF/services/dev.jasonpearson.krit.api.KritRule"))
            jar.write("dev.jasonpearson.krit.fir.batchrules.$ruleId".toByteArray())
            jar.closeEntry()
            // Every class, so a rule's companion object ships with it.
            outDir.walkTopDown().filter { it.isFile && it.extension == "class" }.forEach { cls ->
                jar.putNextEntry(ZipEntry(cls.relativeTo(outDir).invariantSeparatorsPath))
                jar.write(cls.readBytes())
                jar.closeEntry()
            }
        }
        return jarFile
    }
}
