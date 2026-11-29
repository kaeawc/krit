### Fixed
- The manifest Lint ports (`ScopedStorage`, `TranslucentOrientation` and the others that read the target SDK) take
  the module's build-script `targetSdk` over the manifest's `uses-sdk`, as AGP merges it and Lint reads it, and read a
  `targetSdk` or `minSdk` the build script takes from a version catalog (#1891).
