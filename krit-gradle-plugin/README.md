# Krit Gradle Plugin

Gradle plugin that integrates the [krit](https://github.com/kaeawc/krit) Kotlin static analysis tool into your build. Krit is a Go binary that parses Kotlin with tree-sitter and runs its built-in rule set via single-pass AST dispatch, outputting JSON/SARIF/Checkstyle.

> **Multi-module repos:** for a single root config that covers every Kotlin /
> Java / Android subproject, use the [settings plugin](../krit-settings-plugin/README.md)
> instead of applying this one per module.

## Setup

The plugin is published to Maven Central, so include `mavenCentral()` in
your plugin repositories:

```kotlin
// settings.gradle.kts
pluginManagement {
    repositories {
        mavenCentral()
        gradlePluginPortal()
    }
}
```

Add the plugin to your `build.gradle.kts`:

```kotlin
plugins {
    id("dev.jasonpearson.krit") version "0.5.0"
}
```

That's it for most projects — drop a `krit.yml` at the repo root (or next
to the build file) and `./gradlew kritCheck` works. The CLI walks upward
from each analyzed directory looking for `krit.yml` / `.krit.yml`,
stopping at the worktree boundary (`.git` / `.hg` / `.jj`), so one config
at the root covers every subproject without per-module wiring.

### Common configuration

```kotlin
krit {
    config = file("krit.yml")               // optional; explicit override of walk-up discovery
    baseline = file("krit-baseline.xml")    // optional
    ignoreFailures = false                  // fail the build on findings

    reports {
        sarif.required = true               // default
        json.required = true
    }
}
```

### Custom rules

Wire a sibling rule project through the standard `dependencies` block:

```kotlin
dependencies {
    kritCustomRules(project(":my-rules"))
}
```

See [`krit-custom-rule-plugin`](../krit-custom-rule-plugin/README.md) for
authoring the rule module itself.

### Advanced / escape hatches

For overrides most projects never need:

```kotlin
krit {
    advanced {
        toolVersion = "0.5.0"                       // pin the binary version (defaults to the plugin version)
        binary = file("/usr/local/bin/krit")        // skip the download entirely
        parallel = 4                                // -j
        noCache = false                             // --no-cache
        typeInference = true
        allRules = false
        fixLevel = "idiomatic"                      // cosmetic | idiomatic | semantic
        source.setFrom("src/main/kotlin")           // override auto-detection
        reportsDir = layout.buildDirectory.dir("reports/krit")
    }
}
```

`source` (shared by `kritCheck`, `kritFormat` and `kritBaseline`) defaults to `src/main/kotlin`
and `src/test/kotlin`. In a Kotlin Multiplatform project it defaults to the `kotlin` roots of
every Kotlin source set (`src/commonMain/kotlin`, `src/jvmMain/kotlin`, ...), generated roots
left out; a `source` the build sets is kept.

### Reports

Four formats are supported: SARIF (the default), JSON, plain text, and Checkstyle. Each can be toggled independently, and output locations can be customized:

```kotlin
krit {
    reports {
        sarif.required = true                                   // default
        json.required = true
        checkstyle {
            required = true
            outputLocation = file("build/reports/checkstyle/krit.xml")
        }
    }
}
```

Reports are written to `build/reports/krit/` unless overridden via `advanced.reportsDir`.
One krit run writes every enabled report (`--report FORMAT=PATH`), with or without
custom rules. A krit release without `--report FORMAT=PATH` (0.5.0 and earlier) gets one
run per report instead.

### Per-Source-Set Tasks

When the Kotlin JVM plugin or Android Gradle Plugin is applied, krit automatically registers per-source-set or per-variant tasks:

**Kotlin JVM projects:**
```bash
./gradlew kritCheckMain   # Analyze src/main/kotlin
./gradlew kritCheckTest   # Analyze src/test/kotlin
./gradlew kritCheck       # Analyze `source`: src/main/kotlin and src/test/kotlin by default
```

**Android projects:**
```bash
./gradlew kritCheckDebug    # Analyze debug variant sources
./gradlew kritCheckRelease  # Analyze release variant sources
./gradlew kritCheck         # Analyze `source`: src/main/kotlin and src/test/kotlin by default
```

On Android, the default `kritCheck` does not read `src/main/java` (where Android Studio's templates
put Kotlin), `src/androidTest`, or variant and flavor roots such as `src/debug`. Add the roots you
want to `source` (`source.from("src/main/java")`), or run the root project's `kritCheckAll`, which
reads every exported source set. With FIR on, a check leaves out the androidTest components' R
tasks only when its scanned paths overlap an exported source set and no androidTest root.

## Tasks

### `kritExportModel`

Exports resolved compile classpaths for krit. Each applied JVM, Android, or Kotlin
Multiplatform project
registers one `kritExportModel` task and writes one file under the build root's
`.krit/gradle-model/` directory. The root project's file is `_root.json`;
`:feature:login` writes `feature__login.json`. Running `gradle kritExportModel`
selects the task in every project where it exists through ordinary Gradle task-name
selection. No separate aggregate step is needed. Each export also deletes the file of a
project that left the build (removed from settings or renamed), so rerunning
`kritExportModel`, or one project's export alone, clears it. Only files this plugin wrote
for the same build root are deleted; other files in the directory stay. Each file contains that project's
entry, with external artifacts and project dependencies recorded separately. Schema 2
contains a `sourceSets` list (schema 1, written by older plugin versions, is the same
without each source set's `kotlin` object). JVM exports `main`, `test`, and (when enabled)
`testFixtures`. Android (`com.android.application`, `com.android.library`,
`com.android.dynamic-feature` and `com.android.test`) exports the selected production
variant plus available unit and instrumented test variants. A `com.android.test` module
(instrumentation, benchmark or baseline-profile tests) has only `main`, exported as kind
`main` with its `targetProjectPath` in `projectDeps`. Kotlin Multiplatform exports the `main` and `test`
compilations of JVM and Android JVM targets; other targets are skipped. Each compilation's
`sourceDirs` include the source sets it compiles through `dependsOn` (`commonMain`,
intermediate sets), read once configuration ends. An `androidTarget()` (with
`com.android.library`) exports its `<variant>`, `<variant>UnitTest` and `<variant>AndroidTest`
compilations; AGP 9's `com.android.kotlin.multiplatform.library` (`kotlin { android { } }`)
has a single variant, so its target exports `main`, `hostTest` and `deviceTest` (the last two
only when enabled, and told apart by AGP's compilation types) as `androidMain`,
`androidHostTest` and `androidDeviceTest`, with the Android boot classpath. A KMP test
compilation's `classpath` leaves out the project's own main outputs, which KGP adds as file
dependencies, so the export compiles nothing. To do that it resolves a copy of the test compile classpath
configuration, named `<configuration>Copy`, without those dependencies. Two limits follow. A repository
restricted with `content { onlyForConfigurations(...) }` to the original configuration's name does not serve
the copy, so the export fails to resolve the modules only that repository holds. With dependency locking on
for the configuration, the export resolves the configuration itself, since the copy has no lock state; it
then lists the configuration's file dependencies while Gradle builds the task graph, which fails for a file
dependency mapped from a task's output. Android exports the variant `krit.androidVariant` names (default
`debug`). With product flavors and no variant of that name, it takes a variant of that build type (`demoDebug`,
which has the androidTest component), then one of that flavor, then a debug build, then the alphabetically first.

Each source-set entry retains `name`, `platform`, `variant`, `sourceDirs`, `classpath`,
`bootClasspath`, and `projectDeps`, and adds `kind` (`main`, `test`, `testFixtures`, or
`androidTest`), `generatedSourceDirs`, `generatedClasspath`, `jvmTarget`, and `kotlin`: the
compilation's `languageVersion`, `apiVersion`, `optIn`, `freeCompilerArgs`,
`progressiveMode` and the Kotlin Gradle plugin's `pluginVersion`, each empty or `false`
when not configured (krit computes the effective values; see
[Kotlin compiler settings](../docs/kotlin-compiler-settings.md)).
An Android component also lists `namespace` and `resDirs` when AGP's Variant API reports them: the namespace as
AGP resolved it (one a convention plugin sets included; the test namespace for androidTest) and the res
directories of exactly its source sets (AGP's static ones). krit's R classes for an unbuilt checkout use
them instead of reading the build script and guessing source sets from the variant name.
`sourceDirs` excludes paths beneath the project's build directory; those registered
paths appear in `generatedSourceDirs` even before files exist. Each file also records
`rootDir` and `gradleUserHome`, the build root and Gradle user home it was exported
under. krit rebases paths under them when the model is read somewhere else (see
[CI recipe: skip Gradle](#ci-recipe-skip-gradle-when-the-build-has-not-changed)). Android generated
class jars are discovered best-effort from compile artifact views. A module's own R
jar is recorded at the path AGP's R task writes it to, predicted from AGP's version
and task names. A library's unit tests take their stub R jar (`generate<Variant>UnitTestStubRFile`),
or `process<Variant>UnitTestResources`'s with `unitTests.isIncludeAndroidResources`; an
application's or dynamic feature's take the tested variant's. A library with its Android resources
off has none for its production or unit-test components: `androidResources { enable = false }` on
AGP 9, `buildFeatures.androidResources = false` on AGP 8, or, left unset on AGP 8, the
`android.library.defaults.buildfeatures.androidresources=false` Gradle property. These settings are
read from the `android` DSL, so a per-variant override through the Variant API
(`HostTestBuilder.includeAndroidResources` in `beforeVariants`) is not seen. The export never lists the build directory, so building the R jar
does not invalidate the configuration cache. krit looks for the jar when it loads the
model, under AGP's other R-jar folder names too. Missing values
are empty lists or an empty `jvmTarget` string.

```kotlin
krit {
    exportModel = true       // default: this project's kritCheck depends on its kritExportModel
    fir = true               // default: run the FIR checker pass during kritCheck
    exportGenerated = false  // default: export declared paths without running code generation
    androidVariant = "debug" // default; choose another Android variant if needed
    exportTests = true       // default; false exports (and resolves) production source sets only
    resolvePlainPluginTwins = true // unset by default; see below
}
```

The export also resolves the plain twins of JetBrains' embeddable compiler plugin jars (the
Compose plugin's, for example) from the project's repositories, so krit-fir can load them. A twin
that does not resolve is left out without failing the export. Dependency verification
(`gradle/verification-metadata.xml`) changes this:

- Strict verification (the default mode) never resolves twins, even with
  `resolvePlainPluginTwins = true`, because Gradle keeps a rejected twin's failure for the whole
  build. An info line says so; `--dependency-verification lenient` or `off` allows them.
- Lenient verification resolves them only with `resolvePlainPluginTwins = true` or
  `-Pkrit.resolvePlainPluginTwins=true`.
- Without verification they resolve unless the setting is `false`. `false` never resolves them.

Gradle reads that file only at the build tree root (the root build's settings directory), so an
included build follows the root build's verification.

With `exportTests = false`, test sources that a scan still reads (`kritCheck`'s default
`src/test/kotlin`, `kritCheckTest`, `kritCheckAll`) get no classpath from the model, so FIR
gates them. Use it when the scans leave test sources out.
Set `exportModel = false` to run `kritCheck` without generating the model.
The task can still be run explicitly.
Set `fir = false` to pass `--no-fir` to `kritCheck` when FIR is unavailable.
`sourceDirs` and `generatedSourceDirs` come from the build's own source-set APIs: AGP's
Variant API for Android (`variant.sources.java.all` and `variant.sources.kotlin.all`,
AGP 8.0+), and the Kotlin plugin's `kotlin` and `generatedKotlin` source sets for JVM and
Kotlin Multiplatform. A Kotlin Multiplatform Android target gets both: an `androidTarget()`'s
`androidDebug` compilation also takes the Variant API roots of AGP's `debug` component, and the
Android-KMP plugin's `androidMain` those of its `androidMain` variant, which AGP creates after
the export is configured. Those include every root a generator registered with the build,
such as view binding and data binding, BuildConfig, AIDL, SQLDelight, Wire and KSP, so
the model lists generated roots even before they exist.

The roots carry the tasks that produce them. With `fir = true` (the default), every check
task (`kritCheck`, `kritCheck<Variant>`, `kritCheck<SourceSet>`, each by its own `fir`)
depends on the producers of each production source set's roots, plus the Android R-class
tasks and kapt stub tasks, so FIR compiles against generated code on an unbuilt checkout.
`kritCheckAll` runs them too when its own FIR is on: it then selects each project's model as
built by that project's producers, and the root project's own producers run before the root
scan. A `kritCheckAll` with FIR off runs none. `kritBaseline` runs them like `kritCheck`. The
tasks are generators, not the compile of the analyzed source set. KSP and kapt take their
compilation's classpath as an input, though, so in a multi-module build they can still bring in
the compiles of upstream projects. Test source sets' generated roots are
recorded but not produced, because their KSP/kapt runs against the compiled production
classes. Their R jars are produced, though: with test source sets exported (`exportTests`,
on by default), the check tasks also run `generate<Variant>UnitTestStubRFile` and
`process<Variant>AndroidTestResources`, which write R classes and compile nothing. A check whose
scanned paths overlap an exported source set and no androidTest root (the default `kritCheck`)
never reads an androidTest R jar, so it leaves out `process<Variant>AndroidTestResources`;
`kritCheckAll` always runs it.
Generated Android resources need no wiring of their own: AGP's R-class tasks
already depend on every `variant.sources.res` producer. Set `exportGenerated = true` to
run the same generators for `kritExportModel` on its own, so generated sources and
R-class jars exist on disk after export.

#### CI recipe: FIR on an unbuilt checkout

`./gradlew kritCheck` runs the generators FIR needs without compiling. To run krit from
the CLI instead, export with `exportGenerated = true` in the analyzed projects (for example
`krit { exportGenerated = providers.environmentVariable("CI").isPresent }`):

```bash
./gradlew kritExportModel          # runs generators only; no compile tasks
krit --fir -v . 2>&1 | grep -E 'FIR verdict|FIR gated'
```

The `FIR verdict` line counts authoritative and gated files, and each `FIR gated` line
names a file's first compile error. An `Unresolved reference` to a generated package
(`databinding`, a SQLDelight database package, `BuildConfig`) that remains means a
generator that registers its output outside the Variant API, or one that writes Java
sources, which the FIR check does not compile yet (#1626).

### `kritCheck`

Runs krit analysis on all configured Kotlin sources. Produces a SARIF report at `build/reports/krit/krit.sarif`. Wired into the `check` lifecycle automatically.

```bash
./gradlew kritCheck
```

### `kritCheckAll`

One krit scan of the whole build: a single krit process, and so a single FIR
session, over the build root, reading every project's `kritExportModel` output.
Registered on the root project by `dev.jasonpearson.krit.aggregate`, which the
[settings plugin](../krit-settings-plugin/README.md) applies automatically.
Without the settings plugin, apply it to the root project and list the projects:

```kotlin
// build.gradle.kts (root)
plugins { id("dev.jasonpearson.krit.aggregate") version "0.5.0" }

dependencies {
    kritAggregate(project(":app"))
    kritAggregate(project(":lib"))
}
```

Each project with the krit plugin publishes its model on a `kritModelElements`
variant, and `kritCheckAll` resolves them through these project dependencies.
That way it never reads another project's state, and it stays configuration
cache and Isolated Projects safe. A listed project without the krit plugin is
skipped. The root `krit { }` block configures the scan (config, baseline, FIR,
binary, reports). Reports go to `build/reports/krit/all/`. Each finding in the JSON
and SARIF reports names its project (`project`, `properties.project`), and the
reports count findings per project (`byProject`, see
[configuration](../docs/configuration.md)). `kritCheckAll` logs those
counts:

```
krit: findings by project
  :feature:login           3 (1 error, 2 warnings)
  :app                     1 (0 errors, 1 warning)
  (outside every project)  1 (0 errors, 1 warning)
```

The task is up to date until a model, or a Kotlin, Java, XML, Gradle, TOML or
`krit.yml` file under the root (outside `build/`, `.gradle/` and `.krit/`), changes.
`advanced.moduleShards` passes `KRIT_MODULE_SHARDS` to the scan
(`"auto"` or a worker count analyzes modules on several worker JVMs against their
built dependency jars; see [module sharding](../docs/module-sharding.md)). Unset,
krit compiles the whole repository in one session.

**Which task should CI use?** `kritCheckAll`. Per-project `kritCheck` starts one
krit process and FIR JVM per project, and compiles unbuilt upstream projects'
sources again for each dependent project. Keep `kritCheck` for single-module work.

### `kritFormat`

Applies krit auto-fixes to Kotlin sources. The fix level is controlled by the `fixLevel` extension property.

```bash
./gradlew kritFormat
```

### `kritBaseline`

Creates a baseline file that captures all current findings. Subsequent `kritCheck` runs with the baseline configured will only report new issues.

```bash
./gradlew kritBaseline
```

Then reference the baseline in your configuration:

```kotlin
krit {
    baseline = file("build/reports/krit/baseline.xml")
}
```

## Configuration cache and Isolated Projects

`kritCheck`, `kritCheck<SourceSet>`, `kritBaseline`, `kritFormat`, `kritExportModel` and
`kritCheckAll` store and reuse the configuration cache with Isolated Projects on
(`org.gradle.isolated-projects=true`), with no reported problems. TestKit tests in
`src/test` check each one in a multi-project build. Task actions read only their
own properties, and every location, such as the default SARIF report, is wired at
configuration time.

## FIR: JDK and krit-fir jar

FIR runs on a [Java toolchain](https://docs.gradle.org/current/userguide/toolchains.html),
not on whatever `JAVA_HOME` the Gradle daemon has. The default is a toolchain for
the newer of Java 21 (FIR's minimum) and the JVM Gradle runs on. A build whose
Gradle runs on JDK 17 then gets a JDK 21 from Gradle's toolchain detection or
provisioning. Pick another one with:

```kotlin
krit {
    fir { javaLauncher = javaToolchains.launcherFor { languageVersion = JavaLanguageVersion.of(25) } }
}
```

The krit-fir jar can be a normal Gradle dependency in the `kritFir` configuration.
Declare it to pin a version: `dependencies { kritFir("dev.jasonpearson.krit:krit-fir:0.5.0") }`.
It then resolves from the project's repositories, so offline builds, enterprise mirrors and
[dependency verification](https://docs.gradle.org/current/userguide/dependency_verification.html)
apply as for any other jar, and a pin that can't resolve fails the build. With
nothing declared, the plugin resolves `dev.jasonpearson.krit:krit-fir:<krit version>`
from the project's repositories when one of them has it. Otherwise krit downloads
the jar itself, as before: from GitHub or Maven Central, or from the mirror
`KRIT_JAR_REPOSITORY` names, and with that variable set the plugin leaves the
download to krit. With `advanced.binary` set there is no default (the binary's
version is unknown), and krit locates the jar that matches its own build. A
`KRIT_FIR_JAR` environment variable overrides all of these. The jar and the JDK
(its version and vendor, not its path) are task inputs. With `fir = false`,
neither is resolved.

Outside a `krit { }` block, `krit.fir` is the on/off switch; the options are
`krit.firOptions` (for example `krit.firOptions.javaLauncher`).

### Built project dependencies

By default, a per-project `kritCheck` with FIR has krit compile the sources of
every project the checked project depends on, transitively, as context. In a deep
build that repeats the same upstream compiles in every dependent check. Opt in to
resolve project dependencies from their compiled classes instead:

```kotlin
krit { fir { useBuiltDependencies = true } }
```

`kritCheck` then depends on the upstream compile tasks through the exported
source sets' compile classpaths (jars for JVM projects, AGP's
`android-classes-jar` for Android libraries), so those results come from the build
cache when available. krit compiles only the checked project's own sources, and
reads the upstream classes from `--gradle-project-outputs`. The classes are an
ABI-normalized input: an upstream change that keeps the ABI, such as a method body,
does not rerun the check. Projects of included builds are left to krit as
before. The classpath is the one Gradle compiles with, so
upstream implementation dependencies are not visible, as in a normal compile.
The extra FIR sessions krit splits off use the same outputs: the source-set
isolation recheck and the per-settings-group sessions. They take those jars ahead
of a `build/libs` or release `classes.jar` left by an older build.
This needs a krit release after 0.5.0.

### Shared FIR JVMs

krit keeps a FIR JVM warm between runs, but it starts one per source-dir set, so
the per-project checks of an N-project build used to leave N JVMs running (each
up to a quarter of memory). The plugin's `kritFirDaemonPool` build service has
the build's krit tasks share a small pool instead. Each task leases a slot for
its krit run (`KRIT_FIR_DAEMON_POOL`), and every request retargets that JVM to
the project at hand. The JVMs stay warm for later builds of the same root and
exit after 30 idle minutes.

```kotlin
krit {
    fir {
        maxDaemons = 2   // default: warm JVMs, and the most FIR tasks that run at once
        maxHeap = "4g"   // default: a quarter of memory per JVM
    }
}
```

`maxDaemons` is capped by `--max-workers`. Projects share a JVM only when they
agree on the JVM target, Kotlin compiler settings (including compiler plugins) and
the JDK, so a build that mixes, say, Compose and plain modules keeps one warm JVM
per slot and setting. `maxHeap` applies to the JVMs a run starts. Configure both the
same way in every project (for example from a convention plugin): the build
service takes them from the first project that applies krit. When the extension
turns FIR off, krit tasks don't use the pool and run without its limit; a single
task's `fir = false` skips the lease but still counts toward the limit. The pool
needs a krit release after 0.5.0; older ones ignore it.

#### CI recipe: skip Gradle when the build has not changed

A CI job that only needs the model can skip Gradle when no build input changed.
`krit gradle-model key` prints a key that hashes those inputs: settings and build
scripts, version catalogs, lockfiles, `gradle/verification-metadata.xml`,
`gradle.properties`, `local.properties`, the wrapper's Gradle version, and the `src/main`
sources of `buildSrc`, `build-logic` and every build nested under the root (any directory
with its own settings file, such as `includeBuild("gradle/plugins")`). It covers root-relative paths and file contents only, so
checkouts at different paths get the same key (`krit gradle-model key --list` shows the
files). Cache `.krit/gradle-model` under it, together with the Gradle user home's
dependency caches the model's jars live in, which `gradle/actions/setup-gradle` already
restores:

```yaml
- uses: gradle/actions/setup-gradle@<sha> # restores ~/.gradle/caches
- id: model-key
  run: echo "key=$(krit gradle-model key)" >> "$GITHUB_OUTPUT"
- id: model
  uses: actions/cache@<sha>
  with:
    path: .krit/gradle-model
    key: krit-gradle-model-${{ runner.os }}-${{ steps.model-key.outputs.key }}
- if: steps.model.outputs.cache-hit != 'true'
  run: |
    ./gradlew kritExportModel
    if [ ! -f .krit/gradle-model/inputs.key ]; then
      krit gradle-model key --write || echo "::warning::gradle model left unstamped"
    fi
- run: krit --fir .
```

A `kritExportModel` build that exports or finds up to date every model runs
`krit gradle-model key --write` itself, with the krit binary the krit tasks use
(`advanced.binary`, else the `advanced.toolVersion` release). The settings come from the
first project the plugin registers a model for, whether or not it sets `krit.exportModel`,
so set them the same everywhere. The command runs with the build's Gradle user home. An
offline build only uses a binary already downloaded. A build that exports nothing but finds
every model up to date also stamps a directory that has no stamp. A binary older than
krit 0.6.0, which has no `gradle-model key` command, is not run; the build says which
version it needs. If there is no binary, it is too old, or the command fails, the build
still succeeds and warns with the manual command, and the
model stays unstamped, so krit keeps its project-wide checks. The CI recipe above stamps by
hand for that case, so it never caches a model without a stamp.
Scan with the same krit version as `advanced.toolVersion`: a stamp written by another version
is treated as stale, which is safe and only costs the project-wide checks.
Set `krit.exportModel.writeStamp=false` in `gradle.properties` to turn this off, and run
`krit gradle-model key --write` yourself (Bazel or other manual flows keep it).

`--write` stamps the key, with the content hash of every file it covers, in
`.krit/gradle-model/inputs.key`. From then on krit compares the build with the stamp,
not with modification times (a restored model always looks newer). It re-hashes the
files the stamp lists, without walking the tree, and warns
`gradle model … is stale: <file> changed since it was exported` when one differs.
`kritExportModel` deletes the stamp whenever it rewrites a model. A model restored into another checkout path, or onto a machine with another
`GRADLE_USER_HOME`, still resolves. krit rebases paths under the recorded `rootDir` onto
the directory that holds `.krit/gradle-model`, and paths under a recorded
`gradleUserHome` that no longer exists onto `$GRADLE_USER_HOME` (default `~/.gradle`).
Missing jars (a Gradle cache that wasn't restored) produce the usual missing-classpath
warning. Rerun `kritExportModel` then.

The key doesn't cover inputs outside the build's files: environment variables or
system properties that build scripts read, plugins resolved through dynamic versions
without a lockfile, and included builds outside the root (`includeBuild("../shared")`).
A build that depends on those should add them to the cache key. A nested build that
isn't included, such as a sample, still counts as build logic: editing its sources
changes the key and costs one re-export. The stale check sees changes to the files the
stamp lists. A build file added later changes the key, so a cache keyed on it misses.

## Build cache

`kritCheck` and `kritCheckAll` are cacheable, and their cache keys are relocatable:
the same build checked out at another path (another CI agent, a developer machine)
reuses their entries. The exported model is keyed with its paths made location
independent (relative to the build root or the Gradle caches), so each source
set's classpath keeps its identity, and the jars it lists are keyed by content. A
dependency re-published at the same path, such as a SNAPSHOT, reruns the check. With FIR on,
the krit-fir jar and the FIR JDK are inputs too. `advanced.parallel` and `advanced.noCache`
are not inputs because they don't change the findings. Report paths are relative
to the project directory (the build root for `kritCheckAll`), so a replayed
report is valid in the new checkout.

Not keyed yet: for per-project `kritCheck`, upstream projects' sources and models,
unless `fir { useBuiltDependencies = true }` makes their compiled classes an input
(see [Built project dependencies](#built-project-dependencies)). A per-project
check reads the whole `.krit/gradle-model` directory. Use `kritCheckAll`, whose
key covers every project's model and sources, or clean the entries when an
upstream project changes.

## Binary Resolution

The plugin downloads the correct platform-specific krit binary from GitHub Releases and caches it in `~/.gradle/krit/`. Supported platforms: `darwin-arm64`, `darwin-amd64`, `linux-arm64`, `linux-amd64`, `windows-amd64`. To skip the download and use a local binary, set `advanced.binary` (see [Advanced / escape hatches](#advanced--escape-hatches) above).

## Requirements

- Gradle 8.0+
- JDK 17+ for the plugin's JVM 17 bytecode. FIR runs on a Java 21+ toolchain (see [FIR: JDK and krit-fir jar](#fir-jdk-and-krit-fir-jar)); set `fir = false` for Go-only analysis.
