package dev.jasonpearson.krit.gradle

import groovy.json.JsonOutput
import groovy.json.JsonSlurper
import org.gradle.api.DefaultTask
import org.gradle.work.DisableCachingByDefault
import org.gradle.api.file.ConfigurableFileCollection
import org.gradle.api.file.RegularFileProperty
import org.gradle.api.provider.ListProperty
import org.gradle.api.provider.Property
import org.gradle.api.provider.Provider
import org.gradle.api.tasks.Classpath
import org.gradle.api.tasks.Input
import org.gradle.api.tasks.Internal
import org.gradle.api.tasks.Nested
import org.gradle.api.tasks.Optional
import org.gradle.api.tasks.OutputFile
import org.gradle.api.tasks.TaskAction
import java.io.File

internal fun modelPath(file: File): String = file.absoluteFile.normalize().path.replace('\\', '/')

/**
 * The model file name, without `.json`, of the project at [path]: `_root`, or `feature__login` for
 * `:feature:login`.
 */
internal fun modelFileName(path: String): String =
    if (path == ":") "_root" else path.removePrefix(":").replace(":", "__")

/** Prefix of the `generatedBy` field of every model file [KritExportModelTask] writes. */
internal const val MODEL_GENERATOR = "krit-gradle-plugin"

/**
 * The Android variant to export among [available] for the [requested] name (`krit.androidVariant`, default `debug`):
 *  - the variant named [requested];
 *  - else, with product flavors, a variant of the build type [requested] (`demoDebug` for `debug`), so a flavored
 *    app exports its debug variant, which has the androidTest component, not the alphabetically first one (#2306).
 *    A variant whose name ends in a longer known build type is not of [requested]: `demoBenchmarkRelease` is a
 *    `benchmarkRelease` build, unless the declared [flavors] say `demoBenchmark` is a flavor (#2340). With
 *    [buildTypes] unknown, the variant with the fewest flavor segments wins;
 *  - else a variant of the flavor [requested] (`prodDebug` for `prod`), its debug build first;
 *  - else a debug build, else the alphabetically first variant.
 */
internal fun pickAndroidVariant(
    available: List<String>,
    requested: String,
    buildTypes: Collection<String> = emptyList(),
    flavors: Collection<String> = emptyList(),
): String? {
    if (requested in available) return requested
    val sorted = available.sorted()
    val ofBuildType = sorted.filter { buildTypeOf(it, requested, buildTypes, flavors) }
        .minByOrNull { variant -> variant.dropLast(requested.length).count(Char::isUpperCase) }
    if (ofBuildType != null) return ofBuildType
    val ofFlavor = sorted.filter {
        it.length > requested.length && it.startsWith(requested) && it[requested.length].isUpperCase()
    }
    return ofFlavor.firstOrNull { buildTypeOf(it, "debug", buildTypes, flavors) } ?: ofFlavor.firstOrNull()
        ?: sorted.firstOrNull { buildTypeOf(it, "debug", buildTypes, flavors) } ?: sorted.firstOrNull()
}

/**
 * Whether [variant] is a flavored variant of [buildType]: `<flavors><BuildType>`. With the declared [flavors] known,
 * the name must split into them and [buildType] (#2340); otherwise it must not end in a longer known build type.
 */
private fun buildTypeOf(
    variant: String, buildType: String, buildTypes: Collection<String>, flavors: Collection<String>,
): Boolean {
    if (buildType.isEmpty() || variant == buildType) return variant == buildType
    if (flavors.isNotEmpty()) {
        splitAndroidVariant(variant, flavors, buildTypes + buildType)?.let { parts ->
            return parts.buildType == buildType && parts.flavors.isNotEmpty()
        }
    }
    val suffix = buildType.replaceFirstChar(Char::uppercase)
    if (variant.length <= suffix.length || !variant.endsWith(suffix)) return false
    return buildTypes.none { other ->
        other.length > buildType.length && variant.endsWith(other.replaceFirstChar(Char::uppercase))
    }
}

/** `-embeddable-<version>.jar`, the file name tail of an embeddable compiler plugin build. */
private val EMBEDDABLE_JAR = Regex("^(.+)-embeddable-([0-9][^/]*)\\.jar$")

/**
 * The Kotlin compiler plugins `org.jetbrains.kotlin` publishes both as `<name>-embeddable` (which KGP puts on the
 * plugin classpath) and as a plain `<name>` build for the plain compiler krit-fir embeds. Only these get a twin: any
 * other `-embeddable` jar is a third party's or has no plain build (Parcelize has no embeddable build, DataFrame no
 * plain one), and KGP's scripting support is filtered out by krit anyway.
 */
private val PLAIN_TWIN_ARTIFACTS = setOf(
    "kotlin-allopen-compiler-plugin",
    "kotlin-assignment-compiler-plugin",
    "kotlin-atomicfu-compiler-plugin",
    "kotlin-compose-compiler-plugin",
    "kotlin-lombok-compiler-plugin",
    "kotlin-noarg-compiler-plugin",
    "kotlin-power-assert-compiler-plugin",
    "kotlin-sam-with-receiver-compiler-plugin",
    "kotlin-serialization-compiler-plugin",
    "kotlinx-js-plain-objects-compiler-plugin",
)

/**
 * The plain (non-embeddable) twin of an embeddable Kotlin compiler plugin jar named [fileName], as
 * `org.jetbrains.kotlin:<name>:<version>`: `kotlin-compose-compiler-plugin-embeddable-2.4.21.jar` has
 * `org.jetbrains.kotlin:kotlin-compose-compiler-plugin:2.4.21`. Null for a jar not in [PLAIN_TWIN_ARTIFACTS] (#1725).
 */
internal fun plainTwinCoordinates(fileName: String): String? {
    val match = EMBEDDABLE_JAR.matchEntire(fileName) ?: return null
    val (name, version) = match.destructured
    if (name !in PLAIN_TWIN_ARTIFACTS) return null
    return "org.jetbrains.kotlin:$name:$version"
}

/** The file name a resolved twin of [fileName] has in a Maven layout, or null. */
internal fun plainTwinFileName(fileName: String): String? =
    plainTwinCoordinates(fileName)?.split(':')?.let { (_, name, version) -> "$name-$version.jar" }

internal fun bootClasspathPaths(files: List<File>): List<String> =
    files.map(::modelPath).distinct().sorted()

private fun writeJson(file: File, value: Map<String, Any>) {
    file.parentFile.mkdirs()
    file.writeText(JsonOutput.prettyPrint(JsonOutput.toJson(value)) + "\n")
}

abstract class KritModelSourceSet {
    @get:Input abstract val name: Property<String>
    @get:Input abstract val kind: Property<String>
    @get:Input abstract val platform: Property<String>
    @get:Input abstract val variant: Property<String>
    @get:Input abstract val sourceDirs: ListProperty<String>
    @get:Classpath abstract val classpath: ConfigurableFileCollection
    @get:Input abstract val generatedClasspath: ListProperty<String>
    @get:Input abstract val bootClasspath: ListProperty<String>
    @get:Input abstract val projectDeps: ListProperty<String>
    @get:Input abstract val jvmTarget: Property<String>
    /** The Android component's namespace as AGP resolved it; "" for other source sets or when unknown (#2131). */
    @get:Input abstract val namespace: Property<String>
    /** The Android component's res directories, from AGP's Variant API; empty when unknown (#2131). */
    @get:Input abstract val resDirs: ListProperty<String>
    // Kotlin compiler settings as configured on the compilation. Blank / empty
    // means "not configured"; krit resolves the effective defaults (see
    // docs/gradle-model.md), so these are never filled in here.
    // False for a source set with no Kotlin compile task (Java-only): it then has no
    // `kotlin` object, so krit does not read "no settings" as a setting.
    @get:Input abstract val kotlinPresent: Property<Boolean>
    @get:Input abstract val kotlinLanguageVersion: Property<String>
    @get:Input abstract val kotlinApiVersion: Property<String>
    @get:Input abstract val kotlinOptIn: ListProperty<String>
    @get:Input abstract val kotlinFreeCompilerArgs: ListProperty<String>
    @get:Input abstract val kotlinProgressiveMode: Property<Boolean>
    @get:Input abstract val kotlinPluginVersion: Property<String>
    // The compile task's compiler plugin jars (in KGP's order) and `plugin:<id>:<key>=<value>` options.
    @get:Classpath abstract val kotlinCompilerPluginClasspath: ConfigurableFileCollection
    @get:Input abstract val kotlinCompilerPluginOptions: ListProperty<String>
    // The plain twins of the embeddable jars in kotlinCompilerPluginClasspath that resolved (#1725); a twin that did
    // not resolve is absent.
    @get:Classpath abstract val kotlinCompilerPluginClasspathPlain: ConfigurableFileCollection

    /**
     * The paths of the classpath jars, which the model lists. `@Classpath` normalizes a jar to its content, so two
     * coordinates with byte-identical jars look the same to it; these paths make a coordinate change rerun the export.
     */
    @get:Input
    val classpathPaths: Provider<List<String>>
        get() = classpath.elements.map { files -> files.map { modelPath(it.asFile) }.distinct().sorted() }

    /** The paths of the compiler plugin jars, in order, for the same reason as [classpathPaths]. */
    @get:Input
    val kotlinCompilerPluginPaths: Provider<List<String>>
        get() = kotlinCompilerPluginClasspath.elements.zip(kotlinCompilerPluginClasspathPlain.elements) { all, plain ->
            (all + plain).map { modelPath(it.asFile) }
        }
}

/** The stamp `krit gradle-model key --write` leaves next to the models (gradlemodel.InputsKeyFile). */
internal const val INPUTS_STAMP = "inputs.key"

/**
 * The marker an export that rewrites a model leaves next to the models (gradlemodel.PartialExportFile), and a build
 * that exports or confirms every model there removes ([KritBuildProjects]). While it is there, `krit gradle-model key
 * --write` refuses to stamp the models.
 */
internal const val PARTIAL_EXPORT = "export.partial"

/** Model schema written by [KritExportModelTask]. Schema 1 had no `kotlin` object. */
internal const val MODEL_SCHEMA = 2

// Not cacheable on purpose (#1663): the cache key needs every classpath resolved, which is most of the task's
// cost. On 150 projects with the configuration cache reused, an up-to-date export took 19-22 s and a rerun
// 22-23 s, so a cache hit would save at most a few seconds. CI skips Gradle entirely instead, by caching
// .krit/gradle-model under `krit gradle-model key`.
@DisableCachingByDefault(because = "Resolving the classpaths for a cache key costs about as much as exporting them")
abstract class KritExportModelTask : DefaultTask() {
    @get:Nested abstract val sourceSets: ListProperty<KritModelSourceSet>
    @get:Input abstract val buildDir: Property<String>
    @get:Input abstract val projectPath: Property<String>
    @get:Input abstract val projectDir: Property<String>
    @get:Input abstract val generatedBy: Property<String>
    @get:Input abstract val rootDir: Property<String>
    /** Where the dependency jars the model lists live; krit rebases them when a restored model's is gone. */
    @get:Input abstract val gradleUserHome: Property<String>
    /**
     * Fingerprint of the set of projects in this build, which [buildProjects] holds. A change reruns the export.
     * Absent: the set could not be read, and nothing is deleted.
     */
    @get:Input @get:Optional abstract val buildProjectsFingerprint: Property<String>
    /**
     * The model file names of every project in this build. A file of this build that is not listed belongs to a
     * project that left the build, and the export deletes it.
     */
    @get:Internal abstract val buildProjects: Property<KritBuildProjects>
    @get:OutputFile abstract val outputFile: RegularFileProperty

    @TaskAction
    fun export() {
        val build = File(buildDir.get()).absoluteFile.normalize().toPath()
        val entries = sourceSets.get().map { sourceSet ->
            val (generated, ordinary) = sourceSet.sourceDirs.get().distinct().sorted().partition {
                File(it).absoluteFile.normalize().toPath().startsWith(build)
            }
            linkedMapOf<String, Any>(
                "name" to sourceSet.name.get(),
                "kind" to sourceSet.kind.get(),
                "platform" to sourceSet.platform.get(),
                "variant" to sourceSet.variant.get(),
                "sourceDirs" to ordinary,
                "generatedSourceDirs" to generated,
                "classpath" to sourceSet.classpath.files.map(::modelPath).distinct().sorted(),
                "generatedClasspath" to sourceSet.generatedClasspath.get().distinct().sorted(),
                "bootClasspath" to sourceSet.bootClasspath.get().distinct().sorted(),
                "projectDeps" to sourceSet.projectDeps.get().distinct().sorted(),
                "jvmTarget" to sourceSet.jvmTarget.get(),
            ).also { entry ->
                sourceSet.namespace.getOrElse("").takeIf { it.isNotEmpty() }?.let { entry["namespace"] = it }
                sourceSet.resDirs.getOrElse(emptyList()).takeIf { it.isNotEmpty() }?.let { entry["resDirs"] = it }
                if (sourceSet.kotlinPresent.getOrElse(false)) {
                    entry["kotlin"] = linkedMapOf<String, Any>(
                        "languageVersion" to sourceSet.kotlinLanguageVersion.getOrElse(""),
                        "apiVersion" to sourceSet.kotlinApiVersion.getOrElse(""),
                        "optIn" to sourceSet.kotlinOptIn.getOrElse(emptyList()).distinct().sorted(),
                        // Order is significant (later flags win), so it is preserved.
                        "freeCompilerArgs" to sourceSet.kotlinFreeCompilerArgs.getOrElse(emptyList()),
                        "progressiveMode" to sourceSet.kotlinProgressiveMode.getOrElse(false),
                        "pluginVersion" to sourceSet.kotlinPluginVersion.getOrElse(""),
                        // Order is kept: it is the order KGP hands plugins and options to the compiler.
                        "compilerPluginClasspath" to sourceSet.kotlinCompilerPluginClasspath.files.map(::modelPath).distinct(),
                        "compilerPluginOptions" to sourceSet.kotlinCompilerPluginOptions.getOrElse(emptyList()),
                    ).also { kotlin -> plainTwins(sourceSet)?.let { kotlin["compilerPluginClasspathPlain"] = it } }
                }
            }
        }
        val entry = linkedMapOf<String, Any>(
            "path" to projectPath.get(),
            "dir" to projectDir.get(),
            "sourceSets" to entries,
        )
        val output = outputFile.get().asFile
        // The model changes, so a `krit gradle-model key --write` stamp no longer describes it.
        File(output.parentFile, INPUTS_STAMP).delete()
        // The other models may predate this build's inputs until a build confirms them all.
        output.parentFile.mkdirs()
        File(output.parentFile, PARTIAL_EXPORT).writeText("kritExportModel rewrote ${output.name}; a full export removes this file\n")
        writeJson(output, linkedMapOf(
            "schema" to MODEL_SCHEMA,
            "generatedBy" to generatedBy.get(),
            "rootDir" to rootDir.get(),
            "gradleUserHome" to gradleUserHome.get(),
            "projects" to listOf(entry),
        ))
        removeModelsOfProjectsThatLeftTheBuild(output.parentFile)
    }

    /**
     * The resolved plain twins of [sourceSet]'s embeddable plugin jars, or null when none resolved, so a model without
     * twins is unchanged. Each embeddable jar whose twin did not resolve (offline, or not in the build's repositories)
     * is logged at info level; krit-fir then has only the embeddable jar.
     */
    private fun plainTwins(sourceSet: KritModelSourceSet): List<String>? {
        val twins = sourceSet.kotlinCompilerPluginClasspathPlain.files
        val names = twins.mapTo(HashSet()) { it.name }
        sourceSet.kotlinCompilerPluginClasspath.files.forEach { jar ->
            val twin = plainTwinFileName(jar.name)
            if (twin != null && twin !in names) {
                logger.info(
                    "krit: no plain twin of {} resolved ({}); krit-fir gets the embeddable jar only",
                    jar.name,
                    plainTwinCoordinates(jar.name),
                )
            }
        }
        return twins.map(::modelPath).distinct().takeIf { it.isNotEmpty() }
    }

    /**
     * Deletes the model files in [dir] that this plugin wrote for this build (same `rootDir`) and whose project is
     * no longer in it (#2165). Each project's export does it, so a subset run prunes too; a file another build or
     * tool wrote, or one that cannot be read, stays. A file is kept when the project it describes is still in the
     * build, whatever its name: on a case-insensitive file system a project renamed only in case (`:a` to `:A`)
     * rewrites `a.json` in place, and that listing name is not in [live].
     */
    private fun removeModelsOfProjectsThatLeftTheBuild(dir: File) {
        if (!buildProjectsFingerprint.isPresent) return
        val live = buildProjects.orNull?.parameters?.modelFiles?.orNull?.takeIf { it.isNotEmpty() } ?: return
        val root = rootDir.get()
        val own = outputFile.get().asFile
        val candidates = dir.listFiles { file -> file.isFile && file.name.endsWith(".json") && file.name !in live }
        candidates?.forEach { file ->
            if (runCatching { java.nio.file.Files.isSameFile(file.toPath(), own.toPath()) }.getOrDefault(false)) {
                return@forEach
            }
            val model = runCatching { JsonSlurper().parse(file) as? Map<*, *> }.getOrNull() ?: return@forEach
            val generator = model["generatedBy"] as? String ?: return@forEach
            if (!generator.startsWith("$MODEL_GENERATOR ") || model["rootDir"] != root) return@forEach
            val paths = (model["projects"] as? List<*>)?.mapNotNull { (it as? Map<*, *>)?.get("path") as? String }
            if (paths.isNullOrEmpty() || paths.any { "${modelFileName(it)}.json" in live }) return@forEach
            if (file.delete()) {
                logger.lifecycle("krit: removed ${file.name}, the model of a project that left the build")
            }
        }
    }
}
