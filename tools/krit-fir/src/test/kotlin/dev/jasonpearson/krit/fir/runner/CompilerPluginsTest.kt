package dev.jasonpearson.krit.fir.runner

import dev.jasonpearson.krit.fir.cliCompilerPlugins
import dev.jasonpearson.krit.fir.parseModuleRequest
import dev.jasonpearson.krit.fir.parseRequest
import dev.jasonpearson.krit.fir.sessionNeedsRebuild
import dev.jasonpearson.krit.fir.withWarnings
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/**
 * The project's Kotlin compiler plugins (#947): a module that relies on plugin-generated declarations
 * (`Foo.serializer()` from kotlinx.serialization) compiles cleanly only when the plugin is loaded, and the plugin set
 * is part of every compile identity so a plugin change invalidates the incremental state.
 */
class CompilerPluginsTest {
    @TempDir lateinit var tmp: Path

    private val stdlib = File(Unit::class.java.protectionDomain.codeSource.location.toURI()).absolutePath
    private val serializationPlugin = File(requireNotNull(System.getProperty("krit.fir.test.serializationPlugin"))).absolutePath
    private val serializationRuntime = File(requireNotNull(System.getProperty("krit.fir.test.serializationRuntime"))).absolutePath
    private val composePlugin = File(requireNotNull(System.getProperty("krit.fir.test.composePlugin"))).absolutePath
    private val composePluginPlain = File(requireNotNull(System.getProperty("krit.fir.test.composePluginPlain"))).absolutePath
    private val sessions = ArrayList<AnalysisSession>()
    private var counter = 0

    @AfterEach fun cleanUp() = sessions.forEach { it.dispose() }

    private fun sourceDir(vararg files: Pair<String, String>): File =
        tmp.resolve("src-${counter++}").toFile().apply {
            mkdirs()
            for ((name, text) in files) File(this, name).writeText(text)
        }

    private fun session(
        dir: File, plugins: CompilerPlugins = CompilerPlugins.EMPTY, planning: Boolean = false,
    ): AnalysisSession = AnalysisSession(
        listOf(dir.path), listOf(stdlib, serializationRuntime), "", emptyList(),
        incrementalRecording = planning, incrementalPlanning = planning, compilerPlugins = plugins,
    ).also { it.snapshotRootOverride = tmp.resolve("snapshots").toFile(); sessions += it }

    private fun serialization(options: List<String> = emptyList()) = CompilerPlugins.of(listOf(serializationPlugin), options)

    private fun AnalysisSession.checkAll(dir: File) =
        check(1, dir.listFiles()!!.filter { it.extension == "kt" }.sorted().map { FileRef(it.path) }, setOf("ProtocolProbe"))

    @Test fun serializableModuleCompilesCleanlyOnlyWithTheSerializationPlugin() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val without = session(dir).checkAll(dir)
        val errors = without.errorFiles.mapKeys { File(it.key).name }
        assertTrue("Use.kt" in errors, "without the plugin serializer() is unresolved: $errors")
        assertTrue("serializer" in errors.getValue("Use.kt"), errors.toString())

        val with = session(dir, serialization())
        val result = with.checkAll(dir)
        assertEquals(emptyMap(), result.errorFiles, "the plugin generates Foo.serializer()")
        assertEquals(emptyList(), with.compilerPluginWarnings)
        assertTrue(with.effectivePlugins.classpath.contains(serializationPlugin))
    }

    @Test fun theOracleAndTheSharedCheckCompileWithThePlugins() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val s = session(dir, serialization())
        val files = dir.listFiles()!!.filter { it.extension == "kt" }.map { it.path }
        val request = parseRequest("""{"id":3,"command":"check","files":${files.joinToString(",", "[", "]") { "\"$it\"" }},"rules":["ProtocolProbe"]}""")
        val (_, checked) = s.analyzeWithCheck(files, request)
        assertNotNull(checked, "the check shares the oracle's compile")
        assertEquals(emptyMap(), checked.errorFiles)
    }

    @Test fun moduleCompilationsUseTheirModulesPlugins() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val files = dir.listFiles()!!.filter { it.extension == "kt" }.map { it.path }
        val module = ModuleSpec("m", sourceRoots = listOf(dir.path), classpath = listOf(stdlib, serializationRuntime))
        val host = AnalysisSession(emptyList(), emptyList()).also { sessions += it }
        val without = host.analyzeModules(1, listOf(module), files, setOf("ProtocolProbe"))
        assertTrue(without.errorFiles.isNotEmpty(), without.errorFiles.toString())
        val with = host.analyzeModules(2, listOf(module.copy(compilerPluginClasspath = listOf(serializationPlugin))), files,
            setOf("ProtocolProbe"))
        assertEquals(emptyMap(), with.errorFiles, "a plugin change recompiles the module with the plugin")
    }

    @Test fun compileKeyFollowsPluginJarsAndOptions() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE)
        val copy = File(tmp.toFile(), "copy/serialization.jar").apply { parentFile.mkdirs() }
        File(serializationPlugin).copyTo(copy)
        val none = session(dir).compileKeyNow()
        val plugin = session(dir, CompilerPlugins.of(listOf(copy.path), emptyList())).compileKeyNow()
        assertNotEquals(none, plugin, "adding a plugin changes the key")
        assertEquals(plugin, session(dir, CompilerPlugins.of(listOf(copy.path), emptyList())).compileKeyNow(), "stable")
        val option = session(dir, CompilerPlugins.of(listOf(copy.path),
            listOf("plugin:org.jetbrains.kotlinx.serialization:disableIntrinsic=true"))).compileKeyNow()
        assertNotEquals(plugin, option, "a plugin option changes the key")
        // The same path with other contents (a plugin upgrade) changes the key too.
        copy.appendBytes(ByteArray(16))
        copy.setLastModified(copy.lastModified() + 5_000)
        val rebuilt = session(dir, CompilerPlugins.of(listOf(copy.path), emptyList())).compileKeyNow()
        assertNotEquals(plugin, rebuilt, "a rebuilt plugin jar changes the key")
    }

    @Test fun aPluginTheCompilerCannotLoadIsLeftOutWithAWarning() {
        val broken = brokenPlugin()
        val dir = sourceDir("A.kt" to "package p\n\nfun protocolProbe() {}\nfun a() = protocolProbe()\n")
        val s = session(dir, CompilerPlugins.of(listOf(broken.path), emptyList()))
        val result = s.checkAll(dir)
        assertEquals(emptyMap(), result.errorFiles, "the session analyzes as without plugins")
        assertTrue(s.effectivePlugins.isEmpty)
        val warning = s.compilerPluginWarnings.single()
        assertTrue("compiler plugin broken-plugin.jar not loaded" in warning, warning)
        assertTrue("compiler plugin broken-plugin.jar not loaded" in withWarnings("{\"id\":1}", s, ""), "the warning reaches the response")
        assertEquals(session(dir).compileKeyNow(), s.compileKeyNow(), "keyed as the compile it runs: without plugins")
    }

    private fun brokenPlugin(): File = File(tmp.toFile(), "broken-plugin.jar").apply {
        ZipOutputStream(outputStream()).use { zip ->
            zip.putNextEntry(ZipEntry("META-INF/services/org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar"))
            zip.write("com.example.DoesNotExistRegistrar\n".toByteArray())
            zip.closeEntry()
        }
    }

    // Gradle exports the embeddable Compose plugin, which refers to relocated IntelliJ classes the plain compiler
    // krit-fir embeds does not have. It is left out alone: kotlinx.serialization next to it still loads, so
    // Foo.serializer() resolves (#1598).
    @Test fun theEmbeddableComposePluginIsLeftOutAloneAndTheOthersLoad() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val s = session(dir, CompilerPlugins.of(listOf(composePlugin, serializationPlugin), emptyList()))
        assertEquals(emptyMap(), s.checkAll(dir).errorFiles, "kotlinx.serialization is loaded without Compose")
        assertEquals(listOf(serializationPlugin), s.effectivePlugins.classpath)
        val warning = s.compilerPluginWarnings.single()
        assertTrue(warning.startsWith("krit-fir: compiler plugin ${File(composePlugin).name} not loaded, analyzing without it ("), warning)
        assertTrue("serialization" !in warning, "only Compose is named: $warning")
    }

    // An embeddable jar that does not load is retried as the plain twin the Gradle model exported (#1725). The twin
    // here is a copy of the serialization plugin, so Foo.serializer() resolves only when it stands in.
    @Test fun anEmbeddableJarThatFailsItsProbeLoadsAsItsPlainTwin() {
        val (embeddable, twin) = embeddableAndTwin(serializationPlugin)
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val s = session(dir, CompilerPlugins.of(listOf(embeddable.path), emptyList(), listOf(twin.path)))
        assertEquals(emptyMap(), s.checkAll(dir).errorFiles, "the twin is applied")
        assertEquals(listOf(twin.absolutePath), s.effectivePlugins.classpath)
        assertEquals(emptyList(), s.effectivePlugins.plainTwins)
        assertEquals(emptyList(), s.compilerPluginWarnings)
        val direct = session(dir, CompilerPlugins.of(listOf(twin.path), emptyList()))
        assertEquals(direct.compileKeyNow(), s.compileKeyNow(), "keyed as the compile it runs: with the twin")
    }

    // The real case (#1725): the embeddable Compose plugin fails its probe and its real plain twin loads. Compose is
    // then active: a composable called from a plain function is a Compose error, and that file compiles clean without
    // Compose. A correct composable compiles clean with it.
    @Test fun theEmbeddableComposePluginLoadsAsItsRealPlainTwin() {
        val dir = sourceDir("Composable.kt" to COMPOSABLE_ANNOTATION, "Ui.kt" to COMPOSABLE_UI, "Misuse.kt" to COMPOSABLE_MISUSE)
        val s = session(dir, CompilerPlugins.of(listOf(composePlugin, serializationPlugin), emptyList(), listOf(composePluginPlain)))
        val errors = s.checkAll(dir).errorFiles.mapKeys { File(it.key).name }
        assertEquals(setOf("Misuse.kt"), errors.keys, errors.toString())
        assertTrue("must be marked with the @Composable annotation" in errors.getValue("Misuse.kt"), errors.toString())
        assertEquals(listOf(composePluginPlain, serializationPlugin), s.effectivePlugins.classpath)
        assertEquals(emptyList(), s.compilerPluginWarnings)

        val without = session(dir, CompilerPlugins.of(listOf(composePlugin), emptyList()))
        assertEquals(emptyMap(), without.checkAll(dir).errorFiles, "without Compose the misuse is plain Kotlin")
    }

    // A twin of another Kotlin major.minor can register and then break in its checkers, so it is not tried (#1725).
    @Test fun aPlainTwinForAnotherKotlinVersionIsNotTried() {
        val dir = tmp.resolve("skew").toFile().apply { mkdirs() }
        val embeddable = File(composePlugin).copyTo(File(dir, "kotlin-compose-compiler-plugin-embeddable-2.2.0.jar"))
        val twin = File(composePluginPlain).copyTo(File(dir, "kotlin-compose-compiler-plugin-2.2.0.jar"))
        val src = sourceDir("Composable.kt" to COMPOSABLE_ANNOTATION, "Misuse.kt" to COMPOSABLE_MISUSE)
        val s = session(src, CompilerPlugins.of(listOf(embeddable.path), emptyList(), listOf(twin.path)))
        assertEquals(emptyMap(), s.checkAll(src).errorFiles, "Compose is left out")
        assertTrue(s.effectivePlugins.isEmpty)
        val warning = s.compilerPluginWarnings.single()
        assertTrue("its plain twin ${twin.name} was not tried: it is for Kotlin 2.2, and krit-fir embeds Kotlin " in warning, warning)

        assertEquals(null, CompilerPlugins.twinVersionSkew("x-embeddable-2.4.21.jar", "2.4.21"))
        assertEquals(null, CompilerPlugins.twinVersionSkew("x-embeddable-2.4.0-Beta1.jar", "2.4.21"))
        assertEquals("it is for Kotlin 2.3, and krit-fir embeds Kotlin 2.4.21",
            CompilerPlugins.twinVersionSkew("x-embeddable-2.3.20.jar", "2.4.21"))
        assertEquals("its Kotlin version is not in its name", CompilerPlugins.twinVersionSkew("x-embeddable-dev.jar", "2.4.21"))
    }

    @Test fun aPlainTwinThatDoesNotLoadIsLeftOutWithTheEmbeddableJar() {
        val (embeddable, twin) = embeddableAndTwin(brokenPlugin().path)
        val dir = sourceDir("A.kt" to "package p\n\nfun protocolProbe() {}\nfun a() = protocolProbe()\n")
        val s = session(dir, CompilerPlugins.of(listOf(embeddable.path, serializationPlugin), emptyList(), listOf(twin.path)))
        assertEquals(emptyMap(), s.checkAll(dir).errorFiles)
        assertEquals(listOf(serializationPlugin), s.effectivePlugins.classpath)
        val warning = s.compilerPluginWarnings.single()
        assertTrue("compiler plugin ${embeddable.name} not loaded" in warning, warning)
        assertTrue("its plain twin ${twin.name} did not load either" in warning, warning)
    }

    @Test fun plainTwinsArePairedByNameAndCountOnlyWhenPresent() {
        val (embeddable, twin) = embeddableAndTwin(serializationPlugin)
        val unrelated = File(tmp.toFile(), "other-plugin-1.0.jar").apply { writeText("") }
        val plugins = CompilerPlugins.of(listOf(embeddable.path), emptyList(),
            listOf(twin.path, unrelated.path, File(tmp.toFile(), "missing-1.0.jar").path))
        assertEquals(listOf(twin.absolutePath), plugins.plainTwins, "only an existing twin of a listed embeddable jar")
        val without = CompilerPlugins.of(listOf(embeddable.path), emptyList())
        assertEquals("plugins=${embeddable.absolutePath}|options=", without.identity, "no twin: identity as before")
        assertNotEquals(without.identity, plugins.identity)
        assertEquals("kotlin-x-plugin-2.4.21.jar", CompilerPlugins.plainTwinName("kotlin-x-plugin-embeddable-2.4.21.jar"))
        assertEquals(null, CompilerPlugins.plainTwinName("kotlin-x-plugin-2.4.21.jar"))

        val request = parseRequest("""{"id":1,"command":"check","compilerPluginClasspath":["${embeddable.path}"],"compilerPluginClasspathPlain":["${twin.path}"]}""")
        assertEquals(plugins.identity, request.compilerPlugins().identity)
        val cli = cliCompilerPlugins(arrayOf("--compiler-plugin", embeddable.path, "--compiler-plugin-plain", twin.path))
        assertEquals(plugins.identity, cli.identity)
        val modules = parseModuleRequest("""{"id":1,"command":"analyzeModules",
            "modules":[{"id":"m","compilerPluginClasspath":["${embeddable.path}"],"compilerPluginClasspathPlain":["${twin.path}"]}]}""")!!
        assertEquals(listOf(twin.path), modules.modules.single().compilerPluginClasspathPlain)
    }

    /** A broken embeddable jar and, as its plain twin, a copy of [twinSource]. Invented artifact names. */
    private fun embeddableAndTwin(twinSource: String): Pair<File, File> {
        val dir = tmp.resolve("twins-${counter++}").toFile().apply { mkdirs() }
        val embeddable = brokenPlugin().copyTo(File(dir, "kotlin-x-plugin-embeddable-2.4.21.jar"))
        val twin = File(twinSource).copyTo(File(dir, "kotlin-x-plugin-2.4.21.jar"))
        return embeddable to twin
    }

    // A plugin left out takes its options with it only in effect: the kept plugins keep theirs, and an option whose
    // plugin is not loaded does not fail the compile.
    @Test fun theKeptPluginsKeepTheirOptionsWhenAnotherIsLeftOut() {
        val options = listOf("plugin:com.example.broken:key=value", "plugin:org.jetbrains.kotlinx.serialization:disableIntrinsic=true")
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val s = session(dir, CompilerPlugins.of(listOf(brokenPlugin().path, serializationPlugin), options))
        assertEquals(emptyMap(), s.checkAll(dir).errorFiles)
        assertEquals(listOf(serializationPlugin), s.effectivePlugins.classpath)
        assertEquals(options, s.effectivePlugins.options)
        assertTrue(s.compilerPluginWarnings.single().contains("compiler plugin broken-plugin.jar not loaded"), s.compilerPluginWarnings.toString())
    }

    // A plugin split across jars, its registrar jar listed before the jar it links against (Gradle's usual order),
    // in a set another jar keeps from loading: the registrar fails alone, then loads once the helper jar is kept, so
    // only the broken jar is left out (#1598).
    @Test fun aPluginSplitAcrossJarsLoadsWhenItsRegistrarComesFirst() {
        val (registrar, helper) = splitPlugin()
        val broken = brokenPlugin()
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        val s = session(dir, CompilerPlugins.of(listOf(registrar.path, broken.path, helper.path, serializationPlugin), emptyList()))
        assertEquals(emptyMap(), s.checkAll(dir).errorFiles)
        assertEquals(setOf(registrar.path, helper.path, serializationPlugin), s.effectivePlugins.classpath.toSet())
        assertTrue(s.compilerPluginWarnings.single().contains("compiler plugin broken-plugin.jar not loaded"), s.compilerPluginWarnings.toString())
    }

    /** A registrar whose class initializer needs a class from a second jar, compiled with the test JVM's javac. */
    private fun splitPlugin(): Pair<File, File> {
        val root = tmp.resolve("split-plugin").toFile()
        val sources = File(root, "src").apply { mkdirs() }
        val classes = File(root, "classes").apply { mkdirs() }
        val helperSource = File(sources, "Helper.java").apply { writeText("package multi.helper;\npublic class Helper {}\n") }
        val registrarSource = File(sources, "Registrar.java").apply {
            writeText(
                """
                package multi;
                import org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar;
                import org.jetbrains.kotlin.config.CompilerConfiguration;
                public class Registrar extends CompilerPluginRegistrar {
                    private static final Object HELPER = new multi.helper.Helper();
                    @Override public String getPluginId() { return "multi"; }
                    @Override public void registerExtensions(CompilerPluginRegistrar.ExtensionStorage storage, CompilerConfiguration configuration) {}
                    @Override public boolean getSupportsK2() { return true; }
                }
                """.trimIndent(),
            )
        }
        val javac = requireNotNull(javax.tools.ToolProvider.getSystemJavaCompiler()) { "the test JVM has no javac" }
        val exit = javac.run(null, null, null, "-d", classes.path, "-classpath", System.getProperty("java.class.path"),
            helperSource.path, registrarSource.path)
        assertEquals(0, exit, "javac")
        fun jar(name: String, vararg entries: Pair<String, ByteArray>) = File(root, name).apply {
            ZipOutputStream(outputStream()).use { zip ->
                for ((entry, bytes) in entries) {
                    zip.putNextEntry(ZipEntry(entry))
                    zip.write(bytes)
                    zip.closeEntry()
                }
            }
        }
        val registrar = jar("multi-plugin.jar",
            "META-INF/services/org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar" to "multi.Registrar\n".toByteArray(),
            "multi/Registrar.class" to File(classes, "multi/Registrar.class").readBytes())
        val helper = jar("multi-helper.jar", "multi/helper/Helper.class" to File(classes, "multi/helper/Helper.class").readBytes())
        return registrar to helper
    }

    @Test fun pluginSetsAreValidated() {
        val missing = File(tmp.toFile(), "missing.jar").path
        val plugins = CompilerPlugins.of(
            listOf(serializationPlugin, missing, serializationPlugin, " "),
            listOf("plugin:id:key=value", "-Xplugin=x.jar", "plugin:id:key=value", "plugin:id"),
        )
        assertEquals(listOf(serializationPlugin), plugins.classpath)
        assertEquals(listOf("plugin:id:key=value"), plugins.options)
        assertEquals(3, plugins.warnings.size, plugins.warnings.toString())
        assertTrue(plugins.warnings.any { "missing.jar" in it && "not found" in it })
        assertTrue(plugins.warnings.any { "-Xplugin=x.jar" in it })

        val orphan = CompilerPlugins.of(emptyList(), listOf("plugin:id:key=value"))
        assertTrue(orphan.isEmpty)
        assertEquals(emptyList(), orphan.options)
        assertTrue(orphan.warnings.single().contains("no compiler plugin jar"))
        assertEquals("", CompilerPlugins.EMPTY.identity)
    }

    @Test fun requestsAndCommandLinesCarryThePlugins() {
        val request = parseRequest("""{"id":1,"command":"check","compilerPluginClasspath":["$serializationPlugin"],"compilerPluginOptions":["plugin:a:b=c"]}""")
        assertEquals(listOf(serializationPlugin), request.compilerPluginClasspath)
        assertEquals(listOf("plugin:a:b=c"), request.compilerPluginOptions)

        val dir = sourceDir("A.kt" to "package p\n")
        val plain = session(dir)
        assertTrue(sessionNeedsRebuild(request, plain), "a different plugin set rebuilds the session")
        assertFalse(sessionNeedsRebuild(parseRequest("""{"id":1,"command":"check"}"""), plain), "absent keeps the session's")
        val same = session(dir, CompilerPlugins.of(listOf(serializationPlugin), listOf("plugin:a:b=c")))
        assertFalse(sessionNeedsRebuild(request, same))

        val cli = cliCompilerPlugins(arrayOf("--compiler-plugin", serializationPlugin, "--compiler-plugin-option", "plugin:a:b=c"))
        assertEquals(same.compilerPlugins.identity, cli.identity)

        val modules = parseModuleRequest("""{"id":1,"command":"analyzeModules","compilerPluginClasspath":["$serializationPlugin"],
            "modules":[{"id":"m","compilerPluginClasspath":["$serializationPlugin"],"compilerPluginOptions":["plugin:a:b=c"]}]}""")!!
        assertEquals(listOf(serializationPlugin), modules.compilerPluginClasspath)
        assertEquals(listOf(serializationPlugin), modules.modules.single().compilerPluginClasspath)
        assertEquals(listOf("plugin:a:b=c"), modules.modules.single().compilerPluginOptions)
    }

    @Test fun thePlannerSaysWhyAModuleWithCompileErrorsHasNoSnapshot() {
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER)
        // Without the plugin Use.kt has an error: a snapshot leaves it out and the module stays incremental (#971).
        val few = session(dir, planning = true)
        val cold = assertNotNull(few.checkAll(dir).plan)
        assertEquals("cold", cold.reason)
        // The full check says what it left the next one (#1599).
        assertEquals("built without 1 file with compiler errors", cold.snapshot)
        assertEquals("incremental", few.checkAll(dir).plan?.path)

        // Past the bound of files a snapshot leaves out, there is none, and the planner says why.
        val s = session(dir, planning = true)
        s.plannerLimits = s.plannerLimits.copy(staleFraction = 0.0, staleMinFiles = 1)
        val past = assertNotNull(s.checkAll(dir).plan)
        assertEquals("cold", past.reason)
        assertEquals("none: compile errors in 1 file, more than the 0 a snapshot leaves out", past.snapshot)
        val warm = assertNotNull(s.checkAll(dir).plan)
        assertEquals("full", warm.path)
        assertEquals("slice_unavailable", warm.reason)
        assertEquals("COMPILE_ERRORS: compile errors in 1 file, more than the 0 a snapshot leaves out", warm.detail)

        // With the plugin the module is clean: it is snapshotted and the next check is served incrementally.
        val clean = session(dir, serialization(), planning = true)
        val built = assertNotNull(clean.checkAll(dir).plan)
        assertEquals("cold", built.reason)
        assertEquals("built", built.snapshot)
        File(dir, "Use.kt").writeText(USES_SERIALIZER + "\nfun more() = 1\n")
        assertEquals("incremental", clean.checkAll(dir).plan?.path)
    }

    // A partial snapshot runs the plugin's IR phase (#2205), and the next check reads its declarations from it.
    @Test fun aPartialSnapshotWithARealPluginServesTheNextCheckIncrementally() {
        val broken = "package p\n\nfun broken() { missingFunction() }\n"
        val dir = sourceDir("Model.kt" to SERIALIZABLE, "Use.kt" to USES_SERIALIZER, "Broken.kt" to broken)
        val s = session(dir, serialization(), planning = true)
        val cold = assertNotNull(s.checkAll(dir).plan)
        assertEquals("built without 1 file with compiler errors", cold.snapshot)
        File(dir, "Use.kt").writeText(USES_SERIALIZER + "\nfun more() = 1\n")
        val warm = s.checkAll(dir)
        assertEquals("incremental", warm.plan?.path)
        assertEquals(setOf("Broken.kt"), warm.errorFiles.keys.map { File(it).name }.toSet(), warm.errorFiles.toString())
        val reference = session(dir, serialization(), planning = false).checkAll(dir)
        assertEquals(reference.findings, warm.findings)
        assertEquals(reference.errorFiles, warm.errorFiles)
    }

    private companion object {
        const val SERIALIZABLE = "package p\n\nimport kotlinx.serialization.Serializable\n\n@Serializable\ndata class Foo(val x: Int)\n"
        const val USES_SERIALIZER = "package p\n\nimport kotlinx.serialization.KSerializer\n\nfun fooSerializer(): KSerializer<Foo> = Foo.serializer()\n"

        // The Compose runtime's annotation, declared in source so no runtime jar is needed: the plugin matches it by name.
        const val COMPOSABLE_ANNOTATION = "package androidx.compose.runtime\n\n" +
            "@Retention(AnnotationRetention.BINARY)\n" +
            "@Target(AnnotationTarget.FUNCTION, AnnotationTarget.TYPE, AnnotationTarget.TYPE_PARAMETER, AnnotationTarget.PROPERTY_GETTER)\n" +
            "annotation class Composable\n"
        const val COMPOSABLE_UI = "package p\n\nimport androidx.compose.runtime.Composable\n\n" +
            "@Composable fun Greeting(name: String) { Label(name) }\n\n@Composable fun Label(text: String) {}\n"
        const val COMPOSABLE_MISUSE = "package p\n\nimport androidx.compose.runtime.Composable\n\n" +
            "@Composable fun Badge() {}\n\nfun notComposable() { Badge() }\n"
    }
}
