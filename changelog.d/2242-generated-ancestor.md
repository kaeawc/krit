### Fixed
- A project checked out under a folder named `generated` is analysed again: the generated-source filter reads a
  `/generated/` folder only below the project root and the scan paths, so a folder above the checkout no longer
  skips every file, while `build/generated/` inside the project is still skipped. The
  same check covers Java files for the cross-file index, the daemon's cold-start file list and the analysis-cache
  fingerprints, so `krit serve` analyses the project too and warm runs hit the cache (#2242).

### Changed
- The per-node test-source check of the Lint ports is computed once per file, and the configured test-path lock is
  skipped when no test paths are configured: `isProjectTestFile` CPU on a cold 2,900-file scan falls from 0.96 s to
  0.33 s across five runs, with identical findings (#2242).
