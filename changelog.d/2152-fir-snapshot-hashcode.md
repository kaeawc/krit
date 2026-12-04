### Fixed
- The incremental FIR snapshot is built again when a clean file calls `hashCode`, `equals` or `toString` of a data
  class, data object or value class declared in a file with a compile error. Its backend crashed with "Only componentN
  functions should be cached this way" and no snapshot was written. A snapshot that leaves files out now converts
  with the Fir2Ir configuration the Analysis API uses for partial modules; a whole module keeps the JVM compile's
  (#2152, #2132).
- A codegen error that is reported as a diagnostic, such as a JVM signature clash, now costs the FIR snapshot. Before,
  a snapshot that left files out was marked built with no class files (#2152).

### Changed
- In a snapshot that already leaves files out, a backend crash that names a source file now leaves that file out
  too and builds the rest, up to three retries and the left-out bound. Every slice compiles that file from source, so its findings stay those
  of a full check. A crash that names no file, or a crash in a whole-module snapshot, still costs the whole snapshot (#2152).
