### Fixed
- LSP definition, hover, references and rename now resolve the symbol under the cursor through the oracle's call
  target, an explicit qualified name, the file's own declarations, explicit and aliased imports, its package, star
  imports and Kotlin's default imports, so two same-named classes in different packages no longer resolve to the
  wrong one. When the name stays ambiguous, definition returns every candidate, hover lists the candidates without
  describing one, and rename is refused (#2311).
