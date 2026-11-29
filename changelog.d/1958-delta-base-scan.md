### Changed
- `--diff REF` and `--delta REF` count a new file that git neither tracks nor ignores (not yet `git add`ed) as
  changed, with every line changed, in the daemon-routed scan too; a new untracked build file triggers `--delta`'s
  build-change warning (#1958).

### Fixed
- Ctrl-C or SIGTERM during `--delta`'s base-ref scan no longer leaves its `krit-delta-*` worktree registered and its
  temporary directories behind: the base scan stops and both are removed before krit exits (#1958).
- `--delta`'s base-ref scan gets `--fail-on-degraded` and `--gradle-project-outputs` (naming this checkout's file),
  so both sides resolve the same built project outputs; a `--config` or scan path outside the repository given
  relatively is passed absolute instead of naming a file beside the worktree (#1958).
