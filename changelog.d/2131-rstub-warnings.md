### Fixed
- R stub warnings, such as a stub that could not be written because `KRIT_HOME` is unusable, now reach the LSP's log
  and oracle-only module-shard runs (`KRIT_MODULE_SHARDS`), not only the CLI's FIR preflight. A module-shard run also
  logs under `-v` which modules got no stub and why (#2131).
