### Changed
- R stubs for unbuilt Android modules now include the res of the compiled variant's build type, flavors and flavor
  combinations (`src/<buildType>/res`, `src/<flavor>/res`, `src/<flavorCombo>/res`), named from the model's variant; a
  model without a variant keeps main's res and the res beside its source roots. The model has no flavor or build-type
  names, so the sets come from splitting the variant name on camelCase words: a flavor whose name starts another
  flavor's (`free`, `freeTier`) adds the shorter one's res too, which can hide an unresolved `R` reference but never
  reports a false one. A non-XML file in a `values` dir declares nothing, and a resource whose field name is not a Java
  identifier is left out of the stub. A layout that cannot be read keeps its
  `R.layout` field. A warm model load no longer re-hashes res XML files whose size, mtime and (on macOS and Linux) ctime
  match the last read and whose mtime is older than the second of that read. FAT's 2-second mtime and a network file
  system's clock skew can still hide a same-size edit until the next process (#2131).
