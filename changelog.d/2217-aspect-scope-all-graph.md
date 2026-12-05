### Changed
- `krit_aspect` with `--@krit//:scope=all` now gives each target's action a module graph of the target and the targets
  it compiles against (`--module-graph-model`), so module-aware rules that read only a module's own files and
  dependencies, such as `LayerDependencyViolation`, run per target. Rules that need a module's consumers or the whole
  build, such as `ModuleDeadCode`, are skipped there and stay in `krit_project_report`. The default `file` scope is
  unchanged (#2217).
