### Changed
- Kotlin custom rules (`--custom-rule-jars`) send files to krit-fir in batches of 200 instead of one request per file.
  The rule selection and the Gradle, manifest, resources, module and cross-file payloads go up once per scan as a
  session the batches refer to. `--perf` reports the phase
  as `kotlinCustomRules` with its request and payload-upload counts. A krit-fir that predates sessions still gets one
  `analyzeFile` request per file, with a warning (#2141).

### Fixed
- A custom rule that throws on one file no longer fails the scan. The error is reported on stderr and the other files
  keep their findings; a failed daemon request still fails the scan. Rule options from `pluginRules:` in `krit.yml`
  now reach the rule's `RuleContext.config` (#2141).
