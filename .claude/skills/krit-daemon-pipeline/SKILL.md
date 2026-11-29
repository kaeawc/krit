---
name: krit-daemon-pipeline
description: Use when working on Krit's daemon mode, analysis pipeline, cross-file cache, bundle/findings cache, WorkspaceState residency, conservative delta planner, or invalidation semantics. Covers cold vs warm correctness, per-phase timings, and the cache flags used to verify behavior vs cached output.
---

# Krit Daemon and Pipeline

Use this when changing how the analyzer runs end-to-end — daemon residency, cache wiring, bundle reuse, delta planning, or phase timings. When the change touches the oracle's daemon lifecycle, benchmark it with the harness in `docs/benchmarking.md`.

## Mental Model

Each scan flows through phases the dispatcher schedules after the required indexes are built: parse, suppression indexing, AST dispatch, project-scope phases (cross-file, module-aware, parsed-file, Android, Gradle), aggregate, then output. Daemon mode keeps long-lived state alive across scans in `WorkspaceState`:

- `CodeIndex` — source symbol/reference index
- `TypeResolver` — source-level type resolution
- `AnalysisCache` — per-file analysis output (write-back, lookup-side)
- Oracle (krit-fir) lifecycle — resident JVM serving oracle facts across scans
- Findings-bundle cache — full-hit short-circuit when a bundle has not changed

The `ConservativeDeltaPlanner` decides which files genuinely need rework after an edit. "Body-only" edits (structural fingerprint unchanged) take the delta path: the edited file is re-dispatched and its findings are merged into the prior bundle. Replaying the whole prior bundle is unsafe because the edited file's own findings can change (#823).

## Cold vs Warm Correctness

Two failure modes recur:

- **Warm cache returns stale findings after a rule or config change.** Always use cache-disabling flags when verifying behavior, not when measuring perf:
  ```bash
  ./krit -no-cache -perf -f json -q -o /tmp/krit.json /path/to/project || true
  ```
  `-no-cache` keeps the content-keyed parse cache. When the change touches parsing, the tree-sitter grammar, or tree repair, the baseline is `./krit -no-cache -no-parse-cache ...`; otherwise both runs reuse the same cached trees and a missing parse-cache version bump (`kotlinTreeRepairRevision`) goes unnoticed (#1912). A delegated scan honours both flags (#1919): `-no-parse-cache` skips the daemon's parse cache and its resident parsed trees for that request, and `-no-cache` makes the daemon build its type facts, resolver and code index afresh instead of reusing its resident ones (#1947, confirmed by `resident_state_bypassed`; an older daemon gets no delegation).
- **Invalidation does not cover every resident piece of state.** When a config or rule registration changes, invalidation must cover resident resolver, oracle filter, code index, and bundle cache. See `fix(pipeline) InvalidateAll covers resident resolver + oracle filter` (#133).

When changing any resident state, walk every `InvalidateAll` / shutdown path and confirm the new state is included.

## Per-Phase Timings

Daemon mode exposes per-phase wall-time stats. They are the first thing to inspect when latency regresses:

```bash
./krit -perf -f json -q -o /tmp/krit.json /path/to/project || true
jq '.perfPhaseStats' /tmp/krit.json
jq '.perfRuleStats' /tmp/krit.json
```

Useful fields:

- total duration vs per-phase duration (parse, dispatch, cross-file, android, gradle, aggregate, output)
- oracle-related: type-oracle phase, JVM analyze phase, oracle files analyzed
- daemon-only: ResolverHit, bundle hit/miss components

When a bundle misses, `diag(pipeline) report bundle miss components` (#144) emits the reason. Read that before guessing.

## Bundle Reuse And Delta Planning

The findings-bundle cache short-circuits scans whose inputs match a prior bundle. Two invariants:

- **Body-only edits take the delta path, never a verbatim bundle replay.** The edited file is re-dispatched (`tryDeltaDispatch`) and merged against the prior bundle; other files' findings are reused. Replaying the whole prior bundle (the old #154 structural replay) dropped findings added inside the edited body (#823). If a body-only edit forces a full scan, the planner has lost precision — diagnose at the planner, not at the rules.
- **Conservative delta planner pairs with structural cross-file.** A delta that touches structural API must invalidate cross-file dependents; a delta that does not, must not. See `feat(daemon) wire ConservativeDeltaPlanner with structural CrossFile` (#135).

## When To Add Daemon State

Promote state into `WorkspaceState` when:

1. it is expensive to rebuild
2. it is keyed on inputs that change less often than file edits
3. its invalidation rules are clear and survive the `InvalidateAll` audit

If any of those fails, prefer rebuilding per scan. Daemon state with unclear invalidation is the biggest source of warm-cache correctness bugs in this codebase.

## Validation

```bash
go build -o krit ./cmd/krit/
go vet ./...
golangci-lint run ./...
make test
make integration
make regression
```

`make integration` and `make regression` are required for daemon/pipeline changes — `go test ./...` does not exercise the CLI/LSP/MCP integration paths or the playground regression expectations.

## Reporting Standard For Perf Changes

When reporting daemon perf changes, include:

- Krit revision and target revision
- scan command and cache flags
- whether the config was applied
- cold vs warm per-phase timings
- the bundle hit/miss components from the diag output
- whether `InvalidateAll` was audited for any new state

Treat cached warm findings as performance evidence only — never as behavioral truth after rule or config changes.
