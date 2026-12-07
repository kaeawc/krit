# Krit - Neovim Setup

## Prerequisites

- [nvim-lspconfig](https://github.com/neovim/nvim-lspconfig)
- `krit-lsp` binary on your `$PATH` (build with `go build -o krit-lsp ./cmd/krit-lsp/`)

## Installation

Copy the contents of `init.lua` into your Neovim config (`~/.config/nvim/init.lua` or a dedicated plugin file like `lua/plugins/krit.lua`).

## Configuration

The client starts `krit-lsp` at the nearest directory holding `krit.yml`, `.krit.yml`, a Gradle settings or build file, or a Bazel `MODULE.bazel`, `WORKSPACE.bazel` or `WORKSPACE`. In a Bazel workspace, run `bazel run @krit//:export_model -- //...` so the server has the classpath, and run it again after a BUILD or dependency change. The server warns when the model is missing or lists jars that no longer exist, but not when a BUILD file added a dependency the model doesn't list yet.

The LSP server auto-detects `krit.yml` or `.krit.yml` in your project root. To use a custom config path, pass it via `init_options`:

```lua
lspconfig.krit.setup({
  init_options = {
    configPath = '/path/to/krit.yml',
  },
})
```

## Keybindings

The default config maps `<leader>ca` to code actions. Diagnostics appear inline via Neovim's built-in diagnostic UI.
