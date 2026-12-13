### Changed
- A warm run whose only full-parse reason is a resolver rule parses its cache misses alone again: the resolver
  indexes every cached file from the type-index cache, parsing only the files without an entry, and the cached files
  a declaration change re-analyzes are parsed on demand before dispatch (#1803).
