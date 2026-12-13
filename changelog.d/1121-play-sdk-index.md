### Added
- `krit play-sdk-index fetch|status|check` reads the Google Play SDK Index, the data behind Android Lint's
  `PlaySdkIndex*`, `OutdatedLibrary` and `RiskyLibrary` checks. Downloads happen only on request; the snapshot is
  cached with its SHA-256 and a TTL, `--offline` reads the cache only and warns when it is stale, and `--snapshot`
  reads a vendored copy hermetically. `check` matches version catalog entries and build-script dependencies and
  reports each on its declaring line (#1121).
