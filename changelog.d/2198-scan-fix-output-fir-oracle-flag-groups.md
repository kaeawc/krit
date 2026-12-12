### Changed
- The scan verb's fix, report/output, FIR and type-oracle flags live in their own flag groups (`fixFlags`,
  `outputFlags`, `firFlags`, `oracleFlags`), and the daemon's analyze-project request carries the delegated ones as
  embedded `FixOptions`, `ReportOptions`, `FIROptions` and `OracleOptions`, so a new flag of one of these features
  edits only its group. Flag names, defaults and the request's JSON keys are unchanged (#2198).
