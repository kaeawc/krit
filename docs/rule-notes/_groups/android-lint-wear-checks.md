---
title: "Android Lint Wear Checks"
section: "Android Lint ports"
rules:
  - WearableConfigurationAction
  - WearableActionDuplicate
  - WatchFaceForAndroidX
  - WearBackNavigation
  - WearMaterialTheme
  - SquareAndRoundTilePreviews
  - TilePreviewImageFormat
  - StartActivityAndCollapseDeprecated
  - ActivityIconColor
  - MissingOnPlayFromSearch
---

Ports of Android Lint 32.4.1's Wear OS detectors under their Lint IDs, severities and messages. Each has project
fixtures under `tests/fixtures/android-lint/<RuleID>/` with `lint-32.4.1.txt`, the findings Lint reported for the same
Gradle module (recorded with `scripts/lint-parity-record.sh`, AGP 9.4.1); `TestAndroidLintParityFixtures` in
`cmd/krit` replays krit on each and requires the same file, line, column and message.

- `WearableConfigurationAction` (warning) reads each `AndroidManifest.xml` of a project that may depend on
  `androidx.wear.watchface:watchface` and is not a Watch Face Format project. With the
  `wearableConfigurationAction` metadata set to `WATCH_FACE_EDITOR` and no intent filter for that action it reports
  "Watch face configuration activity is missing" at the metadata name. Below minSdk 30 it also reports an editor
  intent filter without the `WEARABLE_CONFIGURATION` category, and an editor intent filter without the metadata.
- `WearableActionDuplicate` (warning) reports a second intent filter for the editor action. Like Lint, the finding
  (and the `tools:ignore` that silences it) sits on the first such `<action>`.
- `WatchFaceForAndroidX` (warning) reports `wearableConfigurationAction` metadata whose value is not
  `WATCH_FACE_EDITOR`, at the value (or the element when the value is missing), only when the build scripts declare
  `androidx.wear.watchface:watchface`. Lint 32.4.1 does not skip Watch Face Format projects here, so krit does not.
- `WearBackNavigation` (warning) reports `<item name="android:windowSwipeToDismiss">false</item>` in any values
  folder of a module whose manifest declares the `android.hardware.type.watch` feature.
- `WearMaterialTheme` (error, Kotlin and Java) reports an import of `androidx.compose.material.MaterialTheme` in such a
  module; a file belongs to the nearest module root above it, so a phone module nested in a Wear project is not
  checked. Lint compares the import text, so an aliased import and `MaterialTheme.*` count; Material 3 imports do not.

- `SquareAndRoundTilePreviews` (warning) reports a tile service (a `<service>` with the
  `androidx.wear.tiles.action.BIND_TILE_PROVIDER` action) without an `androidx.wear.tiles.PREVIEW` metadata ("Tiles
  need preview assets", in any project). In a Wear module it also reads the binary drawables named by each
  `@drawable/` preview in every source set's `drawable*` folders and reports, at the metadata's resource value, a
  preview found only in folders whose name contains `round` or only in the others. This is Lint 32.4.1's behavior;
  later Lint renamed the check `TilePreviews` and dropped the round/square requirement.
- `TilePreviewImageFormat` (error) reports, at the same value, a preview image that is not square or is smaller than
  384px in either dimension. PNG, JPEG and GIF headers are decoded; a WebP preview is 0x0, as it is for Lint, whose
  `ImageIO` has no WebP reader; other formats are skipped.
- `StartActivityAndCollapseDeprecated` (Kotlin and Java) reports the argument of `startActivityAndCollapse(Intent)` on
  a `TileService`: an error from target SDK 34, a warning below. The receiver must be proven a `TileService` (an
  implicit or `this` receiver in a class whose same-file supertype chain reaches it, or a receiver declared as one)
  and the argument an `Intent` (a constructor call, a variable declared or initialized as one, or an `Intent` builder
  call on one); the `PendingIntent` overload and same-named methods of other classes are not reported.

Lint checks the merged manifest; krit checks each manifest file it finds (variant manifests included) on its own, so
a finding that needs entries from two manifests combined, such as watch face metadata in one and a component in
another, or a component declared only in a library manifest, is not seen. The watch face dependency is read from
build scripts and version catalogs.

- `ActivityIconColor` (warning, Kotlin and Java) ports Lint 32.4.1's `ActivityIconColorDetector`. It collects the
  `R.<type>.<name>` arguments of `setAnimatedIcon` and `setStaticIcon` on an `androidx.wear.ongoing.OngoingActivity.Builder`
  (a builder constructor, a chain of builder methods on one, a variable declared or initialized as one, or the receiver
  of an `apply`, `run` or `with` lambda) in the module's non-test sources, keyed by resource name as Lint does. In
  the module's `drawable*` and `mipmap*` folders it then reports, at the value, each `fillColor`, `strokeColor` or
  `color` attribute of an XML file with that name whose value is a `#rrggbb` color other than black or white, and, at
  the setter's argument, each PNG, JPEG or GIF with that name that is not white: every pixel transparent, white, or a
  gray anti-aliasing pixel that differs from a neighbor. The message names the setter ("The static icon for an ongoing
  activity should be white with a transparent background"). `@SuppressLint("ActivityIconColor")` silences a bitmap
  finding and `tools:ignore` a vector one. A builder only type information could prove, a resource ID held in a
  variable, and WebP icons (no `ImageIO` reader in Lint either) are not reported. Its project fixtures under
  `tests/fixtures/android-lint/ActivityIconColor/` follow the detector's bytecode but have no recorded Lint output yet.

- `MissingOnPlayFromSearch` (error, Kotlin and Java) ports Lint 32.4.1's `AndroidAutoDetector` check of that ID. A
  module is an Android Auto media app when a manifest `<meta-data android:name="com.google.android.gms.car.application"
  android:resource="@xml/<name>">` (in the res directory's source set manifest or the module's main manifest) names an
  XML resource whose `<automotiveApp>` has a `<uses name="media"/>` child. In such a module it reports, at the class
  name, each non-test class, object or anonymous class that is not abstract or sealed and extends
  `android.media.session.MediaSession.Callback` or `android.support.v4.media.session.MediaSessionCompat.Callback`
  (directly or through project classes) without declaring `onPlayFromSearch(String, Bundle)` anywhere in its body.
  Like Lint, the `MEDIA_PLAY_FROM_SEARCH` intent-filter is not part of the condition. A callback superclass from a
  library class, or one only type information could prove, is not reported. Its project fixtures under
  `tests/fixtures/android-lint/MissingOnPlayFromSearch/` reproduce Lint's own test case (`MSessionCallback.java:5`) but
  have no recorded Lint output yet.
