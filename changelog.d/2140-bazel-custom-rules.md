### Added
- The Bazel module loads Kotlin custom rules: `--@krit//:custom_rules` for `krit_aspect` (and `krit_project_report`),
  and a `custom_rules` attribute on `krit_test` and `krit_project_report`, taking a `kt_jvm_library`, `java_library`,
  filegroup or `.jar`. The rule jars are inputs of every krit action. Per-target actions run the file-scope custom
  rules and `krit_project_report` the ones declaring `NEEDS_CROSS_FILE` or `NEEDS_MODULE_INDEX` (#2140).

### Fixed
- `--only-scope` and `--exclude-scope` filter Kotlin custom rules too: one declaring `NEEDS_CROSS_FILE` or
  `NEEDS_MODULE_INDEX` is project scope, every other one file scope (#2140).
- `--custom-rule-jars` works when every scan path is a file outside a `kotlin/` or `java/` source directory, instead
  of failing with "no Kotlin source directories found". The krit-fir host then compiles exactly those files, not
  their directories (#2140).
