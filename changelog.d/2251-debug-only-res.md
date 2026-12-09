### Fixed
- A module whose resources live only in a variant source set (`src/debug/res`, no `src/main/res`) is found, so the
  resource rules check it (#2251).
- Kotlin custom rules that read resources see each module's other source sets' res (`src/debug/res`,
  `src/<flavor>/res`) merged with `src/main/res`, as the built-in resource rules do (#2251).
