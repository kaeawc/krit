### Fixed
- `krit lsp` notices a project root marker (`.git`, `.hg`, `.jj`, `krit.yml`, `.krit.yml`, `settings.gradle` or
  `settings.gradle.kts`) created or deleted while it runs. A client that supports dynamic registration of
  `workspace/didChangeWatchedFiles` is asked to watch them, and on a change the server forgets the memoized roots,
  drops the changed root's analyzer and re-publishes diagnostics for the open documents whose root changed. Other
  clients keep the roots found until a config reload (#2246).
- A document under a marked root other than the workspace folder uses that root's own `krit.yml` when it has one,
  as `krit` run on that root does, and the workspace config otherwise. Editing or saving that `krit.yml` rebuilds
  the root's analyzer. The workspace folder's config, and a `configPath` the client sets, work as before (#2246).
