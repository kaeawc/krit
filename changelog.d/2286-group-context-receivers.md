### Fixed
- `--fir` no longer gates every file of a source set whose Gradle model passes `-Xcontext-receivers` (or
  `-XXLanguage:+ContextReceivers`). The embedded Kotlin 2.4 compiler rejects context receivers with a sourceless error,
  so the settings-group shards gated those files while the merged session, which dropped the flag, did not. The flag
  is now reported and left out for every compile, so both modes analyze the same files (#2286).
