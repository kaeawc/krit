### Fixed
- `LayerDependencyViolation` and `ModuleTemplateConformance` report a Bazel target at its `BUILD.bazel` (or `BUILD`)
  instead of a `build.gradle.kts` that a Bazel build does not have, in `krit_project_report` and in `krit_aspect`'s
  `--@krit//:scope=all` actions. The module graph model names the file (`buildFile`); Gradle modules are unchanged
  (#2232).
- `krit_aspect`'s per-target module graph and `krit_project_report`'s give a target the same edges: its JVM `deps`,
  `exports` and `associates` and what those export, transitively. The per-target graph took them from the owners of
  the deps' compile jars, which named the target that builds a jar (such as the `proto_library` behind a
  `java_proto_library`) and missed a target that only exports others, so a layer rule on an exports-only facade two
  levels down was not checked. A new analysis-only aspect collects the export labels, so no Krit action runs on the
  deps (#2232).
