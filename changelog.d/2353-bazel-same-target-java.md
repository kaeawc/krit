### Fixed

- A `krit_aspect` action now compiles the target's own `.java` files with its Kotlin, so a `kt_*_library` that mixes
  Kotlin and Java is FIR-authoritative instead of gating Kotlin that calls same-target Java on an unresolved reference.
  A scanned `.java` file that no source directory holds is now a compile source of the FIR check, and of the oracle
  when another source root gives the oracle Kotlin to compile (#2353).
