### Fixed
- The MCP `analyze` tool's `android` mode runs the resource rules over each module's merged source-set res directories,
  as the CLI does, so a debug-only translation or a debug override of a main resource no longer reports differently
  there (#2251).

### Added
- An `InconsistentArrays/main_vs_flavor` Lint parity fixture: an array of 2 items in `src/main/res` and 3 in
  `src/paid/res`. krit reports it; Lint's default `freeDebug` run does not, and `lintPaidDebug` does (#2251).
