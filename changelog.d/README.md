# Changelog fragments

Don't edit `CHANGELOG.md` directly. Each PR adds its changelog entry as one new file here, a fragment. A new file
never conflicts with another PR, while every PR that edits `CHANGELOG.md`'s `## [Unreleased]` lists conflicts with
the others on GitHub (#1807).

## Format

- Name it `<issue>-<slug>.md`, such as `1807-changelog-fragments.md`: letters, digits, `.`, `_` and `-`, starting
  with a letter or digit. A PR without an issue can use its branch name with `/` replaced by `-`, such as
  `work-foo-bar.md`. Names starting with `.` (`.DS_Store`, editor swap files) are ignored.
- Put the entries under one or more `### <Category>` headings, using the categories `CHANGELOG.md` uses:
  `Added`, `Changed`, `Deprecated`, `Removed`, `Fixed`, `Security`.
- Under each heading, write each entry as a `- ` bullet. Indent its continuation lines by two spaces, and wrap them
  at 120 columns like `CHANGELOG.md`. No other headings, and no text outside a bullet.

Example, `changelog.d/1234-unsafe-cast-generics.md`:

```markdown
### Fixed
- `UnsafeCast` no longer reports a cast to a type parameter's own bound inside a generic function, where the cast
  cannot fail (#1234).

### Changed
- `UnsafeCast` reads the receiver's declared type from source type inference instead of its spelling (#1234).
```

`go run ./internal/devtools/changelogfrag lint` validates every fragment. `scripts/pre-push.sh` and CI's `changelog`
job run it, and both fail when a branch adds lines under `CHANGELOG.md`'s `## [Unreleased]` itself. To reword or fix
an existing entry, delete it from `CHANGELOG.md` and put the new wording in a fragment. Deleting a line from
`CHANGELOG.md` is allowed.

## Assembly

`scripts/changelog-assemble.sh` folds every fragment into `CHANGELOG.md` and deletes the fragments. The entries go at
the top of their category's list, in fragment order: by leading issue number, then by name. A category the section
lacks gets its heading in the order above. With no fragments, the script changes nothing.

```bash
scripts/changelog-assemble.sh                    # into ## [Unreleased]
scripts/changelog-assemble.sh 0.6.0 [2026-12-01] # release: rename ## [Unreleased] to ## [0.6.0] - <date>,
                                                 # then fold the fragments into it
```

Folding fragments into a `## [X.Y.Z]` section that already exists, a released one, is refused so a mistyped version
fails; `scripts/changelog-assemble.sh --force X.Y.Z` does it on purpose.

The release PR runs it with the version ([docs/release.md](../docs/release.md)). Its own lines under
`## [Unreleased]` come from the fragments it deletes, so the direct-edit check lets them through.

## Branches opened before fragments

Branches opened before `changelog.d/` reached `main` may keep their own `CHANGELOG.md` entries until they merge.
The check skips a branch whose merge base has no `changelog.d/README.md`. Otherwise it asks `git blame` which commit
added each new `## [Unreleased]` line, and lets the line through only when that commit was authored before the
commit that added `changelog.d/README.md` landed on `main` (the cut-over). So:

- A rebase, amend or fixup keeps author dates, so an old PR's entries stay exempt through rebases.
- A line added or reworded after the cut-over needs a fragment, even on an old branch.
- Cherry-picking an old commit exempts only the lines that commit added, not the rest of the branch.
- Squashing an old branch into a new commit (`git reset --soft` and a plain `git commit`) gives its lines a new
  author date, so they lose the exemption. `git commit -C <a commit from before the cut-over>` reuses that commit's
  author date; or move the entry to a fragment.
- A merge commit that resolves a conflict in `CHANGELOG.md` with a line that differs from both parents gets that line
  blamed to the merge, whose author date is after the cut-over, so the line loses the exemption. Resolve the conflict
  by keeping the line from one parent as it was, or move the entry to a fragment.

The check needs the history back to the merge base and to the commit that added this file. A shallow clone is
refused, with a `git fetch --unshallow` hint and nothing else, only when its history stops before either; a deeper
one is checked like any other.
