### Changed
- The CLI and the daemon each fill the per-file cache key options (`pipeline.RuleHashInputs`) in one function,
  `ruleHashInputs` in `internal/cli/scan/rule_hash_inputs.go` and `internal/cli/serve/rule_hash_inputs.go`, so a new
  flag-sourced cache input no longer edits the `ProjectArgs` literals in `runner.go`, `analyze_project.go` or
  `strict_verify.go` (#2198).
