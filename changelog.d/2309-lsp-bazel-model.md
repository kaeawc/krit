### Added
- `krit-lsp` warns once when a Bazel workspace has no `.krit/bazel-model`, cannot read it, or the model lists classpath
  jars that are gone, and names `bazel run @krit//:export_model -- //...`. A change to a BUILD, `MODULE.bazel` or
  `.bazelrc` file or to the model directory re-reads the model classpath and re-runs the check (#2309).
