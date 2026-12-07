### Fixed
- LSP rename of a method now edits the callee name at every call site. It used to write the new name at the start of
  the call expression, so renaming `load` turned `repo.load()` into `fetcho.load()`. Rename finds the callee in each
  file's current text (the open buffer, or the file on disk) for qualified, safe, chained, multi-line, infix and
  unqualified calls, and refuses the rename with the file and line when a recorded call no longer names the old
  symbol (#2318).
