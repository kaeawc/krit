### Fixed
- CI keys every krit-fir shadow-jar cache on the jar's own source hash (`krit-dev-jar-hash`), so a change to only `LICENSE`, the notices, a `gradle.properties` or a resource under `src/main` misses the cache instead of testing against the previous jar. A test fails when a krit-fir jar cache key uses `hashFiles` (#2074).
