---
title: "Android Lint Performance Checks (manifest and resources)"
section: "Android Lint ports"
rules:
  - WearableBindListener
  - DuplicateStrings
  - DuplicateDivider
  - SyntheticAccessor
---

- `WearableBindListener` (fatal) reports `com.google.android.gms.wearable.BIND_LISTENER` in an intent filter of a
  `<service>`, only in Gradle projects, as Lint does. With `com.google.android.gms:play-services-wearable` 8.2.0 or
  later declared (or declared without a readable version), the message is "The ... action is deprecated". Otherwise,
  from compileSdk 24, it asks to upgrade to 8.2.0 or later. Lint's variant naming the newest version installed in
  the SDK's Maven repository is not reproduced. Activities and other components are not checked.
- `DuplicateStrings` (opt-in, as in Lint) compares the `<string>` values of every values folder. Folders are grouped
  by locale (language and region); qualifiers such as `-night` share the default locale. Values are compared
  case-insensitively after Lint's quote stripping, so leading or trailing whitespace keeps two strings apart.
  `translatable="false"` strings, strings with child elements (markup or `xliff:g`) and empty strings are skipped.
  Each group is reported once, at the first definition in Lint's folder order. The message lists the names sorted as
  Lint sorts them and adds the `android:inputType`/`android:capitalize` note when the case varies. The resource index
  spans every module krit scans, which matches Lint on an app module that checks its dependencies.

- `DuplicateDivider` (Kotlin and Java) reports a class named `DividerItemDecoration` that extends
  `android.support.v7.widget.RecyclerView.ItemDecoration` (directly, through a class of the file, or through the
  resolver's hierarchy) and declares `HORIZONTAL_LIST` and `VERTICAL_LIST`. Fields, Kotlin properties and companion
  properties all count. Lint registers only the support-library supertype, so an androidx `ItemDecoration` subclass is
  not reported.
- `SyntheticAccessor` (Kotlin and Java, opt-in as in Lint) reports a private method, constructor or Java field used
  from a different class of the same file. That covers inner, nested, local and anonymous classes, the outer class,
  and the Kotlin file class for a top-level `private fun` called from a class. References resolve lexically:
  - an unqualified name binds to the innermost enclosing class declaring it (locals and local functions shadow);
  - `this`/`this@Outer`/`Outer.this`, a class name, a constructor call or a declared variable gives the receiver's
    class;
  - private extension functions resolve from the receiver's declared type.

  As in Lint, Kotlin properties, compile-time constants, lambdas (same class), calls from a companion object,
  sealed-class constructors, and constructors taking a value class are not reported. krit abstains in three cases:
  - for receivers whose type the file does not show;
  - in `apply`/`run`/`with` lambdas;
  - past a superclass declared elsewhere, for names a framework class could declare (single words and `get…`,
    `set…`, `on…`, `add…`, `start…`-style names), which Lint resolves with the compiler.
