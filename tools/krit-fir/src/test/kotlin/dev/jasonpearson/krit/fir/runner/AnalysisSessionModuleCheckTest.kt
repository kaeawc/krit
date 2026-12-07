package dev.jasonpearson.krit.fir.runner

import dev.jasonpearson.krit.fir.CheckRequest
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Files
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A module's check rides on its own facts compile, whatever compile context the whole-repo request carried (#2285). */
class AnalysisSessionModuleCheckTest {
    @TempDir lateinit var tmp: Path

    private val rules = listOf("PrintlnInProduction")

    private fun write(dir: String, name: String, code: String): String =
        tmp.resolve("$dir/$name.kt").toFile().apply { parentFile.mkdirs(); writeText(code) }.absolutePath

    private fun dir(path: String) = tmp.resolve(path).toFile().apply { mkdirs() }.absolutePath

    private fun analyze(spec: ModuleSpec, request: CheckRequest): AnalysisSession.ModuleFacts {
        val session = AnalysisSession(emptyList(), emptyList())
        try { return session.analyzeModuleFacts(spec, AnalysisSession.ModuleCheckIndex(request)) } finally { session.dispose() }
    }

    @Test fun moduleChecksWhenTheRequestNamesAContextGeneratedCommonRoot() {
        val app = write("app/src/main/kotlin", "App", "package app\nfun app() = lib.common() + lib.generated()")
        write("lib/src/commonMain/kotlin", "Common", "package lib\nfun common() = 1")
        val generated = dir("lib/build/generated/ksp/metadata/commonMain/kotlin")
        write("lib/build/generated/ksp/metadata/commonMain/kotlin", "Generated", "package lib\nfun generated() = 2")
        val spec = ModuleSpec(
            id = ":app:main", sourceRoots = listOf(dir("app/src/main/kotlin")),
            contextSourceRoots = listOf(dir("lib/src/commonMain/kotlin"), generated),
        )
        // The whole-repo request lists every project's generated roots, the dependency's among them.
        val request = CheckRequest(
            id = 1, command = "check", files = listOf(FileRef(app)), rules = rules, generatedSourceDirs = listOf(generated),
        )

        val facts = analyze(spec, request)

        assertNull(facts.noCheck)
        assertTrue(!facts.retry)
        val check = assertNotNull(facts.check)
        assertEquals(1, check.succeeded, "$check")
    }

    @Test fun moduleWithoutRequestedFilesSaysWhy() {
        write("app/src/main/kotlin", "App", "package app\nfun app() = 1")
        val other = write("other/src/main/kotlin", "Other", "package other\nfun other() = 1")
        val spec = ModuleSpec(id = ":app:main", sourceRoots = listOf(dir("app/src/main/kotlin")))
        val request = CheckRequest(id = 1, command = "check", files = listOf(FileRef(other)), rules = rules)

        val facts = analyze(spec, request)

        assertNull(facts.check)
        val reason = assertNotNull(facts.noCheck)
        assertTrue(reason.startsWith("none of the 1 requested files is among its 1 sources"), reason)
        assertTrue(!facts.retry, "a reason that repeats for the same inputs is cached, not retried")
    }

    /** The check's spelling of a requested file names its facts; the module's own sources are canonical (#2284). */
    @Test fun moduleKeepsItsFactsWhenItsRootsAreSpelledThroughASymlink() {
        write("real/app/src/main/kotlin", "App", "package app\nfun app() = lib.lib()")
        write("real/lib/src/main/kotlin", "Lib", "package lib\nfun lib() = 1")
        val link = Files.createSymbolicLink(tmp.resolve("link"), tmp.resolve("real")).toString()
        val spec = ModuleSpec(
            id = ":app:main", sourceRoots = listOf("$link/app/src/main/kotlin"), contextSourceRoots = listOf("$link/lib/src/main/kotlin"),
        )
        // The scan requests the file as it spells it, through the symlink.
        val request = CheckRequest(id = 1, command = "check", files = listOf(FileRef("$link/app/src/main/kotlin/App.kt")), rules = rules)

        val facts = analyze(spec, request)

        val files = facts.outcome.result.files.keys
        val canonical = files.map { File(it).canonicalPath }
        assertEquals(listOf(tmp.resolve("real/app/src/main/kotlin/App.kt").toFile().canonicalPath), canonical, "$files")
        assertNotNull(facts.check)
    }
}
