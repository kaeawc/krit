# Lint data generators

Android Lint keeps several tables in its jars and in the SDK. The rules in
`internal/rules` use generated copies so that krit reports what Lint does without
loading Lint at run time. Each generated file starts with `Code generated ... DO NOT EDIT`.

| Script | Output | Source of the data |
| --- | --- | --- |
| `regen-locale.sh` | `internal/rules/locale_data_gen.go` | `LocaleManager` in sdk-common: language and region names, relevant regions, alpha-3 to alpha-2 codes |
| `regen-tables.sh` | `internal/rules/lint_tables_gen.go` | `SystemPermissionsDetector`: protected permissions and the last API level at which apps could hold them |
| `regen-api-tables.sh` | `internal/rules/lint_api_tables_gen.go` | `ApiLookup` over the SDK's `api-versions.xml`: the API level of each `android.R.attr` attribute, and the superclass of each `android.view.View` subclass (`lintViewSuperclass`) |
| `regen-annotation-tables.sh` | `internal/rules/lint_annotation_tables_gen.go` | The annotations Lint reads from the classpath: androidx.webkit's `@RequiresFeature` APIs (from the AAR's `annotations.zip`) and `WebViewFeature` constant values, androidx.window's `@RequiresWindowSdkExtension` members (class files, read with ASM), `android.util.Half`'s `@HalfFloat` positions (the SDK's `annotations.zip`) and `PackageManager`'s `FEATURE_` names (`android.jar`) |
| `regen-sam-tables.sh` | `internal/rules/lint_sam_tables_gen.go` | The SDK's `android.jar`, read with ASM: its single-abstract-method interfaces and the removal methods `SamDetector` treats as removing an instance (a `remove`/`unregister`/`stop` name ending in `Listener`, or with a paired add method in its class) |

Run a script from anywhere; it needs a JDK and the Lint artifacts in the Gradle cache.
`LINT_VERSION` picks the Lint version (default 32.4.1). `regen-annotation-tables.sh` downloads the AARs from
Google Maven at pinned versions, androidx.webkit 1.18.0 and androidx.window 1.5.1 (`WEBKIT_VERSION`,
`WINDOW_VERSION`), and reads the newest SDK platform under `$ANDROID_HOME`; bump the pins together with the rule docs
that name them. `regen-sam-tables.sh` takes the path of an `android.jar`, otherwise the newest platform's; the
checked-in tables come from android-37.0, which also reproduces the `regen-api-tables.sh` attribute table.
`regen-api-tables.sh` also takes the path of an
`api-versions.xml` and otherwise uses the newest platform under `$ANDROID_HOME`. It resolves the Lint
command-line classpath with `lint-classpath.sh`, which uses the Gradle wrapper in `tools/krit-fir` (it needs
network access the first time) or the file named by `LINT_CLASSPATH_FILE`.

After regenerating, run `go test ./internal/rules` and review the diff: a new Lint or SDK release changes
messages and levels the rules report.

Other rule behavior was ported by reading detector bytecode (`javap -c -p -constants`) and checking it against
the Lint command line on small synthetic projects. Gradle projects cannot be compared that way because the
command line refuses them.
