### Fixed
- Bazel: `krit_aspect` builds the Java runtime of its `krit_large` actions in that exec group's own execution
  configuration, like the krit binary, so a large target's action that runs on another execution platform gets that
  platform's `JAVA_HOME`, and `--tool_java_runtime_version` still picks the JDK (#1933).
