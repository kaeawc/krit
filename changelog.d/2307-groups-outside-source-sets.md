### Fixed
- `KRIT_MODULE_SHARDS=groups` checks a Kotlin file the FIR pass requests outside every source directory, such as a
  `spotless/` license template, in a residual unit, as the merged compile does, instead of reporting it as not checked
  (#2307).
