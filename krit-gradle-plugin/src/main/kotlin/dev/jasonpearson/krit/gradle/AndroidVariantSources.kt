package dev.jasonpearson.krit.gradle

import org.gradle.api.Action
import org.gradle.api.Project
import org.gradle.api.file.Directory
import org.gradle.api.file.FileCollection
import org.gradle.api.logging.Logging
import org.gradle.api.provider.Provider
import java.util.concurrent.Callable

/**
 * The Java and Kotlin source roots AGP's Variant API reports for each Android component
 * (`variant.sources.java.all` / `variant.sources.kotlin.all`), keyed by component name
 * (`debug`, `debugUnitTest`, `debugAndroidTest`).
 *
 * Those providers include the directories that tasks generate (view binding, BuildConfig,
 * AIDL, SQLDelight, Wire, KSP: any generator that registers its output through
 * `addGeneratedSourceDirectory` or `srcDir`) and carry the producing tasks as build
 * dependencies. That makes the model self-describing about generated roots, and lets
 * `exportGenerated` run exactly the generators the build registered, without knowing task
 * names.
 *
 * AGP runs `onVariants` callbacks while it creates variants, so they must be registered when
 * AGP is applied, before the plugin's own `afterEvaluate` export. The Android-KMP plugin creates
 * its variant only after that export is wired, so [paths] and [producers] read the roots when
 * they are resolved, not when they are created. The plugin has no compile
 * dependency on AGP, so the API is reached by reflection; on an AGP without it (before 8.0)
 * the map stays empty and the export falls back to the declared source directories.
 */
internal class AndroidVariantSources(private val project: Project) {
    private val roots = linkedMapOf<String, MutableList<Provider<out Collection<Directory>>>>()
    /** Each component's `namespace`, the final value a convention plugin or `afterEvaluate` set (#2131). */
    private val namespaces = linkedMapOf<String, Provider<*>>()
    /**
     * Each component's `sources.res` directories: `static` (its source sets' own, AGP 8.x+), else `all`, which also
     * holds generated ones (#2131).
     */
    private val resRoots = linkedMapOf<String, Provider<*>>()
    /** Each variant's product flavors and build type as AGP reports them (`Variant.productFlavors`, #2340). */
    private val variantParts = linkedMapOf<String, AndroidVariantParts>()
    private var registered = false

    /** Registers the `onVariants` callback once; a no-op without `androidComponents`. */
    fun register() {
        if (registered) return
        val components = project.extensions.findByName("androidComponents") ?: return
        registered = true
        try {
            val selector = reflectCall(reflectCall(components, "selector"), "all")
            val onVariants = components.javaClass.methods.first {
                it.name == "onVariants" && it.parameterCount == 2 &&
                    Action::class.java.isAssignableFrom(it.parameterTypes[1])
            }
            onVariants.invoke(components, selector, Action<Any> { record(this) })
        } catch (error: Exception) {
            val cause = (error as? java.lang.reflect.InvocationTargetException)?.targetException ?: error
            project.logger.info("krit: Android Variant API sources unavailable for ${project.path} " +
                "(${cause.javaClass.simpleName}: ${cause.message}); exporting declared source directories only")
        }
    }

    private fun record(variant: Any) {
        recordParts(variant)
        val single = listOf("getUnitTest", "getAndroidTest", "getTestFixtures").mapNotNull { getter ->
            runCatching { variant.javaClass.getMethod(getter).invoke(variant) }.getOrNull()
        }
        // AGP 8.x+ also lists test components in maps (HasHostTests, HasDeviceTests): the only way
        // to reach an Android-KMP variant's device test (androidDeviceTest, #1987).
        val mapped = listOf("getHostTests", "getDeviceTests").flatMap { getter ->
            (runCatching { variant.javaClass.getMethod(getter).invoke(variant) }.getOrNull() as? Map<*, *>)
                ?.values?.filterNotNull().orEmpty()
        }
        val seen = mutableSetOf<String>()
        (listOf(variant) + single + mapped).forEach { component ->
            val name = runCatching { reflectCall(component, "getName").toString() }.getOrNull() ?: return@forEach
            if (!seen.add(name)) return@forEach
            val namespace = runCatching { reflectCall(component, "getNamespace") }.getOrNull() as? Provider<*>
            namespace?.let { namespaces[name] = it }
            val sources = runCatching { reflectCall(component, "getSources") }.getOrNull() ?: return@forEach
            // Sources.res is null for a component with no Android resources (a host test without them).
            val res = runCatching { sources.javaClass.getMethod("getRes").invoke(sources) }.getOrNull()
            // `static` first: `all` maps generated roots from their tasks' outputs, which a plugin such as
            // google-services may make unreadable before the task runs, and an unbuilt checkout has none.
            val resDirs = res?.let { layered ->
                listOf("getStatic", "getAll").firstNotNullOfOrNull { getter ->
                    runCatching { reflectCall(layered, getter) }.getOrNull()
                }
            } as? Provider<*>
            resDirs?.let { resRoots[name] = it }
            listOf("getJava", "getKotlin").forEach { language ->
                // Sources.java / Sources.kotlin are null when the component has no such sources.
                val directories = runCatching { sources.javaClass.getMethod(language).invoke(sources) }.getOrNull()
                @Suppress("UNCHECKED_CAST")
                val all = directories?.let { runCatching { reflectCall(it, "getAll") }.getOrNull() }
                    as? Provider<out Collection<Directory>>
                if (all != null) roots.getOrPut(name) { mutableListOf() } += all
            }
        }
    }

    /** Reads `Variant.productFlavors` (dimension to flavor pairs, in dimension order) and `Variant.buildType`. */
    private fun recordParts(variant: Any) {
        val name = runCatching { reflectCall(variant, "getName").toString() }.getOrNull() ?: return
        val pairs = runCatching { reflectCall(variant, "getProductFlavors") }.getOrNull() as? Iterable<*> ?: return
        val flavors = pairs.map { pair ->
            (pair as? Pair<*, *>)?.second?.toString()
                ?: pair?.let { runCatching { reflectCall(it, "getSecond").toString() }.getOrNull() }
                ?: return
        }
        val buildType = runCatching { variant.javaClass.getMethod("getBuildType").invoke(variant) }
            .getOrNull()?.toString()
        variantParts[name] = AndroidVariantParts(flavors, buildType)
    }

    /** [variant]'s product flavors and build type as the Variant API reported them; null when it did not. */
    fun parts(variant: String): AndroidVariantParts? = variantParts[variant]

    /** True when the Variant API reported roots for [component]. */
    fun has(component: String): Boolean = roots.containsKey(component)

    /**
     * The component's source roots as model paths, with no task dependency: reading them
     * resolves directory locations only, so exporting without `exportGenerated` runs no
     * generator.
     */
    fun paths(component: String): Provider<List<String>> {
        val projectPath = project.path
        return project.provider {
            roots[component].orEmpty().toList().flatMap { provider ->
                // A plugin that registered a root derived from its task's output content (not
                // its location) cannot be read before that task runs; skip it rather than fail.
                runCatching { provider.get().map { modelPath(it.asFile) } }.getOrElse { error ->
                    Logging.getLogger(AndroidVariantSources::class.java).warn(
                        "krit: a generated source root of $projectPath $component is unknown until its task runs; " +
                            "it is not in the model (${error.message?.lineSequence()?.firstOrNull()})")
                    emptyList()
                }
            }.distinct().sorted()
        }
    }

    /**
     * The component's namespace as AGP resolved it, "" when unknown (no Variant API, or no component). Read when the
     * export runs, so a namespace a convention plugin sets is the one exported.
     */
    fun namespace(component: String): Provider<String> = project.provider {
        namespaces[component]?.let { runCatching { it.orNull?.toString() }.getOrNull() }.orEmpty()
    }

    /**
     * The component's res directories, every source set's (main, flavors, build type, variant), in AGP's order;
     * none when unknown, and krit then derives them from the variant name. Locations only.
     */
    fun resPaths(component: String): Provider<List<String>> {
        val projectPath = project.path
        return project.provider {
            val layers = resRoots[component]?.let { provider ->
                runCatching { provider.orNull }.getOrElse { error ->
                    Logging.getLogger(AndroidVariantSources::class.java).info(
                        "krit: the res directories of $projectPath $component are unknown until a task runs; " +
                            "krit derives them from the variant name (${error.message?.lineSequence()?.firstOrNull()})")
                    null
                }
            } as? Collection<*>
            layers.orEmpty().flatMap { layer -> (layer as? Collection<*>).orEmpty() }
                .mapNotNull { (it as? Directory)?.let { dir -> modelPath(dir.asFile) } }
                .distinct()
        }
    }

    /** The same roots as a file collection that carries their producer tasks as build dependencies. */
    fun producers(component: String): FileCollection = project.files(Callable { roots[component].orEmpty().toList() })

    private fun reflectCall(value: Any, method: String): Any =
        value.javaClass.getMethod(method).invoke(value)
            ?: throw ReflectiveOperationException("$method returned null")
}
