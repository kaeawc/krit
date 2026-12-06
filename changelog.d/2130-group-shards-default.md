### Changed
- Settings-group shards are the default for `--fir` scans of Gradle builds: an unset `KRIT_MODULE_SHARDS` now
  selects `groups`, so each file is FIR-compiled once instead of in the merged whole-repository compile and again in
  its settings group's session. `KRIT_MODULE_SHARDS=0` keeps the whole-repository flow (merged compile, settings
  split and duplicate-declaration recheck), and `merged`, `isolate`, `auto` and a worker count keep their meaning.
  Scans without `--fir`, and scans where the shards do not apply, run the whole-repository flow as before (#2130).
