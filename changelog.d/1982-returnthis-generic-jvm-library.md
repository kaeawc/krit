### Added
- `ReturnThis`, `UseSdkSuppress` and `AnnotateVersionCheck`, ports of Android Lint 32.4.1's `ReturnThisDetector`,
  `SdkSuppressDetector` and `SdkIntDetector` (Kotlin and Java), and `VisibleForTests` as a Lint alias of
  `VisibleForTestingCallerInNonTest` (so `@SuppressLint`, baselines and a lint.xml `ignore` for `VisibleForTests`
  also apply to the krit rule). Findings match Lint on 12 recorded project fixtures (#1256, #1261, #1260, #1255).

### Fixed
- `ReturnThis` reports an override of a generic `@ReturnThis` method, such as `set(value: Int)` in a `Setter<Int>`
  overriding `set(value: T)`, mapping type arguments through each supertype, for Kotlin and Java (#1982).
- `AnnotateVersionCheck` and `ReportShortcutUsage` no longer take a JVM library module for an Android library:
  `java-library` and convention ids with a `jvm` or `java` segment, such as `nowinandroid.jvm.library`, don't count
  (#1982).
