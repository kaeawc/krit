### Fixed
- The incremental FIR snapshot is no longer dropped when a file with a compile error breaks the backend for a file
  without one (#2205). A clean file whose declaration has a type inferred from an unresolved type is left out of the
  backend up front, since its metadata cannot be serialized. A metadata crash that names only a source element is
  traced to its file, which is left out and retried. When a compiler plugin's IR generation extension fails without
  naming a file, for example a DI plugin that looks up the generated factory of a class in a left-out file, the
  backend runs once more without every file that refers to a left-out file: by a frontend lookup, a class supertype
  (including one a plugin generates) or a class literal in a class-level annotation. The IR extensions still run, so
  the metadata they write, such as contribution hints, stays in the snapshot for slices to read. A plugin whose IR
  reaches a declaration in any other way is not followed, and the snapshot is dropped as before. A dropped partial
  snapshot's reason, in `--perf` and the warning, now says which files were left out and why the retries stopped.
