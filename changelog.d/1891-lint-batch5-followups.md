### Added
- `ScopedStorage`, `SelectableText`, `CustomSplashScreen`, `VectorDrawableCompat` and `TranslucentOrientation`, ports
  of Android Lint 32.4.1's `ScopedStorageDetector`, `TextViewDetector` (SelectableText), `SplashScreenDetector`,
  `VectorDrawableCompatDetector` and `TranslucentViewDetector` under their Lint IDs. Findings match Lint on 25
  recorded project fixtures (#1259, #1273, #1266, #1288, #1279).

### Fixed
- `CustomSplashScreen`, and the other Lint ports that check a supertype through the known Android names, no longer
  take an unqualified name the file does not import from an Android package for the Android class: a same-package
  lookalike `Activity` is followed through its own hierarchy, as Lint resolves it (#1891).
- `VectorDrawableCompat` reads Groovy's `vectorDrawables.setUseSupportLibrary(true)` and `useSupportLibrary true`,
  and skips a module whose value is not a literal instead of giving `app:srcCompat` the wrong message. The module
  path in its message is `:/build.gradle` for the root project, and the settings search no longer leaves the module's
  build for an unrelated ancestor more than seven directories up (#1891).
