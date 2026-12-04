package dev.jasonpearson.krit.fir.incremental

import dev.jasonpearson.krit.fir.checkers.protocol.ThrowingProbe
import dev.jasonpearson.krit.fir.runner.AnalysisSession
import dev.jasonpearson.krit.fir.runner.BatchResult
import dev.jasonpearson.krit.fir.runner.CompilerPlugins
import dev.jasonpearson.krit.fir.runner.FileRef
import org.jetbrains.kotlin.util.FileAnalysisException
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import java.util.concurrent.atomic.AtomicInteger
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue
import kotlin.test.fail

/** The snapshot, the slice compile and its merge into [IncrementalState] (#865). */
class SliceCompileTest {
    @TempDir lateinit var tmp: Path

    private val src get() = tmp.resolve("src").toFile()
    private val snaps get() = tmp.resolve("snapshots").toFile()
    private val rules = setOf("ProtocolProbe", "ThrowingProbe")

    @AfterEach fun clearHook() {
        IncrementalTestHook.onStage = null
        IncrementalTestHook.hideMessageBuffer = false
        IncrementalTestHook.onBackendFiles = null
        IncrementalTestHook.onFir2Ir = null
    }

    private fun write(rel: String, text: String) = src.writeSource(rel, text)
    private fun path(rel: String) = canon(File(src, rel).path)

    private val libText = "package p\n\nfun base(): Int = 1\nfun body(): Int { return 1 }\nclass Box { fun size(): Int = 1 }\n"

    private fun baseline() {
        write("Lib.kt", libText)
        write("Mid.kt", "package p\n\nfun mid() = base()\n")
        write("Use.kt", "package q\n\nimport p.Box\n\nfun use(b: Box) = b.size()\n")
        write("Other.kt", "package p\n\nfun other(): String = \"x\"\n")
    }

    private fun refs(vararg rel: String) = rel.map { FileRef(path(it)) }

    private fun full(session: AnalysisSession, ruleIds: Set<String> = rules): BatchResult =
        session.check(1, kotlinFilesIn(src).map { FileRef(it) }, ruleIds)

    private fun slice(session: AnalysisSession, vararg rel: String, ruleIds: Set<String> = rules): BatchResult {
        val outcome = session.sliceCheck(2, refs(*rel), ruleIds)
        return (outcome as? SliceOutcome.Checked)?.result ?: fail("fell back: ${(outcome as SliceOutcome.Fallback).reason} ${outcome.cause}")
    }

    private fun recording() = recordingSession(src, snaps)

    // ---- the snapshot ---------------------------------------------------------------------------------------------

    @Test fun aCleanCheckBuildsTheSnapshotUnderTheKritCacheDirNotTheProject() {
        baseline()
        val session = recording()
        full(session)
        val snapshot = assertNotNull(session.incrementalState.snapshot)
        assertEquals(null, session.sliceFallback())
        assertTrue(snapshot.dir.toPath().startsWith(snaps.toPath()), snapshot.dir.toString())
        assertTrue(filesUnder(snapshot.dir).any { it.endsWith("LibKt.class") }, filesUnder(snapshot.dir).toString())
        assertTrue(File(snapshot.dir, "META-INF/$SNAPSHOT_MODULE_NAME.kotlin_module").isFile)
        assertEquals(4, snapshot.fileCount())
        assertFalse(src.walkTopDown().any { it.extension == "class" }, "nothing is written into the project")
        session.dispose()
        assertFalse(snapshot.root.exists(), "dispose deletes the snapshot")
    }

    @Test fun theCheckThatBuildsTheSnapshotGivesTheVerdictsOfAPlainCheck() {
        write("Api.kt", "package p\n\nfun protocolProbe() {}\nfun throwingProbeReport() {}\nfun throwingProbeCrash() {}\n")
        write("ThrowsInCall.kt", "package p\n\nfun a() { throwingProbeReport(); throwingProbeCrash(); protocolProbe() }\n")
        write("Clean.kt", "package p\n\nfun e() { throwingProbeReport(); protocolProbe() }\n")
        ThrowingProbe.reset()
        val plain = full(plainSession(src))
        ThrowingProbe.reset()
        val session = recording()
        val on = full(session)
        assertNotNull(session.incrementalState.snapshot)
        assertTrue(plain.findings.isNotEmpty() && plain.ruleErrors.isNotEmpty(), plain.toString())
        for (f in kotlinFilesIn(src)) assertEquals(plain.verdictOf(f), on.verdictOf(f), f)
        assertEquals(plain.errorFiles, on.errorFiles)
        session.dispose()
    }

    @Test fun aModuleWithTooManyFilesWithErrorsGetsNoSnapshotAndTheSameVerdict() {
        baseline()
        write("Broken.kt", "package p\n\nfun broken() { missingFunction() }\n")
        val plain = full(plainSession(src))
        val session = recording()
        session.plannerLimits = PlannerLimits(staleFraction = 0.0, staleMinFiles = 1)
        val on = full(session)
        assertTrue(plain.errorFiles.isNotEmpty())
        assertEquals(plain.errorFiles, on.errorFiles)
        assertNull(session.incrementalState.snapshot)
        assertEquals(SliceFallback.COMPILE_ERRORS, session.sliceFallback(), "the compile errors are the reason, not a missing build")
        assertEquals("COMPILE_ERRORS: compile errors in 1 file, more than the 0 a snapshot leaves out", session.sliceFallbackDescription())
        assertEquals(1, session.incrementalState.generation, "the recording is still committed")
        assertTrue(snaps.resolve("fir-snapshots").listFiles().orEmpty().isEmpty(), "no directory is left behind")
    }

    // #971: a few files with errors no longer cost the module its snapshot.
    @Test fun aModuleWithAFewFilesWithErrorsGetsASnapshotOfTheOthersAndTheSameVerdict() {
        baseline()
        write("Broken.kt", "package p\n\nclass Holder { fun n(): Int = 1 }\nfun broken() { missingFunction() }\n")
        write("Uses.kt", "package q\n\nimport p.Holder\n\nfun h(x: Holder) = x.n()\n")
        val plain = full(plainSession(src))
        val session = recording()
        val on = full(session)
        assertEquals(setOf(path("Broken.kt")), plain.errorFiles.keys.map { canon(it) }.toSet())
        assertEquals(plain.errorFiles, on.errorFiles)
        assertEquals(plain.findings.sortedBy { it.path + it.line }, on.findings.sortedBy { it.path + it.line })
        assertEquals(plain.succeeded, on.succeeded)
        assertEquals(plain.firstCompilerError, on.firstCompilerError)
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        assertEquals(null, session.sliceFallback())
        val classes = filesUnder(snapshot.dir)
        assertTrue(classes.any { it.endsWith("UsesKt.class") }, classes.toString())
        assertFalse(classes.any { it.endsWith("Holder.class") || it.endsWith("BrokenKt.class") }, "the file with an error has no binary: $classes")
        assertEquals(setOf(path("Broken.kt")), session.incrementalState.binaryStale(), "every slice compiles it from source")

        // A slice resolves the left-out file's class from its source, and reports its error again.
        write("Uses.kt", "package q\n\nimport p.Holder\n\nfun h(x: Holder) = x.n() + 1\n")
        val edited = slice(session, "Uses.kt")
        val reference = full(plainSession(src))
        assertEquals(reference.verdictOf(path("Uses.kt")), edited.verdictOf(path("Uses.kt")))
        assertEquals(reference.errorFiles.keys.map { canon(it) }.toSet(), edited.errorFiles.keys.map { canon(it) }.toSet())

        // Fixed in a slice, it is clean, and still has no binary until the next snapshot.
        write("Broken.kt", "package p\n\nclass Holder { fun n(): Int = 1 }\nfun broken() {}\n")
        val fixed = slice(session, "Broken.kt")
        assertTrue(fixed.errorFiles.isEmpty(), fixed.errorFiles.toString())
        assertEquals(setOf(path("Broken.kt")), session.incrementalState.binaryStale())
        session.dispose()
    }

    private val leftOutCases = mapOf(
        "inner" to ("fun helper(): Int = 1" to "class Outer { inner class In(val x: Int = helper()) : Runnable { override fun run() {} }; fun make() = In() }"),
        "subclass" to ("open class Base { open fun f(): Int = 1 }" to "class Kid : Base() { override fun f(): Int = 2 }"),
        "inline" to ("inline fun twice(block: () -> Int): Int = block() + block()" to "fun k() = twice { 1 }"),
        "const" to ("const val LIMIT = 3" to "fun k() = LIMIT"),
        "sealed" to ("sealed interface Shape\nclass Circle : Shape" to "class Square : Shape\nfun a(s: Shape) = when (s) { is Circle -> 1; is Square -> 2 }"),
        "call" to ("fun helper(): Int = 1" to "fun k() = helper()"),
        "interface" to ("interface Api { fun x(): Int }" to "class Impl : Api { override fun x() = 1 }"),
        "dataclass" to ("data class D(val a: Int)" to "fun k(d: D) = d.copy(a = 2).component1()"),
        "dataMembers" to ("data class D(val a: Int)" to "fun k(d: D, e: D) = d.hashCode() + d.toString().length + (if (d == e) 1 else 0)"),
        "dataObject" to ("data object Empty" to "fun k() = Empty.hashCode() + Empty.toString().length"),
        "dataAbstractHash" to ("interface Keyed { override fun hashCode(): Int }\nabstract class Keyable { abstract override fun hashCode(): Int }\ndata class D(val a: Int) : Keyable(), Keyed" to "fun k(d: D, k: Keyed) = d.hashCode() + k.hashCode() + d.toString().length"),
        "valueMembers" to ("@JvmInline value class Id(val v: Int)" to "fun k(id: Id) = id.hashCode() + id.toString().length"),
        "objectRef" to ("object Obj { val v = 1 }" to "fun k() = Obj.v"),
        "property" to ("val top: Int get() = 1" to "fun k() = top"),
        "enum" to ("enum class E { A, B }" to "fun k(e: E) = when (e) { E.A -> 1; E.B -> 2 }"),
        "ext" to ("fun Int.ext(): Int = this" to "fun k() = 1.ext()"),
        "delegation" to ("interface Api { fun x(): Int; fun y(): Int = 2 }\nfun impl(): Api = object : Api { override fun x() = 1 }" to "class D(a: Api = impl()) : Api by a"),
        "suspend" to ("suspend fun load(): Int = 1" to "suspend fun k(): Int = load() + 1"),
        "value" to ("@JvmInline value class Id(val v: Int)" to "fun k(id: Id = Id(1)): Id = id"),
        "enumArgs" to ("fun seed(): Int = 1" to "enum class E(val n: Int) { A(seed()), B(2) }"),
        "lambda" to ("fun interface Cb { fun on(x: Int) }\nfun reg(cb: Cb) {}" to "fun k() { reg { println(it) }; val f: (Int) -> Int = { it + 1 } }"),
        "annotation" to ("const val NAME = \"n\"\nannotation class Tag(val v: String)" to "@Tag(NAME) class T"),
        "reified" to ("inline fun <reified T> kind(): String = T::class.java.name" to "fun k() = kind<String>()"),
        "lazy" to ("fun compute(): Int = 1" to "class L { val v by lazy { compute() }; init { compute() } }"),
        "anonymousField" to ("fun helper(): Int = 1" to "class Host { private val holder = object { val v = 1 }; fun read() = holder.v + helper() }"),
        "objectArg" to ("fun interface Cb { fun on(x: Int) }\nfun reg(cb: Cb): Int = 1" to "class Screen { private val listener = reg(object : Cb { override fun on(x: Int) { reg(this) } }) }"),
        "localClass" to ("fun helper(): Int = 1" to "fun k(): Any { class Local { val x = helper() }; return object { val y = Local() } }"),
        "dataSealed" to ("sealed class Res(val code: Int)" to "data class Ok(val v: Int) : Res(200)"),
        "companion" to ("class C { companion object { fun make() = C() } }" to "fun k() = C.make()"),
    )

    // Code in a clean file that reaches into a left-out file: the backend runs on body-stripped IR, so each still
    // gets a snapshot, and a slice of the clean file gives the full check's verdict.
    @Test fun cleanCodeThatReachesIntoALeftOutFileStillGetsASnapshot() {
        for ((name, pair) in leftOutCases) {
            val dir = tmp.resolve("case-$name").toFile()
            dir.writeSource("Broken.kt", "package p\n\n${pair.first}\nfun broken() { missing() }\n")
            dir.writeSource("Clean.kt", "package p\n\n${pair.second}\n")
            val refs = kotlinFilesIn(dir).map { FileRef(it) }
            val session = recordingSession(dir, tmp.resolve("snaps-$name").toFile())
            try {
                session.check(1, refs, rules)
                assertNotNull(session.incrementalState.snapshot, "$name: ${session.sliceFallbackDescription()}")
                val clean = canon(File(dir, "Clean.kt").path)
                val outcome = session.sliceCheck(2, listOf(FileRef(clean)), rules)
                val sliced = (outcome as? SliceOutcome.Checked)?.result ?: fail("$name fell back: $outcome")
                val reference = plainSession(dir).check(3, refs, rules)
                assertEquals(reference.verdictOf(clean), sliced.verdictOf(clean), name)
                assertTrue(sliced.errorFiles.keys.none { canon(it) == clean }, "$name: ${sliced.errorFiles}")
            } finally {
                session.dispose()
            }
        }
    }

    // The bound counts every compiled file with an error, so a request for some of the module's files reports the
    // bound with the module's count, not the requested files' (#1599).
    @Test fun aPartialRequestReportsTheBoundOverTheWholeModule() {
        write("A.kt", "package p\n\nfun a() { missingA() }\n")
        write("B.kt", "package p\n\nfun b() { missingB() }\n")
        write("C.kt", "package p\n\nfun c() = 1\n")
        val session = recording()
        session.plannerLimits = PlannerLimits(staleFraction = 0.0, staleMinFiles = 2)
        session.check(1, refs("A.kt", "C.kt"), rules)
        assertNull(session.incrementalState.snapshot)
        assertEquals("COMPILE_ERRORS: compile errors in 2 files, more than the 1 a snapshot leaves out", session.sliceFallbackDescription())
        session.dispose()
    }

    @Test fun aCompileWithAnErrorInEveryFileGetsNoSnapshot() {
        write("A.kt", "package p\n\nfun a() { missingA() }\n")
        write("B.kt", "package p\n\nfun b() { missingB() }\n")
        val session = recording()
        session.plannerLimits = PlannerLimits(staleFraction = 0.0, staleMinFiles = 2)
        val on = full(session)
        assertEquals(2, on.errorFiles.size)
        assertNull(session.incrementalState.snapshot)
        assertEquals("COMPILE_ERRORS: compile errors in 2 files, more than the 1 a snapshot leaves out", session.sliceFallbackDescription())
        session.dispose()
    }

    private val brokenText = "package p\n\nfun broken() { missingFunction() }\n"

    // The Analysis API's Fir2Ir configuration keeps every FIR body through the backend, so only a snapshot that
    // leaves files out takes it (#2152); a whole module keeps the JVM compile's, which frees them.
    @Test fun onlyASnapshotThatLeavesFilesOutUsesTheAnalysisApiFir2IrConfiguration() {
        val seen = mutableListOf<Boolean>()
        IncrementalTestHook.onFir2Ir = { seen += it }
        baseline()
        val clean = recording()
        full(clean)
        assertNotNull(clean.incrementalState.snapshot, clean.sliceFallbackDescription())
        assertEquals(listOf(false), seen, "a whole module")
        clean.dispose()

        seen.clear()
        write("Broken.kt", brokenText)
        val partial = recording()
        full(partial)
        assertNotNull(partial.incrementalState.snapshot, partial.sliceFallbackDescription())
        assertEquals(listOf(true), seen, "a module with a file left out")
        partial.dispose()
    }

    // In a run that left files out, a backend crash that names a file leaves that file out too and runs the backend
    // again (#2152): the snapshot holds the other files, and the crashed one has no binary, so every slice compiles
    // it from source.
    @Test fun aBackendCrashInOneFileLeavesThatFileOutOfTheSnapshot() {
        baseline()
        write("Broken.kt", brokenText)
        val crashing = path("Mid.kt")
        val seen = mutableListOf<Boolean>()
        IncrementalTestHook.onFir2Ir = { seen += it }
        IncrementalTestHook.onBackendFiles = { files ->
            files.firstOrNull { canon(it) == crashing }?.let { throw FileAnalysisException(it, IllegalArgumentException("injected crash")) }
        }
        val session = recording()
        val on = full(session)
        IncrementalTestHook.onFir2Ir = null
        IncrementalTestHook.onBackendFiles = null
        val reference = full(plainSession(src))
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        assertEquals(reference.succeeded, on.succeeded)
        assertEquals(listOf(true, true), seen, "the retry converts the same FIR with the same configuration")
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        val classes = filesUnder(snapshot.dir)
        assertTrue(classes.any { it.endsWith("LibKt.class") } && classes.any { it.endsWith("Box.class") }, classes.toString())
        assertFalse(classes.any { it.endsWith("MidKt.class") }, "the crashed file has no binary: $classes")
        assertEquals(setOf(path("Broken.kt"), crashing), session.incrementalState.binaryStale())

        write("Mid.kt", "package p\n\nfun mid() = base() + 1\n")
        val sliced = slice(session, "Mid.kt")
        assertEquals(full(plainSession(src)).verdictOf(crashing), sliced.verdictOf(crashing))
        session.dispose()
    }

    // A whole-module run's fir2ir freed the FIR bodies it converted, so a crash there is not retried: the compile
    // keeps its verdicts and exit code and has no snapshot, as before #2152.
    @Test fun aBackendCrashInAWholeModuleIsNotRetried() {
        baseline()
        val crashing = path("Mid.kt")
        val runs = AtomicInteger()
        IncrementalTestHook.onBackendFiles = { files ->
            runs.incrementAndGet()
            files.firstOrNull { canon(it) == crashing }?.let { throw FileAnalysisException(it, IllegalArgumentException("injected crash")) }
        }
        val session = recording()
        val on = full(session)
        IncrementalTestHook.onBackendFiles = null
        val reference = full(plainSession(src))
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        assertEquals(reference.succeeded, on.succeeded)
        assertEquals(1, runs.get())
        assertNull(session.incrementalState.snapshot)
        val reason = session.sliceFallbackDescription().orEmpty()
        assertTrue(reason.startsWith("NO_SNAPSHOT: building it failed: ") && "injected crash" in reason, reason)
        session.dispose()
    }

    @Test fun aBackendCrashNamesItsFileInEitherMessageForm() {
        val file = File(src, "Named.kt").apply { parentFile.mkdirs(); writeText("") }.path
        val positioned = FileAnalysisException(file, IllegalArgumentException("x"), 3 to 21)
        assertEquals(canon(file), crashedFile(RuntimeException("wrapped", positioned)))
        assertEquals(canon(file), crashedFile(FileAnalysisException(file, IllegalArgumentException("x"))))
        assertNull(crashedFile(IllegalStateException("no file")))
    }

    // A crash that names no compiled file cannot be isolated: the compile keeps its verdicts and has no snapshot.
    @Test fun aBackendCrashThatNamesNoFileStillCostsTheSnapshot() {
        baseline()
        write("Broken.kt", brokenText)
        IncrementalTestHook.onBackendFiles = { throw IllegalArgumentException("injected crash") }
        val session = recording()
        val on = full(session)
        IncrementalTestHook.onBackendFiles = null
        val reference = full(plainSession(src))
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        assertNull(session.incrementalState.snapshot)
        val reason = session.sliceFallbackDescription().orEmpty()
        assertTrue(reason.startsWith("NO_SNAPSHOT: building it failed: ") && "injected crash" in reason, reason)
        val isolation = "left out 1 file with errors, 0 with error types and 0 after crashes; " +
            "closure retry not run: no compiled file refers to a left-out file"
        assertTrue(isolation in reason, reason)
        session.dispose()
    }

    // Isolation is bounded: a backend that crashes in every file it is given stops after MAX_BACKEND_RETRIES.
    @Test fun aBackendThatKeepsCrashingStopsRetrying() {
        baseline()
        write("Broken.kt", brokenText)
        val runs = AtomicInteger()
        IncrementalTestHook.onBackendFiles = { files ->
            runs.incrementAndGet()
            files.sorted().firstOrNull()?.let { throw FileAnalysisException(it, IllegalArgumentException("injected crash")) }
        }
        val session = recording()
        session.plannerLimits = PlannerLimits(staleFraction = 0.0, staleMinFiles = 10)
        full(session)
        assertNull(session.incrementalState.snapshot)
        assertEquals(MAX_BACKEND_RETRIES + 1, runs.get())
        val reason = session.sliceFallbackDescription().orEmpty()
        assertTrue("and $MAX_BACKEND_RETRIES after crashes; $MAX_BACKEND_RETRIES retries, the most a snapshot runs" in reason, reason)
        session.dispose()
    }

    // ---- error types and compiler plugins in a partial snapshot (#2205) ---------------------------------------------

    // A clean file's inferred type comes from a left-out file's unresolved type: the frontend reports nothing there,
    // but its metadata cannot be serialized. The file is left out up front, and the snapshot keeps the others.
    @Test fun aCleanFileWhoseInferredTypeIsAnErrorTypeIsLeftOut() {
        baseline()
        write("Holder.kt", "package p\n\nclass Holder { val binding: MissingBinding get() = TODO() }\n")
        write("Bind.kt", "package q\n\nimport p.Holder\n\nfun bind(h: Holder) = h.binding\n")
        // More such files than the backend's retries could leave out one by one: only the up-front check keeps them.
        for (i in 1..MAX_BACKEND_RETRIES + 1) write("Bind$i.kt", "package q\n\nimport p.Holder\n\nfun bind$i(h: Holder) = h.binding\n")
        val bound = (1..MAX_BACKEND_RETRIES + 1).map { path("Bind$it.kt") }
        val reference = full(plainSession(src))
        assertEquals(setOf(path("Holder.kt")), reference.errorFiles.keys.map { canon(it) }.toSet(), reference.toString())
        val runs = AtomicInteger()
        IncrementalTestHook.onBackendFiles = { runs.incrementAndGet() }
        val session = recording()
        session.plannerLimits = PlannerLimits(staleFraction = 0.0, staleMinFiles = 20)
        val on = full(session)
        IncrementalTestHook.onBackendFiles = null
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        assertTrue(filesUnder(snapshot.dir).any { it.endsWith("UseKt.class") }, filesUnder(snapshot.dir).toString())
        assertEquals(setOf(path("Holder.kt"), path("Bind.kt")) + bound, session.incrementalState.binaryStale())
        assertEquals(1, runs.get(), "the error-typed files are left out before the first run")

        write("Use.kt", "package q\n\nimport p.Box\n\nfun use(b: Box) = b.size() + 1\n")
        val sliced = slice(session, "Use.kt")
        val after = full(plainSession(src))
        for (rel in listOf("Use.kt", "Bind.kt")) assertEquals(after.verdictOf(path(rel)), sliced.verdictOf(path(rel)), rel)
        session.dispose()
    }

    // The up-front check reads no local declaration. Metadata serialization then fails on a SourceCodeAnalysisException,
    // which names a source element and no path; that element's file alone is left out and the backend runs again.
    @Test fun aMetadataCrashInALocalDeclarationLeavesItsFileOut() {
        baseline()
        write("Holder.kt", "package p\n\nclass Holder { val binding: MissingBinding get() = TODO() }\n")
        write("Local.kt", "package q\n\nimport p.Holder\n\nfun local(h: Holder): Any = object { val b = h.binding }\n")
        // Refers to Holder too, but only the crashing file is left out.
        write("Ref.kt", "package q\n\nimport p.Holder\n\nfun ref(h: Holder?): Int = 1\n")
        val reference = full(plainSession(src))
        assertEquals(setOf(path("Holder.kt")), reference.errorFiles.keys.map { canon(it) }.toSet(), reference.toString())
        val runs = AtomicInteger()
        IncrementalTestHook.onBackendFiles = { runs.incrementAndGet() }
        val session = recording()
        val on = full(session)
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        assertEquals(setOf(path("Holder.kt"), path("Local.kt")), session.incrementalState.binaryStale())
        assertEquals(2, runs.get())
        session.dispose()
    }

    // ---- a compiler plugin's IR phase in a partial snapshot (#2205) -------------------------------------------------

    /** A jar that only names [NestedFactoryTestRegistrar]; the plugin loader finds it on the test classpath. */
    private fun nestedFactoryPlugin(): CompilerPlugins {
        val jar = tmp.resolve("nested-factory-plugin.jar").toFile()
        if (!jar.isFile) ZipOutputStream(jar.outputStream()).use { zip ->
            zip.putNextEntry(ZipEntry("META-INF/services/org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar"))
            zip.write("${NestedFactoryTestRegistrar::class.java.name}\n".toByteArray())
            zip.closeEntry()
        }
        return CompilerPlugins.of(listOf(jar.path), emptyList())
    }

    private fun pluginSession(recording: Boolean) = AnalysisSession(
        listOf(src.path), listOf(testStdlib), incrementalRecording = recording, incrementalPlanning = false,
        compilerPlugins = nestedFactoryPlugin(),
    ).also { if (recording) it.snapshotRootOverride = snaps }

    private fun factories(leftOut: Boolean, wireNeedsTarget: Boolean = true) {
        baseline()
        write("Gen.kt", "package gen\n\nannotation class Gen\nannotation class Collect\n")
        write("Kept.kt", "package p\n\nimport gen.Gen\n\n@Gen class Kept\n")
        val broken = if (leftOut) "\nfun target() { missingFunction() }\n" else ""
        write("Target.kt", "package p\n\nimport gen.Gen\n\n@Gen class Target\n$broken")
        write("Wire.kt", wireText("", wireNeedsTarget))
        write("Registry.kt", registryText(""))
    }

    private fun wireText(extra: String, needsTarget: Boolean = true) =
        "package q\n\nimport p.Kept\nimport p.Target\n\n" +
            "fun wire(): Int = ${if (needsTarget) "Target.Factory().create() + " else ""}Kept.Factory().create()$extra\n"

    // `hasKept` and `hasTarget` are generated from the `@Gen` classes; in a slice, Kept comes from the snapshot.
    private fun registryText(extra: String) =
        "package r\n\nimport gen.Collect\n\n@Collect object Registry { fun total(): Int = hasKept() + hasTarget()$extra }\n"

    // In a slice of Registry.kt, Kept is read from the snapshot, and only the hint the plugin's IR phase wrote names
    // it: a snapshot built without the IR extensions would leave `hasKept` unresolved.
    private fun assertRegistrySliceMatchesAFullCheck(session: AnalysisSession) {
        write("Registry.kt", registryText(" + 0"))
        val sliced = slice(session, "Registry.kt")
        val after = full(pluginSession(recording = false))
        assertEquals(after.verdictOf(path("Registry.kt")), sliced.verdictOf(path("Registry.kt")))
        assertEquals(after.errorFiles.keys.map { canon(it) }.toSet(), sliced.errorFiles.keys.map { canon(it) }.toSet())
        assertFalse(sliced.errorFiles.keys.any { canon(it) == path("Registry.kt") }, sliced.errorFiles.toString())
    }

    // A compiled file needs the generated factory of a class in a left-out file; the plugin's IR phase cannot find
    // it and throws, naming the class and no file. The backend then also leaves out every file that refers to a
    // left-out file, and the IR extensions run again on the rest, hints included.
    @Test fun aPluginIrPhaseThatNeedsALeftOutFileLeavesOutTheFilesThatReferToIt() {
        factories(leftOut = true)
        val reference = full(pluginSession(recording = false))
        val errored = reference.errorFiles.keys.map { canon(it) }.toSet()
        assertEquals(setOf(path("Target.kt")), errored, reference.toString())
        NestedFactoryTestRegistrar.irRuns.set(0)
        val session = pluginSession(recording = true)
        val on = full(session)
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        assertEquals(reference.succeeded, on.succeeded)
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        val classes = filesUnder(snapshot.dir)
        assertTrue("p/Kept\$Factory.class" in classes && "genhints/KeptGenHintKt.class" in classes, classes.toString())
        assertFalse("p/Target\$Factory.class" in classes || "q/WireKt.class" in classes, classes.toString())
        assertEquals(setOf(path("Target.kt"), path("Wire.kt")), session.incrementalState.binaryStale())
        assertEquals(2, NestedFactoryTestRegistrar.irRuns.get(), "the retry runs the IR extensions again")

        // Kept.Factory comes from the snapshot's class files, Target.Factory from Target.kt's source.
        write("Wire.kt", wireText(" + 1"))
        val sliced = slice(session, "Wire.kt")
        val after = full(pluginSession(recording = false))
        assertEquals(after.verdictOf(path("Wire.kt")), sliced.verdictOf(path("Wire.kt")))
        assertFalse(sliced.errorFiles.keys.any { canon(it) == path("Wire.kt") }, sliced.errorFiles.toString())
        assertRegistrySliceMatchesAFullCheck(session)
        session.dispose()
    }

    // The plugin adds a left-out file's interface to a graph as a generated supertype, found by predicate, so the
    // graph's file records no lookup of it. The closure follows the supertype and leaves the graph's file out too.
    @Test fun aGeneratedSupertypeFromALeftOutFileLeavesOutTheFileThatGetsIt() {
        baseline()
        write("Gen.kt", "package gen\n\nannotation class Contributes\nannotation class Graph\n")
        write("Api.kt", "package p\n\nimport gen.Contributes\n\n@Contributes interface Api\n\nfun api() { missingFunction() }\n")
        write("AppGraph.kt", "package r\n\nimport gen.Graph\n\n@Graph interface AppGraph\n")
        val reference = full(pluginSession(recording = false))
        assertEquals(setOf(path("Api.kt")), reference.errorFiles.keys.map { canon(it) }.toSet(), reference.toString())
        NestedFactoryTestRegistrar.irRuns.set(0)
        val session = pluginSession(recording = true)
        val on = full(session)
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        assertEquals(setOf(path("Api.kt"), path("AppGraph.kt")), session.incrementalState.binaryStale())
        assertEquals(2, NestedFactoryTestRegistrar.irRuns.get(), "the closure retry runs the IR extensions again")
        session.dispose()
    }

    // A partial snapshot whose IR phase succeeds keeps the metadata it writes, as before #2205.
    @Test fun aPartialSnapshotKeepsTheMetadataThePluginIrPhaseWrites() {
        factories(leftOut = true, wireNeedsTarget = false)
        NestedFactoryTestRegistrar.irRuns.set(0)
        val session = pluginSession(recording = true)
        full(session)
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        assertTrue("genhints/KeptGenHintKt.class" in filesUnder(snapshot.dir), filesUnder(snapshot.dir).toString())
        assertEquals(setOf(path("Target.kt")), session.incrementalState.binaryStale())
        assertEquals(1, NestedFactoryTestRegistrar.irRuns.get())
        assertRegistrySliceMatchesAFullCheck(session)
        session.dispose()
    }

    // A whole module keeps the IR extensions: they fill the generated bodies as in a real compile.
    @Test fun aWholeModuleSnapshotStillRunsThePluginIrPhase() {
        factories(leftOut = false)
        NestedFactoryTestRegistrar.irRuns.set(0)
        val session = pluginSession(recording = true)
        val on = full(session)
        assertTrue(on.errorFiles.isEmpty(), on.errorFiles.toString())
        val snapshot = assertNotNull(session.incrementalState.snapshot, session.sliceFallbackDescription())
        val classes = filesUnder(snapshot.dir)
        assertTrue("p/Target\$Factory.class" in classes && "p/Kept\$Factory.class" in classes, classes.toString())
        assertTrue("genhints/TargetGenHintKt.class" in classes, classes.toString())
        assertEquals(1, NestedFactoryTestRegistrar.irRuns.get())
        assertEquals(emptySet(), session.incrementalState.binaryStale())
        session.dispose()
    }

    // Codegen reports a JVM signature clash as a diagnostic, not a crash; the output writer then writes nothing, so
    // the snapshot must record a backend failure instead of being built without binaries.
    private val clashText = "package p\n\nclass Clash {\n    val size: Int get() = 1\n    fun getSize(): Int = 2\n}\n"

    private fun assertAClashCostsTheSnapshot(partial: Boolean) {
        baseline()
        write("Clash.kt", clashText)
        if (partial) write("Broken.kt", brokenText)
        val reference = full(plainSession(src))
        assertFalse(reference.errorFiles.keys.any { canon(it) == path("Clash.kt") }, "the clash is the backend's: $reference")
        val session = recording()
        val on = full(session)
        assertEquals(reference.findings, on.findings)
        assertEquals(reference.errorFiles, on.errorFiles)
        assertEquals(reference.firstCompilerError, on.firstCompilerError)
        assertEquals(reference.succeeded, on.succeeded)
        assertNull(session.incrementalState.snapshot, "built without binaries")
        val reason = session.sliceFallbackDescription().orEmpty()
        assertTrue(reason.startsWith("NO_SNAPSHOT: building it failed: "), reason)
        session.dispose()
    }

    @Test fun aSignatureClashInAWholeModuleCostsTheSnapshot() = assertAClashCostsTheSnapshot(partial = false)

    @Test fun aSignatureClashInAModuleWithFilesLeftOutCostsTheSnapshot() = assertAClashCostsTheSnapshot(partial = true)

    @Test fun aSnapshotThatCannotBeCreatedChangesNothingButTheSnapshot() {
        baseline()
        val plain = full(plainSession(src))
        val blocked = tmp.resolve("not-a-directory").toFile().apply { writeText("x") }
        val session = recordingSession(src, blocked)
        val on = full(session)
        assertEquals(plain.findings, on.findings)
        assertEquals(plain.errorFiles, on.errorFiles)
        assertNull(session.incrementalState.snapshot)
        assertEquals(SliceFallback.NO_SNAPSHOT, session.sliceFallback())
        assertEquals(1, session.incrementalState.generation)
    }

    @Test fun aBackendFailureAfterACleanFrontendChangesNothingButTheSnapshot() {
        write("Api.kt", "package p\n\nfun protocolProbe() {}\n")
        write("Use.kt", "package p\n\nfun u() { protocolProbe() }\n")
        val plain = full(plainSession(src))
        IncrementalTestHook.onStage = { if (it == IncrementalStage.SNAPSHOT_BACKEND) error("backend boom") }
        val session = recording()
        val on = full(session)
        assertTrue(plain.findings.isNotEmpty())
        assertEquals(plain.findings.sortedBy { it.path + it.line }, on.findings.sortedBy { it.path + it.line })
        assertEquals(plain.errorFiles, on.errorFiles)
        assertEquals(plain.crashed, on.crashed)
        assertEquals(null, on.firstCompilerError)
        assertNull(session.incrementalState.snapshot)
        assertEquals(1, session.incrementalState.generation)
        assertTrue(snaps.resolve("fir-snapshots").listFiles().orEmpty().isEmpty())
    }

    @Test fun withoutTheCompilersMessageBufferNoBackendRunsAndNothingChanges() {
        write("Api.kt", "package p\n\nfun protocolProbe() {}\n")
        write("Use.kt", "package p\n\nfun u() { protocolProbe() }\nfun v(): Int = \"x\"\n")
        val plain = full(plainSession(src))
        IncrementalTestHook.hideMessageBuffer = true
        val session = recording()
        val on = full(session)
        assertTrue(plain.errorFiles.isNotEmpty())
        assertEquals(plain.errorFiles, on.errorFiles)
        assertEquals(plain.findings, on.findings)
        assertEquals(plain.firstCompilerError, on.firstCompilerError)
        IncrementalTestHook.hideMessageBuffer = false
        // A clean module: the marker is reached, fails closed, and the result is the plain one.
        write("Use.kt", "package p\n\nfun u() { protocolProbe() }\n")
        val cleanPlain = full(plainSession(src))
        IncrementalTestHook.hideMessageBuffer = true
        val clean = full(session)
        assertEquals(cleanPlain.findings, clean.findings)
        assertEquals(cleanPlain.errorFiles, clean.errorFiles)
        assertEquals(null, clean.firstCompilerError)
        assertTrue(clean.crashed.isEmpty())
        assertNull(session.incrementalState.snapshot)
        assertTrue(snaps.resolve("fir-snapshots").listFiles().orEmpty().isEmpty(), "no directory is left behind")
        session.dispose()
    }

    @Test fun aSharedOracleAndCheckCompileKeepsTheSnapshot() {
        baseline()
        val session = recording()
        full(session)
        val snapshot = assertNotNull(session.incrementalState.snapshot)
        val before = filesUnder(snapshot.dir)
        val paths = kotlinFilesIn(src)
        val (_, checked) = session.analyzeWithCheck(
            paths, dev.jasonpearson.krit.fir.CheckRequest(id = 9, command = "check", files = paths.map { FileRef(it) }, rules = listOf("ProtocolProbe")),
        )
        assertNotNull(checked)
        assertEquals(null, session.sliceFallback())
        assertTrue(snapshot === session.incrementalState.snapshot)
        assertEquals(before, filesUnder(snapshot.dir))
        assertEquals(emptySet(), slice(session, "Lib.kt").errorFiles.keys)
        session.dispose()
    }

    // ---- sealed hierarchies and what a slice adds on its own -------------------------------------------------

    private fun sealedModule() {
        write("S.kt", "package p\n\nsealed interface U\nclass D1 : U\nfun bodyOnly(): Int = 1\n")
        write("S2.kt", "package p\n\nclass D2 : U\n")
        write("W.kt", "package p\n\nfun h(u: U): Int = when (u) { is D1 -> 1; is D2 -> 2 }\n")
    }

    @Test fun aBodyOnlyEditOfASealedParentsFileChangesNeitherItsSurfaceNorItsBinary() {
        sealedModule()
        val session = recording()
        full(session)
        val state = session.incrementalState
        val before = state.surfaceHash(path("S.kt"))
        write("S.kt", "package p\n\nsealed interface U\nclass D1 : U\nfun bodyOnly(): Int = 2\n")
        val outcome = session.sliceCheck(2, refs("S.kt"), rules) as SliceOutcome.Checked
        assertEquals(setOf(path("S2.kt")), outcome.added, "the inheritor in the snapshot is compiled with its sealed parent")
        assertEquals(before, state.surfaceHash(path("S.kt")), "the inheritor list is complete, so the surface is stable")
        assertFalse(state.surfaceChanged(path("S.kt")))
        assertFalse(state.surfaceChanged(path("S2.kt")))
        assertEquals(emptySet(), state.binaryStale())
        assertEquals(emptySet(), state.dependentsOf(listOf(path("S.kt"))))
        // And it stays that way for the next slice.
        write("S.kt", "package p\n\nsealed interface U\nclass D1 : U\nfun bodyOnly(): Int = 3\n")
        assertEquals(emptySet(), (session.sliceCheck(3, refs("S.kt"), rules) as SliceOutcome.Checked).result.errorFiles.keys)
        assertEquals(emptySet(), state.binaryStale())
        session.dispose()
    }

    @Test fun aClassThatBecomesSealedInTheEditBringsItsInheritorsToo() {
        write("S.kt", "package p\n\ninterface U\nclass D1 : U\n")
        write("S2.kt", "package p\n\nclass D2 : U\n")
        val session = recording()
        full(session)
        write("S.kt", "package p\n\nsealed interface U\nclass D1 : U\n")
        val outcome = session.sliceCheck(2, refs("S.kt"), rules) as SliceOutcome.Checked
        assertEquals(setOf(path("S.kt"), path("S2.kt")), outcome.compiled)
        assertEquals(setOf(path("S2.kt")), outcome.added)
        assertEquals(emptySet(), outcome.result.errorFiles.keys)
        session.dispose()
    }

    @Test fun aSliceAlwaysCompilesTheBinaryStaleFiles() {
        baseline()
        val session = recording()
        full(session)
        write("Lib.kt", libText.replace("fun base(): Int = 1", "fun base(): Long = 1L"))
        slice(session, "Lib.kt")
        assertEquals(setOf(path("Lib.kt")), session.incrementalState.binaryStale())
        // The caller asks for Mid.kt alone: the stale Lib.kt comes along, so Mid.kt sees the new base().
        val outcome = session.sliceCheck(3, refs("Mid.kt"), rules) as SliceOutcome.Checked
        assertEquals(setOf(path("Mid.kt"), path("Lib.kt")), outcome.compiled)
        assertEquals(setOf(path("Lib.kt")), outcome.added)
        assertEquals(setOf(path("Lib.kt"), path("Mid.kt")), session.incrementalState.binaryStale())
        session.dispose()
    }

    // ---- the slice check ---------------------------------------------------------------------------------------

    @Test fun aSliceReturnsTodaysPerFileShapeWithTheRuleErrorRecorderArmed() {
        write("Api.kt", "package p\n\nfun protocolProbe() {}\nfun throwingProbeReport() {}\nfun throwingProbeCrash() {}\n")
        write("ThrowsInCall.kt", "package p\n\nfun a() { throwingProbeReport(); throwingProbeCrash(); protocolProbe() }\n")
        write("Clean.kt", "package p\n\nfun e() { throwingProbeReport(); protocolProbe() }\n")
        ThrowingProbe.reset()
        val session = recording()
        val whole = full(session)
        ThrowingProbe.reset()
        val sliced = slice(session, "ThrowsInCall.kt", "Clean.kt")
        for (f in listOf("ThrowsInCall.kt", "Clean.kt")) assertEquals(whole.verdictOf(path(f)), sliced.verdictOf(path(f)), f)
        assertTrue(sliced.ruleErrors.getValue("ThrowingProbe").containsKey(path("ThrowsInCall.kt")), sliced.ruleErrors.toString())
        assertTrue(sliced.findings.isNotEmpty())
        assertEquals(2, sliced.succeeded)
        session.dispose()
    }

    @Test fun aSliceWithoutASnapshotIsAFallback() {
        baseline()
        val session = plainSession(src)
        full(session)
        assertEquals(SliceFallback.NO_SNAPSHOT, session.sliceFallback())
        assertEquals(SliceFallback.NO_SNAPSHOT, (session.sliceCheck(1, refs("Lib.kt"), rules) as SliceOutcome.Fallback).reason)
    }

    @Test fun aChangedClasspathEntryMakesTheSnapshotUnusable() {
        write("A.kt", "package a\nfun a() = 1\n")
        val extra = tmp.resolve("extra-classes").toFile().apply { mkdirs() }
        val session = AnalysisSession(listOf(src.path), listOf(testStdlib, extra.path), incrementalRecording = true, incrementalPlanning = false)
        session.snapshotRootOverride = snaps
        session.check(1, refs("A.kt"), emptySet())
        assertEquals(null, session.sliceFallback())
        File(extra, "x.txt").writeText("changed")
        assertEquals(SliceFallback.STATE_CHANGED, session.sliceFallback())
        session.dispose()
    }

    @Test fun parkingRestoresTheSnapshotWhenTheSliceCompileThrows() {
        baseline()
        val session = recording()
        full(session)
        val snapshot = assertNotNull(session.incrementalState.snapshot)
        val before = filesUnder(snapshot.dir)
        val libClass = before.first { it.endsWith("LibKt.class") }
        var parkedDuring: Boolean? = null
        IncrementalTestHook.onStage = {
            if (it == IncrementalStage.SLICE_COMPILE) {
                parkedDuring = !File(snapshot.dir, libClass).exists()
                error("slice boom")
            }
        }
        val generation = session.incrementalState.generation
        val lookups = session.incrementalState.lookupsOf(path("Lib.kt"))
        val outcome = session.sliceCheck(2, refs("Lib.kt"), rules) as SliceOutcome.Fallback
        assertEquals(SliceFallback.SLICE_FAILED, outcome.reason)
        assertEquals("slice boom", outcome.cause?.message)
        assertEquals(true, parkedDuring, "the stale output is out of the way during the compile")
        assertEquals(before, filesUnder(snapshot.dir), "every class file is back")
        assertFalse(snapshot.corrupt)
        // The state is untouched and the next slice works.
        assertEquals(generation, session.incrementalState.generation)
        assertEquals(lookups, session.incrementalState.lookupsOf(path("Lib.kt")))
        assertNotNull(session.incrementalState.lastSliceFailure)
        IncrementalTestHook.onStage = null
        assertEquals(emptySet(), slice(session, "Lib.kt").errorFiles.keys)
        assertEquals(before, filesUnder(snapshot.dir))
        session.dispose()
    }

    @Test fun parkedPutsFilesBackWhenTheBlockThrows() {
        val root = tmp.resolve("snap-root").toFile()
        val snapshot = Snapshot(root)
        File(snapshot.dir, "p").mkdirs()
        val a = File(snapshot.dir, "p/AKt.class").apply { writeText("a") }
        File(snapshot.dir, "p/BKt.class").writeText("b")
        snapshot.adopt(mapOf(canon(File(tmp.toFile(), "A.kt").path) to listOf(a.path)))
        try {
            snapshot.parked(listOf(File(tmp.toFile(), "A.kt").path)) {
                assertFalse(a.exists())
                throw IllegalStateException("boom")
            }
            fail("should throw")
        } catch (e: IllegalStateException) {
            assertEquals("boom", e.message)
        }
        assertEquals("a", a.readText())
        assertFalse(snapshot.corrupt)
        snapshot.delete()
        assertFalse(root.exists())
    }

    // ---- merge-commit ---------------------------------------------------------------------------------------------

    @Test fun aSliceMergesIntoTheStateAndKeepsEverythingElse() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        val useLookups = state.lookupsOf(path("Use.kt"))
        val otherLookups = state.lookupsOf(path("Other.kt"))
        val midLookups = state.lookupsOf(path("Mid.kt"))
        val otherHash = state.contentHash(path("Other.kt"))
        val libHash = state.contentHash(path("Lib.kt"))
        val oldLibLookups = state.lookupsOf(path("Lib.kt"))
        val allFiles = state.files()
        val compileKey = state.compileKey

        // Lib.kt now calls something else (a body edit) and gains a comment.
        write("Lib.kt", libText.replace("fun body(): Int { return 1 }", "fun body(): Int { return other().length }"))
        slice(session, "Lib.kt")

        assertEquals(2, state.generation)
        assertEquals(compileKey, state.compileKey)
        assertEquals(allFiles, state.files())
        // Compiled file: replaced.
        assertNotEquals(libHash, state.contentHash(path("Lib.kt")))
        assertTrue(Sym("p", "other") in state.lookupsOf(path("Lib.kt")), state.lookupsOf(path("Lib.kt")).toString())
        assertFalse(Sym("p", "other") in oldLibLookups)
        // Everything else: kept.
        assertEquals(useLookups, state.lookupsOf(path("Use.kt")))
        assertEquals(otherLookups, state.lookupsOf(path("Other.kt")))
        assertEquals(midLookups, state.lookupsOf(path("Mid.kt")))
        assertEquals(otherHash, state.contentHash(path("Other.kt")))
        // Changes: unchanged for the files that were not compiled; a body edit changed no surface.
        assertFalse(state.surfaceChanged(path("Use.kt")))
        assertFalse(state.surfaceChanged(path("Lib.kt")))
        assertEquals(emptySet(), state.dependentsOf(listOf(path("Lib.kt"))))
        session.dispose()
    }

    @Test fun aSliceKeepsThePreviousSurfaceOnTheChangeAndTheDeclarationIndexes() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        assertEquals(path("Lib.kt"), state.fileDeclaring("p.Box"))
        write("Lib.kt", libText.replace("class Box { fun size(): Int = 1 }", "class Box { fun size(): Long = 1L }"))
        slice(session, "Lib.kt")
        val change = assertNotNull(state.changeOf(path("Lib.kt")))
        assertEquals(setOf(Sym("p.Box", "size")), change.symbols)
        assertNotNull(change.previous, "the surface before the slice is kept")
        assertTrue(state.surfaceChanged(path("Lib.kt")))
        assertEquals(setOf(path("Use.kt")), state.dependentsOf(listOf(path("Lib.kt"))))
        assertEquals(path("Lib.kt"), state.fileDeclaring("p.Box"))
        assertEquals(setOf(path("Lib.kt")), state.filesDeclaring(Sym("p.Box", "size")))
        session.dispose()
    }

    @Test fun aFullCompileStillReplacesTheWholeState() {
        baseline()
        val session = recording()
        full(session)
        write("Lib.kt", libText.replace("fun base(): Int = 1", "fun base(): Long = 1L"))
        slice(session, "Lib.kt")
        assertEquals(setOf(path("Lib.kt")), session.incrementalState.binaryStale())
        val oldRoot = assertNotNull(session.incrementalState.snapshot).root
        full(session)
        assertEquals(emptySet(), session.incrementalState.binaryStale())
        assertFalse(oldRoot.exists(), "the replaced snapshot is deleted")
        assertNotEquals(oldRoot, session.incrementalState.snapshot?.root)
        assertEquals(4, session.incrementalState.snapshot?.fileCount())
        assertTrue(session.incrementalState.files().containsAll(kotlinFilesIn(src)))
        session.dispose()
    }

    // ---- binary staleness --------------------------------------------------------------------------------------

    @Test fun aSignatureEditMakesTheFileBinaryStaleAndABodyEditDoesNot() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        assertEquals(emptySet(), state.binaryStale())

        write("Other.kt", "package p\n\nfun other(): String = \"a different body\"\n")
        slice(session, "Other.kt")
        assertEquals(emptySet(), state.binaryStale(), "a body-only edit leaves the binary valid")

        write("Lib.kt", libText.replace("fun base(): Int = 1", "fun base(): Long = 1L"))
        slice(session, "Lib.kt")
        assertEquals(setOf(path("Lib.kt")), state.binaryStale())

        // Mid.kt's inferred type follows base(): compiled together with the binary-stale Lib.kt it becomes stale too.
        slice(session, "Lib.kt", "Mid.kt")
        assertEquals(setOf(path("Lib.kt"), path("Mid.kt")), state.binaryStale())

        // Restoring the signature makes the snapshot's binary valid again.
        write("Lib.kt", libText)
        slice(session, "Lib.kt", "Mid.kt")
        assertEquals(emptySet(), state.binaryStale())
        session.dispose()
    }

    @Test fun filesWithCompilerErrorsAndNewFilesAreBinaryStale() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        write("Other.kt", "package p\n\nfun other(): String = missing()\n")
        val result = slice(session, "Other.kt")
        assertTrue(path("Other.kt") in result.errorFiles)
        assertEquals(setOf(path("Other.kt")), state.binaryStale())

        write("Fresh.kt", "package p\n\nfun fresh() = 1\n")
        slice(session, "Fresh.kt")
        assertEquals(setOf(path("Other.kt"), path("Fresh.kt")), state.binaryStale())

        write("Other.kt", "package p\n\nfun other(): String = \"x\"\n")
        slice(session, "Other.kt")
        assertEquals(setOf(path("Fresh.kt")), state.binaryStale(), "fixing the error with the same surface frees the file")
        session.dispose()
    }

    @Test fun aDeletedFileIsHiddenFromEverySliceUntilTheNextSnapshot() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        File(path("Lib.kt")).delete()
        // Mid.kt used base() from the deleted file: the slice must not find the snapshot's binary.
        val result = slice(session, "Mid.kt", "Lib.kt")
        assertTrue(path("Mid.kt") in result.errorFiles, result.errorFiles.toString())
        assertEquals(setOf(path("Lib.kt")), state.removedSinceSnapshot())
        assertFalse(path("Lib.kt") in state.files())
        assertNull(state.contentHash(path("Lib.kt")))
        assertEquals(emptySet(), state.lookupsOf(path("Lib.kt")))
        // Still hidden in a later slice that does not mention it.
        assertTrue(path("Mid.kt") in slice(session, "Mid.kt").errorFiles)
        session.dispose()
    }

    @Test fun theStaleBound() {
        baseline()
        val session = recording()
        full(session)
        val state = session.incrementalState
        write("Lib.kt", libText.replace("fun base(): Int = 1", "fun base(): Long = 1L"))
        slice(session, "Lib.kt")
        assertEquals(1, state.binaryStale().size)
        assertFalse(session.needsResnapshot(), "one file of four is under the default minimum")
        assertTrue(session.needsResnapshot(maxFraction = 0.1, minFiles = 1))
        assertFalse(session.needsResnapshot(maxFraction = 0.5, minFiles = 1))
        // Resnapshot: a full check builds a fresh snapshot and replaces the state.
        session.check(3, kotlinFilesIn(src).map { FileRef(it) }, rules)
        assertEquals(emptySet(), state.binaryStale())
        assertFalse(session.needsResnapshot(0.0, 1))
        session.dispose()
    }
}
