# Krit

Krit is a Go-first static analyzer for Kotlin, Java, and Android projects. It parses with tree-sitter, runs rules through a checked-in v2 registry and single-pass AST dispatcher, emits JSON/SARIF/Checkstyle, and ships autofix, LSP, MCP, Gradle/editor integrations, Android XML/resource analysis, and a Kotlin type oracle.

## Working Rules
- Keep core analyzer and rule work in Go. Edit Kotlin/Gradle only for `krit-gradle-plugin/` or the JVM helpers under `tools/krit-*/`.
- Use tree-sitter AST/flat nodes for structural analysis; use regex only for line-oriented checks.
- New rules use the v2 pipeline: implement the local rule struct with the existing bases (`FlatDispatchBase`, `LineBase`, `ManifestBase`, `ResourceBase`, `GradleBase`), expose node types or line/project capabilities through checked-in registry metadata, and never add standalone `Check(file)` tree walks.
- Rules that need project context must declare the right capability (`NeedsCrossFile`, `NeedsModuleIndex`, `NeedsParsedFiles`, `NeedsManifest`, `NeedsResources`, `NeedsGradle`, `NeedsTypeInfo`, etc.) so the dispatcher/pipeline can provide indexes, Android data, or type info.
- New rules require positive and negative fixtures under `tests/fixtures/`; fixable rules also need fixable fixtures.
- Auto-fixes must be ktfmt-compatible and declare a safety level: `FixCosmetic`, `FixIdiomatic`, or `FixSemantic`.
- Do not read a new input (manifest, flag, config value, Gradle/Bazel fact) without adding it to the key of every cache that stores the output. Keys must be content-based and stable across processes. Add a cold-then-warm test that changes only that input and compares with `--no-cache`. See CLAUDE.md "Rule Implementation Guardrails".
- In process, `--no-cache` keeps the parse cache. When a change touches parsing, the tree-sitter grammar, or tree repair, compare against `--no-cache --no-parse-cache` instead, or a missing parse-cache version bump (such as `kotlinTreeRepairRevision`) goes unnoticed: both runs reuse the same cached trees (#1912). A delegated scan honours both flags (#1919), and under `--no-cache` the daemon builds its type facts, resolver and code index afresh instead of reusing its in-memory ones (#1947).
- Changelog entries go in a new `changelog.d/<issue>-<slug>.md` fragment (`- ` bullets under `### Added` / `### Changed` / `### Fixed`; format in `changelog.d/README.md`), never under `CHANGELOG.md`'s `## [Unreleased]`: direct edits make every other open PR conflict on GitHub. The pre-push hook and CI's `changelog` job fail on them. To reword an entry, delete it from `CHANGELOG.md` and add the new wording as a fragment (#1807).

## Review Guidance
- When reviewing PRs, do not report code-quality, security, correctness, style, or idiom issues in `tests/fixtures/negative/**` or `tests/fixtures/fixable/**`. These files intentionally contain suspicious, non-idiomatic, unsafe, invalid, or fixable code so Krit rules and autofixes can be tested.
- Treat negative and fixable fixture contents as test input, not production code. Focus review findings on the Go rule implementation, registry metadata, tests, and positive fixtures.
- Only comment on negative or fixable fixtures when the fixture mechanics themselves are wrong, such as an incorrect path/category, malformed `.expected` pair, missing companion fixture, or a change that prevents Krit's test harness from parsing the fixture.

## Build & Validate

```bash
go build -o krit ./cmd/krit/   # Build CLI
go vet ./...                    # Lint Go code
golangci-lint run ./...         # Lint (gofmt, unused, etc.) — REQUIRED, easy to forget
make test                       # Full Go test suite (process-capped)
scripts/lint-actions.sh         # actionlint — REQUIRED after `.github/workflows/*.yml` edits
make prepush                    # Fast local mirror of CI for the changed files (also the pre-push hook)
```

Install the hooks once per clone with `make hooks` (`scripts/install-hooks.sh`; worktrees share it; existing hooks keep running, so don't set `core.hooksPath`). The pre-push hook runs `scripts/pre-push.sh`: merge-with-origin/main build, git-ignored Kotlin/Java sources (every push), gofmt, build, vet, golangci-lint on changed packages, rule gates, oracle fingerprints, schema freshness, changed-package tests (with `make test`'s timeout; `KRIT_GO_TEST_TIMEOUT` overrides it), actionlint and docs nav, each other check only when relevant. See CONTRIBUTING.md "Pre-push Hook". When CI catches something it missed, file a `prepush-gap` issue.

After implementation changes, run all four Go steps: `go build -o krit ./cmd/krit/`, `go vet ./...`, `golangci-lint run ./...`, and `make test`. CI runs `golangci-lint`, so missing a gofmt/unused/lint issue locally just causes a CI round-trip — always run it before pushing. Use focused package tests while iterating.

Never run a bare `go test ./...`: `make test` runs it through `scripts/go-test.sh`, which caps the process count (`ulimit -u`) and package parallelism (`-p 4`) so a runaway spawn fails fast instead of filling the machine's process table. Privileged Linux runs use systemd `TasksMax` or cgroup v2, warning and continuing without a cap if neither is usable. Use `scripts/go-test.sh` for other multi-package runs too. Code that re-launches krit must resolve its binary with `selfexec.Executable()`, never `os.Executable()`: under `go test` that is the test binary, and re-launching it reruns the suite, which spawns again.

After editing any GitHub Actions workflow (`.github/workflows/*.yml`), also run `scripts/lint-actions.sh`. `actionlint` catches semantic errors that plain YAML parsers accept — e.g. `${{ hashFiles(...) }}` at workflow-`env` scope, which is syntactically valid YAML but illegal in GitHub Actions and causes the workflow to fail to load with **zero checks scheduled** on the PR. The dedicated `actionlint` CI job runs the same check.

Rule metadata and registry entries are checked-in Go source. Update the
relevant `internal/rules/registry_*.go` file and `Meta()` descriptor directly.
Each file registers itself from its own `func init()`; there is no central
registration or meta-provider list to edit.

## Git

Use branch prefix `work/` for agent-created branches.

## Project Map
- `cmd/krit/`, `cmd/krit-lsp/`, `cmd/krit-mcp/` - CLI, LSP server, MCP server.
- `internal/rules/` - rule implementations, bases, metadata, v2 dispatcher, registry tests.
- `internal/scanner/` - tree-sitter parsing, flat AST helpers, suppression, cross-file indexes, bloom-filter caches.
- `internal/pipeline/`, `internal/deadcode/`, `internal/module/` - project analysis orchestration, dead-code passes, Gradle module graph.
- `internal/android/`, `internal/tsxml/` - Android manifests, resources, icons, Gradle/XML analysis.
- `internal/typeinfer/`, `internal/oracle/` - source-level inference and krit-fir (K2 FIR) type-oracle daemon.
- `internal/lsp/`, `internal/mcp/`, `internal/output/`, `internal/fixer/` - protocol servers, formatters, fix engine.
- `internal/config/`, `internal/cache/`, `internal/schema/`, `internal/perf/` - config, incremental cache, schema generation, timing.
- `tests/fixtures/` - positive, negative, and fixable rule fixtures.
- `playground/`, `docs/`, `editors/`, `homebrew/`, `scoop/`, `winget/` - integration samples, docs, editor/package manager assets.

## Architecture Notes

The dispatcher classifies `v2.Rule` entries by `NodeTypes`, `Languages`, and `Needs` capabilities. Node-targeted rules receive matching flat AST nodes during one file walk; line rules scan `file.Lines`; cross-file, module-aware, parsed-file, Android, Gradle, and aggregate rules run in pipeline phases after the needed indexes are built.

Cross-file analysis indexes Kotlin declarations plus Kotlin, Java, and XML references. Bloom filters provide fast negative reference checks and are cached per shard for warm runs.

Suppression is built into the dispatcher via `@Suppress("RuleName")`, `@Suppress("all")`, `@SuppressWarnings`, and `detekt:` prefixes.

Config loads `krit.yml` / `.krit.yml` from the project root, with `--config FILE` as an override. The schema and rule descriptors come from checked-in `Meta()` implementations.
