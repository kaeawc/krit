### Added
- `krit-lsp` runs the FIR check for a Kotlin file on open and on save when a build model (`.krit/gradle-model` or
  `.krit/bazel-model`) and `krit-fir.jar` are found, and publishes the verdict `krit --fir <file>` reports: the same
  source-set compile context, settings split, source-set isolation and merge with the Go findings. Edits still publish
  the Go findings at once; a newer edit or save cancels a running check. `initializationOptions.fir` (`auto`, `on`,
  `off`) and `firLatencyBudgetSeconds` (default 60) control it, and a file FIR cannot compile gets one message per
  session naming the cause (#2191).
