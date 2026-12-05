### Fixed
- With `--module-graph-model`, `ModuleDeadCode` no longer reports declarations in a file no target lists, such as one
  only `krit_project_report`'s `srcs` names: the file belongs to no module, and its calls still count as uses. A call
  from a file that the declaring target also compiles no longer counts as a use by another target, so a call between
  two files both targets compile keeps its could-be-internal finding. A broken model warns that module-aware rules are
  skipped only when one is active. With a module-aware rule active, `--delta` now warns that its base-ref scan reads
  this checkout's model, so a module finding caused by removing a file or a deps edge is not reported as new (#2217).
