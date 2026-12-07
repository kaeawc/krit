### Fixed
- LSP rename of a method now edits the callee name at each call site it has a record for. It used to write the new
  name at the start of the call expression, so renaming `load` turned `repo.load()` into `fetcho.load()`. Rename
  finds the callee in each file's current text (the open buffer, or the file on disk) for qualified, safe, chained,
  multi-line, infix, generic, unqualified and trailing-lambda calls. It requires each call to start and end at the
  bytes the oracle recorded, and refuses the rename with the file and line when a recorded call no longer names the
  old symbol, or when a file may have changed after it was indexed (#2318). The error says what clears it: retry once
  a pending edit is indexed, save an open buffer that differs from the indexed file, or, for a file changed on disk,
  wait for the editor to report the change.
- The LSP now watches `.kt`, `.kts` and `.java` files and removes the index records of a file changed outside the
  editor, including changes reported while the startup index builds. Rename does not yet re-index such a file, or a
  file edited in the editor whose records the refresh removed, so it skips the call sites in that file until the
  next full index.
- The LSP percent-encodes the `file://` URIs it builds, and rename finds open buffers whose client URI is
  percent-encoded, such as a path with a space or a Windows `file:///c%3A/...` URI.
