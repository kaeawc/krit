### Fixed
- LSP hover shows the severity from the config of the document's own root, as its diagnostic does, instead of the workspace config. Saving or watching a change of the workspace folder's own `krit.yml` now reloads the workspace config and rebuilds the workspace analyzer before the open documents are re-published (#2255).
