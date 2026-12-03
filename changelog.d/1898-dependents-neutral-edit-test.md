### Fixed

- A regression test pins that the edit after a resolver-dependent re-analysis (a body-only or import-only change to the same file) re-analyzes no dependents again, on the per-file, bundle and daemon paths (#1898).
