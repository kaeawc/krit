# AndroidX Lint ports

Krit ports the Lint checks that AndroidX libraries bundle in their AARs (`lint.jar`) under the Lint issue IDs, so
`lint.xml`, Gradle `lint { }` severities and `@SuppressLint` reach them. Each library's
ports are described on its [rule notes](rules/notes/index.md#androidx-lint-ports) page and on the pages of its rules;
the older AndroidX ports (appcompat, fragment, work, recyclerview, Compose runtime and UI) share the
[AndroidX Library Lint Checks](rules/notes/androidx-library-lint-checks.md) notes, and more of the fragment and
WorkManager ports are in [Android Lint Performance Checks (AnimatorKeep)](rules/notes/android-lint-performance-checks-animatorkeep.md).

Like Lint, these checks also run on test sources. Each port is checked against the real detector: the inputs under
`internal/rules/testdata/<group>/` were run through the Android Lint CLI 9.4 with the release `lint.jar` on the rule
path and the library jars on the classpath, and `TestAndroidxLintParity` requires krit to report exactly the recorded
findings, apart from the divergences listed next to them.

Lint resolves every call; krit proves the callee from imports, fully qualified names and same-file declarations. A
function of the same name declared in the calling class, the enclosing function or the file itself wins over the
import, as it does in Kotlin.

## Libraries

The table of libraries is generated from `docs/rule-notes/_groups/`: see
[AndroidX Lint ports](rules/notes/index.md#androidx-lint-ports) in the rule notes. A new port adds a group note
there (or extends one), and its parity root under `internal/rules/testdata/` holds an `axl-parity.txt` marker, so
neither this page nor `androidx_lint_parity_test.go` changes.

Sections that used to be on this page:

- <a id="activity-compose"></a>[Activity Compose](rules/notes/androidx-activity-compose.md)
- <a id="compose-material-and-material3"></a>[Compose material and material3](rules/notes/androidx-compose-material-and-material3.md)
- <a id="compose-foundation"></a>[Compose foundation](rules/notes/androidx-compose-foundation.md)
- <a id="opt-in-markers"></a>[Opt-in markers](rules/notes/androidx-opt-in-markers.md)
- <a id="lifecycle"></a>[Lifecycle](rules/notes/androidx-lifecycle.md)
- <a id="lifecycle-runtime-and-livedata"></a>[Lifecycle runtime and LiveData](rules/notes/androidx-lifecycle-runtime-and-livedata.md)
- <a id="constraintlayout-compose"></a>[ConstraintLayout Compose](rules/notes/androidx-constraintlayout-compose.md)
- <a id="startup"></a>[Startup](rules/notes/androidx-startup.md)
- <a id="compose-animation"></a>[Compose animation](rules/notes/androidx-compose-animation.md)
- <a id="webkit-and-uiautomator"></a>[WebKit and UiAutomator](rules/notes/androidx-webkit-and-uiautomator.md)
