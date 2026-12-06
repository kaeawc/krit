### Fixed
- `--delta` reports new findings when the working directory or a scan path is spelled through a symlink to the
  repository, as on macOS, where `/tmp` is a symlink to `/private/tmp`. git names the repository by its physical path,
  so the scan path did not map into the base worktree, the base scan scanned this checkout, and every new finding was
  filtered out. Paths are now compared by their physical path too, the build model is forwarded the same way, and a
  scan path outside the repository is an error instead of a base scan of this checkout (#2261).
