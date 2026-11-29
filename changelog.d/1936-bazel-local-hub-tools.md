### Fixed
- Bazel: with `KRIT_BAZEL_LOCAL_DIST` (or a local `krit_toolchains` override) lacking `krit-lsp` or `krit-mcp`,
  `@krit//:krit-lsp` and `:krit-mcp` no longer dangle and break `bazel build @krit//:all`; the missing tool is
  declared incompatible with every platform instead (#1936).
