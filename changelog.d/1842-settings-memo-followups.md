### Fixed
- The settings memo (`.krit/cache/settings-memo.gob`, #1842) is not rewritten by a `--no-cache` scan, and
  `--clear-cache` and a daemon's cache clear remove it. A daemon whose memo is full of used parses starts over
  instead of parsing every new settings file on each discovery.
