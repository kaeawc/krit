### Added
- `MissingMediaBrowserServiceIntentFilter` (opt-in, error) ports Android Lint's `AndroidAutoDetector` check: an app
  whose manifest registers an Android Auto descriptor declaring `<uses name="media">` but has no `<service>` with an
  `android.media.browse.MediaBrowserService` intent-filter is reported at `<application>` (#1129).
- `MissingMediaBrowserServiceIntentFilter` findings match Lint on 2 recorded project fixtures (#1129).

### Fixed
- The Android project findings cache and the findings bundle now key on the `res*/xml*` files the res/xml manifest rules read
  (`NetworkSecurityConfig` family, `LocaleConfigMissing`, `MissingIntentFilterForMediaSearch`,
  `MissingMediaBrowserServiceIntentFilter`), so a warm scan no longer replays a finding after a
  descriptor in a folder such as `res-custom` changes (#1129).
