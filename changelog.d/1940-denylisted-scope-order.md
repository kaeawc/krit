### Fixed
- `DenyListedApi` follows Kotlin's resolution order for unqualified calls and property accesses more closely
  (#1940, #1888):
  - Implicit receivers are checked innermost first, past lambdas that bind none (`xs.forEach { }` inside
    `cal.apply { }`) and past source receivers that lack the member (`with(cal) { with(b) { set(1, 2) } }`).
  - Extension receivers count (`fun View.clear() { setOnClickListener(null) }`), and an enclosing class's member
    ranks below them.
  - Inside `cal.run { }`, a plain property read such as `timeInMillis` is reported.
  - A same-package extension or a function that cannot take the call's arguments no longer shadows
    `kotlin.runCatching`.
  - Calls through an import alias are reported.
  - `"x".runCatching { }` is no longer reported when the file's package declares a `runCatching` extension.

  The source resolver records whether each top-level function is an extension and how many arguments it takes.
  These facts join the per-file cache's cross-file key.
