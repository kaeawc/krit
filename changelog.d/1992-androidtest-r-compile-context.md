### Fixed
- Gradle plugin: with FIR on, a `kritCheck` or `kritBaseline` whose scan reads an androidTest root again runs that
  component's R task when the root comes from a task-level `setSource(...)`, a symlink, or a Variant API root, and when
  its source matches no exported source set (the scan then compiles the whole model) (#1992).
