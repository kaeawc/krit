### Added
- `ActivityIconColor`, a port of Android Lint 32.4.1's `ActivityIconColorDetector` under its Lint ID, severity and
  messages (Kotlin and Java). It reports a colored `fillColor`, `strokeColor` or `color` in the drawable XML, and a
  bitmap that is not white, passed to `OngoingActivity.Builder.setAnimatedIcon` or `setStaticIcon`. The builder must be
  proven from source. Resource-scope rules that read the sources now honor `@SuppressLint` and the per-file excludes
  for the findings they report into source files (#1125).
