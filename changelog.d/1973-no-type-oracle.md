### Added
- `--no-type-oracle` is the documented way to turn off the type oracle; source-level type inference keeps running
  and no findings change (#1973).

### Changed
- `--no-type-inference` is a deprecated alias of `--no-type-oracle`: it sets the same option and prints a one-line
  deprecation warning on stderr. In-process runs now key the findings cache the same for both spellings (#1973).
