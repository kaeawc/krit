### Fixed
- `ComposeModifierComposed` keeps an outer `it` visible inside a lambda with an explicit empty parameter list
  (`{ -> }`), sees the outer name in a for loop's iterated expression, and treats a `when (val x = ...)` subject
  binding as shadowing in the entries (typed `Modifier`, it is one). `ComposeParameterOrder` treats a project class
  that shadows a default-imported functional type but is annotated `@FunctionalInterface` (Java or Kotlin) as a
  trailing function, as Lint does. All recorded with the compose-lints 1.6.1 Lint CLI (#1821).
