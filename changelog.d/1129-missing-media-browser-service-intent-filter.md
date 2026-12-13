### Added
- `MissingMediaBrowserServiceIntentFilter` (opt-in, error) ports Android Lint's `AndroidAutoDetector` check: an app
  whose manifest registers an Android Auto descriptor declaring `<uses name="media">` but has no `<service>` with an
  `android.media.browse.MediaBrowserService` intent-filter is reported at `<application>` (#1129).
