---
title: "compose-lints"
section: "Third-party Lint ports"
rules:
  - ComposableNaming
  - ComposeCompositionLocalUsage
  - ComposeCompositionLocalGetter
  - ComposePreviewPublic
  - ComposePreviewNaming
  - ComposeM2Api
  - ComposeItemKeyHashCode
  - ComposeModifierComposed
  - ComposeModifierMissing
  - ComposeModifierWithoutDefault
  - ComposeParameterOrder
  - ComposeMutableParameters
  - ComposeUnstableCollections
  - ComposeViewModelForwarding
  - ComposeViewModelInjection
  - ComposeContentEmitterReturningValues
  - ComposeMultipleContentEmitters
  - ComposeNonRestartableComposable
  - ComposeUnstableReceiver
  - ComposeRedundantComposable
  - ComposeReadOnlyComposable
---

Rules named `Compose…` with a Lint issue ID port [compose-lints](https://github.com/slackhq/compose-lints)
(`com.slack.lint.compose:compose-lint-checks`) 1.6.1. They live in the `compose` rule set, analyze Kotlin only (as
compose-lints does), and use the Lint issue ID, message and severity, so `@SuppressLint`, `tools:ignore` and
`lint.xml` entries for the Lint ID apply. They are experimental and off by default: they encode the compose-lints
style guide, and some overlap AndroidX Compose ports that are on. Enable them by ID
(`--enable-rules ComposeCompositionLocalUsage`) or with `--experimental`. Their findings are checked against the Lint
CLI running compose-lint-checks 1.6.1 on the inputs under `internal/rules/testdata/compose_lints/`.

| Lint issue | krit rule | Notes |
|------------|-----------|-------|
| `ComposeNamingUppercase`, `ComposeNamingLowercase` | `ComposableNaming` | The AndroidX port (on by default) reports both casings. `@Suppress`/`@SuppressLint` of a compose-lints ID silences its direction only (Uppercase: Unit composables, Lowercase: value-returning ones); a `lint.xml` entry for them leaves `ComposableNaming` on, as in Lint. Its `allowedComposableFunctionNames` option is compose-lints' `allowed-composable-function-names`. Unlike compose-lints it skips overrides, and it also reports lowercase Unit composables with a receiver and expression bodies with a provable return type. |
| `ComposeCompositionLocalUsage` | same ID | `allowedCompositionLocals` is compose-lints' `allowed-composition-locals`. The factory must resolve to `androidx.compose.runtime`; Lint matches the name alone. |
| `ComposeCompositionLocalGetter` | same ID | The factory must resolve to `androidx.compose.runtime`, as for `ComposeCompositionLocalUsage`. It has no allowlist. |
| `ComposePreviewPublic` | same ID | Runs once per analysis over the cross-file index, so multipreview annotations declared in other files count. Multipreviews resolve to top-level annotation classes in the analyzed sources and to the AndroidX (`PreviewLightDark`, `PreviewFontScale`, `PreviewScreenSizes`, `PreviewDynamicColors`) and Wear tooling multipreviews. compose-lints' autofix (make the function private) is not ported. |
| `ComposePreviewNaming` | same ID | Cross-file like `ComposePreviewPublic`; top-level annotation classes only. |
| `ComposeM2Api` | same ID | Off by default in compose-lints too. Resolves through imports, not types: a call or reference to an `androidx.compose.material` top-level declaration (explicit import, or the wildcard import for a name Material 2 declares), `M2Class.member`, `MaterialTheme.colors/typography/shapes.member`, and imported M2 extensions. A member read on a local of an M2 type (`colors.primary`) is a known false negative. `allowedM2Apis` (compose-lints `allowed-m2-apis`) matches source names, as Lint does with `enable-mangling-workaround`. |
| `ComposeItemKeyHashCode` | same ID | A zero-argument `hashCode()` inside a `key =` argument of a call in a `@Composable` function. |
| `ComposeModifierComposed` | same ID | The receiver must be provably a `Modifier` (`Modifier`, `this` or the implicit receiver of a `Modifier` extension, a parameter or local declared as `Modifier`, or a call chain rooted in one). |
| `ComposeModifierMissing` | same ID | Cross-file (previews are exempt, including multipreviews from other files). Options: `contentEmitters` (compose-lints `content-emitters`) and `visibilityThreshold` (`only_public`, `public_and_internal` or `all`; compose-lints `visibility-threshold`). An extension receiver that resolves to `Modifier` or `androidx.glance.GlanceModifier` counts as the modifier parameter, as in Lint's UAST. |
| `ComposeModifierWithoutDefault` | same ID | Autofix (idiomatic): appends a default written as the parameter's type (` = Modifier`, ` = GlanceModifier`, the qualified name or the import alias). A `vararg` parameter, or a lookalike type named `Modifier` or `GlanceModifier` that resolves elsewhere, is reported without a fix. |
| `ComposeParameterOrder` | same ID | Cross-file, so a trailing-function type alias declared in another file is expanded. As in Lint, a trailing function is a function type, a type alias of one, `kotlin.Function`/`FunctionN` or `kotlin.jvm.functions.*`, or a Java `@FunctionalInterface` type such as `Runnable` or `Comparator`; a Kotlin `fun interface` is not, and neither is a project class that shadows one of those names. The message prints each parameter's source text with whitespace runs collapsed, so a multi-line default reads as one line (Lint keeps the line breaks). compose-lints' reordering autofix is not ported, because moving parameters breaks positional callers. |
| `ComposeMutableParameters` | same ID | Parameters and extension receivers whose type's simple name is one of compose-lints' mutable types (`MutableList`, `ArrayList`, `MutableState`, `MutableStateFlow`, ...). Type aliases are not expanded. A `vararg` parameter's type is an array, so, as in Lint, it is reported only when written as `MutableList<…>`, `MutableSet<…>`, `MutableMap<…>` or `MutableCollection<…>` (compose-lints' text match). |
| `ComposeUnstableCollections` | same ID | Off by default in compose-lints too. Cross-file, so project type aliases of `List`/`Set`/`Map`/`Collection` expand. It overlaps `ComposeUnstableParameter` (on by default), which reports the same parameters only when strong skipping is off, so enable one or the other. A `vararg` parameter (an array) is not reported. |
| `ComposeViewModelForwarding` | same ID | Cross-file, so a capitalized callee resolves against the project: a composable counts, a class constructor or plain function does not, and an undeclared name counts (Lint's unresolved fallback). A name imported from a `java.`, `javax.`, `kotlin.` or `android.` package (`Intent`, `WeakReference`), or a default-imported Kotlin/JVM class the project doesn't declare (`Pair`, `Triple`, `StringBuilder`, ...), resolves in Lint and doesn't count. Follows Lint's data flow through `val x = viewModel` and `val x = f(viewModel)`; a lambda parameter, an earlier local or a local function's parameter of the same name shadows the ViewModel. |
| `ComposeViewModelInjection` | same ID | `viewModelFactories` is compose-lints' `viewmodel-factories`. Like compose-lints it searches the whole body, lambdas included. |
| `ComposeContentEmitterReturningValues` | same ID | As in compose-lints, emission is followed through composables of the same file, by name, to a fixpoint. Takes `contentEmitters`. |
| `ComposeMultipleContentEmitters` | same ID | Same-file fixpoint as above, and a top-level `for` loop that emits counts twice (a single-call loop body is checked shallowly, as in compose-lints, so `key(t) { Text(t) }` doesn't count). Takes `contentEmitters`. compose-lints' exemption for emitters scoped to context parameters is not ported. |
| `ComposeNonRestartableComposable` | same ID | Informational. Cross-file: the delegate must resolve to project composables (every overload non-inline, not `@ReadOnlyComposable`, returning Unit), or to a small table of Compose library composables (`Text`, `Icon`, `Image`, `Spacer`, dividers, progress indicators, `Checkbox`, `Switch`, `RadioButton`, `Snackbar`) imported from their packages. Other library delegates are not reported. As in compose-lints, the delegate's receiver must be `this`, a parameter, or a qualifier whose every segment is a package or a type (`Widgets.Labels.Render(text)`), so `holder.child.Render(text)` on a property isn't a pass-through. |
| `ComposeUnstableReceiver` | same ID | Off by default in compose-lints too. Cross-file. Project classes are stable when they or a supertype are enums or functional interfaces (`fun interface`, `@FunctionalInterface`), or are annotated `@Stable`, `@Immutable` or with a `@StableMarker` annotation; a value class is as stable as its underlying type. The Lint CLI misses these annotations on source classes and reports such receivers; krit follows compose-lints' own tests and does not. Library receivers are judged from the Compose `*Scope`/`*State`/`*Modifier` stability tables generated from the jars, kotlin collections and `Any`; other library types are not reported. |
| `ComposeRedundantComposable` | same ID | Cross-file, prove-or-abstain: every call and property read must resolve, in Kotlin's lookup order (explicit import, the file's package, star imports, default imports, and members of implicit receivers), to a non-composable project declaration, a declaration of a scanned library (Compose, material3, Glance, lifecycle-viewmodel, kotlin-stdlib, coroutines, from tables generated by `scripts/compose-lints/gen_tables.py`), an Android SDK or JDK member, or a default import. Anything from another library (a star import, an imported receiver type, a class extending one) or an unknown `.value` read makes it abstain. Override, open and interface members, getters included, are not reported. Option: `ignoreAnnotated`, which takes fully qualified names as compose-lints' `ignore-annotated` does (imported, same-package and star-imported spellings match), and also exempts the Unit `operator fun invoke` of an annotated object. The remove-annotation autofix is not ported. |
| `ComposeReadOnlyComposable` | same ID | Same classification; `Local*.current` (when the name resolves to a scanned library's or a project `*compositionLocalOf` CompositionLocal), library `@ReadOnlyComposable` functions and getters (`stringResource`, `isSystemInDarkTheme`, `MaterialTheme.colorScheme`) and project `@ReadOnlyComposable` declarations are read-only. The add-annotation autofix is not ported. |
