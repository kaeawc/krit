---
title: "Android Lint Annotated-API Checks (features, window extensions, half floats)"
section: "Android Lint ports"
rules:
  - RequiresFeature
  - RequiresWindowSdk
  - HalfFloat
---

Ports of Android Lint 32.4.1 checks with recorded Lint output under `tests/fixtures/android-lint/<RuleID>/`. Lint
reads these annotations from the libraries on the classpath; krit keeps them in `lint_annotation_tables_gen.go`,
which `tools/lintdata/regen-annotation-tables.sh` regenerates from androidx.webkit, androidx.window and the SDK's
`annotations.zip`.

- `RequiresFeature` (warning, Kotlin and Java) reports a call of an API annotated `@RequiresFeature(name,
  enforcement)` that is not inside a check of that feature with the enforcement method: androidx.webkit 1.18.0's
  APIs (`WebSettingsCompat`, `WebViewCompat`, `Profile`, `ProcessGlobalConfig`, ...) when the module depends on
  androidx.webkit, and same-file `@RequiresFeature` methods. A check counts in an enclosing `if`, `when` entry,
  ternary, `&&` or `||`, negated or not, as an earlier `if (!check) return` statement of an enclosing block, through a
  same-file helper whose single expression is a check, and around a lambda passed to a same-file function that runs it
  inside one. The enforcement call must be on its class, or on an instance whose declared type is it. The feature name
  can be a literal, a `WebViewFeature` or `PackageManager.FEATURE_*` constant (qualified or imported, singly or on
  demand; a value can differ from its name, `SPECULATIVE_LOADING` is `"SPECULATIVE_LOADING_STATUS"`) or a local val
  holding one. A parameter, field or call, whose value krit cannot see, counts as the feature's name, though Lint
  evaluates some of these; any other name krit cannot evaluate names another feature. Like Lint, a Boolean local
  holding the check does not count. Unlike Lint, an early return inside an earlier statement's lambda
  (`return@forEach`) or local function does not count; one before a lambda holding the call does.
- `RequiresWindowSdk` (error, Kotlin and Java) reports a call, property read, constructor or callable reference of an
  androidx.window 1.5.1 API annotated `@RequiresWindowSdkExtension(version = N)` (`WindowInfoTracker.supportedPostures`,
  `SplitController.pinTopActivityStack`, ...) when the module depends on androidx.window and nothing proves level N:
  the nearest enclosing `@RequiresWindowSdkExtension` declaration, `if` branch, `&&` or `||` on a
  `WindowSdkExtensions.getInstance().extensionVersion` comparison decides, as in Lint, and the message names that
  level (`(current is 5)`). Lint 32.4.1 does not resolve Kotlin's `extensionVersion` property, so it reports Kotlin
  code guarded the way its own documentation shows; krit counts the property like Java's `getExtensionVersion()`, on
  `WindowSdkExtensions.getInstance()` or a variable holding it.
  `when` entries and early returns do not count.
- `HalfFloat` (error, Kotlin and Java) reports a resource id passed for a `@HalfFloat` parameter, and a half-float value
  (an `android.util.Half` constant or call, a same-file `@HalfFloat` parameter, property, field or function) used in an
  expression of another type, such as `half + 1`, `-half`, `"x" + half`, `half.toInt()` or `Half.toFloat(half)`:
  Lint walks out to the first expression whose type is not `short` and reports it unless a cast comes first or the
  type is `boolean`, `byte`, `void` or `Half`. Lint visits a value once per role, so a half-float argument of a
  `Half` method is reported twice at the same place. krit follows the expressions whose types are known from source
  and leaves out Kotlin local declarations, assignments, branches, lambdas and calls of other library functions,
  which Lint reports through UAST types. It also stops at a Kotlin `Unit` call or `return`, which Lint reads as
  widened to `kotlin.Unit` / `java.lang.Void`, though the value passed or returned is still a half float.
