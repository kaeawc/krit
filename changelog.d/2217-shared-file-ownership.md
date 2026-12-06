### Fixed
- With `--module-graph-model`, a use through a target that compiles some of another target's files counts only for the
  declarations in those shared files, so `ModuleDeadCode` now reports an unused or could-be-internal declaration in a
  file only its own target compiles. A file that a test target and a library target both compile is owned by the
  library, the first by label among library targets, so its findings name the library rather than the test (#2217).
