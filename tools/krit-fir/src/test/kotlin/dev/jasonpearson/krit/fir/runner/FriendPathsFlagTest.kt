package dev.jasonpearson.krit.fir.runner

import dev.jasonpearson.krit.fir.createDaemonSession
import dev.jasonpearson.krit.fir.parseRequest
import dev.jasonpearson.krit.fir.sessionNeedsRebuild
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The `--friend-path` launch flag (#2199) and the daemon session it starts. */
class FriendPathsFlagTest {
    @TempDir lateinit var tmp: Path

    @Test
    fun absentFlagGivesNoFriends() {
        assertEquals(emptyList(), FriendPathsFlag.parse(arrayOf("--sources", "/a", "--classpath", "/b.jar")))
    }

    @Test
    fun flagRepeatsInOrderAndKeepsEachValueWhole() {
        val args = arrayOf("--friend-path", "/x/a.jar", "--sources", "/s", "--friend-path", "/x/b:c.jar", "--friend-path", " /x/lead.jar")
        assertEquals(listOf("/x/a.jar", "/x/b:c.jar", " /x/lead.jar"), FriendPathsFlag.parse(args))
    }

    @Test
    fun trailingFlagWithoutValueIsIgnored() {
        assertEquals(emptyList(), FriendPathsFlag.parse(arrayOf("--sources", "/s", "--friend-path")))
    }

    @Test
    fun daemonLaunchedWithFriendsKeepsItsSessionForTheSameFriends() {
        val src = tmp.resolve("src").toFile().apply { mkdirs() }.canonicalPath
        val friend = tmp.resolve("lib.jar").toFile().absolutePath
        val request = parseRequest("""{"id":1,"command":"check","files":[],"friendPaths":["$friend"]}""")

        val launchedWithFriends = createDaemonSession(arrayOf("--daemon", "--sources", src, "--friend-path", friend))
        val launchedWithout = createDaemonSession(arrayOf("--daemon", "--sources", src))
        try {
            assertEquals(listOf(friend), launchedWithFriends.friendPaths)
            assertFalse(sessionNeedsRebuild(request, launchedWithFriends))
            assertTrue(sessionNeedsRebuild(request, launchedWithout))
        } finally {
            launchedWithFriends.dispose()
            launchedWithout.dispose()
        }
    }
}
