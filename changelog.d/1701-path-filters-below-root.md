### Fixed
- The FIR/oracle default excludes (`testData/`, `test-resources/`), the module SLO line counts and `krit gen`'s test-file listing match the path below the scan root, so a project checked out under a folder named `test` or `testData` is no longer dropped or classified as test code (#1701).

### Changed
- User excludes (`--exclude`, `excludes`) match the path below each scanned directory, not the whole absolute path: `**/build/**` no longer drops a project checked out under a `build` folder. An exclude that named the project folder or one of its parents (`myproject/gen`) now matches nothing; write it relative to the scanned directory (`gen`). A file named on the command line is still matched as spelled (#1701).
