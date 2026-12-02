### Fixed
- `ReturnThis` matches an override to the `@ReturnThis` method it overrides structurally: use-site variance in the override's spelling (`List<out CharSequence>` for the super's `List<T>`) and the names of the method's own type parameters (`<A>` for `<T>`) no longer hide the override (#2105).
