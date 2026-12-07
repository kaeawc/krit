### Changed
- `MODULE.bazel`, `WORKSPACE.bazel` and `WORKSPACE` mark a project root, as `settings.gradle` does, so a Bazel-only checkout without a VCS marker gets a project root for path heuristics, caches and the LSP. The Neovim config starts the LSP at those roots too, and at a Groovy `settings.gradle` (#2312).
