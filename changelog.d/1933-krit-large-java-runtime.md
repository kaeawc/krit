### Fixed
- Bazel: `krit_aspect` resolves the Java runtime toolchain inside the `krit_large` exec group, like the krit binary,
  so a large target's action that runs on another execution platform gets that platform's `JAVA_HOME` (#1933).
