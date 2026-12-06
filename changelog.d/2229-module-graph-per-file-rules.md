### Fixed
- `DenyListedApi` now checks the module graph in real scans: a same-package declaration in a module the caller does
  not depend on, directly or through other modules, no longer hides a deny-listed call. Before, only the Android
  phase passed the graph to rules, so per-file rules never got it. File scans read the graph of the build above
  them too. When `DenyListedApi` is active, the per-file cache, the findings bundle and the cross-file findings
  cache are keyed on the graph's modules and dependency edges, so a warm run after a build file adds or removes a
  dependency reports what `--no-cache` does, on the CLI and through the daemon. With the rule off, cache keys stay
  the same. With `--module-graph-model`, the keys also follow the model file, so moving a file to another target
  invalidates them (#2229).
- `DenyListedApi` treats Bazel test folders (`javatests/`, `kotlintests/`, `javatest/`, `kotlintest/`), a `test/`
  folder directly under the module's folder (when a module graph is known) and test paths added in the config as test
  code. Main code in modules named like `test-utils` or `benchmark` still shadows for the modules that depend on it.
  When no project root is recorded, a folder above the project whose name looks like a test source set no longer
  makes every file test code (#2229).
