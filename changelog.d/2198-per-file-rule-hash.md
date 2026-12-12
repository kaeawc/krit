### Changed
- The per-file analysis cache's rule hash is now composed in one function, `perFileRuleHash` in
  `internal/pipeline/project_fingerprint.go`, shared by hosted runs and the index phase. A new cache input is
  folded in there once instead of in three copies across two files (#2198).
