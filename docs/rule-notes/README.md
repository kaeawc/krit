# Rule notes

Hand-written prose for the generated rule pages. `go run ./cmd/krit-docgen` renders it; mkdocs does not publish
these files directly.

- `<RuleID>.md`: one rule's semantics, divergences from Lint and known limits. It appears under "Notes" on that
  rule's page. The file name must be a registered rule ID.
- `_groups/<group>.md`: notes shared by a group of rules, such as the checks ported from one Lint library. It starts
  with front matter:

  ```yaml
  ---
  title: "AndroidX Startup"
  section: "AndroidX Lint ports"
  rules:
    - EnsureInitializerNoArgConstr
    - EnsureInitializerMetadata
  ---
  ```

  The group gets a page under `rules/notes/`, listed under its `section` on the generated
  rule notes index (`rules/notes/index.md`), and its text appears on the page of every rule it lists.

Write links relative to the note file, as GitHub shows them. A hand-written page is `../rules.md` from a rule note
and `../../rules.md` from a group note; another group is `androidx-startup.md` from a group note; a rule's note is
`../LogConditional.md` from a group note.
docgen rewrites them for the generated pages. A note that names an unregistered rule fails `krit-docgen`, the docs
build and `go test ./internal/docgen/`.

A new rule or a follow-up to one edits these files, not `docs/rules.md` or `docs/androidx-lint-ports.md`.
