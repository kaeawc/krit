### Fixed
- The daemon puts every rule option back to its default once `krit.yml` stops setting it. Options that
  `default-krit.yml` does not list (88 of them) kept a deleted or edited config's value, as did rules that derive
  state from their options once, until the daemon restarted (#2055).
