### Fixed
- With `ExportedPreferenceActivityManifest` active, the manifest cache keys cover the `PreferenceActivity` facts the
  rule reads from the sources, not every source file's bytes, when the run parsed every source. A build-script edit
  now re-runs the manifest rules of its own module only, and a source edit that changes no class declaration re-runs
  none. A warm run that parsed only its cache misses now derives the facts from the whole source set the run has (the
  Kotlin files, and the Java files when the run parses Java), so it no longer drops findings for activities whose
  `PreferenceActivity` base class is in an unchanged Kotlin file. A run that does not parse Java still does not see
  Java subclasses, as before. A class declared in more than one source set now counts as a `PreferenceActivity`
  subclass when any of its declarations is one, whatever order the files are read in (#2223).
