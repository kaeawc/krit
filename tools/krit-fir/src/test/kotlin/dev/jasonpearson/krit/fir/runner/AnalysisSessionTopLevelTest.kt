package dev.jasonpearson.krit.fir.runner

import dev.jasonpearson.krit.fir.oracle.FilePayload
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * The oracle's records of top-level functions and properties, and of callable references (#2327): what an
 * LSP rename needs to tell overloads apart and to find `::load` as a use.
 */
class AnalysisSessionTopLevelTest {

    @TempDir
    lateinit var tmp: Path

    private val source = """
        package com.acme.load

        fun load() {}
        fun load(x: Int) {}
        fun Int.load() {}
        val `limit`: Int = 3

        class Repo {
            fun load() {}
        }

        fun caller(repo: Repo) {
            load()
            load(1)
            2.load()
            val f: () -> Unit = ::load
            val g = repo::load
        }
    """.trimIndent()

    @Test
    fun topLevelFunctionsAndPropertiesRecordFqnKindSignatureAndNameSpan() {
        val (text, file) = analyzed()
        val loads = file.topLevel.filter { it.fqn == "com.acme.load.load" }
        assertEquals(3, loads.size, "${file.topLevel}")
        assertTrue(loads.all { it.kind == "function" && it.name == "load" })
        assertEquals(3, loads.map { it.signature }.toSet().size, "overloads must have distinct signatures: $loads")
        // The signature carries the extension receiver and the parameter types.
        assertEquals(listOf("", "", "kotlin.Int"), loads.map { it.signature.split("|")[3] })
        assertEquals(listOf("", "kotlin.Int", ""), loads.map { it.signature.split("|")[4] })
        for (load in loads) assertEquals("load", text.substring(load.nameStartByte, load.nameEndByte))
        // A class member is not top-level.
        assertTrue(file.topLevel.none { it.fqn.endsWith("Repo.load") }, "${file.topLevel}")

        val limit = file.topLevel.single { it.kind == "property" }
        assertEquals("com.acme.load.limit", limit.fqn)
        assertEquals("limit", limit.name)
        assertEquals("`limit`", text.substring(limit.nameStartByte, limit.nameEndByte))
        assertTrue(file.topLevel.any { it.fqn == "com.acme.load.caller" })
    }

    @Test
    fun callsRecordTheSignatureOfTheOverloadTheyResolveTo() {
        val (_, file) = analyzed()
        val signatures = file.topLevel.filter { it.fqn == "com.acme.load.load" }.map { it.signature }.toSet()
        val calls = file.expressions.values.filter { it.callTarget == "com.acme.load.load" }
        assertEquals(3, calls.size, "${file.expressions}")
        assertEquals(signatures, calls.mapNotNull { it.callTargetSignature }.toSet())
    }

    @Test
    fun callableReferencesRecordAReferenceTargetAndNoCallTarget() {
        val (text, file) = analyzed()
        val refs = file.expressions.values.filter { it.referenceTarget != null }
        val bare = refs.singleOrNull { text.substring(it.startByte, it.endByte) == "::load" }
        assertNotNull(bare, "no ::load reference: ${file.expressions}")
        assertEquals("com.acme.load.load", bare.referenceTarget)
        assertNull(bare.callTarget)
        val noArgs = file.topLevel.first { it.fqn == "com.acme.load.load" }
        assertEquals(noArgs.signature, bare.referenceTargetSignature)

        val bound = refs.singleOrNull { text.substring(it.startByte, it.endByte) == "repo::load" }
        assertNotNull(bound, "no repo::load reference: ${file.expressions}")
        assertEquals("com.acme.load.Repo.load", bound.referenceTarget)
        assertNotNull(bound.referenceTargetSignature)
        assertNull(bound.callTarget)
    }

    private fun analyzed(): Pair<String, FilePayload> {
        val path = tmp.resolve("Load.kt").toFile().apply { writeText(source) }.absolutePath
        val result = AnalysisSession(sourceDirs = listOf(tmp.toFile().absolutePath), classpath = emptyList())
            .analyze(emptyList())
        val file = result.files[path]
        assertNotNull(file, "file payload missing: files=${result.files.keys}")
        return source to file
    }
}
