### Added
- Kotlin custom rules' `Resolver` gains structured queries: `typeOf`, `resolve`, `resolveCall`, `resolveType`,
  `isSubtypeOf`, `supertypes`, `overriddenSymbols` and `effectiveVisibility`, returning `ResolvedType`,
  `ResolvedSymbol` (with annotations and their arguments) and `ResolvedCall` (receivers, argument to parameter
  mapping, type arguments). They answer for same-file, other-module and classpath symbols, and `expressionType` now
  also types literals, `if` / `when` / `try` expressions and lambdas. `examples/external-rule` adds a subtype, an
  annotation and a banned-type sample rule (#2143).
