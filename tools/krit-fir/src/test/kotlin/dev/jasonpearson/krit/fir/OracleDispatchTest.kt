package dev.jasonpearson.krit.fir

import dev.jasonpearson.krit.fir.runner.AnalysisSession
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/**
 * Pins the JSON-RPC dispatch path for the oracle commands (`analyze`,
 * `analyzeAll`) end-to-end through `handleRequestLine` — the same entry
 * point both the stdio and TCP daemon loops use. Field-level FIR
 * projection lives in `OracleResponseTest`; this file's job is the
 * routing contract.
 */
class OracleDispatchTest {

    private val session = AnalysisSession(emptyList(), emptyList())

    @TempDir
    lateinit var tmp: Path

    @Test
    fun invalidJvmTargetWarnsAndDaemonSessionKeepsServing() {
        val rebuilt = handleRequestLine(
            """{"id":81,"command":"rebuild","jvmTarget":"not-a-target"}""",
            session, startTime = 0L,
        ) as RequestResult.SessionRebuilt
        assertTrue(""""warning":"Unsupported JVM target 'not-a-target'; using """ in rebuilt.json, rebuilt.json)
        assertTrue(""""ok":true""" in rebuilt.json, rebuilt.json)
        val next = handleRequestLine("""{"id":82,"command":"analyzeAll"}""", rebuilt.newSession, startTime = 0L)
        val response = (next as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":82,"result":{"""), response)
        assertTrue(""""files":{}""" in response, response)
        rebuilt.newSession.dispose()
    }

    @Test
    fun analyzeCommandRoutesToOracleResponseBuilder() {
        val request = """{"id":11,"command":"analyze"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":11,"result":{"""), response)
        assertTrue(""""files":{}""" in response, response)
        assertTrue(""""dependencies":{}""" in response, response)
        assertFalse("Unknown command" in response, response)
    }

    @Test
    fun analyzeAllCommandRoutesToOracleResponseBuilder() {
        val request = """{"id":12,"command":"analyzeAll"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":12,"result":{"""), response)
        assertTrue(""""files":{}""" in response, response)
        assertTrue(""""dependencies":{}""" in response, response)
    }

    @Test
    fun analyzeFilesCommandRoutesToOracleResponseBuilder() {
        val request = """{"id":13,"command":"analyzeFiles"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":13,"result":{"""), response)
        assertTrue(""""files":{}""" in response, response)
        assertTrue(""""dependencies":{}""" in response, response)
    }

    @Test
    fun analyzeWithDepsCommandUsesFlatEnvelopeWithCacheDeps() {
        // analyzeWithDeps uses a flat envelope shape:
        // `result` / `errors` / `cacheDeps` as siblings. The
        // `cacheDeps` field always carries the protocol preamble
        // (`version`, `approximation`) so the Go-side client can
        // detect the new-protocol daemon even when no per-file deps
        // have been recorded.
        val request = """{"id":14,"command":"analyzeWithDeps"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":14,"result":{"""), response)
        assertTrue(""""cacheDeps":{"version":1,"approximation":"fir-whole-compilation","files":{},"crashed":{}}""" in response, response)
    }

    @Test
    fun analyzeFileWithMissingPathReturnsError() {
        val request = """{"id":21,"command":"analyzeFile"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(""""error":"analyzeFile requires path"""" in response, response)
    }

    @Test
    fun analyzeFileWithNoPluginsReturnsEmptyFindings() {
        // No plugin jars loaded → no rules to run → response carries
        // an empty findings array. The handler short-circuits before
        // touching K2 / PSI.
        val request = """{"id":22,"command":"analyzeFile","path":"/tmp/x.kt","source":"fun x() {}"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":22,"result":{"findings":["""), response)
        assertFalse(""""error":""" in response, response)
    }

    @Test
    fun listPluginsCommandReturnsEmptyRulesWhenNoJarsProvided() {
        // Zero pluginJars → the registry has nothing to load, and the
        // response carries an empty `rules` array, in the shape the
        // Go-side plugin client decodes.
        val request = """{"id":20,"command":"listPlugins"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":20,"result":{"rules":["""), response)
        assertFalse(""""error":""" in response, response)
    }

    @Test
    fun analyzeResponseIsNotAnErrorEnvelope() {
        // Belt-and-suspenders: an `else` clause that returns
        // `{"id":...,"error":"Unknown command:..."}` is one accidental
        // dispatch ordering bug away from regressing this. Confirm the
        // response has no `error` field at the top level for any
        // oracle command.
        for (cmd in listOf("analyze", "analyzeAll", "analyzeFiles", "analyzeWithDeps")) {
            val response =
                (handleRequestLine("""{"id":1,"command":"$cmd"}""", session, 0L)
                    as RequestResult.Response).json
            assertFalse(""""error":""" in response, "$cmd should not produce an error envelope: $response")
        }
    }

    @Test
    fun unknownOracleCommandStillProducesUnknownCommandError() {
        // Negative: a typo'd command name (e.g. `analyzz`) must NOT
        // fall through to the oracle handler. Pins the dispatch's
        // exact-match behavior so additions like `analyzeWithDeps` /
        // `analyzeFiles` in later PRs don't silently absorb typos.
        val request = """{"id":99,"command":"analyzz"}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(""""error":"Unknown command:""" in response, response)
        assertEquals(true, response.contains("analyzz"), response)
    }

    @Test
    fun methodFieldIsAcceptedAsCommandAlias() {
        // Regression: internal/oracle/daemon.go sends requests as
        // {"id":N,"method":"analyzeWithDeps","params":{...}} when it
        // routes small miss requests through the persistent daemon.
        // Before this fix, parseRequest threw on the missing "command"
        // field, the daemon error-replied with id=null, and the Go side
        // saw a response ID mismatch and fell back to a fresh one-shot
        // JVM — defeating the daemon optimization entirely.
        val request = """{"id":21,"method":"analyzeAll","params":{}}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":21,"result":{"""), response)
        assertFalse(""""error":""" in response, response)
    }

    @Test
    fun methodFieldRoutesAnalyzeWithDepsCorrectly() {
        // Pin the exact path the oracle.Daemon takes most often: the
        // analyzeWithDeps round-trip used by small-miss warm reruns.
        val request = """{"id":22,"method":"analyzeWithDeps","params":{"files":[]}}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        val response = (result as RequestResult.Response).json
        assertTrue(response.startsWith("""{"id":22,"result":{"""), response)
        assertTrue(""""cacheDeps":""" in response, response)
    }

    @Test
    fun daemonSessionTracksSourceFilesAddedAndDeletedAfterStart() {
        // The persistent daemon outlives edits, so its source set must be the
        // current one on every request rather than a snapshot from the first.
        // C.kt appears only after the session served a request; B.kt's receiver
        // type lives there, so the diagnostic needs the fresh source list.
        val doomed = tmp.resolve("Doomed.kt").toFile().apply { writeText("class Doomed") }
        val source = tmp.resolve("B.kt").toFile().apply {
            writeText(
                """
                fun sample(value: C) {
                    println(value.text!!)
                }
                """.trimIndent(),
            )
        }.canonicalPath
        val stdlib = File(Unit::class.java.protectionDomain.codeSource.location.toURI()).absolutePath
        val daemonSession = createDaemonSession(
            arrayOf("--daemon", "--sources", tmp.toFile().canonicalPath, "--classpath", stdlib),
        )
        val request = """{"id":25,"method":"analyzeWithDeps","params":{"files":[${jsonStr(source)}]}}"""
        handleRequestLine(request, daemonSession, startTime = 0L)

        tmp.resolve("C.kt").toFile().writeText(
            """
            class C {
                val text: String get() = "value"
            }
            """.trimIndent(),
        )
        assertTrue(doomed.delete())
        val response = (handleRequestLine(request, daemonSession, startTime = 0L) as RequestResult.Response).json
        assertTrue(""""factoryName":"UNNECESSARY_NOT_NULL_ASSERTION"""" in response, response)
        assertFalse("Doomed.kt" in response, response)
    }

    @Test
    fun extractFileRefsIgnoresBracesAndCommasInsidePathStrings() {
        // A `{` inside a plain-string path used to be matched as an object
        // entry, yielding an empty FileRef and dropping the real path.
        assertEquals(
            listOf("/repo/src/{generated}/B.kt", "/repo/src/a,b/C.kt"),
            extractFileRefs("""{"files":["/repo/src/{generated}/B.kt","/repo/src/a,b/C.kt"]}""").map { it.path },
        )
        assertEquals(
            listOf("/repo/src/{x}/A.kt" to "h1", "/repo/B.kt" to "h2"),
            extractFileRefs(
                """{"files":[{"path":"/repo/src/{x}/A.kt","contentHash":"h1"},{"path":"/repo/B.kt","contentHash":"h2"}]}""",
            ).map { it.path to it.contentHash },
        )
    }

    @Test
    fun extractFileRefsIgnoresBracketsInsidePathStrings() {
        val refs = extractFileRefs(
            """{"params":{"files":["/repo/src/[id]/A.kt","/repo/src/weird]name/B.kt"],"after":["x"]}}""",
        )
        assertEquals(
            listOf("/repo/src/[id]/A.kt", "/repo/src/weird]name/B.kt"),
            refs.map { it.path },
        )
    }

    @Test
    fun extractStringArrayIgnoresBracketsInsideStrings() {
        val json = """{"compilerPluginClasspathPlain":["/twins/[cache]/x-2.4.21.jar","/a\"]b/y.jar"],"after":["z"]}"""
        assertEquals(
            listOf("/twins/[cache]/x-2.4.21.jar", "/a\"]b/y.jar"),
            extractStringArray(json, "compilerPluginClasspathPlain"),
        )
        assertEquals(listOf("z"), extractStringArray(json, "after"))
        assertEquals(emptyList(), extractStringArray("""{"k": [ ]}""", "k"))
        assertEquals(null, extractStringArray("""{"other":["v"]}""", "k"))
    }

    @Test
    fun goDaemonStringFileMissUsesSiblingSourcesForCompilerDiagnostics() {
        // Regression for the <=8-miss path in internal/oracle/runMissAnalysis.
        // Only B.kt is a miss, but resolving its receiver type requires A.kt
        // from the source roots supplied when the daemon starts.
        tmp.resolve("A.kt").toFile().writeText(
            """
            class A {
                val text: String get() = "value"
            }
            """.trimIndent(),
        )
        val source = tmp.resolve("B.kt").toFile().apply {
            writeText(
                """
                fun sample(value: A) {
                    println(value.text!!)
                }
                """.trimIndent(),
            )
        }.canonicalPath
        val stdlib = File(Unit::class.java.protectionDomain.codeSource.location.toURI()).absolutePath
        // The earlier literal "files" plus a following decoy array ensures
        // extraction anchors on the files key-value pair, not a string value.
        val request =
            """{"id":24,"method":"analyzeWithDeps","params":{"callFilterCalleeNames":["files"],"callFilterRuleProfiles":[{"ruleID":"Rule"}],"files":[${jsonStr(source)}]}}"""

        val result = handleRequestLine(
            request,
            createDaemonSession(
                arrayOf(
                    "--daemon",
                    "--sources",
                    tmp.toFile().canonicalPath,
                    "--classpath",
                    stdlib,
                ),
            ),
            startTime = 0L,
        )
        val response = (result as RequestResult.Response).json

        assertTrue(jsonStr(source) in response, response)
        assertTrue(""""factoryName":"UNNECESSARY_NOT_NULL_ASSERTION"""" in response, response)
    }

    @Test
    fun missingBothCommandAndMethodStillErrors() {
        // Negative guard: if neither field is present, parseRequest
        // must still raise so the daemon never silently processes a
        // request with no routing.
        val request = """{"id":23}"""
        val result = handleRequestLine(request, session, startTime = 0L)
        assertTrue(result is RequestResult.ParseError, "expected ParseError, got $result")
    }

    @Test
    fun emptyRequestSourceDirsReusesExistingSession() {
        // Regression for the warm-rerun session-rebuild storm: the
        // oracle.Daemon path sends analyzeWithDeps with `files` only;
        // it never re-ships `sourceDirs` (set once at daemon launch
        // via `--sources …`). Before this fix, comparing an empty
        // request.sourceDirs to the session's real source roots
        // mismatched on every call, triggering a full K2 FIR session
        // rebuild per request (tens of seconds on a large repo).
        val sessionWithSources = AnalysisSession(listOf("/repo/src/main"), listOf("/lib.jar"))
        val request = CheckRequest(
            id = 1,
            command = "analyzeWithDeps",
            sourceDirs = emptyList(),
            classpath = emptyList(),
        )
        assertFalse(
            sessionNeedsRebuild(request, sessionWithSources),
            "empty request.sourceDirs must reuse the existing session — otherwise every persistent-daemon call rebuilds",
        )
    }

    @Test
    fun nonEmptyDifferentSourceDirsStillForcesRebuild() {
        // Symmetric guard: an explicit sourceDirs that differs from
        // the session is still a real retarget, must still rebuild.
        val sessionWithSources = AnalysisSession(listOf("/repo/src/main"), emptyList())
        val request = CheckRequest(
            id = 1,
            command = "analyzeWithDeps",
            sourceDirs = listOf("/different/src"),
            classpath = emptyList(),
        )
        assertTrue(
            sessionNeedsRebuild(request, sessionWithSources),
            "explicit sourceDirs mismatch must rebuild — otherwise retargeting silently no-ops",
        )
    }

    @Test
    fun matchingExplicitSourceDirsReusesSession() {
        // Same-sourceDirs request must NOT rebuild — that case predates
        // the empty-fallback change and should still hold.
        val sessionWithSources = AnalysisSession(listOf("/repo/src/main"), emptyList())
        val request = CheckRequest(
            id = 1,
            command = "analyzeWithDeps",
            sourceDirs = listOf("/repo/src/main"),
            classpath = emptyList(),
        )
        assertFalse(sessionNeedsRebuild(request, sessionWithSources))
    }
}
