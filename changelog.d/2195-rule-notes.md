### Changed
- Per-rule documentation moved out of `docs/rules.md` and `docs/androidx-lint-ports.md` into note files under
  `docs/rule-notes/`: `<RuleID>.md` for one rule and `_groups/<group>.md` for a port batch. `krit-docgen` renders
  them on each rule's page and on generated group pages under `rules/notes/`, and fails on a note for an unregistered
  rule. The moved sections' old anchors link to their new pages (#2195).
- `TestAndroidxLintParity` finds its testdata roots by an `axl-parity.txt` marker instead of a hand-kept list (#2195).
