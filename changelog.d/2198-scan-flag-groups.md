### Changed
- The scan verb's cache flags and timing/profiling flags live in their own flag groups, and the daemon's
  analyze-project request carries them as embedded `CacheOptions` and `ProfileOptions`, so a new flag of either
  feature edits only its group instead of the shared scan flags, request and serve field lists. The request's JSON
  is unchanged (#2198).
