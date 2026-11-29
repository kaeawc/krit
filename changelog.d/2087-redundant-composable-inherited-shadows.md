### Fixed
- `ComposeRedundantComposable` and `ComposeReadOnlyComposable` resolve a type name inside a class body as Kotlin
  does before imports: a class nested in the class's companion object or in a class of its superclass chain (not one
  nested in an interface or a superclass's companion) now shadows a same-named top-level class, and krit abstains
  when the superclass is one it cannot see into. A member extension property, like a member extension function,
  now counts as what `list.first()` may call inside its class (#2087).
