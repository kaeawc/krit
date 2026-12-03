### Changed
- `krit --fir` with a Gradle model starts the settings-group sessions as soon as the check request is known, so they
  compile while the type oracle's merged compile does instead of after it. Verdicts are merged exactly as before; the
  early result is used only for a byte-identical request whose sessions all finished over unchanged sources (otherwise
  the split reruns after the merged check), and the split runs after the merged check, as before, when the merged
  check's JVM heap (the type oracle's, from `KRIT_ORACLE_EXTRA_JVM_ARGS`, when the check rides on it) and the worker
  heaps do not fit in three quarters of the available memory, or with `KRIT_FIR_SPLIT_CONCURRENT=0`. `--perf` reports
  the order and the time the pass waited on the `firSettingsSplit` entry (#2130).
