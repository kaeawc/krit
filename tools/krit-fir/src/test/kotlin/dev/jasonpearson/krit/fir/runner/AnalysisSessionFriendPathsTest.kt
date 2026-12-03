package dev.jasonpearson.krit.fir.runner

import dev.jasonpearson.krit.fir.incremental.compileKotlinLibrary
import dev.jasonpearson.krit.fir.incremental.testStdlib
import dev.jasonpearson.krit.fir.parseRequest
import dev.jasonpearson.krit.fir.sessionNeedsRebuild
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

/**
 * A whole-repo check sees the `internal` declarations of its friend jars (#1731): a Bazel target's
 * `associates` compile against them with -Xfriend-paths, and krit-fir must compile the same way.
 */
class AnalysisSessionFriendPathsTest {
    @TempDir lateinit var tmp: Path

    private fun lib(): File {
        val out = tmp.resolve("lib-classes").toFile().apply { mkdirs() }
        val src = tmp.resolve("lib-src/Lib.kt").toFile().apply { parentFile.mkdirs(); writeText("package lib\n\ninternal fun secret(): String = \"s\"\n") }
        compileKotlinLibrary(listOf(src.path), out)
        return out
    }

    private fun errorsFor(friends: List<String>, lib: File): Map<String, String> {
        val dir = tmp.resolve("src-${friends.size}").toFile().apply { mkdirs() }
        val file = File(dir, "UsesSecret.kt").apply { writeText("package t\n\nfun probe(): Int = lib.secret().length\n") }
        val session = AnalysisSession(listOf(dir.path), listOf(testStdlib, lib.path), "", friendPaths = friends)
        try {
            return session.check(1, listOf(FileRef(file.path)), setOf("ProtocolProbe")).errorFiles.mapKeys { File(it.key).name }
        } finally {
            session.dispose()
        }
    }

    @Test fun friendPathsMakeAnInternalDeclarationResolve() {
        val lib = lib()
        assertEquals(emptyMap(), errorsFor(listOf(lib.path), lib))
        val stranger = errorsFor(emptyList(), lib)
        assertEquals(setOf("UsesSecret.kt"), stranger.keys)
        assertTrue("internal" in stranger.getValue("UsesSecret.kt"), stranger.toString())
    }

    @Test fun friendPathsAreReadFromTheRequestAndRebuildASessionWithOthers() {
        val request = parseRequest("""{"id":1,"command":"check","files":[],"friendPaths":["/a.jar"]}""")
        assertEquals(listOf("/a.jar"), request.friendPaths)
        assertEquals(emptyList(), parseRequest("""{"id":1,"command":"check","files":[]}""").friendPaths)
        val without = AnalysisSession(emptyList(), emptyList())
        val with = AnalysisSession(emptyList(), emptyList(), friendPaths = listOf("/a.jar"))
        try {
            assertTrue(sessionNeedsRebuild(request, without))
            assertFalse(sessionNeedsRebuild(request, with))
            // Absent keeps the session's, like every other compile field.
            assertFalse(sessionNeedsRebuild(parseRequest("""{"id":1,"command":"check","files":[]}"""), with))
            assertNotEquals(without.compileKeyNow(), with.compileKeyNow())
        } finally {
            without.dispose()
            with.dispose()
        }
    }
}
