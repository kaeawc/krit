### Added
- `MissingOnPlayFromSearch`, a port of Android Lint 32.4.1's `AndroidAutoDetector` check under its Lint ID, severity
  and message (Kotlin and Java). In a module whose car application meta-data names an `automotiveApp` descriptor
  with `<uses name="media"/>`, it reports each non-abstract `MediaSession.Callback` or `MediaSessionCompat.Callback`
  subclass that does not declare `onPlayFromSearch(String, Bundle)` (#1130).
- `MissingOnPlayFromSearch` findings match Lint on 2 recorded project fixtures (#1130).
