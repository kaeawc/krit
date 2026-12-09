### Fixed
- `krit --fir <paths>` and the LSP compile against the same context. That is the classpath of the scanned source
  sets and their dependencies, and the Kotlin settings and JVM target of the scanned source sets alone. Before, the
  CLI used the whole model's classpath and settings, and both used the model's highest JVM target, so a JVM 11
  module resolved JDK 21 APIs. A scan of the repository root still covers every source set, and a file in a
  directory several Bazel targets share selects only the target that lists it (#2313).
