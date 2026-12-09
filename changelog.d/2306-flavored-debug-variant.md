### Fixed
- The Gradle plugin exports a flavored Android module's debug variant (`demoDebug`) by default, instead of its
  alphabetically first variant (such as `demoBenchmarkRelease`). The model then has the module's unit-test and
  androidTest source sets, so their files compile against their own dependencies (#2306). A requested name that
  matches no variant picks a variant of that build type, then of that flavor, then a debug build.
