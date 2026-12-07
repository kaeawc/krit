### Fixed
- `krit-lsp` drops the analyzer of a project root when its last open document closes, so a long session no longer keeps one per root it ever visited. The next open rebuilds it (#2255).
