package dev.jasonpearson.krit.gradle

import org.gradle.api.Action
import org.gradle.api.file.ConfigurableFileCollection
import org.gradle.api.file.RegularFileProperty
import org.gradle.api.model.ObjectFactory
import org.gradle.api.provider.Property
import javax.inject.Inject

/**
 * DSL extension for configuring the krit Kotlin static analysis plugin.
 *
 * The common-path surface is intentionally small — apply the plugin, drop a
 * `krit.yml` next to the build file, and that's enough for most projects.
 * The few settings most users want:
 *
 * ```
 * krit {
 *     config = file("krit.yml")          // optional; auto-discovered when omitted
 *     baseline = file("krit-baseline.xml")
 *     ignoreFailures = false             // gate the build on findings
 *     reports {
 *         sarif.required = true
 *         json.required = true
 *     }
 * }
 * ```
 *
 * Escape hatches (binary path, parallelism, cache toggles, fix level, etc.)
 * live under [advanced]. Project-level custom-rule wiring goes through the
 * `kritCustomRules` configuration in the `dependencies` block:
 *
 * ```
 * dependencies { kritCustomRules(project(":custom-rules")) }
 * ```
 *
 * For one-off jars or task outputs that don't fit the dependency-block model,
 * append directly to [customRuleJars] (a `ConfigurableFileCollection`):
 *
 * ```
 * krit { customRuleJars.from(file("libs/my-rules.jar")) }
 * ```
 */
abstract class KritExtension @Inject constructor(objects: ObjectFactory) {

    /** Path to krit.yml. Optional — when unset, the CLI auto-discovers from the project root. */
    abstract val config: RegularFileProperty

    /** Fail the build when findings exceed the configured severity threshold. Default: false. */
    abstract val ignoreFailures: Property<Boolean>

    /** Baseline file for suppressing known issues. */
    abstract val baseline: RegularFileProperty

    /** Kotlin custom-rule jars to load through krit-fir. Populated by `kritCustomRules` deps. */
    abstract val customRuleJars: ConfigurableFileCollection

    /** Run this project's model export before this project's kritCheck. */
    abstract val exportModel: Property<Boolean>

    /** Run the FIR checker pass during kritCheck. Default: true. */
    abstract val fir: Property<Boolean>

    /** How FIR runs: its JDK. The krit-fir jar comes from the `kritFir` configuration. */
    val firOptions: KritFirOptions = objects.newInstance(DefaultKritFirOptions::class.java)

    /** Configure FIR via `fir { javaLauncher = ... }`; `fir = false` still turns FIR off. */
    fun fir(action: Action<KritFirOptions>) {
        action.execute(firOptions)
    }

    /** Run registered code generation tasks before model export. Default: false. */
    abstract val exportGenerated: Property<Boolean>

    /**
     * Export test source sets (`test`, `testFixtures`, `androidTest`) as well as `main`.
     * Each exported source set resolves its compile classpath, so a build whose krit scans
     * leave test sources out can set this to false and resolve only production classpaths.
     * Default: true.
     */
    abstract val exportTests: Property<Boolean>

    /**
     * Resolve the plain (non-embeddable) twins of the Kotlin compiler plugins' embeddable jars, such as the Compose
     * plugin's, from the project's repositories during model export, so krit-fir can load plugins whose embeddable
     * build it cannot. Without dependency verification, unset resolves them. Under lenient verification
     * (`gradle/verification-metadata.xml` with `--dependency-verification lenient`) only true resolves them. Under
     * strict verification they are never resolved, even when true, because Gradle keeps a rejected twin's failure for
     * the whole build. False never resolves them. The `krit.resolvePlainPluginTwins` Gradle property sets it too.
     */
    abstract val resolvePlainPluginTwins: Property<Boolean>

    /**
     * Android variant exported to the Gradle model. Defaults to debug. A module with product flavors and no
     * variant of this name exports a variant of this build type (`demoDebug` for `debug`), or of this flavor.
     */
    abstract val androidVariant: Property<String>

    /** Report format configuration. */
    val reports: KritReports = objects.newInstance(DefaultKritReports::class.java)

    /** Configure reports via DSL block. */
    fun reports(action: Action<KritReports>) {
        action.execute(reports)
    }

    /** Advanced/escape-hatch settings — see [KritAdvanced]. */
    val advanced: KritAdvanced = objects.newInstance(DefaultKritAdvanced::class.java)

    /** Configure advanced settings via DSL block. */
    fun advanced(action: Action<KritAdvanced>) {
        action.execute(advanced)
    }
}
