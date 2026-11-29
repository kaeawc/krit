### Fixed
- `ComposeRedundantComposable` and `ComposeReadOnlyComposable` resolve the qualified type of a `.value` receiver, so a
  project `model.Result` with a composable `value` getter is no longer taken for `kotlin.Result`. A call on a
  receiver declared as a project class (`b: B`, `b.content()`) considers only that class's members and its
  supertypes', instead of abstaining when another class has a same-named member. Invoking a plain function element of
  a `kotlin.collections` container (`cbs.first()()` on a `List<() -> Unit>`) counts as no composable use again (#1990).
