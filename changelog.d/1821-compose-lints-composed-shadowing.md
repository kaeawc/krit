### Fixed
- `ComposeModifierComposed` sees through `!!` and parentheses (`modifier!!.composed { }`), proves a Modifier through
  a typed lambda, anonymous-function or for-loop binding, and no longer resolves a name that such a binding (or an
  implicit `it`) shadows to an outer Modifier. `ComposeParameterOrder` treats a same-package Java class named
  `Function0`, `FunctionN`, `Comparator` or `Runnable` as shadowing the default import, as it already did for Kotlin
  classes. Both match the compose-lints 1.6.1 Lint CLI on the new parity inputs, except an untyped lambda parameter
  (`{ m -> m.composed { } }`), whose type Lint infers and krit does not (#1821).
