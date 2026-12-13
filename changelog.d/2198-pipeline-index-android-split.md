### Changed
- `internal/pipeline/index.go` and `internal/pipeline/android.go` are split by concern into smaller files in the same
  package (oracle, code/module index builds and module shards; resource scans, manifest, resource-source, RTL and
  providers), with no logic change, so no file under `internal/pipeline` exceeds ~1,500 lines (#2198).
