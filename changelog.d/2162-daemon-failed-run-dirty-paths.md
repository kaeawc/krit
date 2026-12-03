### Fixed

- The daemon puts the watcher's drained dirty paths back when an analyze fails or is cancelled, so the next scan no longer trusts an empty dirty set and misses the edits the failed run had drained (#2162).
