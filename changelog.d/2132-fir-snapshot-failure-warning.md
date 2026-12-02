### Changed
- A `--fir` run whose krit-fir could not build the incremental snapshot (a backend error) now prints a one-line warning with the reason, instead of reporting it only in the `--perf` attributes. Every later scan is a full FIR check until the snapshot builds (part of #2132).
