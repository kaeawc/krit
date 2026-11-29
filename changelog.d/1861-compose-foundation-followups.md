### Fixed
- `UseOfNonLambdaOffsetOverload` no longer reports `holder.rect.offset(...)` or `this.rect.offset(...)` when a
  same-file class declares `rect` as a non-Modifier (`android.graphics.Rect`). `UnusedBoxWithConstraintsScope` no longer
  counts a declared name (`val maxWidth = 3`, `{ maxWidth -> }`), a lambda parameter shadowing a scope property, or
  a call of a same-named local function as a scope read. `TextFieldBufferInternalAppend` follows a receiver-less
  `run { }` inside `edit { }`, and `edit { }` counts only on a proven `TextFieldState`. All match the Lint CLI with
  compose-foundation 1.13.0's lint.jar on the new parity inputs (#1861).

### Changed
- Resolving a name to a same-file top-level property reads a per-file index instead of rescanning the file's
  declarations; with `UseOfNonLambdaOffsetOverload` alone, a file of 3,000 top-level vals and 2,440 offset calls went
  from about 2.9 s to 0.27 s (#1861).
