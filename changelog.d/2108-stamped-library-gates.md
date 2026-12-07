### Fixed
- `UseKtx`, `RequiresFeature`, `RequiresWindowSdk`, `InvalidUseOfOnBackPressed`, `WatchFaceForAndroidX` and
  `AppCompatResource` decide by the resolved compile classpath of the file's module when the Gradle model carries a
  stamp from `krit gradle-model key --write` that matches the build's current inputs: every settings, build and
  version catalog file and every build-logic source, so an edit or a new file in any of them since the stamp counts.
  Before, a library any module declared counted for every module. Without a stamp, or with a stale one, the rules
  keep the project-wide check of every module's declared dependencies, and the cache keys are unchanged. A module
  whose classpath certainly lacks the library is not reported. The first five rules also report a module whose
  classpath path proves the library present though no build script declares it, such as a library that arrives
  through another one. `AppCompatResource` only removes findings: it drops its `app:` advice for a menu in a module
  whose classpath certainly lacks appcompat, and its `android:` advice for one whose classpath proves appcompat. A
  resource directory that another module's build script also declares counts the libraries of both modules, and one
  that a build script may declare through a variable keeps the project-wide check. The project-wide check also stays
  for a file the model does not cover (including a file of an Android variant, flavor or build type the model does
  not hold), for a source directory more than one project compiles, when a classpath jar's path names the library
  without proving its group, when the settings script includes another build (an `includeBuild` outside
  `pluginManagement`) or the classpath lists a project the model has no project for, and when a build script of the
  file's module, of a project it depends on, or of the build root declares the library but the classpath lacks it.
  On Android the export lists AARs as extracted jars, which name no group, so presence there still comes from the
  declared dependencies. A Kotlin Multiplatform platform artifact (`navigation-runtime-android`) counts as its
  library. A Bazel model keeps the project-wide check (#2108).
  The stamp's inputs now also include every TOML file under a `gradle/` directory, any catalog file the settings
  import (`from(files(...))`, also outside the root), `versions.properties`, and the Gradle user home's
  `gradle.properties`, `init.gradle(.kts)` and `init.d` scripts, and any file a script applies with `apply from`
  from a literal path inside the root, so the stamps of older versions are stale. The rules keep the project-wide
  check when any stamp input (a `gradle.properties`, build script, catalog or build-logic source) holds a dynamic,
  range, `latest.` or `-SNAPSHOT` version anywhere, not only in a dependency coordinate (a build script's own pinned
  `version = "..."`, a properties file's `version` and `VERSION_NAME` keys, a `+` inside a value that is not a
  version, and a bare `"-SNAPSHOT"` literal excepted; a `+` before `@ext` or `:classifier` counts), or `mavenLocal()`, or the settings import a catalog by an expression, because those
  re-resolve with no input change, and `--verbose` names the input that did it; when a script applies one from outside the root, from a URL, or by an
  expression; when a `pluginManagement` `includeBuild` names a build outside the root, or one
  that is not a plain string or has no settings script of its own (other than `buildSrc` and `build-logic`); and, for
  resource files, when build logic (buildSrc, an included build, a script plugin or an init script) declares a
  resource directory or a module adds one through the Variant API (`res.addStaticSourceDirectory`). `kritExportModel`
  leaves `export.partial` in the model directory whenever it rewrites a model, and a build that exports or finds up
  to date every model there removes it (each build counts only its own tasks, so an included build's marker stays
  until that build's models are exported); `krit gradle-model key --write` refuses to stamp while it is there. A daemon
  keeps the stamp inputs' hashes by size, modification time and inode, so a warm run reads only the inputs that
  changed. Known limit: a `dependencySubstitution` in the same build that replaces a library with one of its own
  projects, brought in through a third-party library, is not seen; the export does not list transitive project
  components, so a module the substitution reaches may still be judged by a classpath without that library.
