### Changed
- Rules register themselves from a `func init()` in their own file. The central lists in `meta_index.go`,
  `registry_bootstrap.go` and `registry_android_lint_ports.go` are gone, so adding a rule no longer edits a file shared
  with every other rule PR. `api.Registry` is sorted by rule ID after registration, so `krit --list-rules` now prints
  rules in ID order (#2193).
