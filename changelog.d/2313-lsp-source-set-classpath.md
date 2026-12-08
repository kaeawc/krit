### Changed
- LSP FIR diagnostics now compile an open file against its own source set's classpath and the classpaths of the
  project dependencies it compiles with, and apply only that source set's Kotlin compiler settings, under both
  `.krit/gradle-model` and `.krit/bazel-model`. Before, every file used the union of every module's classpath and
  settings, so a file could resolve types from a module it does not depend on. Files outside every source set keep
  the whole model's classpath. The compile context of each source set is cached until the model files change or a
  missing classpath jar appears (#2313).
