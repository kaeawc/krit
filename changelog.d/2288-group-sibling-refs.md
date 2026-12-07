### Fixed
- `KRIT_MODULE_SHARDS=groups` no longer gates files that use a project of an included build. The Gradle model does
  not export such a project, so a settings-group unit got neither its sources nor a jar, while the merged session
  compiled its files with every other. A source set that depends on such a project, directly or through its model
  dependencies, now compiles the scanned sources outside every model project as context, and so do the residual units
  for those files, within the context limit (a unit's dependency sources counted) and, for the residual units, the
  memory gate. A directory of loose sources that holds a `build/` or `out/` directory is not used as such a root (#2288).
- `KRIT_MODULE_SHARDS=groups` now counts the context sources of a settings-group unit, and of a residual unit, in the
  memory gate and the shard balancing. A group unit counted none, and a residual unit only part of its template's (#2288).
