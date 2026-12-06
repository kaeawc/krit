### Added
- `--base-module-graph-model FILE`: with `--delta` and `--module-graph-model`, the base-ref scan reads the base
  revision's module graph model, so a module finding that a removed deps edge or files moved to another target cause
  is reported as new (#2217).

### Changed
- `--delta` with `--module-graph-model` warns that the base scan reads this checkout's graph only when a build file
  changed since the base ref and no `--base-module-graph-model` was given. A deleted file's finding was already new: the
  base scan counts its calls as uses (#2217).
