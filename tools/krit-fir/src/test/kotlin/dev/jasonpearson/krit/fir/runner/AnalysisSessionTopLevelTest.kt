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
        private fun helper() {}
        internal fun shared() {}

        class Repo {
            fun load() {}
        }

        fun caller(repo: Repo) {
            load()
            load(1)
            2.load()
            val f: () -> Unit = ::load
            val g = repo::load
            repo.load()
            helper()
        }

        fun cast(x: Any) = if (x is String) x::length else null
    """.trimIndent()

    // A second file of the package with its own `private fun helper()`: the same callable id and signature.
    private val other = """
        package com.acme.load

        private fun helper() {}

        fun otherCaller() = helper()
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

        assertEquals("public", limit.visibility)
        assertEquals("private", file.topLevel.single { it.name == "helper" }.visibility)
        assertEquals("internal", file.topLevel.single { it.name == "shared" }.visibility)
    }

    @Test
    fun sameSignaturePrivateFunctionsOfTwoFilesAreToldApartByVisibility() {
        val result = analyzedFiles()
        val load = result.getValue(loadPath)
        val other = result.getValue(otherPath)
        val helpers = listOf(load, other).map { f -> f.topLevel.single { it.name == "helper" } }
        // Same id and signature: the Go index tells them apart because a private one is visible only in its file.
        assertEquals(1, helpers.map { it.signature }.toSet().size, "the two helpers share a signature: $helpers")
        assertTrue(helpers.all { it.visibility == "private" }, "$helpers")
        for (file in listOf(load, other)) {
            val call = file.expressions.values.single { it.callTarget == "com.acme.load.helper" }
            assertEquals(helpers[0].signature, call.callTargetSignature)
        }
    }

    @Test
    fun memberAndStdlibCallsRecordNoSignature() {
        val (_, file) = analyzed()
        val member = file.expressions.values.single { it.callTarget == "com.acme.load.Repo.load" }
        assertNull(member.callTargetSignature, "$member")
        assertTrue(
            file.expressions.values.none { it.callTargetSignature != null && "kotlin." in it.callTarget.orEmpty() },
            "${file.expressions}",
        )
    }

    @Test
    fun smartCastReceiverOfACallableReferenceKeepsBothTypes() {
        val (text, file) = analyzed()
        val reference = file.expressions.values.single { text.substring(it.startByte, it.endByte) == "x::length" }
        assertEquals("kotlin.reflect.KProperty0<kotlin.Int>", reference.type)
        assertEquals("kotlin.String.length", reference.referenceTarget)
        // The reference keeps the line:col key; the receiver's smart-cast type is kept under its byte range.
        assertTrue('@' !in file.expressions.entries.single { it.value === reference }.key, "${file.expressions}")
        val receiver = file.expressions.values.single {
            it.startByte == reference.startByte && text.substring(it.startByte, it.endByte) == "x"
        }
        assertEquals("kotlin.String", receiver.type)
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
        assertNull(bound.referenceTargetSignature, "a member target records no signature")
        assertNull(bound.callTarget)
    }

    private val loadPath get() = tmp.resolve("Load.kt").toFile().absolutePath
    private val otherPath get() = tmp.resolve("Other.kt").toFile().absolutePath

    private fun analyzedFiles(): Map<String, FilePayload> {
        tmp.resolve("Load.kt").toFile().writeText(source)
        tmp.resolve("Other.kt").toFile().writeText(other)
        val result = AnalysisSession(sourceDirs = listOf(tmp.toFile().absolutePath), classpath = emptyList())
            .analyze(emptyList())
        assertTrue(loadPath in result.files && otherPath in result.files, "file payload missing: ${result.files.keys}")
        return result.files
    }

    private fun analyzed(): Pair<String, FilePayload> = source to analyzedFiles().getValue(loadPath)
}
