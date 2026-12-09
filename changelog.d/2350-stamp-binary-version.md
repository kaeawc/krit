### Fixed
- The Gradle plugin no longer stamps the model with a krit older than 0.6.0. Such a binary has no
  `gradle-model key` command, so it read `gradle-model` as a scan path, scanned the build and failed with a misleading
  `stat …/gradle-model` error. The build now says which krit version stamping needs (#2350).
