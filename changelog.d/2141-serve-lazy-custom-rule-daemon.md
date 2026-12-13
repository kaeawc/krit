### Fixed
- `krit serve` no longer starts the krit-fir JVM up front for a `--no-type-oracle` scan with custom rule jars. It starts the JVM only when the custom rules run, so a findings-bundle hit starts none, as an in-process scan already did (#2141).
