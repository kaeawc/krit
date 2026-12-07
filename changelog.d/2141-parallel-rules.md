### Changed
- Breaking for custom rule authors: krit-fir checks the files of a custom-rule batch on several threads, the smaller
  of 4 and the CPU count, so `KritRule.check` can run on one rule instance for several files at once. Rules must be
  thread-safe and keep no shared mutable state (fields, companion objects, top-level properties); one that does can
  report findings against the wrong file. Findings keep the order of the scanned files. `KRIT_CUSTOM_RULE_THREADS=1`
  checks one file at a time, and another positive number sets the thread count (#2141).
