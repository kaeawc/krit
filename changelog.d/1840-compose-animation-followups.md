### Fixed
- `ConstantContentStateKeyInItemsCall` folds same-file `Object.CONST` and companion `Class.CONST` keys (and `+` of
  them, and a local `val` aliasing one) unless a parameter, local or property of the owner's name is visible,
  follows a local `val` one step to its initializer but not a local that initializer names (`val b = a`), as Lint's
  `evaluate()` does, no longer folds a `val` whose initializer reads a `var`, and no longer counts a same-file class
  constructor (`class Card(...)`) as a composable under an `androidx.compose.*` star import. Resolving a name to a
  same-file constant now ignores locals declared in a sibling block (another `items { }` lambda), which hid a
  top-level `const val` of the same name. All match the Lint CLI with compose-animation 1.13.0's lint.jar; the
  shared parity case swaps its unresolvable material `Card` for a `Column` and drops its divergence (#1840).

### Changed
- Resolving a name to its same-file declaration and checking whether it is reassigned read per-file indexes
  instead of walking the file for each name; with `ConstantContentStateKeyInItemsCall` alone, a 5,000-line file with
  1,000 keys went from about 3.4 s to 0.4-0.6 s, and a 20,000-line file with 4,000 keys from 51-55 s to 1.2-2 s
  (#1840).
