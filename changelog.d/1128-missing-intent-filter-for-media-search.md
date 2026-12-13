### Added
- `MissingIntentFilterForMediaSearch`, a port of Android Lint 32.4.1's `AndroidAutoDetector` check of the same name:
  an app whose car-application `<meta-data>` names an `@xml` Android Auto descriptor declaring `<uses name="media"/>`,
  and whose manifest has no `<intent-filter>` with the `android.media.action.MEDIA_PLAY_FROM_SEARCH` action, is
  reported at `<application>`. Library and test modules are skipped, as Lint does. The finding's position and message
  match Lint's `AndroidAutoDetectorTest.testMissingMediaSearchIntent` (#1128).
