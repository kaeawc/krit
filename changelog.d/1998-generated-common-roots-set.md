### Fixed
- FIR: a generated root of a Kotlin Multiplatform common source set is judged on its own path and against the Gradle
  model's generated roots, which Go now sends in every check request and keys into the FIR check cache. An
  out-of-tree root (`--generated-srcjars`, a build directory outside the project) or an empty one no longer changes
  which roots compile as common (#1998).
