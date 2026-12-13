### Added
- `--keep-unverified` reports the Go findings of FIR-required rules (`fir.requireAuthoritativeRules`) in files FIR
  could not compile instead of withholding them, with their confidence halved and an `unverified` marker: JSON
  `"verification": "unverified"`, SARIF `properties.unverified`, Checkstyle `verification="unverified"` and a plain
  `(unverified)` suffix. `summary.fir.keptUnverified` counts them instead of `withheld`; such scans run in-process
  (#1755).
