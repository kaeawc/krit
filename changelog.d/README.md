# Changelog fragments

Don't edit `CHANGELOG.md` directly. Each PR adds its changelog entry as one new file here, a fragment. A new file
never conflicts with another PR, while every PR that edits `CHANGELOG.md`'s `## [Unreleased]` lists conflicts with
the others on GitHub (#1807).

## Format

- Name it `<issue>-<slug>.md`, such as `1807-changelog-fragments.md`: letters, digits, `.`, `_` and `-`, starting
  with a letter or digit. A PR without an issue can use its branch name.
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

The release PR runs it with the version ([docs/release.md](../docs/release.md)). Its own lines under
`## [Unreleased]` come from the fragments it deletes, so the direct-edit check lets them through.

## Branches opened before fragments

Branches opened before `changelog.d/` reached `main` may keep their `CHANGELOG.md` edits until they merge. The check
skips a branch whose merge base has no `changelog.d/README.md`, or that has a commit authored before the commit that
added it landed on `main`. A rebase keeps author dates, so such a branch stays exempt after a rebase too.
