### Fixed
- LSP rename of a method across the workspace now edits the method's declaration too, exactly once, in its open
  buffer or in the file on disk. It finds the declaration by its fully qualified name in the declaring file's current
  text, with the same freshness checks as call sites, and refuses the rename when that file cannot be read, does not
  declare the name, or declares it more than once (overloads, which the index cannot tell apart) (#2320).
- LSP find-references now reports each call at the callee name (`load` in `repo.load()`) instead of the start of the
  call expression, and each source declaration at its name, using the same lookup as rename. A reference still in the index
  in a file rename would refuse keeps the position the index recorded; calls of a file whose records the index
  dropped are omitted from find-references.
- LSP rename now refuses, naming the files, when the index removed the records of a file that used the symbol (after
  an edit refresh, or a change outside the editor) and has not indexed it again. It used to skip that file's calls
  silently. Rename works again after the file is indexed again, for example after the next full index.
