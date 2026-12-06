### Fixed
- When the marked project root moves between nested markers for the same scan paths (a VCS marker added in a module
  inside another marked checkout), caches whose location does not follow the root no longer replay findings whose rule
  excludes matched paths relative to the earlier root (#1855). These caches changed:
  - An explicit `--cache-dir` file: its name now also hashes the marked root, spelled relative to the enclosing
    repository when the directory is that repository's `.krit/cache` and absolute otherwise; a `--cache-dir` inside
    the marked root's own state directory keeps its name. After upgrading, a `--cache-dir` outside that directory
    misses once and leaves its old `krit-<hash>.cache` file behind.
  - The unified store's incremental entries: each key now folds in the file's path relative to the marked root, so
    workspaces at different absolute paths sharing a `--store-dir`, and a checkout moved whole, still hit. Existing
    entries under a marked root miss once.
  - The daemon's Android findings disk cache (all entries, the project and Gradle bundles included) and its whole-run
    findings bundle: their rule hash now folds in the marked root relative to the daemon's repository when the two
    differ, and the daemon's in-memory Gradle findings cache keys on the marked root.
  The default `.krit/cache`, the one-shot CLI's Android findings cache and findings bundle, and the shared rule hash are
  unchanged: they already live under the root's state directory and stay the same across scan sets.
  The daemon's cross-file findings cache is not covered yet (#2238).
