### Fixed
- `krit --fir <paths>` and the LSP compile against the same context. That is the classpath of the scanned source
  sets and their dependencies, and the Kotlin settings and JVM target of the scanned source sets alone. Before, the
  CLI used the whole model's classpath and settings, and both used the model's highest JVM target, so a JVM 11
  module resolved JDK 21 APIs. A scan of the repository root, or of paths in no source set, still uses the whole
  model (#2313).
