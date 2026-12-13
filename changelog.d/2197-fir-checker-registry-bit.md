### Changed
- The set of rules with a krit-fir checker now comes from a `FIRChecker` bit on each Go rule registration instead of
  the hand-synced `internal/firchecks/known_rules.go` map and the literal ID list in krit-fir's `ListRulesTest`, so a
  new FIR checker edits only its Kotlin checker and its Go registration (#2197).
