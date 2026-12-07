### Fixed
- `KRIT_MODULE_SHARDS=groups` no longer gates files that use a project of an included build. The Gradle model does
  not export such a project, so a settings-group unit got neither its sources nor a jar, while the merged session
  compiled its files with every other. A source set that depends on such a project, directly or through its model
  dependencies, now compiles the scanned sources outside every model project as context, and so do the residual units
  for those files (#2288).
