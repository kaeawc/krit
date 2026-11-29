### Fixed
- `ComposeRedundantComposable` and `ComposeReadOnlyComposable` resolve the qualified type of a `.value` receiver, so a
  project `model.Result` with a composable `value` getter is no longer taken for `kotlin.Result`, and a fully
  qualified `kotlinx.coroutines.flow.StateFlow` is now treated like an imported one (its `value` reads no
  composition). A `.value` counts as a Compose State read only when the type resolves to `androidx.compose.runtime`:
  a project class named `State` is classified by its own `value`, and another library's `State` abstains. A call on
  a receiver declared as a project class (`b: B`, `b.content()`) considers only that class's members and its
  supertypes', instead of abstaining when another class has a same-named member; a nested class, local class or type
  parameter named like the top-level class still abstains. Invoking a plain function element of a
  `kotlin.collections` container (`cbs.first()()` on a `List<() -> Unit>`) counts as no composable use again, unless
  a top-level or extension declaration shares the accessor's name; a container behind a type alias or written
  qualified (`kotlin.collections.List`) still abstains (#1990, #2064).
