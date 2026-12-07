### Fixed
- LSP rename of a method now edits the callee name at every call site. It used to write the new name at the start of
  the call expression, so renaming `load` turned `repo.load()` into `fetcho.load()`. Rename finds the callee in each
  file's current text (the open buffer, or the file on disk) for qualified, safe, chained, multi-line, infix, generic
  and unqualified calls. It requires each call to have the byte span the oracle recorded, and refuses the rename with
  the file and line when a recorded call no longer names the old symbol, or when a file changed after it was indexed
  (#2318).
- The LSP percent-encodes the `file://` URIs it builds, and rename finds open buffers whose client URI is
  percent-encoded, such as a path with a space or a Windows `file:///c%3A/...` URI.
