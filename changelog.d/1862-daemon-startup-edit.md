### Fixed
- A daemon started from a subdirectory no longer serves stale findings for a file edited right after it starts,
  before its watcher covers the tree. The fix shipped in #2161; a regression test now reproduces the case
  deterministically (#1862).
