### Fixed
- `BindsMismatchedArity` no longer reports `@Binds` / `@BindsOptionalOf` annotations that resolve to a package other than Dagger or Metro (imported or local lookalikes), matching `BindsReturnTypeMatchesParam` (#1760).
