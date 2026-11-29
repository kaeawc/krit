### Fixed
- FIR: when the Gradle model's generated roots are unknown (type-oracle compiles, no Gradle model), a Kotlin
  Multiplatform root is judged only on its path below the project, so a checkout under directories named
  `generated` and `commonMain` no longer turns a hand-written root into common code (#1987 regression from #1998).
  A model that lists no generated roots now says so, and promotes none.
- FIR: a check that shares the type oracle's compile does so only when its generated roots compile the sources
  as the oracle's session does, and the incremental compile key names the generated roots compiled as common, so
  facts built under one classification are not reused under another (#1998).
