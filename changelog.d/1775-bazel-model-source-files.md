### Fixed
- Bazel `export_model` lists each target's own source files (`sourceFiles`), and the FIR settings-group split and
  krit-fir compile exactly those, so targets that share a package directory keep their own Kotlin settings
  (`kotlinc_opts`, compiler plugins) outside Bazel instead of being gated on the merged session's errors (#1775).
