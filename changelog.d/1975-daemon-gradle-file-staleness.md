### Fixed
- The daemon no longer serves stale Gradle-file findings (#1975). It sees a `gradle.properties` edit, so removing
  `kotlin.experimental.tryK2` drops its `ObsoleteKotlinVersionFlags` finding. The findings bundle keys the
  `gradle.properties` files and version catalogs beside the scanned build scripts, so a `libs.versions.toml` edit
  drops a `VersionCatalogDuplicateVersion` finding, in the daemon and in process. A scan from another directory or
  with another spelling of the root (`.`, the absolute path, `..` from a module) reports paths relative to its own
  root instead of ones an earlier scan's directory made up.
