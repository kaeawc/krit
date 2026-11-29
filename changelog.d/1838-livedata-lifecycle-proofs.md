### Fixed
- `NullSafeMutableLiveData` reads null proofs from the parsed code instead of text (#1838):
  - A guard proves only the name it tests, only as a `&&` term and only in its own branch.
  - A proof inside a lambda or local function does not hold after it, `x ?: returnLater()` is no exit, and an
    imported `error()` lookalike is not `Nothing`.
  - A `var` assigned between its proof and the value is no longer proven.
  - A for-loop variable, destructured local or catch parameter shadows a nullable property of the same name.
  - A function with thousands of matching assignments is checked in linear time.
- `UnsafeLifecycleWhenUsage` counts a same-file suspend function only for calls that can reach it, so `items.first()`
  on a List is not a class's `suspend fun first()`, and another class's `fun delay()` no longer hides
  `kotlinx.coroutines.delay` (#1838).
