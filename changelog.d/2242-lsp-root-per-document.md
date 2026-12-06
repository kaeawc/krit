### Fixed
- The LSP no longer takes the project root only from the workspace folder. A marked workspace root still serves every
  document under it, as `krit .` does. A document outside a marked workspace root, for example in a workspace opened at
  an unmarked parent folder, uses its own marked root, as `krit <file>` does, so it reports the path-based findings the
  CLI reports on the project. Each such root gets its own analyzer, so no analysis changes the root another one reads
  (#2242).
