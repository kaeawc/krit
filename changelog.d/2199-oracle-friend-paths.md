### Fixed
- Type oracle and FIR check daemons now start with the source set's friend jars (Bazel `associates`), passed to
  krit-fir as a new repeatable `--friend-path` flag. The first check request that carries the same `friendPaths` no
  longer rebuilds the analysis session, and compiles that use an associate's `internal` declarations now record their
  incremental snapshots. A krit-fir jar that predates the flag starts without the friend jars and krit warns once
  (#2199).
