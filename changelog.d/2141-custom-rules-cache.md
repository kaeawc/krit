### Changed
- A scan that loads `--custom-rule-jars` keeps the findings bundle, so a warm run with no input change is served from it for built-in and custom rules alike instead of re-running every rule. The bundle key covers each rule jar's content, the `pluginRules` config, the `--only-scope`/`--exclude-scope` filter, the krit-fir jar that runs the rules, and the classpath and out-of-scan source roots the custom-rule compile reads; changing any of them misses. A run in which a custom rule could not check a file is not saved, so the next run checks again (#2141). A blank `.kt` file is no longer a custom-rule file error.

### Fixed
- A resident krit-fir daemon reloads a custom rule jar that was rebuilt at the same path, so later scans run the new rules instead of the classes it loaded first (#2141).
