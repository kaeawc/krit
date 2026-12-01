### Fixed
- A warm run no longer replays a stale finding for a file that resolves through a declaration another run edited. A CLI
  run and a daemon scan, or two spellings of one scan root, share the per-file analysis cache but not the findings
  bundle. When one refreshed the cache after an edit to a typealias, the other merged the bundle's older rows for the
  alias's users (`DoNotCallViewToString` on `fun KV.f() = toString()` after `typealias KV = KView?`) and reported
  what a cold run does not. The bundle's manifest now records each file's resolver-visible declarations, and a run
  whose own differ re-runs the files that resolve through them (#1971).
