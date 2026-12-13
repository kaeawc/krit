---
title: "Android Lint Manifest and Resource Checks (storage, themes, splash screens)"
section: "Android Lint ports"
rules:
  - ScopedStorage
  - SelectableText
  - CustomSplashScreen
  - VectorDrawableCompat
  - TranslucentOrientation
  - MissingMediaBrowserServiceIntentFilter
---

Ports of Android Lint 32.4.1 checks with recorded Lint output under `tests/fixtures/android-lint/<RuleID>/`:

- `ScopedStorage` (warning) reports `READ_EXTERNAL_STORAGE` / `WRITE_EXTERNAL_STORAGE` by the effective SDK
  (`min(targetSdk, maxSdkVersion)`): deprecated from 33, write access lost from 29 (from 30 with
  `requestLegacyExternalStorage`), nothing when `MANAGE_EXTERNAL_STORAGE` is also requested. `MANAGE_EXTERNAL_STORAGE`
  itself always reports the Play policy message. `tools:node="remove"` entries are skipped.
- `SelectableText` (opt-in, as in Lint) reports a `<TextView>` with an `android:id` and no `android:text`,
  `textIsSelectable`, `visibility` or `onClick`.
- `CustomSplashScreen` (warning, Kotlin and Java, target SDK 31+) reports a class whose name contains SplashScreen,
  SplashActivity, LaunchActivity or LaunchScreen (any case) and extends an Activity, an AndroidX or support Fragment,
  or a View. An unqualified supertype the file does not import from an Android package is a class of the file's own
  package, so a lookalike `Activity` there does not count.
- `VectorDrawableCompat` (error) applies below a literal `minSdk` 21: with `vectorDrawables.useSupportLibrary = true`
  (or Groovy's `setUseSupportLibrary(true)`), `android:src` naming a vector drawable; without it, `app:srcCompat`
  naming one. A module whose `useSupportLibrary` value is not a literal is skipped, and only vectors of the layout's
  own res directory count.
- `TranslucentOrientation` (warning, target SDK 26+) reports the first `android:windowIsFloating` (or un-prefixed
  `windowIsTranslucent`, matching Lint) item of a style used by an activity with a fixed portrait or landscape
  orientation, or of the application theme when such an activity has no theme. `setTheme()` calls are not followed.
- `MissingMediaBrowserServiceIntentFilter` (error, opt-in) ports `AndroidAutoDetector`: an app module's main manifest
  that names an Android Auto descriptor (`<meta-data android:name="com.google.android.gms.car.application"
  android:resource="@xml/NAME">`, anywhere in the manifest), where a `res*/xml*/NAME.xml` of a non-test source set has
  an `<automotiveApp>` with `<uses name="media">`, and no `<service>` has an `<intent-filter>` action
  `android.media.browse.MediaBrowserService`, is reported at its `<application>` element. Library modules are skipped;
  a service declared in another source set's or a dependency's manifest is not seen, as in Lint's per-module analysis.
