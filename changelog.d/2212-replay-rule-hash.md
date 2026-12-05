### Fixed
- A warm run that edited several Kotlin or Java files after a `krit.yml` edit, a rule-set change or a new krit version
  replayed the previous run's findings, computed under the old rules or config, for the files outside the edit.
  The affected-set replay now falls back to full dispatch when the rule hash, config, binary version, Gradle library
  inputs, library facts or Kotlin compiler settings differ from the previous run's, not only the XML inputs (#2212).
