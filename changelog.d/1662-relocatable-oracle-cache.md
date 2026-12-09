### Changed
- The type-oracle cache (`.krit/types-cache/` and the oracle entries of `.krit/store/`) hits after a restored `.krit/`
  lands in a checkout at another absolute path, with its jars under another `GRADLE_USER_HOME`: entries record their
  dependency closure and smart-cast declaration files relative to the repository, and the cache scope and compilation
  fingerprint identify jars by content. Unchanged files no longer start the `krit-fir` JVM after a CI cache restore
  (#1662).

### Fixed
- A `.krit/types.json` restored into another checkout with its modification time kept is no longer reused there; its
  file keys name the old checkout (#1662).
