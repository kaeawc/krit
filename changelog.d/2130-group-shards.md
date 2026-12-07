### Added
- `KRIT_MODULE_SHARDS=groups`, an opt-in mode for `--fir` scans of Gradle builds whose source sets compile with
  different settings. Each settings group compiles once on the module worker JVMs, plus one unit with the merged
  session's settings for every other source set. Those compiles produce the type oracle and the FIR check, so no
  whole-repository compile runs, the settings split does not recheck the groups, and each file is FIR-compiled once
  (the duplicate-declaration recheck still runs for the files it gates). A file a group session gates stays gated,
  where the default flow keeps the merged session's answer for it. When the mode cannot apply (no settings group
  differs, a multiplatform source set, dropped dependency context, too many files without facts, the memory gate
  or units too large for a worker's heap when it compiles one per thread, a worker error, or no `--fir`), the scan runs the default flow and `-v`
  logs why. Files no model source set owns compile with the merged session's settings and classpath, and an unchanged rerun
  reuses the cached units without a merged FIR compile. `--perf` shows a `moduleShardsGroups` entry with
  the units and `oracleJvmLaunched: 0`, and `firSettingsSplit` with `rechecked: 0` (#2130).
