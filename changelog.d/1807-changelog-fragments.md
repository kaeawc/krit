### Changed
- Changelog entries are fragments now: each PR adds a `changelog.d/<issue>-<slug>.md` file instead of editing
  `CHANGELOG.md`, so open PRs no longer conflict on the `## [Unreleased]` lists. `scripts/changelog-assemble.sh` folds
  the fragments into `CHANGELOG.md` (with a version, it renames `## [Unreleased]` for a release first), and
  `scripts/pre-push.sh` and CI's `changelog` job reject malformed fragments and lines added under `## [Unreleased]`
  by hand. `CHANGELOG.md` no longer uses `merge=union`, which silently kept stale lines of reworded entries (#1807).
