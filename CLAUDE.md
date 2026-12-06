# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Krit

Go-first static analyzer for Kotlin, Java, and Android projects. Krit parses
source with tree-sitter, runs rules through the checked-in v2 registry and
single-pass AST dispatcher, and emits JSON, SARIF, Checkstyle, LSP, MCP, and
autofix output. Source-level inference handles most type-aware checks; rules
can opt into JVM-backed FIR helper facts (`tools/krit-fir/`,
`tools/krit-java-facts/`) when source analysis is not enough.

## Key Rules

- Keep analyzer and rule work in Go. Edit Kotlin/Gradle only for
  `krit-gradle-plugin/` or `tools/krit-*/`.
- After implementation changes, run all four:
  `go build -o krit ./cmd/krit/ && go vet ./... && golangci-lint run ./... && make test`.
- **`golangci-lint run ./...` is required** — `go vet` does not catch
  gofmt drift, unused functions/imports, or many other lint classes that
  CI enforces. Skipping it just causes a CI round-trip. It's especially
  easy to forget after a refactor or deletion that leaves orphan helpers;
  make it part of every validation pass.
- **Install the hooks once per clone: `make hooks`**
  (`scripts/install-hooks.sh`; worktrees share it). Don't set
  `core.hooksPath` instead: that silently disables hooks already in
  `.git/hooks`, such as tool-installed commit-trailer hooks. Every `git push` then
  runs `scripts/pre-push.sh` (or run `make prepush`): a merged-with-
  `origin/main` build, git-ignored Kotlin/Java sources (every push), gofmt,
  build, vet, golangci-lint on changed packages, rule gates, oracle
  fingerprints, schema freshness, changed-package tests (with `make test`'s
  `-timeout`; `KRIT_GO_TEST_TIMEOUT` overrides it), actionlint and docs nav,
  each other check only when the changed files need it. When CI
  catches something it missed, file a `prepush-gap` issue (see
  CONTRIBUTING.md "Pre-push Hook").
- **Changelog entries are `changelog.d/` fragments; never edit
  `CHANGELOG.md`'s `## [Unreleased]` directly** (#1807). Add one new file,
  `changelog.d/<issue>-<slug>.md`, with `- ` bullets under `### Added` /
  `### Changed` / `### Fixed` (format and example in
  `changelog.d/README.md`). GitHub ignores `merge=union`, so a direct edit
  makes every other open PR CONFLICTING, and union merges silently corrupted
  reworded entries. To reword an entry, delete it from `CHANGELOG.md` and put
  the new wording in a fragment. The pre-push hook and CI's `changelog` job
  enforce this; releases fold fragments in with
  `scripts/changelog-assemble.sh X.Y.Z`.
- **After editing `.github/workflows/*.yml`, run `scripts/lint-actions.sh`.**
  `actionlint` catches GitHub Actions semantic errors that plain YAML
  parsers (including `yamllint`) accept — most importantly, function-call
  context violations like `${{ hashFiles(...) }}` at workflow-`env`
  scope, where it is valid YAML but illegal in GitHub Actions and causes
  the workflow to fail to load with **zero checks scheduled** on the PR.
  The `actionlint` CI job runs the same check, so a missed local run
  just costs a round-trip.
- Run `make test` for full test validation; use focused package tests
  while iterating. **Never run a bare `go test ./...`.** `make test` goes
  through `scripts/go-test.sh`, which caps the process count
  (`ulimit -u`: current processes + 2048) and package parallelism
  (`-p 4`); privileged Linux runs use systemd `TasksMax` or cgroup v2,
  warning and continuing without a cap if neither is usable; use that script
  for any other multi-package run. An
  uncapped run once filled the machine's process table.
- Code that re-launches krit (daemon autostart, score, metrics,
  `--delta`, experiment matrices, snapshot simulate) must resolve the
  binary with `selfexec.Executable()`, never `os.Executable()`. Under
  `go test` the executable is the package's `.test` binary; it ignores
  verbs like `serve`, reruns its whole suite, reaches the same spawn,
  and launches another copy without bound.
- For local JVM helpers, run `make fir-jar` from the repository root.
  This builds a shadow jar once per source hash under
  `~/.krit/jars/dev/<hash>/`, shared by worktrees. The Go jar locator uses
  that cache before a worktree-local `build/libs` jar; an explicit `KRIT_FIR_JAR`
  override still takes precedence.
- Use tree-sitter AST/flat nodes for structural analysis and regex only for
  line-oriented checks.
- New rules use the v2 pipeline: implement the local rule struct with the
  existing bases (`FlatDispatchBase`, `LineBase`, `ManifestBase`, `ResourceBase`,
  `GradleBase`), expose dispatch metadata in the checked-in registry, and
  declare the capabilities the dispatcher must provide. Never add standalone
  `Check(file)` tree walks.
- Rules that need project context must declare the matching capability:
  `NeedsCrossFile`, `NeedsModuleIndex`, `NeedsParsedFiles`, `NeedsManifest`,
  `NeedsResources`, `NeedsGradle`, `NeedsResolver`, `NeedsOracle`, `NeedsTypeInfo`,
  and related type-information hints. `make lint-rules` enforces the
  `NeedsResolver` / `NeedsOracle` declaration gate, and fails when a resource
  rule's check functions reach a build-file helper
  (`ruleslinter.BuildInfoHelpers`) without implementing
  `rules.ResourceBuildInfoReader`.
- Before adding a rule, confirm it belongs in the built-in registry: see
  `docs/rule-scope.md` for the qualification checklist (opt-in / experimental /
  project-local rules go elsewhere).
- Add positive and negative fixtures under `tests/fixtures/<category>/`;
  fixable rules also need fixable fixtures.
- Auto-fixes must produce ktfmt-compatible output and declare `FixCosmetic`,
  `FixIdiomatic`, or `FixSemantic`.

## Rule Implementation Guardrails

Recent rule fixes repeatedly came from the same evidence bugs. Before adding,
porting, or broadening a rule:

- Prefer tree-sitter flat AST, identifiers, navigation chains, imports, and
  source index facts over `strings.Contains`, raw prefixes, or broad regexes.
- If a line/text scanner is unavoidable, make it lexical-state aware: skip
  comments, KDoc, escaped strings, raw strings, and Gradle string literals.
- Require receiver/owner proof for common method names and local lookalikes:
  `System.out/err`, Android `Context`/`Activity`/`Service`, lifecycle methods,
  database APIs, logging APIs, and ignored-return fallbacks.
- Path heuristics read `projectPath(ctx, file.Path)`, the path relative to
  the scanned project's root, never directory names above it. The per-file
  cache moves verdicts to checkouts at other absolute paths (#1662, #1814);
  `TestFindingsIgnoreFoldersAboveTheProjectRoot` scans one tree at two roots
  and fails when a rule's findings differ, and `TestRulePathHeuristicsReadProjectPath`
  flags raw-path reads; a deliberate absolute-path read takes a
  `// rawpath-ok: <reason>` comment on the raw-path argument's line or the
  line directly above it.
- Stop body walks at real scope boundaries such as nested functions, lambdas,
  anonymous functions, classes/objects, and local declarations that can shadow
  names.
- Walk all relevant operands, siblings, and ancestors; do not inspect only the
  first child or stop at the first unrelated call expression unless that is a
  real semantic boundary.
- Verify parser shape for important constructs (`x!!`, Elvis, safe calls,
  infix expressions, raw strings) with focused parser/helper tests.
- For Java-capable rules, add Java positives and Java local-lookalike negatives.
- Keep config schema validation and runtime matching in sync, especially for
  regex options and implicit anchoring.
- **Do not read a new input without adding it to the cache key.** When a rule
  or phase starts depending on something new (a manifest, a flag, a config
  value, a Gradle/Bazel fact, an included build), fold it into the key of
  every cache that stores that rule's output: the per-file analysis cache,
  the res-dir/resource caches, the project bundle, the FIR/oracle
  fingerprints, the Gradle model freshness key. Keys must be content-based
  and identical across processes (no "is this file recent" tokens). A
  verdict that depends on declarations in *other* files (resolver lookups
  such as class hierarchy or annotated parameters) depends on those files'
  content too. The per-file cache tracks resolver lookups through each
  entry's declaration facts (#1778, `internal/pipeline/resolver_dependents.go`);
  any other cross-file input must still prove same-file only or key on a
  cross-file fingerprint. Add a
  cold-then-warm test that changes only the new input and compares the warm
  result with `--no-cache`. Six PRs on 2026-11-26 had this bug in review
  (#1698, #1713, #1719, #1748, #1759, #1769).
- **In process, `--no-cache` keeps the parse cache.** When a change touches
  parsing, the tree-sitter grammar, or tree repair, the cold baseline is
  `--no-cache --no-parse-cache`. With `--no-cache` alone, the
  warm run and the baseline reuse the same cached trees, so a missing
  parse-cache version bump (such as `kotlinTreeRepairRevision` in
  `internal/scanner/parse_cache.go`) goes unnoticed (#1912). A delegated scan
  honours both flags (#1919): under `--no-cache` the daemon builds its type
  facts, resolver and code index afresh instead of reusing its in-memory
  ones (#1947), and a daemon too old to confirm that runs the scan
  in-process.

Bug fixes should include the regression test that would have failed before the
fix: lexical negatives, nested-scope negatives, local-lookalike negatives, Java
parity cases, or helper unit tests as appropriate.

## Fixture Conventions

Files under `tests/fixtures/negative/**` and `tests/fixtures/fixable/**`
intentionally contain suspicious, non-idiomatic, unsafe, invalid, or fixable
code so Krit rules and autofixes can be tested. Treat them as test input, not
production code — do not flag style or correctness issues there during review.
Only call out fixture-mechanics problems: wrong category path, malformed
`.expected` pair, missing companion fixture, or changes that prevent the test
harness from parsing the fixture.

## Project Structure

- `cmd/krit/` - CLI entry point
- `cmd/krit-lsp/` - LSP server
- `cmd/krit-mcp/` - MCP server
- `internal/rules/` - rule implementations, v2 registry metadata
  (`registry_*.go`), dispatcher, config, and rule tests
- `internal/ruleslinter/` - capability-drift / ad-hoc-cache / build-info-reader
  gates enforced by `make lint-rules`
- `internal/scanner/` - tree-sitter parsing, flat AST helpers, suppression,
  cross-file indexes, baselines, and bloom-filter caches
- `internal/pipeline/`, `internal/deadcode/`, `internal/module/` - project
  analysis orchestration, dead-code passes, Gradle module discovery and
  dependency graph
- `internal/android/`, `internal/tsxml/` - Android manifests, resources, icons,
  Gradle/XML analysis
- `internal/typeinfer/`, `internal/oracle/`, `internal/firchecks/` -
  source-level Kotlin/Java type inference, krit-fir type-oracle daemon, FIR
  helper integration
- `internal/librarymodel/`, `internal/javafacts/` - library / Gradle catalog
  profile facts and Java source facts
- `internal/lsp/`, `internal/mcp/`, `internal/output/`, `internal/fixer/` -
  protocol servers, formatters, and fix application
- `internal/config/`, `internal/cache/`, `internal/schema/`, `internal/perf/` -
  config, incremental cache, schema generation, and timing
- `tests/fixtures/` - positive, negative, and fixable rule fixtures, organized
  by category (`a11y`, `android`, `coroutines`, `performance`, ...)
- `tools/krit-fir/`, `tools/krit-java-facts/` - JVM-backed
  helpers for compiler-grade facts
- `krit-gradle-plugin/`, `playground/`, `docs/`, `editors/`, `homebrew/`,
  `scoop/`, `winget/` - integrations, samples, docs, and package manifests

## Build & Validate

The Makefile is the canonical entry point — `make ci` mirrors what CI runs.

```bash
make build          # Builds krit, krit-lsp, krit-mcp with version ldflags
make test           # go test ./... -count=1 under a process cap (scripts/go-test.sh)
make vet            # go vet ./...
make lint-rules     # Enforce NeedsResolver/NeedsOracle capability declarations
make integration    # Full integration suite (build + playground + CLI/LSP/MCP)
make regression     # Verify playground regression expectations
make ci             # build + vet + test + integration + regression
make bench          # Performance benchmarks
make schema         # Regenerate schemas/krit-config.schema.json
```

Manual equivalents (use during iteration):

```bash
go build -o krit ./cmd/krit/
go vet ./...
golangci-lint run ./...
make test
```

Focused package tests:

```bash
go test ./internal/rules/ -run TestPositiveFixtures -v
go test ./internal/scanner/ -v
go test ./internal/pipeline/ -v
```

**Always run `make integration` (or `make ci`) before pushing.** It catches
issues — missing binary outputs, LSP/MCP regressions, integration-only test
failures — that `go test ./...` alone does not exercise.

## Architecture

The v2 registry describes each rule's ID, category, severity, dispatch nodes,
languages, capabilities, fix level, confidence, and executable callback. The
dispatcher classifies registered rules once, walks each file's flat AST once,
routes matching nodes to node-targeted rules, runs line rules over
`file.Lines`, and lets project-scope phases (cross-file, module-aware,
parsed-file, Android, Gradle, aggregate) run after the required indexes are
built.

Cross-file dead-code detection indexes Kotlin declarations and Kotlin, Java,
and XML references. Bloom filters provide fast negative reference checks and
are cached per shard for warm runs.

Suppression is built into the dispatcher: `@Suppress("RuleName")` on any
declaration suppresses that rule for the declaration's scope, and the
dispatcher also honors `@Suppress("all")`, `@SuppressWarnings`, and `detekt:`
prefixes.

## Adding a Rule

1. Create the rule struct in the appropriate `internal/rules/*.go` file and
   embed the matching base (`FlatDispatchBase`, `LineBase`, `ManifestBase`,
   `ResourceBase`, `GradleBase`).
2. Implement the rule's local `check` method using the registry callback context.
3. Register it in the matching `internal/rules/registry_*.go` file.
4. Declare `NodeTypes`, `Languages`, `Needs`, Android dependency bits, type
   hints, `Fix`, `Confidence`, and `Implementation` as needed.
5. Add or update the `Meta()` descriptor and config/default metadata; set
   `DefaultActive` to control whether the rule runs by default.
6. Create positive and negative fixtures under `tests/fixtures/`.
7. For autofix rules, add fixable fixtures and set the fix safety level.

## Configuration

Krit loads `krit.yml` / `.krit.yml` from the project root, with
`--config FILE` as an override. `krit --init` writes a starter config. The
schema and rule descriptors come from checked-in Go `Meta()` implementations;
`make schema` regenerates `schemas/krit-config.schema.json`.

## Git

Agent-created branches use the `work/` prefix (see `AGENTS.md`).
