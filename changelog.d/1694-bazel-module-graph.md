### Fixed
- Module-aware rules such as `ModuleDeadCode` now run in `krit_project_report`. Its action sees no BUILD files, so
  module discovery found no modules there. The rule now writes the graph of its Bazel targets and passes it with the new
  `--module-graph-model FILE` flag: one module per target, owning its own sources, with edges from its deps and through
  the `exports` of its deps, so a target that only exports others keeps the edges through it. The file is an action
  input and, with the working directory its relative paths resolve against, part of krit's findings cache key; a warm
  run reads it too. Two targets in one package are two modules, so a declaration a sibling
  target uses is not reported as could-be-internal, and a file several targets compile counts the uses through each
  of them, and its calls count in each. A file no target lists belongs to no module. `--delta` passes the model to its base scan, and fails when it cannot. Without the flag krit discovers modules as before.
  `ModuleDependencyCycle` still reports nothing on Bazel graphs, by design: Bazel rejects target cycles itself (#1067)
  (#1694).
