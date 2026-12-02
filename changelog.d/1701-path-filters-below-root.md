### Fixed
- User excludes (`--exclude`, `excludes`), the cached file walk, the FIR/oracle default excludes (`testData/`, `test-resources/`), the module SLO line counts and `krit gen` test-file listing now match the path below the scan root, so a project checked out under a folder named `build`, `test` or `testData` is no longer dropped or classified as test code (#1701).
