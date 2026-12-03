### Fixed
- Bazel: a rules_kotlin target with `associates` is FIR-checked the way rules_kotlin compiles it. `krit_aspect`,
  type-aware `krit_test` and the exported model put each associate's class jar on the classpath in place of its
  compile jar and list it in the source set's new `friendPaths`, which krit-fir passes as `-Xfriend-paths`. A file
  that uses an associate's `internal` declaration is no longer gated with `Cannot access` or `Unresolved reference`,
  also when ABI jars strip internal declarations (`experimental_treat_internal_as_private_in_abi_jars`) (#1731).
