### Fixed
- `ModuleDependencyCycle` and `LayerDependencyViolation` report on a directory scan of the Gradle build, as they did on a scan of one file in it: their findings sit on `build.gradle.kts`, and the Kotlin script policy dropped them there as architecture-rule findings on a script. Both rules now declare the Gradle script scope (#1761).
