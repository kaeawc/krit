### Changed
- LSP rename renames a top-level function across the workspace: its declaration, the calls and callable references (`::name`) that resolve to the same overload, and its imports, keeping `as` aliases. It refuses when a use's overload is unknown or matches several declarations, when a file's import also serves another overload it uses, and for top-level properties (#2327).
