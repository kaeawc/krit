package dev.jasonpearson.krit.fir.plugins

import dev.jasonpearson.krit.api.EffectiveVisibilityKind
import dev.jasonpearson.krit.api.SymbolKind
import dev.jasonpearson.krit.api.SymbolOrigin
import dev.jasonpearson.krit.fir.oracle.FileOffsetTable
import dev.jasonpearson.krit.fir.runner.AnalysisSession
import dev.jasonpearson.krit.fir.runner.TestJars
import org.jetbrains.kotlin.cli.common.arguments.K2JVMCompilerArguments
import org.jetbrains.kotlin.cli.common.messages.MessageCollector
import org.jetbrains.kotlin.cli.jvm.K2JVMCompiler
import org.jetbrains.kotlin.config.Services
import org.jetbrains.kotlin.psi.KtCallExpression
import org.jetbrains.kotlin.psi.KtCallableReferenceExpression
import org.jetbrains.kotlin.psi.KtClass
import org.jetbrains.kotlin.psi.KtConstantExpression
import org.jetbrains.kotlin.psi.KtElement
import org.jetbrains.kotlin.psi.KtFile
import org.jetbrains.kotlin.psi.KtIfExpression
import org.jetbrains.kotlin.psi.KtLambdaExpression
import org.jetbrains.kotlin.psi.KtNameReferenceExpression
import org.jetbrains.kotlin.psi.KtNamedFunction
import org.jetbrains.kotlin.psi.KtParameter
import org.jetbrains.kotlin.psi.KtTreeVisitorVoid
import org.jetbrains.kotlin.psi.KtTryExpression
import org.jetbrains.kotlin.psi.KtTypeAlias
import org.jetbrains.kotlin.psi.KtTypeReference
import org.jetbrains.kotlin.psi.KtWhenExpression
import org.junit.jupiter.api.AfterAll
import org.junit.jupiter.api.BeforeAll
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.TestInstance
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import java.util.jar.JarOutputStream
import java.util.zip.ZipEntry
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * End-to-end coverage for the structured [dev.jasonpearson.krit.api.Resolver] queries (#2143): a real K2 oracle
 * compile with plugin facts on, over a file that uses symbols declared in the same file, in another source root (as
 * another module would be) and in a classpath jar, answered through [FirOracleResolver] on the file's own PSI.
 */
@TestInstance(TestInstance.Lifecycle.PER_CLASS)
class FirOracleResolverFactsTest {

    private lateinit var tmp: Path

    private lateinit var mainPath: String
    private lateinit var mainText: String
    private lateinit var parsed: KtFileParser.ParsedKtFile
    private lateinit var resolver: FirOracleResolver

    @BeforeAll
    fun analyze(@TempDir dir: Path) {
        tmp = dir
        val libJar = compileLibrary(
            """
            package lib

            @Retention(AnnotationRetention.BINARY)
            annotation class DoNotCall(val reason: String, val level: DeprecationLevel = DeprecationLevel.WARNING)

            open class LibBase {
                open fun onCreate() {}
            }

            @DoNotCall("use safe()", level = DeprecationLevel.ERROR)
            fun forbidden(x: Int, y: Int = 0): Int = x + y

            class Banned
            """.trimIndent(),
        )
        val otherDir = tmp.resolve("other").toFile().apply { mkdirs() }
        otherDir.resolve("Other.kt").writeText(
            """
            package other

            @lib.DoNotCall("other module")
            fun otherForbidden() {}

            open class OtherBase : lib.LibBase()
            """.trimIndent(),
        )
        val appDir = tmp.resolve("app").toFile().apply { mkdirs() }
        mainText = """
            package app

            import lib.*
            import other.OtherBase
            import other.otherForbidden

            typealias Alias = Banned

            annotation class Local(val level: DeprecationLevel)

            class Screen : OtherBase() {
                override fun onCreate() {}
            }

            internal class Hidden {
                fun visible() {}
            }

            @Local(DeprecationLevel.ERROR)
            fun localForbidden() {}

            fun use(a: Alias, list: List<Banned>?, flag: Boolean): Int {
                forbidden(y = 2, x = 1)
                otherForbidden()
                localForbidden()
                val lit = 42
                val w = when { flag -> "a" else -> "b" }
                val i = if (flag) 1L else 2L
                val t = try { 1 } catch (e: Exception) { 2 }
                val l = { s: String -> s.length }
                val ref = ::forbidden
                val legacy = java.util.Date(120, 0, 1)
                val code = 'a'.toInt()
                println(listOf(a, w, i, t, l, ref, list, legacy, code))
                return lit
            }
        """.trimIndent() + "\n"
        val main = appDir.resolve("Main.kt").apply { writeText(mainText) }
        mainPath = main.absolutePath
        val session = AnalysisSession(
            sourceDirs = listOf(appDir.absolutePath, otherDir.absolutePath),
            classpath = listOf(TestJars.kotlinStdlib, libJar.absolutePath),
        )
        val payload = try {
            session.analyzePluginFacts(emptyList()).files[mainPath]
        } finally {
            session.dispose()
        }
        assertNotNull(payload, "no payload for $mainPath")
        assertNotNull(payload.pluginFacts, "plugin facts missing")
        parsed = KtFileParser.parse(mainText, pathHint = mainPath)
        resolver = FirOracleResolver(
            payload.expressions, FileOffsetTable(mainText), payload.lambdaSuspendByLineCol, payload.pluginFacts,
        )
    }

    @AfterAll
    fun close() {
        parsed.close()
    }

    @Test
    fun plainOracleCompileRecordsNoPluginFacts() {
        val dir = tmp.resolve("plain").toFile().apply { mkdirs() }
        val file = dir.resolve("Plain.kt").apply { writeText("package plain\nfun f() = 1\n") }
        val session = AnalysisSession(sourceDirs = listOf(dir.absolutePath), classpath = listOf(TestJars.kotlinStdlib))
        try {
            assertNull(session.analyze(emptyList()).files[file.absolutePath]?.pluginFacts)
        } finally {
            session.dispose()
        }
    }

    @Test
    fun typeOfCoversLiteralsWhenIfTryAndLambdas() {
        val ktFile = parsed.ktFile
        assertEquals("kotlin.Int", resolver.typeOf(find<KtConstantExpression>(ktFile) { it.text == "42" })?.fqName)
        assertEquals("kotlin.String", resolver.typeOf(find<KtWhenExpression>(ktFile))?.fqName)
        assertEquals("kotlin.Long", resolver.typeOf(find<KtIfExpression>(ktFile))?.fqName)
        assertEquals("kotlin.Int", resolver.typeOf(find<KtTryExpression>(ktFile))?.fqName)
        val lambda = resolver.typeOf(find<KtLambdaExpression>(ktFile))
        assertEquals("kotlin.Function1", lambda?.fqName)
        assertEquals(listOf("kotlin.String", "kotlin.Int"), lambda?.arguments?.map { it?.fqName })
        // The legacy string query falls back to the same facts.
        assertEquals("kotlin.Int", resolver.expressionType(find<KtConstantExpression>(ktFile) { it.text == "42" }))
    }

    @Test
    fun resolveCallMapsNamedArgumentsAndDefaultsOfALibraryCall() {
        val call = resolver.resolveCall(call("forbidden"))
        assertNotNull(call)
        assertEquals("lib.forbidden", call.target.fqName)
        assertEquals(SymbolKind.FUNCTION, call.target.kind)
        assertEquals(SymbolOrigin.LIBRARY, call.target.origin)
        val annotation = call.target.annotation("lib.DoNotCall")
        assertNotNull(annotation, "annotations: ${call.target.annotations}")
        assertEquals("use safe()", annotation.arguments["reason"])
        assertEquals("kotlin.DeprecationLevel.ERROR", annotation.arguments["level"])
        assertEquals(listOf("y" to "2", "x" to "1"), call.arguments.map { it.parameterName to it.expression?.text })
        assertEquals(listOf(1, 0), call.arguments.map { it.parameterIndex })
        assertEquals("kotlin.Int", call.argumentFor("x")?.parameterType?.fqName)
        assertEquals(emptyList(), call.defaultedParameters)
        assertEquals("kotlin.Int", call.returnType?.fqName)
    }

    @Test
    fun resolveCallReadsDeprecationFromTheJdkAndTheStdlib() {
        val date = resolver.resolveCall(call("Date"))
        assertNotNull(date)
        assertEquals(SymbolKind.CONSTRUCTOR, date.target.kind)
        assertEquals(SymbolOrigin.LIBRARY, date.target.origin)
        assertEquals("java.util.Date", date.target.containingClassFqName)
        // The compiler reads Java's @Deprecated as kotlin.Deprecated.
        assertEquals("Deprecated in Java", date.target.annotation("kotlin.Deprecated")?.arguments?.get("message"))
        val toInt = resolver.resolveCall(call("toInt"))
        assertNotNull(toInt)
        assertEquals(SymbolOrigin.LIBRARY, toInt.target.origin)
        assertNotNull(toInt.target.annotation("kotlin.Deprecated"), "annotations: ${toInt.target.annotations}")
        assertEquals("kotlin.Char", toInt.dispatchReceiverType?.fqName)
    }

    @Test
    fun resolveTypeCoversATypeAliasExpansion() {
        val alias = find<KtTypeAlias>(parsed.ktFile)
        assertEquals("lib.Banned", resolver.resolveType(alias.getTypeReference()!!)?.fqName)
    }

    @Test
    fun resolveReadsAnnotationsFromAnotherSourceRootAndTheSameFile() {
        val other = resolver.resolve(call("otherForbidden"))
        assertNotNull(other)
        assertEquals("other.otherForbidden", other.fqName)
        assertEquals(SymbolOrigin.SOURCE, other.origin)
        assertEquals("other module", other.annotation("lib.DoNotCall")?.arguments?.get("reason"))

        val local = resolver.resolve(call("localForbidden"))
        assertNotNull(local)
        assertEquals("kotlin.DeprecationLevel.ERROR", local.annotation("app.Local")?.arguments?.get("level"))
    }

    @Test
    fun resolveCoversNameAndCallableReferences() {
        val ktFile = parsed.ktFile
        val reference = find<KtCallableReferenceExpression>(ktFile)
        assertEquals("lib.forbidden", resolver.resolve(reference.callableReference)?.fqName)
        val lit = find<KtNameReferenceExpression>(ktFile) { it.text == "lit" && it.parent !is KtCallExpression }
        val local = resolver.resolve(lit)
        assertEquals(SymbolKind.LOCAL_VARIABLE, local?.kind)
        assertEquals("lit", local?.fqName)
        // A name in a type position resolves to the alias it names.
        val aliasName = find<KtNameReferenceExpression>(ktFile) { it.text == "Alias" }
        assertEquals(SymbolKind.TYPE_ALIAS, resolver.resolve(aliasName)?.kind)
        assertEquals("app.Alias", resolver.resolve(aliasName)?.fqName)
    }

    @Test
    fun resolveTypeExpandsAliasesAndNestedArguments() {
        val ktFile = parsed.ktFile
        val parameters = find<KtNamedFunction>(ktFile) { it.name == "use" }.valueParameters
        val alias = resolver.resolveType(parameters[0].typeReference!!)
        assertEquals("lib.Banned", alias?.fqName)
        assertEquals("app.Alias", alias?.typeAliasFqName)
        val list = resolver.resolveType(parameters[1].typeReference!!)
        assertEquals("kotlin.collections.List", list?.fqName)
        assertTrue(list?.nullable == true)
        assertEquals("lib.Banned", list.arguments.single()?.fqName)
        val nested = find<KtTypeReference>(ktFile) { it.text == "Banned" && it.parent !is KtParameter }
        assertEquals("lib.Banned", resolver.resolveType(nested)?.fqName)
    }

    @Test
    fun supertypesAndSubtypeChecksReachLibraryClasses() {
        val screen = find<KtClass>(parsed.ktFile) { it.name == "Screen" }
        val supertypes = resolver.supertypes(screen)
        assertTrue("other.OtherBase" in supertypes, "supertypes: $supertypes")
        assertTrue("lib.LibBase" in supertypes, "supertypes: $supertypes")
        val type = dev.jasonpearson.krit.api.ResolvedType(fqName = "app.Screen")
        assertTrue(resolver.isSubtypeOf(type, "lib.LibBase"))
        assertFalse(resolver.isSubtypeOf(type, "lib.Banned"))
    }

    @Test
    fun overriddenSymbolsAndEffectiveVisibility() {
        val ktFile = parsed.ktFile
        val onCreate = find<KtNamedFunction>(ktFile) { it.name == "onCreate" }
        val overridden = resolver.overriddenSymbols(onCreate)
        assertEquals(listOf("lib.LibBase.onCreate"), overridden.map { it.fqName })
        assertEquals(SymbolOrigin.LIBRARY, overridden.single().origin)
        assertEquals("lib.LibBase", overridden.single().containingClassFqName)
        val visible = find<KtNamedFunction>(ktFile) { it.name == "visible" }
        assertEquals(EffectiveVisibilityKind.INTERNAL, resolver.effectiveVisibility(visible))
        assertEquals(EffectiveVisibilityKind.PUBLIC, resolver.effectiveVisibility(onCreate))
    }

    private fun call(name: String): KtCallExpression =
        find<KtCallExpression>(parsed.ktFile) { it.calleeExpression?.text == name }

    private inline fun <reified T : KtElement> find(file: KtFile, crossinline predicate: (T) -> Boolean = { true }): T {
        var found: T? = null
        file.accept(object : KtTreeVisitorVoid() {
            override fun visitKtElement(element: KtElement) {
                if (found == null && element is T && predicate(element)) found = element
                super.visitKtElement(element)
            }
        })
        return found ?: error("no ${T::class.simpleName} matched in:\n$mainText")
    }

    private fun compileLibrary(source: String): File {
        val srcDir = tmp.resolve("lib-src").toFile().apply { mkdirs() }
        val outDir = tmp.resolve("lib-out").toFile().apply { mkdirs() }
        val sourceFile = srcDir.resolve("Lib.kt").apply { writeText(source) }
        val args = K2JVMCompilerArguments().apply {
            freeArgs = listOf(sourceFile.absolutePath)
            destination = outDir.absolutePath
            classpath = TestJars.kotlinStdlib
            noStdlib = true
            noReflect = true
        }
        val exit = K2JVMCompiler().exec(MessageCollector.NONE, Services.EMPTY, args)
        check(exit.code == 0) { "library compilation failed: $exit" }
        val jar = tmp.resolve("lib.jar").toFile()
        JarOutputStream(jar.outputStream()).use { out ->
            outDir.walkTopDown().filter { it.isFile }.forEach { file ->
                out.putNextEntry(ZipEntry(file.relativeTo(outDir).invariantSeparatorsPath))
                out.write(file.readBytes())
                out.closeEntry()
            }
        }
        return jar
    }
}
