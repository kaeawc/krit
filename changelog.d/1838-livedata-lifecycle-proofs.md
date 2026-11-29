### Fixed
- `NullSafeMutableLiveData` reads null proofs from the parsed code instead of text (#1838):
  - A guard proves only the name it tests and only in its own branch: a `&&` term testing it non-null in the
    then branch, or a `||` term testing it for null in the else branch.
  - A proof inside a lambda or local function does not hold after it, `x ?: returnLater()` is no exit, and an
    imported `error()` lookalike is not `Nothing`.
  - A `var` assigned between its proof and the value is no longer proven.
  - A for-loop variable, destructured local or catch parameter shadows a nullable property of the same name.
  - Many assignments of one nullable name in a function check each statement of its block once, not once per
    assignment.
  - A proof inside a branch, loop body, short-circuited operand or caught try clause no longer counts after its
    statement; a test or write of another declaration of the name, such as an inner `val x`, does not count for
    the outer one; a write after the proving term or proof in the same condition or statement undoes it; and an
    imported `requireNotNull`, `checkNotNull`, `require` or `check` lookalike proves nothing.
- `UnsafeLifecycleWhenUsage` counts a same-file suspend function only for calls that can reach it, so `items.first()`
  on a List is not a class's `suspend fun first()`, and another class's `fun delay()` no longer hides
  `kotlinx.coroutines.delay`. A call on `this@Outer` reaches the enclosing class's members, and a same-file
  extension counts only for a receiver of its type (#1838).
