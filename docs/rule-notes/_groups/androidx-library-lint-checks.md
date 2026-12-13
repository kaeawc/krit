---
title: "AndroidX Library Lint Checks"
section: "AndroidX Lint ports"
rules:
  - UseAndroidAlpha
  - UseAppTint
  - UseSwitchCompatOrMaterialXml
  - UseCompatTextViewDrawableXml
  - UsingOnClickInXml
  - FragmentGradleConfiguration
  - FragmentTagUsage
  - InvalidFragmentVersionForActivityResult
  - InvalidUseOfOnBackPressed
  - UseSupportActionBar
  - UseCompatLoadingForColorStateLists
  - UseCompatLoadingForDrawables
  - UseCompatTextViewDrawableApis
  - UseSwitchCompatOrMaterialCode
  - FragmentLiveDataObserve
  - FragmentBackPressedCallback
  - FragmentAddMenuProvider
  - UnsafeRepeatOnLifecycleDetector
  - MissingColorAlphaChannel
  - InvalidColorHexValue
  - InvalidLanguageTagDelimiter
  - TestManifestGradleConfiguration
  - MultipleAwaitPointerEventScopes
  - ReturnFromAwaitPointerEventScope
  - ModifierFactoryExtensionFunction
  - ModifierFactoryReturnType
  - ModifierFactoryUnreferencedReceiver
  - ModifierParameter
  - UnnecessaryComposedModifier
  - SuspiciousModifierThen
  - ModifierNodeInspectableProperties
  - SuspiciousCompositionLocalModifierRead
  - LocalContextConfigurationRead
  - LocalContextResourcesRead
  - LocalContextGetResourceValueCall
  - ConfigurationScreenWidthHeight
  - NonObservableLocale
---

Lint loads the checks bundled in an AndroidX AAR only when that AAR is on the module's classpath. Krit's ports of
the checks that need a declared dependency run only when the project declares the library (or one that brings it, such as Material for appcompat, or
appcompat or Material for fragment); a library declared through buildSrc constants or a convention plugin, or that
arrives only transitively, is not seen, so those checks stay silent there. Checks gated on an import instead (the
Compose checks below) run wherever the import appears, however the library arrives.

The ports of the Compose material, animation, foundation and ConstraintLayout checks and of the activity, lifecycle,
annotation, startup, webkit and UiAutomator checks are described in [AndroidX Lint ports](../../androidx-lint-ports.md).

`androidx.appcompat:appcompat` 1.8.0:

- `UseAndroidAlpha` reports `app:alpha` on a `<selector>` `<item>` that has `android:color` but no `android:alpha`,
  in any resource folder. Lint reports an item of a nested `<selector>` once per enclosing selector at the same
  position; krit reports it once.
- `UseAppTint`, `UseSwitchCompatOrMaterialXml` and `UseCompatTextViewDrawableXml` match the exact layout tags
  `ImageView`/`ImageButton`, `Switch` and `TextView`, as Lint does, so `android.widget.Switch` or
  `AppCompatTextView` tags are not reported. Attributes are matched by namespace URI, not by prefix.
- `UsingOnClickInXml` reports an `onClick` attribute in any namespace whose value is not a data binding expression,
  when minSdk is below 23. When the build does not show minSdk (for example, a convention plugin sets it), Lint
  assumes API 1 and reports; krit abstains.

`androidx.fragment` 1.9.1 and `androidx.activity:activity` 1.13.0:

- `FragmentGradleConfiguration` reports a bare string dependency on `androidx.fragment:fragment-testing` or
  `fragment-testing-manifest` declared on any configuration but `debugImplementation`, at the statement. Both testing
  artifacts register this ID, so Lint reports a `fragment-testing-manifest` line twice; krit reports it once. Lint's
  detector also reports any other assignment of such a string (an `ext` constant, a local variable, a
  `testInstrumentationRunner` value with the same prefix); krit only reads the `dependencies` closure.
- `FragmentTagUsage` reports the tag name of each `<fragment>` in a layout. Navigation graph destinations are not
  layouts and are not reported.
- `InvalidFragmentVersionForActivityResult` reports each `registerForActivityResult(...)` call (Lint matches the name
  only) in a module whose `androidx.fragment:fragment` dependency is older than 1.3.0. Krit reads the module's build
  file and its version catalog; a fragment version that only arrives transitively is a known false negative until
  dependency artifacts are analyzed (#1120). Lint compares versions as strings, so it reports `1.10.0` as older than
  `1.3.0`; krit compares the numbers. Lint reports a call once per old declaration; krit once.
- `InvalidUseOfOnBackPressed` reports `onBackPressed()` inside a method named `handledOnBackPressed`, exactly as Lint
  does. `OnBackPressedCallback`'s method is `handleOnBackPressed`, so the shipped detector does not fire inside a real
  callback; krit keeps Lint's verdicts rather than reporting what Lint does not.

`androidx.appcompat:appcompat` 1.8.0 source checks (Kotlin and Java):

- `UseSupportActionBar` reports `setActionBar(toolbar)` whose receiver (explicit, `this`, or the enclosing class)
  extends `AppCompatActivity`.
- `UseCompatLoadingForColorStateLists` reports `Resources.getColorStateList(int)`. The message names
  `ContextCompat.getColorStateList()` from minSdk 24 and `AppCompatResources.getColorStateList()` below it, or when
  minSdk is unknown, as Lint does. `Context.getColorStateList(int)` is not reported.
- `UseCompatLoadingForDrawables` reports `Context.getDrawable(int)`, `Resources.getDrawable(int)` and
  `Resources.getDrawable(int, Theme)`.
- `UseCompatTextViewDrawableApis` reports `setCompoundDrawableTintList` / `setCompoundDrawableTintMode` on a `TextView`
  and the Kotlin property assignments `compoundDrawableTintList = …` / `compoundDrawableTintMode = …` that call them.
- `UseSwitchCompatOrMaterialCode` reports properties, locals, fields and parameters of type `android.widget.Switch`
  (declared, constructed, cast or from `findViewById<Switch>`) and classes that extend it.

Receivers are proven from declarations, imports, constructor calls, the resolver's class hierarchy, Java facts and the
type oracle when it runs. Where Lint's compiler resolution sees further, krit abstains: an implicit receiver inside
`apply`/`run`/`with` whose subject type is not proven (for example `holder.label.apply { … }`, or a call that Kotlin
resolves past the subject to the enclosing class) is not reported.
`androidx.fragment` 1.9.1 lifecycle-owner checks (Kotlin and Java):

- `FragmentLiveDataObserve`, `FragmentBackPressedCallback` and `FragmentAddMenuProvider` report the Fragment itself
  passed as the `LifecycleOwner` of `LiveData.observe`, `OnBackPressedDispatcher.addCallback(owner, callback)` or
  `MenuHost.addMenuProvider` from `onCreateView`, `onViewCreated`, `onActivityCreated` or `onViewStateRestored` of a
  Fragment that is not a `DialogFragment`. As in Lint, calls are followed into same-file helpers (Lint follows them
  into other files too), an owner that is the enclosing class is reported at the argument, and one that is a Fragment
  of another class at the call ("Unsafe call to …"). The Kotlin `addCallback(owner) { }` extension is not reported,
  as Lint's owner check does not match it. An `observe` receiver must be proven to be `LiveData` from this file or by
  the type oracle, so a ViewModel property declared in another file is a known false negative of the Go path.
- `UnsafeRepeatOnLifecycleDetector` reports `repeatOnLifecycle` in those methods of such a Fragment unless the
  enclosing launch call has a receiver and `viewLifecycleOwner` appears, case-insensitively, in that receiver or any
  enclosing expression up to the method body. As in Lint, a mention anywhere in the method body (a comment included)
  passes.

`androidx.compose.ui` 1.12.1 (`ui-graphics-android`, `ui-text-android`), Kotlin and Java:

These Compose checks run on any file that imports the Compose API they check, since the import already proves the
library is present; Compose Multiplatform code is checked too, although Lint does not run there. Their IDs are the Lint issue
IDs, so `@SuppressLint`, `tools:ignore`, `lint.xml` and Gradle `lint { }` severities apply to them.

- `MissingColorAlphaChannel` and `InvalidColorHexValue` report the literal passed to a one-argument Compose
  `Color(...)` (imported, star-imported, aliased or fully qualified, and not shadowed by a same-file `Color`). Lint
  counts the digits after `0x` with `_` and `L` removed: 6 digits misses the alpha channel (the fix prepends `FF`, or
  `ff` when the first letter digit is lowercase), 8 is valid, and any other count is invalid. Parenthesized,
  negated or computed arguments are not literals and are skipped, as in Lint. Lint cannot resolve `Color(0x...u)`
  (there is no `UInt` overload), so neither check reports it.
- `InvalidLanguageTagDelimiter` reports a Compose `Locale` / `LocaleList` language tag containing `_`, at the
  argument, in Kotlin and Java. Tags are evaluated from literals (raw strings included), `+` concatenation, parentheses
  and same-file `val`s and constants; string templates are not constant, as in Lint. A constant declared in another
  file is a known false negative. The fix rewrites a literal tag only.

`androidx.compose.ui:ui-test-manifest` 1.12.1 (Gradle):

- `TestManifestGradleConfiguration` reports a statement whose value is a bare string starting with
  `androidx.compose.ui:ui-test-manifest` and whose name, lowercased, contains `implementation`, `api`, `compileonly`,
  `runtimeonly`, `annotationprocessor`, `lintchecks` or `lintpublish` but not `debugimplementation`, and starts with one
  of them or with `test` or `android`. As in Lint, the enclosing block does not matter, so an `ext` property named like a
  configuration is reported too; catalog accessors, `platform(...)`, map notation and declarations with a closure are
  not read. The fix renames the configuration to `debugImplementation`. The Lint CLI cannot run Gradle checks on Kotlin
  scripts, so the `.kts` behavior follows the detector's source.
`androidx.compose.ui:ui-android` 1.12.1 pointer input (Kotlin):

- `awaitPointerEventScope` is a `PointerInputScope` member, so it needs no import; the checks require the file to import
  from `androidx.compose.ui.input.pointer` and not to declare a function of that name.
- `MultipleAwaitPointerEventScopes` counts the calls within the nearest enclosing `pointerInput` call (Lint's first
  Modifier-typed ancestor; only its own arguments and trailing lambda, not the receiver chain) or, failing that, the
  containing declaration (a local `val` counts as one, as in Lint), and reports each call when there is more than one.
- `ReturnFromAwaitPointerEventScope` reports an unqualified call that initializes a local variable, or that is returned
  (`return`, an expression body, or the last expression of any lambda, which UAST treats as an implicit return) with no
  enclosing call named `pointerInput`, `PointerInputEventHandler` or `coroutineScope` and no enclosing lambda declared as
  `suspend PointerInputScope.() -> ...` on its property or parameter. Lint looks at the call's direct parent, so a
  qualified `scope.awaitPointerEventScope { }` is never reported; krit keeps that verdict.
`androidx.compose.ui:ui-android` 1.12.1 Modifier declarations (Kotlin):

- `ModifierFactoryExtensionFunction`, `ModifierFactoryReturnType` and `ModifierFactoryUnreferencedReceiver` check
  functions (members, interface functions and overrides included, local functions excluded) and top-level `val`
  getters that return a Modifier other than a `ParentDataModifier`. The return type must be declared as
  `androidx.compose.ui.Modifier`, `Modifier.Element`, a public Compose Modifier interface (`LayoutModifier`,
  `DrawModifier`, `ModifierNodeElement`, ...) or a same-file class implementing one, or be shown by an expression body
  (`Modifier`, a `Modifier.padding(...)...` chain of known factories, an object literal or a same-file constructor).
  Other inferred return types need type resolution and are not checked.
- `ModifierFactoryUnreferencedReceiver` treats any `this` and any unqualified call that may bind the receiver
  implicitly as a use; calls to constructors, Kotlin top-level functions such as `listOf` and `TODO`, function-typed
  locals and same-file top-level functions are not. Lint reports every extension-property getter, because its check
  only matches named functions; krit reports only getters that do not use the receiver.
- `ModifierParameter` checks the first Modifier-typed parameter of a `@Composable` function returning `Unit`: it should
  be named `modifier`, typed `Modifier`, default to the bare `Modifier` and be the first optional parameter. Lint's
  rename and retype quick fixes are not ported, because they would leave call sites and the body unchanged.

`androidx.compose.ui:ui-android` 1.12.1 Modifier usage and nodes:

- `UnnecessaryComposedModifier` reports `composed` (imported from `androidx.compose.ui`) whose `factory` argument, nested
  lambdas included, calls nothing that may be `@Composable`. A call proves nothing when it names a same-file function
  that is not `@Composable`, a known Compose Modifier factory, a Kotlin stdlib function or a same-file class; any other
  call, a `.current` read or a property read on an object other than `Modifier`, `Color`, `Alignment` or `Arrangement`
  makes krit abstain, so factories that call functions declared in other files are not reported.
- `SuspiciousModifierThen` reports, inside `then(arg)` on a Modifier receiver, each call in `arg` without an explicit
  receiver to a same-file `Modifier.` extension or a known Compose Modifier factory. Calls in lambdas inside `arg` have
  their own receivers and are skipped. As in Lint, a call nested in two `then`s is reported once per `then`.
- `ModifierNodeInspectableProperties` (informational) reports Kotlin classes, objects and object literals (named `null`,
  as Lint does) that reach `ModifierNodeElement` through same-file superclasses without declaring
  `fun InspectorInfo.inspectableProperties()`, and Java classes extending `ModifierNodeElement`, which cannot declare it.
  A superclass from another file is a known false negative.
- `SuspiciousCompositionLocalModifierRead` reports `currentValueOf(...)` in `onAttach`/`onDetach` and constructors
  (`init` blocks and secondary constructors) of a class that itself implements `CompositionLocalConsumerModifierNode`
  (stopping at lambdas and local functions, as Lint does), and inside any `lazy { }`.

`androidx.compose.ui:ui-android` 1.12.1 LocalContext, Configuration and Locale (Kotlin):

- `LocalContextConfigurationRead` reports `….configuration` read from the `resources` of `LocalContext.current`,
  directly or through same-file variables (`val context = LocalContext.current`, `val res = context.resources`).
  `LocalContextResourcesRead` reports `LocalContext.current.resources` (or `context.resources`) unless that read is part
  of such a Configuration read, so each chain is reported once, as in Lint. `LocalContextGetResourceValueCall` reports
  `getString`, `getText`, `getColor`, `getDrawable` and `getColorStateList` on `LocalContext.current` or a variable
  holding it. Lint's quick fixes are not ported, because they add imports.
- `ConfigurationScreenWidthHeight` reports `screenWidthDp`/`screenHeightDp` on a value shown to be a `Configuration`
  (`LocalConfiguration.current`, `….resources.configuration`, or a parameter or val declared or initialized as one) in
  composition, or on a variable initialized to `LocalConfiguration.current` anywhere. It joins source with manifests:
  files under a module whose `AndroidManifest.xml` declares `android.hardware.type.watch` are skipped, matching Lint's
  merged-manifest filter, and so are files importing `androidx.wear`. It only runs in projects with a manifest.
- `NonObservableLocale` reports `java.util.Locale.getDefault()`, `android.os.LocaleList.getAdjustedDefault()` and
  `androidx.core.os.LocaleListCompat.getAdjustedDefault()` in composition, using the same composition walk as the Compose
  runtime ports: reads inside `remember { }` and other non-inline lambdas are not in composition, while reads inside
  stdlib inline lambdas such as `let` and `forEach` are. Reads inside `map`, `filter` and the other collection
  operations count only when the receiver is proven to be an `Iterable`, `Array` or `Map`.
