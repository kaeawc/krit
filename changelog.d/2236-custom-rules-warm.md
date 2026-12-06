### Changed
- A scan with `--custom-rule-jars` starts or connects to the custom-rule krit-fir daemon only when the custom rules run, so a warm run served from the findings bundle starts no JVM. A run hashes the out-of-scan source roots of the custom-rule compile once, not once per bundle lookup (#2236).
