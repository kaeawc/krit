### Changed
- A Gradle build that exports or finds up to date every model in `.krit/gradle-model` now stamps it by running
  `krit gradle-model key --write` with the binary the krit tasks use, so the per-module library gates apply without
  a separate step. A build whose stamp is gone stamps it again once every model is confirmed. When no binary is
  available (an offline build uses only a downloaded one) or the command fails, the build succeeds with a warning that
  names the manual command, and the model stays unstamped. The `krit.exportModel.writeStamp=false` Gradle property
  turns it off; `krit gradle-model key --write` stays for Bazel and manual flows (#2277).
- The Gradle model stamp now covers a script applied with `project.apply { from(...) }` or
  `rootProject.apply(from = ...)` (a `rootProject` receiver resolves a relative path against the build root), and
  keeps the project-wide check when such a target is not a literal path inside the root. A version built by
  appending a `"-SNAPSHOT"` literal (`base + "-SNAPSHOT"`) now counts as unpinned (#2277).
