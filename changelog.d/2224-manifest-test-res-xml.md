### Fixed
- The manifest cache keys cover the res/xml files of every source set beside the manifest, test ones included, when
  `NetworkSecurityConfig`, `PinSetExpiry`, `MissingBackupPin`, `AcceptsUserCertificates` or `LocaleConfigMissing` is
  active. Editing one of those files in a test source set no longer leaves a warm run reporting the old findings (#2224).
