### Fixed
- Library facts resolve version-catalog aliases across separators: Gradle reads `-`, `_` and `.` in an alias as one separator, so `androidx_corektx = { ... }` is reached through `libs.androidx.corektx`. A catalog keyed with underscores left every `libs.*` alias unresolved and every dependency-gated rule silent (#2101).
