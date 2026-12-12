### Changed
- The scan verb's rule-selection, baseline and build-model flags live in their own flag groups (`ruleSelectionFlags`,
  `baselineFlags`, `modelFlags`), and the daemon's analyze-project request carries the delegated ones as embedded
  `RuleSelectionOptions`, `BaselineOptions` and `ModelOptions`. Flag names, defaults and the request's JSON keys are
  unchanged (#2198).
