package dev.jasonpearson.krit.fir.runner

import org.jetbrains.kotlin.cli.common.arguments.K2JVMCompilerArguments
import java.io.File

/**
 * Splits a Kotlin Multiplatform project's JVM-side sources into K2's two
 * compilation levels: common sources and platform sources.
 *
 * The Go launcher has already dropped roots of non-JVM target source sets
 * (js, wasm, native, apple, ...). What is left still mixes `expect`
 * declarations with their JVM `actual`s. Compiled as one flat JVM module,
 * every call through an `expect` becomes ambiguous and loses its type and
 * warnings. Marking the right files as `-Xcommon-sources` under
 * `-Xmulti-platform` gives the same result as the JVM compilation kotlinc
 * runs for a common + jvm project.
 *
 * K2's CLI model has exactly two levels, so each root is placed on one side,
 * matching kotlinc ground truth measured per shape:
 *  - `commonMain` / `commonTest` are common.
 *  - Any other `src/<sourceSet>/kotlin` root (an intermediate set such as
 *    `concurrentMain` or `jvmCommonMain`, and even a leaf) is common when its
 *    files declare an `expect` and declare no `actual`: its actuals live in a
 *    platform set, and compiling it as platform puts `expect` and `actual` in
 *    one module (errors, ambiguous calls). JVM-only APIs still resolve from
 *    the common level in a JVM compilation.
 *  - A root that declares any `actual` stays platform. Promoting it would
 *    pull the `actual` into the common module next to its `expect` and break
 *    common code. A root holding both an `actual` and a new `expect` cannot
 *    be modeled with two levels; leaving it platform keeps the damage inside
 *    that root instead of spreading to commonMain.
 *  - A generated root of a common source set is common too: a root under a
 *    `generated` directory with a `commonMain` / `commonTest` segment below it, such as
 *    SQLDelight's `build/generated/sqldelight/code/<Db>/commonMain` or KSP's
 *    `out/generated/ksp/metadata/commonMain/kotlin`, under any build directory. Compiled as
 *    platform, common code cannot see it (#1752).
 *  - `main` / `test` and other roots outside the `src/<sourceSet>/` layout are
 *    never promoted.
 *
 * Without a `commonMain`/`commonTest` root the project is not treated as
 * multiplatform at all and no file is read, so plain JVM and Android
 * projects compile exactly as before.
 */
internal object MultiplatformSources {

    private val commonSourceSets = setOf("commonMain", "commonTest")
    private val neverPromoted = setOf("main", "test")

    /**
     * Configures [args] for a multiplatform JVM compilation when [sourceDirs]
     * contain a common source set. [sourceFiles] must be the exact strings
     * placed in `freeArgs`: K2 only treats a file as common when its
     * `-Xcommon-sources` entry matches the free argument.
     */
    fun configure(
        args: K2JVMCompilerArguments,
        sourceDirs: List<String>,
        sourceFiles: List<String>,
        generated: Collection<String>? = null,
    ) {
        val common = commonSources(sourceDirs, sourceFiles, generated)
        if (common.isEmpty()) return
        args.multiPlatform = true
        args.expectActualClasses = true
        args.commonSources = common.toTypedArray()
    }

    /**
     * The subset of [sourceFiles] K2 should compile as common sources. [generated] are the roots the
     * Gradle model lists as generated, null when unknown (see [generatedCommonRoots]).
     */
    fun commonSources(
        sourceDirs: List<String>, sourceFiles: List<String>, generated: Collection<String>? = null,
    ): List<String> {
        val bySourceSet = sourceDirs.map { it to sourceSetName(it) }
        if (bySourceSet.none { (_, name) -> name in commonSourceSets }) return emptyList()
        val generatedCommon = promotedGeneratedRoots(sourceDirs, generated)
        val commonRoots = bySourceSet.mapNotNull { (dir, name) ->
            when {
                name == null -> dir.takeIf { it in generatedCommon }
                name in neverPromoted -> null
                name in commonSourceSets -> dir
                declaresExpectOnly(dir) -> dir
                else -> null
            }
        }
        if (commonRoots.isEmpty()) return emptyList()
        // Match by the root as passed (a walked file keeps that spelling even
        // when it is a symlink leading elsewhere) and by canonical path (a
        // requested file may be spelled differently from its root).
        val prefixes = commonRoots.flatMap {
            listOf(File(it).absoluteFile.normalize().path + File.separator, canonicalOrSelf(it) + File.separator)
        }.distinct()
        return sourceFiles.filter { path ->
            val absolute = File(path).absoluteFile.normalize().path
            val canonical = canonicalOrSelf(path)
            prefixes.any { absolute.startsWith(it) || canonical.startsWith(it) }
        }
    }

    /**
     * The roots [commonSources] compiles as generated common roots: [generatedCommonRoots], or none when no root of
     * [sourceDirs] is a common source set (the compile is not multiplatform). Two sets of [generated] roots compile
     * [sourceDirs] alike exactly when they give the same result here.
     */
    fun promotedGeneratedRoots(sourceDirs: List<String>, generated: Collection<String>?): Set<String> {
        if (sourceDirs.none { sourceSetName(it) in commonSourceSets }) return emptySet()
        return generatedCommonRoots(sourceDirs, generated)
    }

    /**
     * The generator output roots of common source sets among [sourceDirs] (see the class comment): a root with a
     * `commonMain` / `commonTest` segment below its own last `generated` directory. Any build directory counts:
     * `build/`, `out/`, the root build directory's `<module>/`. A root's verdict ignores the request's roots outside
     * the `src/<sourceSet>/` layout, so an out-of-tree root (`--generated-srcjars`, a build directory outside the
     * project) or an empty one changes no other verdict (#1998).
     *
     * [generated] are the roots the Gradle model lists as generated (under each project's real build directory):
     * when known, only those can be generated roots, so a hand-written root under a checkout directory named
     * `generated` is never promoted, whatever the checkout's location (#1987). Empty when the model lists none.
     *
     * Null when unknown (the type oracle, no Gradle model). A root is then judged only on its segments below the
     * nearest directory known to be inside the project ([projectAnchors]), never on the directories the checkout
     * sits under, which the FIR check cache key ignores (#1987). A root under no such directory is not promoted.
     */
    internal fun generatedCommonRoots(sourceDirs: List<String>, generated: Collection<String>? = null): Set<String> {
        if (generated == null) {
            val anchors = projectAnchors(sourceDirs)
            return sourceDirs.filter { dir ->
                val segments = segments(dir)
                val anchor = anchors.filter { isPrefix(it, segments) }.maxOfOrNull { it.size } ?: return@filter false
                hasGeneratedCommonSegment(segments.drop(anchor))
            }.toSet()
        }
        val known = generated.flatMap { listOf(normalized(it), canonicalOrSelf(it)) }.toSet()
        return sourceDirs.filter { dir ->
            (normalized(dir) in known || canonicalOrSelf(dir) in known) && hasGeneratedCommonSegment(segments(dir))
        }.toSet()
    }

    /**
     * Directories known to be inside the project, as path segments: the module directory of each
     * `<module>/src/<sourceSet>/<language>` root, the deepest directory every such module shares (the project
     * directory of a whole-repo request), and that directory's parent, which holds a root build directory's
     * `<module>/` when the request names one module. A root's verdict then reads no segment at or above the
     * checkout: below the parent, its first segment is a sibling of the module, never one of its ancestors.
     */
    private fun projectAnchors(sourceDirs: List<String>): List<List<String>> {
        val modules = sourceDirs.filter { sourceSetName(it) != null }.map { segments(it).dropLast(3) }.distinct()
        val shared = modules.reduceOrNull { prefix, next ->
            prefix.zip(next).takeWhile { (a, b) -> a == b }.map { it.first }
        } ?: return emptyList()
        return modules + listOf(shared) + listOfNotNull(shared.dropLast(1).takeIf { shared.isNotEmpty() })
    }

    private fun isPrefix(prefix: List<String>, segments: List<String>): Boolean =
        prefix.size <= segments.size && segments.subList(0, prefix.size) == prefix

    private fun hasGeneratedCommonSegment(segments: List<String>): Boolean {
        val generated = segments.lastIndexOf("generated")
        return generated >= 0 && segments.drop(generated + 1).any { it in commonSourceSets }
    }

    private fun segments(dir: String): List<String> =
        normalized(dir).split(File.separatorChar).filter { it.isNotEmpty() }

    private fun normalized(dir: String): String = File(dir).absoluteFile.normalize().path

    /** `<name>` for a root shaped `.../src/<name>/kotlin` (or `java`), else null. */
    internal fun sourceSetName(dir: String): String? {
        val sourceSet = File(dir).absoluteFile.parentFile ?: return null
        if (sourceSet.parentFile?.name != "src") return null
        return sourceSet.name
    }

    /**
     * True when [args] compile as multiplatform, or any of [sourceFiles] declares an `expect` or `actual` (modifier
     * form, comments and strings ignored). Unreadable files are skipped.
     */
    fun usesExpectActual(args: K2JVMCompilerArguments, sourceFiles: List<String>): Boolean {
        if (args.multiPlatform || !args.commonSources.isNullOrEmpty()) return true
        return sourceFiles.any { path ->
            val text = try { File(path).readText() } catch (_: Exception) { return@any false }
            // Most files mention neither word: skip the lexical pass for them.
            (text.contains("expect") || text.contains("actual")) && declaresExpectOrActual(text)
        }
    }

    internal fun declaresExpectOrActual(text: String): Boolean {
        val code = stripCommentsAndStrings(text)
        return EXPECT_MODIFIER.containsMatchIn(code) || ACTUAL_MODIFIER.containsMatchIn(code)
    }

    private fun declaresExpectOnly(dir: String): Boolean {
        var sawExpect = false
        File(dir).walkTopDown().filter { it.isFile && it.extension == "kt" }.forEach { file ->
            val text = try { file.readText() } catch (_: Exception) { return@forEach }
            val code = stripCommentsAndStrings(text)
            if (ACTUAL_MODIFIER.containsMatchIn(code)) return false
            if (!sawExpect && EXPECT_MODIFIER.containsMatchIn(code)) sawExpect = true
        }
        return sawExpect
    }

    // `expect`/`actual` are soft keywords: `expect(value)`, `val actual = x`
    // and `assertEquals(expected, actual)` are ordinary identifiers. Only the
    // modifier form counts: at the start of a line after optional annotations
    // and other modifiers, then followed (possibly across a line break) by
    // another modifier or a declaration keyword. The line-start anchor keeps
    // `val y = actual` followed by a `val z` line from reading as a modifier.
    private const val MODIFIERS =
        "public|internal|private|protected|abstract|open|final|sealed|enum|annotation|data|value|" +
            "inline|external|suspend|infix|operator|tailrec|inner|override|const|lateinit"
    private const val DECLARATIONS = "fun|class|interface|object|val|var|typealias|constructor"
    private const val LEADING = "(?m)^[ \\t]*(?:(?:@[\\w.]+(?:\\([^)\\n]*\\))?|$MODIFIERS)\\s+)*"
    private const val FOLLOWING = "\\s+(?:$MODIFIERS|$DECLARATIONS)\\b"
    private val EXPECT_MODIFIER = Regex("${LEADING}expect$FOLLOWING")
    private val ACTUAL_MODIFIER = Regex("${LEADING}actual$FOLLOWING")

    /**
     * Blanks out comments and string/char literals so words inside them are
     * not read as modifiers. String templates are blanked with the string;
     * a declaration never appears inside one.
     */
    internal fun stripCommentsAndStrings(text: String): String {
        val out = StringBuilder(text.length)
        var i = 0
        val n = text.length
        while (i < n) {
            val c = text[i]
            when {
                text.startsWith("//", i) -> {
                    while (i < n && text[i] != '\n') i++
                }
                text.startsWith("/*", i) -> {
                    // Kotlin block comments nest.
                    var depth = 0
                    while (i < n) {
                        if (text.startsWith("/*", i)) { depth++; i += 2; continue }
                        if (text.startsWith("*/", i)) { depth--; i += 2; if (depth == 0) break; continue }
                        if (text[i] == '\n') out.append('\n')
                        i++
                    }
                    out.append(' ')
                }
                text.startsWith("\"\"\"", i) -> {
                    val end = text.indexOf("\"\"\"", i + 3)
                    i = if (end < 0) n else end + 3
                    while (i < n && text[i] == '"') i++
                    out.append("\"\"")
                }
                c == '"' || c == '\'' -> {
                    i++
                    while (i < n && text[i] != c && text[i] != '\n') {
                        if (text[i] == '\\') i++
                        i++
                    }
                    i++
                    out.append(c).append(c)
                }
                else -> {
                    out.append(c)
                    i++
                }
            }
        }
        return out.toString()
    }

    private fun canonicalOrSelf(path: String): String =
        try { File(path).canonicalPath } catch (_: Exception) { File(path).absolutePath }
}
