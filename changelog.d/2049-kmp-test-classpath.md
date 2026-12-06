### Fixed
- Gradle plugin: `kritExportModel` no longer fails with "Querying the mapped value of ... before task ... has completed"
  when a KMP test compilation's classpath holds a file dependency mapped from a task's output. The export now resolves
  a copy of the test classpath configuration without the project's own outputs, so Gradle lists no files while it
  builds the task graph, and the jar's task runs before the export, as it does for a main compilation (#2049).
- Gradle plugin: `kritExportModel` exports a KMP test compilation whose classpath configuration uses strict dependency
  locking again. With locking on, it resolves the configuration itself instead of the copy, which has no lock state.
  A repository restricted with `onlyForConfigurations` to the original configuration does not serve the copy; the
  plugin README lists both limits (#2049).
