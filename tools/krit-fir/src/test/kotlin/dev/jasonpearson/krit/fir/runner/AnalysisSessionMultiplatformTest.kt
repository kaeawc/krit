package dev.jasonpearson.krit.fir.runner

import org.jetbrains.kotlin.cli.common.arguments.K2JVMCompilerArguments
import org.junit.jupiter.api.Assumptions.assumeTrue
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * Kotlin Multiplatform JVM compilations: the source roots Go hands over
 * (non-JVM target sets already removed) must compile the way kotlinc
 * compiles a common + jvm project, not as one flat module in which every
 * `expect` collides with its `actual`.
 *
 * Expected diagnostics were measured with K2JVMCompiler directly
 * (`-Xmulti-platform -Xexpect-actual-classes -Xcommon-sources=...`).
 */
class AnalysisSessionMultiplatformTest {

    @TempDir
    lateinit var tmp: Path

    private lateinit var stdlibClasspath: List<String>

    @BeforeEach
    fun resolveStdlib() {
        val stdlib = findKotlinStdlib()
        assumeTrue(stdlib != null, "kotlin-stdlib jar not found; set KOTLIN_STDLIB_JAR or populate the Gradle cache")
        stdlibClasspath = listOfNotNull(stdlib)
    }

    // The KMP divergence reproduction. A flat compile loses lines 30 and 31
    // (the call through `expect fun platformLabel()` is ambiguous); kotlinc's
    // common + jvm compile reports all five.
    @Test
    fun commonAndJvmActualRetainExpectDependentWarnings() {
        val common = write("src/commonMain/kotlin/repro/Common.kt", COMMON_KT)
        write("src/jvmMain/kotlin/repro/Platform.kt", JVM_PLATFORM_KT)

        val result = session("commonMain", "jvmMain").analyze(emptyList())

        assertEquals(
            listOf(
                12 to "UNNECESSARY_SAFE_CALL",
                18 to "USELESS_ELVIS",
                25 to "UNNECESSARY_SAFE_CALL",
                30 to "UNNECESSARY_SAFE_CALL",
                31 to "USELESS_ELVIS",
            ),
            diagnostics(result.files[common]?.diagnostics),
        )
    }

    // An intermediate source set that declares an `expect` whose `actual` is
    // in jvmMain must be common: compiled as platform, kotlinc reports
    // "expect and corresponding actual are declared in the same module" and
    // every call through it is ambiguous.
    @Test
    fun intermediateSetDeclaringExpectIsCompiledAsCommon() {
        write("src/commonMain/kotlin/r/Common.kt", "package r\n\nfun commonValue(): Int = 1\n")
        val concurrent = write(
            "src/concurrentMain/kotlin/r/Concurrent.kt",
            """
            package r

            expect fun lockLabel(): String

            fun concurrentSafe(): Int = lockLabel()?.length ?: 0
            fun concurrentElvis(): String = lockLabel() ?: "none"
            """.trimIndent() + "\n",
        )
        val jvm = write(
            "src/jvmMain/kotlin/r/Jvm.kt",
            """
            package r

            import java.io.File

            actual fun lockLabel(): String = File(".").name

            fun jvmSafe(): Int = lockLabel()?.length ?: 0
            """.trimIndent() + "\n",
        )

        val result = session("commonMain", "concurrentMain", "jvmMain").analyze(emptyList())

        assertEquals(
            listOf(5 to "UNNECESSARY_SAFE_CALL", 6 to "USELESS_ELVIS"),
            diagnostics(result.files[concurrent]?.diagnostics),
        )
        assertEquals(listOf(7 to "UNNECESSARY_SAFE_CALL"), diagnostics(result.files[jvm]?.diagnostics))
    }

    // An intermediate source set that holds an `actual` must stay platform:
    // compiled as common, kotlinc puts the `actual` beside commonMain's
    // `expect` and breaks every caller, including commonMain's own.
    @Test
    fun intermediateSetDeclaringActualIsCompiledAsPlatform() {
        val common = write(
            "src/commonMain/kotlin/r/Common.kt",
            "package r\n\nexpect fun label(): String\n\nfun commonSafe(): Int = label()?.length ?: 0\n",
        )
        val shared = write(
            "src/jvmAndroidMain/kotlin/r/JvmAndroid.kt",
            """
            package r

            import java.io.File

            actual fun label(): String = File(".").name

            fun sharedSafe(): Int = label()?.length ?: 0
            """.trimIndent() + "\n",
        )
        val jvm = write("src/jvmMain/kotlin/r/Jvm.kt", "package r\n\nfun jvmSafe(): Int = label()?.length ?: 0\n")

        val result = session("commonMain", "jvmAndroidMain", "jvmMain").analyze(emptyList())

        assertEquals(listOf(5 to "UNNECESSARY_SAFE_CALL"), diagnostics(result.files[common]?.diagnostics))
        assertEquals(listOf(7 to "UNNECESSARY_SAFE_CALL"), diagnostics(result.files[shared]?.diagnostics))
        assertEquals(listOf(3 to "UNNECESSARY_SAFE_CALL"), diagnostics(result.files[jvm]?.diagnostics))
    }

    @Test
    fun commonSourcesFollowTheMeasuredClassification() {
        val common = write("src/commonMain/kotlin/r/Common.kt", "package r\nexpect fun a(): String\n")
        val commonTest = write("src/commonTest/kotlin/r/CommonTest.kt", "package r\nfun t() = expect(a())\nfun expect(s: String) = s\n")
        val expectOnly = write("src/concurrentMain/kotlin/r/C.kt", "package r\n@Suppress(\"x\") public expect class Lock()\n")
        val actualOnly = write("src/jvmAndroidMain/kotlin/r/J.kt", "package r\nactual fun a(): String = \"\"\n")
        val mixed1 = write("src/jvmCommonMain/kotlin/r/M1.kt", "package r\nexpect fun b(): String\n")
        val mixed2 = write("src/jvmCommonMain/kotlin/r/M2.kt", "package r\nactual class Lock actual constructor()\n")
        val jvm = write("src/jvmMain/kotlin/r/Jvm.kt", "package r\nactual fun b(): String = \"\"\n")
        // Words inside comments and strings are not modifiers.
        val commentOnly = write(
            "src/desktopMain/kotlin/r/D.kt",
            "package r\n// expect fun x()\n/* outer /* expect class Y */ still comment */\nval s = \"expect fun z()\"\nval r = \"\"\"\nexpect val q\n\"\"\"\n",
        )
        // A modifier split from its declaration keyword by a line break still
        // counts, and `actual` used as an identifier does not demote the set.
        val lineBreak = write(
            "src/serverMain/kotlin/r/S.kt",
            "package r\n@Suppress(\"x\")\ninternal expect\nfun s(): String\nfun check(actual: String) = actual\nval after = 1\n",
        )
        // An identifier at the end of a line is not a modifier of the next line.
        val identifierOnly = write(
            "src/jvmSharedMain/kotlin/r/I.kt",
            "package r\nfun e(expect: String) = expect\nfun g() = 1\n",
        )
        val main = write("src/main/kotlin/r/Main.kt", "package r\nexpect fun m(): String\n")
        val flat = write("other/kotlin/r/Flat.kt", "package r\nexpect fun f(): String\n")
        val all = listOf(
            common, commonTest, expectOnly, actualOnly, mixed1, mixed2, jvm, commentOnly, lineBreak, identifierOnly,
            main, flat,
        )

        val dirs = listOf(
            "src/commonMain", "src/commonTest", "src/concurrentMain", "src/jvmAndroidMain",
            "src/jvmCommonMain", "src/jvmMain", "src/desktopMain", "src/serverMain", "src/jvmSharedMain",
            "src/main", "other",
        ).map { tmp.resolve("$it/kotlin").toFile().path }

        assertEquals(listOf(common, commonTest, expectOnly, lineBreak), MultiplatformSources.commonSources(dirs, all))
    }

    // Plain JVM/Android projects have no commonMain/commonTest root: the
    // compiler arguments stay exactly as before the multiplatform support.
    @Test
    fun plainProjectKeepsFlatCompilerArguments() {
        val main = write("src/main/kotlin/p/Main.kt", "package p\n// expect fun looksLikeKmp()\nfun plain(): String { val s: String = \"ok\"; return s ?: \"x\" }\n")
        val concurrent = write("src/concurrentMain/kotlin/p/C.kt", "package p\nexpect fun c(): String\n")
        val dirs = listOf(main, concurrent).map { File(it).parentFile.parentFile.path }

        val args = K2JVMCompilerArguments()
        MultiplatformSources.configure(args, dirs, listOf(main, concurrent))
        val untouched = K2JVMCompilerArguments()
        assertFalse(args.multiPlatform)
        assertFalse(args.expectActualClasses)
        assertEquals(untouched.commonSources?.toList(), args.commonSources?.toList())
        assertEquals(untouched.multiPlatform, args.multiPlatform)
        assertEquals(untouched.expectActualClasses, args.expectActualClasses)

        val plainOnly = AnalysisSession(listOf(File(main).parentFile.parentFile.path), stdlibClasspath)
        assertEquals(
            listOf(3 to "USELESS_ELVIS"),
            diagnostics(plainOnly.analyze(emptyList()).files[main]?.diagnostics),
        )
    }

    @Test
    fun commonSourcesUseTheFreeArgumentSpelling() {
        val common = write("src/commonMain/kotlin/r/Common.kt", "package r\n")
        val jvm = write("src/jvmMain/kotlin/r/Jvm.kt", "package r\n")
        val viaDotDot = tmp.toFile().path + "/src/jvmMain/../commonMain/kotlin/r/Common.kt"
        val dirs = listOf("src/commonMain/kotlin", "src/jvmMain/kotlin").map { tmp.resolve(it).toFile().path }

        assertEquals(listOf(viaDotDot), MultiplatformSources.commonSources(dirs, listOf(viaDotDot, jvm)))
        assertEquals(listOf(common), MultiplatformSources.commonSources(dirs, listOf(common, jvm)))
    }

    // #1752: SQLDelight (and KSP for commonMain) generate code for commonMain under the build
    // directory. That root must be common, or commonMain's callers cannot see it.
    @Test
    fun generatedRootOfCommonMainIsCommon() {
        val common = write(
            "src/commonMain/kotlin/r/Store.kt",
            "package r\n\nimport r.db.Database\n\nexpect fun label(): String\n\n" +
                "fun stored(): Int = Database().size + label().length\n",
        )
        val generated = write("build/generated/sqldelight/code/Db/commonMain/r/db/Database.kt",
            "package r.db\n\nclass Database { val size: Int = 1 }\n")
        val kspMetadata = write("build/generated/ksp/metadata/commonMain/kotlin/r/K.kt", "package r\n")
        val kspJvm = write("build/generated/ksp/jvm/jvmMain/kotlin/r/KJ.kt", "package r\n")
        val jvm = write("src/jvmMain/kotlin/r/Jvm.kt", "package r\n\nactual fun label(): String = \"jvm\"\n")
        val dirs = listOf(
            "src/commonMain/kotlin", "src/jvmMain/kotlin", "build/generated/sqldelight/code/Db/commonMain",
            "build/generated/ksp/metadata/commonMain/kotlin", "build/generated/ksp/jvm/jvmMain/kotlin",
        ).map { tmp.resolve(it).toFile().path }

        assertEquals(listOf(common, generated, kspMetadata),
            MultiplatformSources.commonSources(dirs, listOf(common, generated, kspMetadata, kspJvm, jvm)))
        val result = AnalysisSession(dirs, stdlibClasspath).check(1, listOf(FileRef(common), FileRef(jvm)), emptySet())
        assertTrue(result.errorFiles.isEmpty(), result.errorFiles.toString())
    }

    @Test
    fun sourceSetNameReadsTheGradleLayout() {
        assertEquals("commonMain", MultiplatformSources.sourceSetName("/p/src/commonMain/kotlin"))
        assertEquals("main", MultiplatformSources.sourceSetName("/p/src/main/java"))
        assertNull(MultiplatformSources.sourceSetName("/p/commonMain/kotlin"))
        assertTrue(generatedCommon("/p/build/generated/sqldelight/code/Db/commonMain"))
        assertFalse(generatedCommon("/p/build/generated/ksp/jvm/jvmMain/kotlin"))
        assertFalse(generatedCommon("/p/commonMain/kotlin"))
        // The checkout's own path does not count: only what is below the root's last `generated` directory.
        assertFalse(generatedCommon("/work/commonMain/p/build/generated/ksp/jvm/jvmMain/kotlin"))
        assertTrue(generatedCommon("/work/generated/p/build/generated/ksp/metadata/commonMain/kotlin"))
        assertTrue(MultiplatformSources.stripCommentsAndStrings("a // expect fun b\nc").startsWith("a \nc"))
    }

    // #1998: a moved build directory (`out/`, or the root build directory's `<module>/`) holds the same
    // generated common roots; only the generator's own `generated` directory marks them.
    @Test
    fun generatedCommonRootsUnderAMovedBuildDirectoryAreCommon() {
        for (generated in listOf(null, true)) {
            val known = { root: String -> if (generated == null) null else listOf(root) }
            for (root in listOf("/p/out/generated/ksp/metadata/commonMain/kotlin",
                "/repo/build/shared/generated/sqldelight/code/Db/commonMain")) {
                assertTrue(generatedCommon(root, known(root)), "$root, generated=$generated")
            }
            val jvm = "/p/out/generated/ksp/jvm/jvmMain/kotlin"
            assertFalse(generatedCommon(jvm, known(jvm)))
        }
    }

    // #1998 review: a root's verdict does not depend on the request's other roots. An out-of-tree root (a
    // `--generated-srcjars` extraction, a build directory outside the project) or an empty one changed the
    // directory the roots share, and with it the verdict, without changing the FIR check cache key.
    @Test
    fun aGeneratedCommonVerdictDoesNotDependOnTheOtherRoots() {
        val generated = "/repo/shared/out/generated/ksp/metadata/commonMain/kotlin"
        val outOfTree = "/home/u/.krit/srcjars/abc/generated/ksp/metadata/commonMain/kotlin"
        val requests = listOf(
            listOf("/repo/shared/src/commonMain/kotlin", generated),
            listOf("/repo/shared/src/commonMain/kotlin", generated, outOfTree),
            listOf("/repo/shared/src/commonMain/kotlin", generated, "/"),
            listOf("/repo/shared/src/commonMain/kotlin", generated, ""),
        )
        for (dirs in requests) {
            for (known in listOf(null, listOf(generated, outOfTree))) {
                val roots = MultiplatformSources.generatedCommonRoots(dirs, known)
                assertTrue(generated in roots, "$dirs, known=$known")
                // Unknown, a root outside the project has no directory to be judged below (#2063 review).
                assertEquals(known != null && outOfTree in dirs, outOfTree in roots, "$dirs, known=$known")
            }
        }
        // A hand-written root with no `generated` directory of its own, in a checkout under directories named
        // `generated` and `commonMain`: an out-of-tree root shrank the shared directory to `/`, which put the
        // checkout's directories in play and flipped its verdict.
        val checkout = "/ci/generated/commonMain/repo"
        val custom = "$checkout/shared/custom/kotlin"
        val inTree = listOf("$checkout/shared/src/commonMain/kotlin", custom)
        for (known in listOf(null, listOf(outOfTree))) {
            val alone = custom in MultiplatformSources.generatedCommonRoots(inTree, known)
            assertEquals(alone, custom in MultiplatformSources.generatedCommonRoots(inTree + outOfTree, known), "known=$known")
            assertEquals(alone, custom in MultiplatformSources.generatedCommonRoots(inTree + "/", known), "known=$known")
        }
        assertFalse(custom in MultiplatformSources.generatedCommonRoots(inTree + outOfTree, listOf(outOfTree)))
    }

    // #1987, #1998: a hand-written root under a checkout directory named `generated` is never promoted, wherever the
    // checkout is; a generated root is, wherever the checkout is. Known (the Gradle model's generated roots) or not
    // (#2063 review: the type oracle, no Gradle model), since the FIR check cache key ignores the checkout's location.
    @Test
    fun aGeneratedCommonVerdictDoesNotDependOnTheCheckoutLocation() {
        val srcjar = "/home/u/.krit/srcjars/abc/kotlin"
        for (checkout in listOf("/ci", "/ci/build/generated/x/commonMain", "/home/u/generated/commonMain")) {
            val custom = "$checkout/p/custom/kotlin"
            val generated = "$checkout/p/build/generated/ksp/metadata/commonMain/kotlin"
            // The srcjar root lies outside the checkout, so nothing the roots share hides the checkout's directories.
            for (known in listOf(null, listOf(generated, srcjar))) {
                val roots = MultiplatformSources.generatedCommonRoots(
                    listOf("$checkout/p/src/commonMain/kotlin", custom, generated, srcjar), known)
                assertEquals(setOf(generated), roots, "$checkout, known=$known")
            }
        }
    }

    // #2063 review: unknown generated roots, a root is judged below the nearest directory known to be in the
    // project: its module, the modules' shared directory, or that directory's parent (a root build directory).
    @Test
    fun unknownGeneratedRootsAreJudgedBelowTheProject() {
        fun promoted(vararg dirs: String) = MultiplatformSources.generatedCommonRoots(dirs.toList(), null)
        val module = "/ci/generated/commonMain/repo/shared"
        // The root build directory's `<module>/`, beside the only module the request names.
        val rootBuild = "/ci/generated/commonMain/repo/build/shared/generated/sqldelight/code/Db/commonMain"
        assertEquals(setOf(rootBuild), promoted("$module/src/commonMain/kotlin", rootBuild))
        // Above the checkout's parent, only the checkout's own directories could promote it.
        val above = "/ci/generated/commonMain/other/kotlin"
        assertEquals(emptySet(), promoted("$module/src/commonMain/kotlin", above, "$module/custom/kotlin"))
        // Each module of a whole-repo request is judged below itself.
        val a = "/ci/generated/commonMain/repo/a"
        assertEquals(setOf("$a/build/generated/ksp/metadata/commonMain/kotlin"), promoted(
            "$a/src/commonMain/kotlin", "$a/build/generated/ksp/metadata/commonMain/kotlin", "$a/custom/kotlin",
            "/ci/generated/commonMain/repo/b/src/main/kotlin", "/ci/generated/commonMain/repo/b/custom/kotlin"))
        // No `src/<sourceSet>/` root: nothing is known to be in the project.
        assertEquals(emptySet(), promoted("/ci/build/generated/ksp/metadata/commonMain/kotlin"))
    }

    // #2063 review, end to end: in a checkout under directories named `generated` and `commonMain`, a hand-written
    // root stays platform whether the generated roots are unknown or known; a model that lists none promotes none.
    @Test
    fun commonSourcesIgnoreTheCheckoutLocationInEveryMode() {
        val repo = "ci/generated/commonMain/repo"
        val common = write("$repo/src/commonMain/kotlin/r/Store.kt", "package r\n\nfun stored(): Int = 1\n")
        val custom = write("$repo/custom/kotlin/r/Custom.kt", "package r\n\nfun custom(): Int = 2\n")
        val generated = write("$repo/out/generated/ksp/metadata/commonMain/kotlin/r/K.kt", "package r\n")
        val jvm = write("$repo/src/jvmMain/kotlin/r/Jvm.kt", "package r\n")
        val generatedRoot = tmp.resolve("$repo/out/generated/ksp/metadata/commonMain/kotlin").toFile().path
        val dirs = listOf("src/commonMain/kotlin", "src/jvmMain/kotlin", "custom/kotlin")
            .map { tmp.resolve("$repo/$it").toFile().path } + generatedRoot
        val files = listOf(common, custom, generated, jvm)
        for (known in listOf(null, listOf(generatedRoot))) {
            assertEquals(listOf(common, generated), MultiplatformSources.commonSources(dirs, files, known),
                "known=$known")
        }
        assertEquals(listOf(common), MultiplatformSources.commonSources(dirs, files, emptyList()))
    }

    // #2063 review: the compile key names the generated roots compiled as common, so state built under one
    // classification is not reused under another; a rider check shares the oracle's compile only when its
    // generated roots classify the sources as the session does, since Go files its verdicts under them.
    @Test
    fun generatedRootsKeyTheCompileAndGateTheSharedCheck() {
        val common = write("src/commonMain/kotlin/r/Store.kt", "package r\n\nfun stored(): Int = 1\n")
        val generated = write("build/generated/ksp/metadata/commonMain/kotlin/r/K.kt",
            "package r\n\nfun k(): Int = 3\n")
        val generatedRoot = tmp.resolve("build/generated/ksp/metadata/commonMain/kotlin").toFile().path
        val dirs = listOf("src/commonMain/kotlin").map { tmp.resolve(it).toFile().path } + generatedRoot
        fun session(known: List<String>?) = AnalysisSession(dirs, stdlibClasspath, generatedSourceDirs = known)
        val unknown = session(null)
        val listed = session(listOf(generatedRoot))
        val none = session(emptyList())
        try {
            assertEquals(unknown.compileKeyNow(), listed.compileKeyNow(), "both compile the generated root as common")
            assertTrue(unknown.compileKeyNow() != none.compileKeyNow(),
                "a model listing no generated root compiles it as platform")
            // Adopted in place (withActiveSession), the set gives the key it would have given from the start.
            unknown.generatedSourceDirs = emptyList()
            assertEquals(none.compileKeyNow(), unknown.compileKeyNow())
            unknown.generatedSourceDirs = null

            val files = listOf(common, generated)
            fun rider(known: List<String>?) = dev.jasonpearson.krit.fir.CheckRequest(
                id = 7, command = "check", files = files.map { FileRef(it) }, rules = listOf("ProtocolProbe"),
                generatedSourceDirs = known)
            assertTrue(unknown.analyzeWithCheck(files, rider(listOf(generatedRoot))).second != null,
                "the same classification shares the compile")
            assertNull(unknown.analyzeWithCheck(files, rider(emptyList())).second,
                "a rider whose generated roots classify differently compiles on its own")
            assertNull(none.analyzeWithCheck(files, rider(null)).second)
        } finally {
            listOf(unknown, listed, none).forEach { it.dispose() }
        }
    }

    // #1998 review: a whole-repo request holds several modules' roots; each module's generated common root
    // counts, whatever its build directory.
    @Test
    fun aMultiModuleRequestKeepsEachModulesGeneratedCommonRoots() {
        val a = "/repo/a/build/generated/ksp/metadata/commonMain/kotlin"
        val b = "/repo/b/out/generated/sqldelight/code/Db/commonMain"
        val bJvm = "/repo/b/out/generated/ksp/jvm/jvmMain/kotlin"
        val dirs = listOf("/repo/a/src/commonMain/kotlin", "/repo/a/src/jvmMain/kotlin", a,
            "/repo/b/src/commonMain/kotlin", b, bJvm)
        for (known in listOf(null, listOf(a, b, bJvm))) {
            assertEquals(setOf(a, b), MultiplatformSources.generatedCommonRoots(dirs, known), "known=$known")
        }
    }

    // #1998 review: end to end, a generated common root under `out/` puts its files in the common sources.
    @Test
    fun commonSourcesIncludeAGeneratedCommonRootUnderOut() {
        val common = write("src/commonMain/kotlin/r/Store.kt", "package r\n\nfun stored(): Int = 1\n")
        val generated = write("out/generated/ksp/metadata/commonMain/kotlin/r/K.kt", "package r\n")
        val kspJvm = write("out/generated/ksp/jvm/jvmMain/kotlin/r/KJ.kt", "package r\n")
        val jvm = write("src/jvmMain/kotlin/r/Jvm.kt", "package r\n")
        val roots = listOf("out/generated/ksp/metadata/commonMain/kotlin", "out/generated/ksp/jvm/jvmMain/kotlin")
            .map { tmp.resolve(it).toFile().path }
        val dirs = listOf("src/commonMain/kotlin", "src/jvmMain/kotlin").map { tmp.resolve(it).toFile().path } + roots
        for (known in listOf(null, roots)) {
            assertEquals(listOf(common, generated),
                MultiplatformSources.commonSources(dirs, listOf(common, generated, kspJvm, jvm), known), "known=$known")
        }
    }

    /** [root]'s verdict in a request whose other root is a commonMain root, with [known] generated roots. */
    private fun generatedCommon(root: String, known: List<String>? = null): Boolean =
        MultiplatformSources.generatedCommonRoots(listOf("/p/src/commonMain/kotlin", root), known).contains(root)

    private fun session(vararg sourceSets: String) =
        AnalysisSession(sourceSets.map { tmp.resolve("src/$it/kotlin").toFile().path }, stdlibClasspath)

    private fun diagnostics(list: List<dev.jasonpearson.krit.fir.oracle.DiagnosticPayload>?) =
        list.orEmpty().map { it.line to it.factoryName }.sortedBy { it.first }

    private fun write(relative: String, text: String): String {
        val file = tmp.resolve(relative).toFile()
        file.parentFile.mkdirs()
        file.writeText(text)
        // The session reports each walked file as its source root, as passed,
        // plus the relative path; tmp is already absolute.
        return file.path
    }

    private fun findKotlinStdlib(): String? {
        System.getenv("KOTLIN_STDLIB_JAR")?.let { override ->
            if (File(override).isFile) return override
        }
        val home = System.getProperty("user.home") ?: return null
        val cacheRoot = File(home, ".gradle/caches/modules-2/files-2.1/org.jetbrains.kotlin/kotlin-stdlib")
        if (!cacheRoot.isDirectory) return null
        return cacheRoot.walkTopDown()
            .filter { it.isFile && it.name.startsWith("kotlin-stdlib-") && it.name.endsWith(".jar") }
            .filter { !it.name.contains("sources") && !it.name.contains("javadoc") }
            .toList()
            .maxByOrNull { it.name }
            ?.absolutePath
    }

    private companion object {
        val COMMON_KT = """
            package repro

            expect fun platformLabel(): String

            expect class PlatformBox {
                fun text(): String
            }

            // Expected UNNECESSARY_SAFE_CALL: the receiver is declared non-null.
            fun commonSafeCall(): Int {
                val value: String = "ready"
                return value?.length ?: 0
            }

            // Expected USELESS_ELVIS: the left operand is declared non-null.
            fun commonElvis(): String {
                val value: String = "ready"
                return value ?: "fallback"
            }

            // Resolution of trim() depends on kotlin-stdlib being on the oracle classpath.
            // Expected UNNECESSARY_SAFE_CALL with stdlib present.
            fun commonStdlibCase(): Int {
                val trimmed = " ready ".trim()
                return trimmed?.length ?: 0
            }

            // These depend on resolution of the expect declaration. A correctly scoped
            // common+jvm compilation should report UNNECESSARY_SAFE_CALL and USELESS_ELVIS.
            fun expectResultSafeCall(): Int = platformLabel()?.length ?: 0
            fun expectResultElvis(): String = platformLabel() ?: "fallback"
        """.trimIndent() + "\n"

        val JVM_PLATFORM_KT = """
            package repro

            import java.io.File

            actual fun platformLabel(): String = File(".").absolutePath

            actual class PlatformBox {
                actual fun text(): String = File(".").name
            }
        """.trimIndent() + "\n"
    }
}
