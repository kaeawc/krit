---
title: "slack-lints"
section: "Third-party Lint ports"
rules:
  - MoshiUsageEnumMissingUnknown
  - TestParameterSiteTarget
  - MustUseNamedParams
  - RestrictCallsTo
  - JavaOnlyDetector
  - FullyQualifiedResource
  - MissingResourceImportAlias
  - WrongResourceImportAlias
  - CastingViewContextToActivity
  - ArgInFormattedQuantityStringRes
  - SpanMarkPointMissingMask
  - SubscribeOnMain
  - RxObservableDoesNotEmit
  - RxFlowableDoesNotEmit
  - AvoidUsingNotNullOperator
  - ExceptionMessage
  - NullableConcurrentHashMap
  - GuavaPreconditionsUsedInKotlin
  - ParcelizeFunctionProperty
  - DenyListedApi
  - DenyListedBlockingApi
  - MustBeInModule
  - BindsMustBeAbstract
  - ProvidesMustNotBeAbstract
  - BindingReturnType
  - BindingReceiverParameter
  - BindsMismatchedArity
  - BindsReturnTypeMatchesParam
  - BindsTypeMismatch
  - DoNotCallProviders
  - DoNotMockAnything
  - DoNotMockRecordClass
  - DoNotCallViewToString
  - InflationInItemDecoration
  - InclusiveNaming
  - SerializableUsage
  - SerialVersionUIDInSerializableClass
  - Deprecation
  - MoshiUsageAdaptedByRequiresAdapter
  - MoshiUsageAdaptedByRequiresKeep
  - MoshiUsageArray
  - MoshiUsageBlankGenerator
  - MoshiUsageBlankJsonName
  - MoshiUsageBlankTypeLabel
  - MoshiUsageClassVisibility
  - MoshiUsageDoubleClassAnnotation
  - MoshiUsageDoubleTypeLabel
  - MoshiUsageDuplicateJsonName
  - MoshiUsageEnumAnnotatedUnknown
  - MoshiUsageEnumCasing
  - MoshiUsageEnumJsonClassGenerated
  - MoshiUsageEnumMissingJsonClass
  - MoshiUsageEnumPropertyCouldBeMoshi
  - MoshiUsageEnumPropertyDefaultUnknown
  - MoshiUsageGenerateAdapterShouldBeTrue
  - MoshiUsageGenericSealedSubtype
  - MoshiUsageInappropriateTypeLabel
  - MoshiUsageMissingPrimary
  - MoshiUsageMissingTypeLabel
  - MoshiUsageMutableCollections
  - MoshiUsageNonMoshiClassCollection
  - MoshiUsageNonMoshiClassMap
  - MoshiUsageNonMoshiClassPlatform
  - MoshiUsageObject
  - MoshiUsageParamNeedsInit
  - MoshiUsagePrivateConstructor
  - MoshiUsagePrivateConstructorProperty
  - MoshiUsageQualifierRetention
  - MoshiUsageQualifierTarget
  - MoshiUsageRedundantJsonName
  - MoshiUsageRedundantSiteTarget
  - MoshiUsageSealedMustBeSealed
  - MoshiUsageSerializedName
  - MoshiUsageSnakeCase
  - MoshiUsageTransientNeedsInit
  - MoshiUsageUnsupportedType
  - MoshiUsageUseData
  - MoshiUsageVarProperty
  - DoNotMockAutoValue
  - DoNotMockDataClass
  - DoNotMockObjectClass
  - DoNotMockPlatformTypes
  - DoNotMockSealedClass
---

The `slack-lint` rule set ports checks from [slack-lints](https://github.com/slackhq/slack-lints) 0.11.1. Each rule
uses its Lint issue ID, message and severity, so `@SuppressLint("MoshiUsageEnumCasing")`, `tools:ignore` and
`lint.xml` entries for the Lint ID apply to the krit rule. The rules are experimental and off by default; turn them
on by ID (`--enable-rules MoshiUsageEnumCasing`) or with `--experimental`. `DoNotMockAnything` is the exception: it is
not experimental, so `--experimental` leaves it off; enable it by ID.

The `MoshiUsage*` rules port `MoshiUsageDetector`. As in Lint, one pass over the project serves all of them, and
they need Kotlin or Java sources that import Moshi (`com.squareup.moshi`) or moshix (`dev.zacsweers.moshix`).
They report only what the source proves:

- an annotation counts only when its import, full name, wildcard import or package proves it is Moshi's;
- an annotation argument that is not a literal (a `const val` reference, an escaped string) makes the check
  abstain. Lint evaluates constants and so reports, for example, `MoshiUsageEnumMissingUnknown` on an enum whose
  `generator` is a constant `""`. On a non-literal `generateAdapter` Lint itself fails with an internal error.

Not ported: `MoshiUsageNonMoshiClassInternal` and `MoshiUsageNonMoshiClassExternal`, which split on whether a type
lives in Slack's own `slack.*` packages.

Three checks read annotations:

- `TestParameterSiteTarget` reports `@TestParameter` on a Kotlin constructor property (`val`/`var`) without the
  `param:` site target. As in Lint, any annotation named `TestParameter` counts.
- `MustUseNamedParams` reports a Kotlin call with a positional argument to a Kotlin function or constructor
  annotated `@slack.lint.annotations.MustUseNamedParams`.
- `RestrictCallsTo` reports a Kotlin call, from another file, to a function annotated
  `@slack.lint.annotations.RestrictCallsTo`, including calls through an override.

Both call checks match only what the source shows: a top-level function through its import, package or a star
import; a constructor through its class; a member through the receiver's resolved or declared type (walking project
supertypes as each declaring file names them), or through the enclosing class for an unqualified call. A local
function or a member of an enclosing class (or of its project supertypes) with the same name wins over a top-level
function, as in Kotlin. When the annotated declaration has same-named overloads (in its file, other files of its package,
or classes between the receiver's type and the owner, including overrides for `MustUseNamedParams`), or its class
has other constructors, the call must fit its argument count and no overload's; otherwise krit abstains. Annotated
declarations in libraries are not seen, and as in Lint 0.11.1, Java call sites are not checked. Known false
negatives: a call through an import alias (`import com.example.f as g`), an unqualified member call from a nested,
inner or anonymous class inside a subclass, and annotated extension functions.

`JavaOnlyDetector` ports `JavaOnlyDetector` for slack-lint-annotations' `@JavaOnly` and `@KotlinOnly`. As in Lint,
it checks Kotlin sources only (Lint leaves Java to an ErrorProne check) and reads Java declarations for them. It
reports a class or function annotated with both; a class whose direct superclass or interface, or a function whose
overridden function, is annotated but which does not repeat the annotation (`@KotlinOnly` is checked before
`@JavaOnly`); an object expression or a SAM-constructor lambda of a `@JavaOnly` Java type, unless returned from a
`@JavaOnly` function; and a call or callable reference to a `@JavaOnly` function or to any member of a `@JavaOnly`
class, with the annotation's `reason` in the message. Calls are matched like `MustUseNamedParams` above. A finding on
a class sits at the declaration, where Lint starts it at the KDoc above. Not checked: annotated library
declarations, a lambda passed where a `@JavaOnly` interface is expected without its SAM constructor, and Lint's
package-level `@KotlinOnly` lookup.

The R class import-alias checks (Kotlin only, as import aliases are a Kotlin feature) read the `importAliases` option,
Lint's `import-aliases`: entries such as `slack.l10n.R as L10nR`.

```yaml
slack-lint:
  FullyQualifiedResource:
    active: true
    importAliases: ["slack.l10n.R as L10nR"]
```

- `FullyQualifiedResource` reports a fully qualified R class (`slack.l10n.R.string.app_name`) other than `android.R`,
  naming the configured alias when there is one. Every segment before `R` must be a package segment (lower-case), so
  unlike Lint `Outer.R.x` (a nested `object R`) and `Build.VERSION_CODES.R` are not reported.
- `MissingResourceImportAlias` reports `import other.module.R` without an alias. Lint treats an import from the
  module's own package as local; krit does not read the module's namespace and uses Lint's fallback, so an import
  whose package is a prefix of the file's package is local. This differs from Lint in both directions: the module's
  own R is reported when its namespace is not a prefix of the file's package (`namespace = "slack.features.home"`
  with `package com.app.home` and `import slack.features.home.R`), and another module's R is not reported when its
  package happens to be such a prefix. As in Lint, of the imports that have a configured alias only the file's last
  one is reported.
- `WrongResourceImportAlias` reports the file's first R class import whose alias differs from the configured one, so
  it reports nothing until `importAliases` is set.

Three Android source checks prove their receiver before reporting:

- `CastingViewContextToActivity` reports `view.getContext() as Activity` (also `as?` and a Java cast) when the
  receiver's type is a `View` subtype, or the call is an implicit `getContext()` in a Kotlin or Java `View` subclass.
  As in Lint, the Kotlin property form `view.context` and a parenthesized call are not reported. Unlike Lint, an
  `is Activity` / `instanceof Activity` check is not reported: it is not a cast.
- `ArgInFormattedQuantityStringRes` reports format arguments of `Resources.getQuantityString` that are not a
  `getFormattedCount()` call (in Java, also a local initialized by one). The receiver must be typed `Resources` (or a
  Kotlin or Java source subclass, direct or indirect, with each supertype resolved through its declaring file's
  imports), or be Android's accessor (`context.resources`, `getResources()`, an unqualified `resources`) on a Context,
  View or Fragment, so a project's own `getQuantityString` wrapper or `Resources` lookalike is not reported. Missed:
  a supertype that only an on-demand import names (`import android.content.res.*`, then `: Resources(...)`), a
  supertype written through a typealias, and a parameter typed as a qualified nested class.
- `SpanMarkPointMissingMask` reports `==`/`!=` against a `Spanned` mark-point flag (`SPAN_EXCLUSIVE_EXCLUSIVE`, ...)
  whose other side does not mask with `SPAN_POINT_MARK_MASK` (a bitwise `and`/`&`; `or`/`|` does not mask). A
  parameter or local named like the flag shadows its static import. Unlike Lint, krit looks inside parentheses, so
  the correctly masked `(flags & Spanned.SPAN_POINT_MARK_MASK) == Spanned.SPAN_EXCLUSIVE_EXCLUSIVE` is not
  reported. Lint's quick fix, which inserts the mask, is not ported.

`SubscribeOnMain` reports `subscribeOn(AndroidSchedulers.mainThread())`, or `immediateMainThread()`, on RxJava 3's
`Observable`, `Flowable`, `Single`, `Maybe` and `Completable`. Lint resolves the receiver's type; krit requires the file
to import from RxJava 3 and not from RxJava 1/2 or Reactor, which also declare `subscribeOn`. As in Lint, a scheduler
variable counts when its initializer ends in `mainThread()`; a parameter does not, nor (in Java) a statically imported
`mainThread()`.

`RxObservableDoesNotEmit` and `RxFlowableDoesNotEmit` report a kotlinx-coroutines-rx `rxObservable`/`rxFlowable`
whose lambda never calls `send()` or `trySend()` on its `ProducerScope`. A nested factory is checked on its own. They
follow slack-lints main (c0e92cb): the 0.11.1 release looks for `kotlin.coroutines.ProducerScope`, which does not exist,
so it never reports on real code.

Five single-node checks resolve the names they need through the file's imports and stay silent when a same-file
declaration could shadow them:

- `AvoidUsingNotNullOperator` reports every Kotlin `!!`, at the operator. It differs from detekt's
  `UnsafeCallOnNullableType`, which needs type information and skips some receivers, so it is a separate rule.
- `ExceptionMessage` reports kotlin's `check`, `checkNotNull`, `require` and `requireNotNull` without a `lazyMessage`
  (trailing, positional or named), outside test sources. A call through an import alias (`import kotlin.require as req`)
  is not checked.
- `NullableConcurrentHashMap` reports a nullable key or value type argument of a `java.util.concurrent.ConcurrentHashMap`
  variable type or constructor call; in Java, a type argument annotated `@…Nullable`.
- `GuavaPreconditionsUsedInKotlin` reports Kotlin calls into `com.google.common.base.Preconditions`. Lint's quick fix,
  which renames `checkState` to `check` and leaves the message argument in a position `check` does not accept, is not
  ported.
- `ParcelizeFunctionProperty` reports function-typed primary constructor parameters of a `@Parcelize` class, including
  `kotlin.FunctionN` and same-file typealiases. As in Lint, `@IgnoredOnParcel` does not exempt them: it targets the
  property, and the detector reads the parameter.

`DenyListedApi` and `DenyListedBlockingApi` port `DenyListedApiDetector`'s fixed list for Kotlin and Java: RxJava 3
`hide()` and `blocking*()` calls, `Schedulers.newThread()`, `ContextCompat.getDrawable(context, id)`, Espresso's
`withId()`, `View.setOnClickListener(null)`, `Flow.launchIn()`, the kotlinx-coroutines-rx3 builders called without a
dispatcher, `runCatching`, the `LinkedList`, `Stack` and `Vector` constructors, and every method, constructor and
static field of `java.util.Date`, `java.util.Calendar` and `java.text.DateFormat`/`SimpleDateFormat`, including
static field imports and Kotlin property access and writes (`date.time`, `cal.timeInMillis = t`, and
`timeInMillis = t` or a plain `timeInMillis` read inside `cal.apply { }`). A listed top-level function called through
an import alias (`import kotlin.runCatching as rc`) counts too. An instance call
needs the receiver's type: from the source resolver, a declared type, a constructor or static factory (including
RxJava 3's and subjects' and relays' `create*`), a property of a class declared in the same file, or the implicit
receiver of `apply`/`run`/`with` or an enclosing View subclass. A class of the file's own package wins over an
on-demand import. A receiver krit cannot type (a chained operator's result, a constructor property of a class in
another file) is not reported. A Kotlin receiver typed as a Java source subclass of `View` is a View: the resolver
indexes Java source classes (#1885). As in Lint 0.11.1, the list's
`ResourcesCompat.getDrawable`, `ViewPager2.setId` and `runBlocking` entries never match. Differences from Lint:

- a top-level `runCatching` of the file's package (in any file, unless it is `private` to another file) shadows
  kotlin's, as the Kotlin compiler resolves it; Lint still reports it in some setups. Only a function the call can
  reach counts: an extension does not shadow a call without a receiver, and neither does a function that cannot
  take the call's arguments (`runCatching(a: Int, b: Int)` for `runCatching { 1 }`). A package extension of the
  name does shadow kotlin's `T.runCatching` for a call with a receiver.

  As in Kotlin, an unqualified call or property access resolves to a local declaration first, then to a member of
  the implicit receivers, innermost first: the receiver a scope-function lambda binds (`cal.apply { }`, `run`,
  `with`), an extension function's receiver, and `this` of the enclosing class, then of each class an `inner` class
  is nested in. Only then does it resolve to a top-level function of the file or its package. A lambda that binds no
  receiver (`xs.forEach { }`) is passed over. An enclosing class's member ranks below a closer receiver, and a
  source receiver that lacks the member is passed over. krit stops at a receiver it cannot type or see into (a
  library class other than the listed ones), so it never reaches an outer receiver's member through one. Not
  modelled: companion-object receivers, object literals' supertypes, and receivers bound by other functions with
  receiver lambdas (builders such as `buildString { }`);
- the detector also reports layout XML tags named after a listed constructor's class (`<java.util.LinkedList>`,
  which no real layout contains); krit does not check layouts.

The Dagger rules (`MustBeInModule`, `BindsMustBeAbstract`, `ProvidesMustNotBeAbstract`, `BindingReturnType`,
`BindingReceiverParameter`) port `DaggerIssuesDetector` for Kotlin and Java `@Binds`/`@Provides` methods. As in
Lint, a method gets at most one of the detector's issues, in the detector's order. Two of its IDs map onto existing
rules instead: `BindsWrongParameterCount` is a Lint alias of `BindsMismatchedArity`, and `RedundantBinds` of
`BindsReturnTypeMatchesParam`. Differences from Lint:

- a finding on a whole method is anchored at its first annotation or modifier. Lint starts the location at a KDoc,
  Javadoc or comment directly above it, which would put the finding outside the range a `@SuppressLint` on the
  method covers;
- `BindingReturnType` abstains on a Kotlin expression body without a declared type, unless the body is `Unit`.

`BindsTypeMismatch` and `DoNotCallProviders` complete the Dagger checks and look across the project:

- `BindsTypeMismatch` is the detector's last check: a `@Binds` method none of the earlier checks reported whose
  parameter type is not assignable to its return type. krit reports it only when the return type is a project class
  and the parameter is either a project class whose project supertypes never reach it, or a library type, which
  cannot implement a project type. Names resolve in the enclosing classes first, then through imports and the
  package. It abstains on a parameterized return type, a library return type, and a parameter or supertype it
  cannot place (a typealias, a generated class of a project package).
- `DoNotCallProviders` reports a call from main sources to a project method annotated `@Binds`, `@Provides` or
  `@Produces`, unless the innermost class is annotated `@Generated`. The call is matched through the class name
  (`Module.INSTANCE.m()` and `Module.Companion.m()` from Java too), the receiver's resolved or declared type, a
  `with`/`run`/`apply` receiver, or the enclosing class. Provider methods in libraries are not seen.

The `DoNotMock*` rules port `MockDetector` and, as in Lint, look only at test sources (`src/test`, `src/androidTest`
and the other test source sets). A mock site is a call to one of the detector's default factories
(`org.mockito.Mockito.mock`/`spy`, `org.mockito.kotlin.mock`/`spy`, `slack.test.mockito.mock`), also under an import
alias, or a field annotated `@org.mockito.Mock` or `@org.mockito.Spy`; Lint's `mock-factories` and `mock-annotations`
options are not read yet. The mocked type comes from a type argument, a class literal, the declared type of the field
or of the variable a `mock()` initializes, or a local variable those initialize. The detector's checkers run in its
order (platform, data, `@DoNotMock`, sealed, AutoValue, object, record), so a platform data class such as `kotlin.Pair`
is reported as a platform type, and a type annotated `@DoNotMock` is left to that check. A class reached only through an
on-demand import is resolved to that package when it is a well-known platform class (`android.content.Context`,
`java.util.Date`, ...); any other unindexed name might be a same-package class krit does not see, so it abstains.

`DoNotMockAnything` reports every mock. Lint keeps it disabled unless it is named, and so does krit: it is not
experimental, so `--experimental` does not turn it on, and it is marked noisy, so `--strict` leaves it off. Enable it
with `--enable-rules DoNotMockAnything` or in `krit.yml`.

Differences from Lint:

- a `mock()` passed as an argument, whose type Lint infers from the parameter, is not reported;
- `DoNotMockAnything` reports alongside the other `DoNotMock*` rules. Lint runs it first, so when it is enabled the
  others stay silent;
- `DoNotMockRecordClass` also reports Java records, which Lint 0.11.1's own tests leave out pending Lint support.

`DoNotCallViewToString` and `InflationInItemDecoration` port slack-lints' View checks for Kotlin and Java. They walk
Kotlin and Java source class hierarchies through the resolver, resolving each supertype through its declaring file's
imports, so a project class named `View` in another package does not count as Android's. A Java source class in the
middle of a hierarchy continues the walk: the resolver indexes Java source classes (#1885):

- `DoNotCallViewToString` reports a `toString()` call that resolves to an override declared in a subclass of
  `android.view.View`, including an inherited override and an unqualified call inside the class or in a plain lambda
  there, or an unqualified call in an extension function on that class, written directly, through a typealias, in
  parentheses or as a type parameter's bound (`fun <T : KView> T.f()`, any `where` bound). A receiver that is
  nullable, written so or through its alias or bound, is not reported. A call inside an `apply`/`run`/`with`/`build*`
  block, or inside an extension function on another type (`fun String.render() = toString()`, `List<KView>`, or a
  function type such as `(() -> Unit)`), whose receiver is another object, is not reported. As in Lint, a call that
  resolves to View's own `toString()` (a plain `View` or a framework widget) is not reported, and neither is a string
  template. An override declared in Java is not seen, because the resolver records Kotlin members only.
- `InflationInItemDecoration` reports, inside a class, object or anonymous class extending
  `RecyclerView.ItemDecoration` (directly, through source superclasses, or through `DividerItemDecoration` and
  `ItemTouchHelper`), an `inflate()` call on a `LayoutInflater` (a typed receiver, or a property or local initialized
  from `LayoutInflater.from(...)`), a static `inflate()` of a generated `…Binding` class (in a `databinding` package),
  or a static or member `inflate()` of a source class implementing `ViewBinding` (an extension `inflate()` is not the
  class's). A class or companion object nested inside the decoration is not part of it, as in Lint.

`InclusiveNaming` ports `InclusiveNamingSourceCodeScanner` for Kotlin and Java. It reports nothing until its
`blockList` option (Lint's `block-list`) lists words, for example:

```yaml
slack-lint:
  InclusiveNaming:
    active: true
    blockList: [master, slave, whitelist, blacklist]
```

As in Lint, a name matches when its lower-cased text contains an entry as written, and the names checked are those of
the file, its package and the declarations Lint's light classes have: classes, functions and methods, fields and
Kotlin properties (as the backing field and the `getX` getter, so a `val` constructor parameter is reported twice),
parameters, local variables and labels. A local function, a `for` loop variable and a destructured lambda parameter
are not checked, matching Lint. Differences from Lint:

- an `internal` Kotlin member is reported under its source name. Lint reports the JVM name, which carries a
  module-dependent suffix;
- the resource half of the detector (XML attribute names) is not ported.

`SerializableUsage` keeps slack-lints' Lint ID but is a generalization of `SerializableDetector`, not a port with
parity. The detector stops walking supertypes at the first class whose name does not contain `slack`, so outside
Slack's own packages it reports nothing. krit reports any Kotlin or Java class, interface, object, companion object
or record, in main or test sources, that names `java.io.Serializable` or `java.io.Externalizable` as a supertype
without also being an `android.os.Parcelable`. `@SuppressLint("SerializableUsage")` and `tools:ignore` for the ID
apply. A `lint.xml` entry does not turn it off while it is experimental: `--experimental`, `experimental: true` and
`active: true` all take precedence. Java serialization is fragile and a long-standing source of security holes, and Effective Java (3rd ed.)
Item 85 is titled "Prefer alternatives to Java serialization". On Android, a class passed through a `Bundle` or
`Intent` should implement `Parcelable`, usually through `@Parcelize`
([Parcelables and Bundles](https://developer.android.com/guide/components/activities/parcelables-and-bundles),
[Parcelable implementation generator](https://developer.android.com/kotlin/parcelize)). Android's
[unsafe deserialization](https://developer.android.com/privacy-and-security/risks/unsafe-deserialization) guidance
explains the attack surface `Serializable` adds. The rule is experimental and off by default. Its `packages` option
limits it to package prefixes, matched against each file's package declaration (`com.example` matches
`com.example.feature`, not `com.examples`; blank entries are ignored, and a list of only blank entries checks every
package):

```yaml
slack-lint:
  SerializableUsage:
    active: true
    packages: [com.example.app]
```

The rule reports only what the source proves:

- the supertype must resolve to java.io's interface, through an explicit import or alias, its full name, or a
  `java.io.*` import that no class of the file's package shadows. A `Serializable` declared where the supertype list
  can see it (in the file, an enclosing class or an enclosing block, or nested in a project supertype of an enclosing
  class) or in the same package, kotlinx.serialization's `@Serializable` annotation, and a typealias do not count. A
  library supertype is taken to declare no nested `Serializable`, and so is a name no source class of the package
  or a wildcard-imported package declares. A project without Kotlin files has no source index, so there the rule
  abstains on a nested class inside a class with a project supertype;
- every other supertype must be shown not to be Parcelable: a `java.`, `javax.` or `kotlin.` type, or a source class
  whose own supertypes all are. A library supertype, which might be Parcelable, makes the rule abstain;
- only the declaration that names the interface is reported, at its name (an unnamed companion object at its
  `companion` keyword). A subclass or implementation that is Serializable through a project supertype is not (Lint
  reports those inside `slack` packages), and neither are enums, annotation classes, anonymous objects and classes,
  or exceptions that are Serializable only through `Throwable`.

The differences from Lint are recorded in `internal/rules/testdata/slack_lint/serializable/divergences.txt`, against
what Lint reported on the same sources. `SerialVersionUIDInSerializableClass` reads the same Kotlin supertype list,
so a Kotlin class or object this rule reports for naming `Serializable` is one that rule checks for a
`serialVersionUID`.

`Deprecation` also answers to slack-lints' `DeprecatedCall` ID, so `@SuppressLint("DeprecatedCall")` and `lint.xml`
entries for it apply. `DeprecatedCall` reports calls to deprecated methods and constructors; `Deprecation` covers
those and deprecated property and type references too, and uses the compiler's verdict when the type oracle runs.
