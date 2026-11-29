### Added
- `--perf` reports the Kotlin same-line-body repair as a `kotlinBodyRepair` entry: the files that needed a repair
  re-parse, the re-parses, and how many were kept or discarded, so a parser regression or a pathological file is
  visible instead of hiding inside the parse time (#1916).
