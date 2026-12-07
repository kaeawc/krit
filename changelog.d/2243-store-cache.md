### Added
- `KRIT_STORE_CACHE=1`, an experimental switch that is off by default, keeps the per-file analysis cache's findings in
  the unified store (`--store-dir`, else `.krit/store` under the project root) for CLI and daemon scans. Before, the
  store was wired in only for the type oracle, so `--store-dir` never changed how scans used the per-file cache. With
  the switch on, `--clear-cache` empties that store too. Known limit: store entries are never pruned, so the store
  gains one entry per file content and rule set. Scans without the switch are unchanged (#2243).
