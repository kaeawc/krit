### Fixed

- The Android SDK-level cache key spells module directories against the scan root, so moving a lone SDK-declaring build script to another directory of the checkout no longer reuses findings computed with the old levels (#1855).
