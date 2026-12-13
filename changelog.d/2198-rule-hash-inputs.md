### Changed
- The run options that key the per-file analysis cache (config, `--editorconfig`, `--no-type-oracle`,
  `--module-graph-model`) are grouped in one `pipeline.RuleHashInputs` struct, embedded in `ProjectArgs` and handed
  to the index phase whole, so a new cache input from a flag is one field and one fold in
  `internal/pipeline/rule_hash_inputs.go` instead of fields on both `ProjectArgs` and `IndexInput`. Rule hashes are
  unchanged (#2198).
