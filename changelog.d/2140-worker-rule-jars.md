### Changed
- Bazel: a persistent worker runs the Kotlin custom rules of every action it serves in one krit-fir host, which loads
  each rule jar once and reloads it when the jar's SHA-256 changes, instead of starting a JVM per action. Targets with
  different `custom_rules` share the host; without workers each action still starts its own (#2140).
- Bazel: the worker's custom-rule host is replaced when a classpath jar it compiled against is rebuilt at the same
  path, so `NEEDS_RESOLVER` rules never see the old classes (#2140).
