### Fixed
- `RemoteViewLayout` reads another module's layout only from a module the caller depends on through local, non-test
  project dependencies, as Lint's `LOCAL_DEPENDENCIES` scope does, instead of from every module with a layout of that
  name. Module ownership comes from the Gradle module graph, so a caller in a custom source directory keeps its own
  layout. The module graph is part of the cache key (#1913).
