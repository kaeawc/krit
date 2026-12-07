### Changed
- The FIR coverage workflow's Gradle vs Bazel findings parity check now loads a Kotlin custom rule jar on both sides and is required. `playground/fir-coverage-android/rules` builds one rule source with the Gradle `kritRuleJar` (loaded by `kritCheckAll` through `kritCustomRules`) and with `krit_rules_library` (passed to `krit_aspect` as `--@krit//:custom_rules=//rules`). The check fails on any finding only one build reports, on a required rule with no finding on both sides, and on a stale entry in `ci/findings-parity-allowlist.json`, where known differences are listed with a reason. `scripts/fir-coverage-parity.sh` runs the same check locally (#2140).

### Fixed
- The Gradle plugin's `kritCheck` and `kritBaseline` tasks now run after the `kritExportModel` of every project in
  their compile classpaths and of a `com.android.test` module's tested app, unless that project sets
  `exportModel = false`. A cold `./gradlew kritCheck` could scan a project before its dependency projects' models were
  written, so FIR compiled it without their sources and gated files with "Unresolved reference" errors. The wait adds
  no compile task, a KMP project's own main compilation included (#2140).
