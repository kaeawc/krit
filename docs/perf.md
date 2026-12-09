# Performance Tuning

Krit aims to be fast out of the box. This page lists the knobs available for
people who need to push further — large repositories, CI tight on wall-clock, or
laptops on battery. Each option lists what it changes, when it's worth using,
and what you give up.

If you're unsure where to start, the daemon plus `--diff` covers the vast
majority of "make my CI faster" asks.

## The single biggest win: run the daemon

Cold `krit .` reparses every file, rebuilds the cross-file index, and warms
type inference from scratch. That's fine for one-off runs, but in IDEs, pre-
commit hooks, and CI it adds up.

```bash
krit serve --root . &       # long-lived process per project root
krit --daemon .             # uses the running daemon
```

Subsequent calls reuse the warm parse tree, cross-file index, resolver, and
library facts. On a large Kotlin/Android repo this typically takes
analyze-project from seconds cold to a fraction of a second warm.

The daemon also keeps an LSP and MCP server in the same process, so editors
and AI agents share the warm state.

See `--no-daemon` to force the cold path explicitly.

The ready line's `module Kotlin files` count covers `.kt` files in the
discovered Gradle modules' conventional `src/<source-set>/kotlin` and
`src/<source-set>/java` roots. It is not a repository-wide inventory: Java
files, custom source layouts, and files outside those roots are not counted.
Consequently, `0 module Kotlin files` does not mean an empty repository. The
scan response reports the files actually scanned separately.

### Helper JVM lifetime and shutdown

The Go project daemon (`krit serve`) and the JVM helpers are separate
processes. Even a one-shot CLI invocation can leave persistent krit-fir
helpers running: the FIR checker and cached oracle compilation can reuse or
start TCP helpers, then release their connections without shutting down the
JVMs. Later invocations reuse their warm compiler state. Not every scan starts
a helper; cache hits and one-shot compilation paths can avoid one.

Persistent TCP helpers exit after **30 minutes waiting for a client**. A new
connection that sends no request has the same timeout. After its first
request, an established connection has no read-idle timeout, so a long-lived
client can keep a helper alive. The Go daemon's `--idle-timeout` is a separate
timer; it does not configure these JVM timeouts.

- `--no-daemon` bypasses the Go project daemon for this invocation. It neither
  stops an existing daemon nor disables persistent FIR/oracle helpers.
- `--no-fir-daemon` makes the FIR checker and the type oracle's cache-miss
  analysis use one-shot JVMs. It does not disable `--daemon`'s resident oracle
  or stop helpers already running.
- To avoid persistent helper startup for an in-process scan, combine
  `--no-daemon --no-fir-daemon` (without `--daemon` or custom rule jars).
  `--output-types` also runs one-shot under `--no-daemon` alone.
- `KRIT_EPHEMERAL_DAEMONS=1` scopes **newly started** TCP helpers to their
  launching process: they poll parent liveness every two seconds and use a
  two-minute client-wait timeout. It does not retroactively change a reused
  persistent helper.

`krit daemon stop --repo .` stops the Go project daemon. On graceful shutdown
it closes its oracle handles: owned JVMs shut down, while reused/shared JVMs
only lose that connection. It does not stop independently persistent
helpers.

`krit daemon stop --all` stops this project's Go daemon and then every
krit-fir and oracle helper recorded in the registry, for all projects. A
helper is signalled only when its recorded start time proves the live PID is
that helper, and a record another krit holds locked is left alone; stale
records are removed. The command prints how many helpers it stopped and how
many it left.

To stop a single helper by hand instead, inspect its PID record in
`~/.krit/cache/daemons/` (or `KRIT_DAEMON_REGISTRY_DIR` when set). Oracle records
use `*.pid`; FIR checker records use `*.krit-fir.pid`. Verify the live process
with `ps -p PID -o pid=,args=` and confirm that its jar and source arguments
belong to the intended project before sending `kill -TERM PID`. Do not signal
a PID solely because a record exists: it can be stale or reused. Otherwise,
release clients and let the helper's idle timeout stop it.

## Filesystem watching

When the daemon is running, it watches the project tree for edits and
invalidates exactly the cache slots that need rebuilding. Two backends:

| Backend | Platforms | Setup | Best for |
|---|---|---|---|
| `fsnotify` (default) | macOS, Linux, Windows | None | All users |
| `fanotify` | Linux 5.17+ | `setcap` (see below) | Repos with >50k directories |

Default behavior (`--watch-backend auto`):

- On Linux, probe fanotify. If `CAP_SYS_ADMIN` + `CAP_DAC_READ_SEARCH` are
  available, use it. Otherwise silently fall back to fsnotify.
- On every other platform, fsnotify.

The daemon prints which backend resolved on its `krit daemon: ready` line.

### Enabling fanotify

fanotify uses a single filesystem-wide kernel mark instead of one inotify
watch per directory. On repos with tens of thousands of directories this
avoids hitting the per-user inotify watch limit and skips the recursive walk
to register every dir.

It requires two Linux capabilities the krit binary doesn't have by default.
Grant them once:

```bash
sudo setcap cap_sys_admin,cap_dac_read_search+ep "$(command -v krit)"
```

Then restart the daemon. The `krit daemon: ready (..., watcher=fanotify)`
line confirms it took effect. If you ever re-install or upgrade krit, rerun
the `setcap` command — capabilities don't survive a binary swap.

To force one backend or the other:

```bash
krit serve --watch-backend fsnotify    # skip the fanotify probe
krit serve --watch-backend fanotify    # require fanotify; warn on fallback
```

The explicit `fanotify` value logs a warning on fallback (the user asked for
it, so a silent fsnotify swap would hide misconfigured caps). Use `auto` if
you're fine with whichever the system supports.

### When fanotify probably isn't worth it

- Small and mid-sized repos. The inotify cost is negligible.
- Networked / virtual filesystems (NFS, sshfs, virtio-fs). Many don't export
  file handles, which fanotify needs.
- CI runners that recreate the worktree per job. The daemon doesn't live
  long enough to amortize anything.

## Memory limits

### `--max-parse-bytes N`

```bash
krit serve --max-parse-bytes 2147483648    # 2 GiB cap on resident parse trees
```

Caps the bytes held by the resident parse-cache. Over the cap, the watcher's
LRU evicts least-recently-used entries. Reclaimed via `runtime.GC()` after
each eviction batch.

Default `0` = unbounded. Set this if you've seen the daemon's RSS grow
without bound on huge repos, or if you're sharing a laptop with other heavy
processes.

### `--parse-cache-cap-mb N`

Caps the **on-disk** parse-cache size (default 1024 MB; `0` = use config or
default; negative = unlimited). Independent of `--max-parse-bytes` — that
one bounds RAM, this one bounds disk. A scan with a non-zero value runs
in-process: the daemon's parse cache is resident and keeps the default cap.

### `--idle-timeout DURATION`

```bash
krit serve --idle-timeout 10m      # default 30m, 0 disables
```

Daemon auto-shuts down after this much time without a request. The next call
spins it back up with `krit --daemon`. Useful on laptops to avoid keeping the
Go project daemon alive overnight; shared JVM helpers have their own lifetime
(see above).

## Limit the work per scan

### `--diff REF` / `--delta REF`

```bash
krit --diff origin/main .          # findings on lines changed since main
krit --delta origin/main .         # findings *newly introduced* since main
```

The best perf knob for PR/CI runs. Both report only findings in changed
files (`--diff` only on changed lines). Both compare the working tree with
REF, so a changed file is one `git diff REF` lists or a new file git neither
tracks nor ignores (not yet `git add`ed), all of whose lines count as
changed. Ignored files, such as build outputs, never count.

With `--diff`, the JVM work is scoped to the change as well (PR mode,
#1660). With a Gradle model, the type oracle and the FIR check compile only
the modules that hold changed Kotlin files: each module with its
dependencies as built jars, or as source context when they are not built,
the way module sharding does (see [module sharding](module-sharding.md)).
Every other file keeps Go's verdict, and `--diff` drops its findings
anyway. A change with no Kotlin file starts no JVM at all. `-v` reports
`PR mode: the type oracle and FIR analyzed 3 changed files in 2 modules`,
and the FIR summary line says how many files stayed with Go.

PR mode falls back to the whole-repository compile, and says why under
`-v`, when:
- there is no Gradle model or no krit-fir jar or JDK;
- `KRIT_MODULE_SHARDS=merged` is set;
- a changed file's module would compile without some of its dependencies
  (their unbuilt sources exceed 3000 files);
- too few changed files get facts.

A dependency whose own sources changed is compiled from those sources, not
from a built jar that predates the change. PR-mode verdicts are kept out of
the FIR check cache, which holds whole-repository verdicts only, so a later
`--no-pr-mode` scan never replays them.

`--delta` uses PR mode too. The current scan compiles the changed files'
modules, and the scan of the base ref, in a temporary worktree, compiles the
same changed files' modules there (a file the base ref lacks is skipped), so
an unchanged file keeps Go's verdict on both sides and its findings compare
like for like. On a 480-file, 12-module project (one function changed in a
module that depends on another), a cold `--fir --delta` took 21s against
31–34s for the whole-repository compile on both sides.

The base scan reads this checkout's build model, in either mode. The model
(`.krit/gradle-model`, `.krit/bazel-model` or a `--gradle-model` directory)
is untracked, so the worktree has none, and without it FIR would be skipped
on the base side only. The copy names the base ref's own project and source
directories; its build outputs (generated sources, R.jar, KSP and Dagger
output, project and compiler-plugin jars) are the worktree's when it has
them, otherwise this checkout's, since a fresh checkout has built nothing. A
model the base ref commits is used as it is. A `--gradle-model` directory is
passed to the base scan with `--gradle-model`; a discovered one goes where
the base scan discovers it. So `--delta` compares source changes: a change to
build scripts, settings or the version catalog (dependency versions, compiler
options, plugins) reaches both sides through the same model, and the findings
it causes are not reported as new. krit warns when such files changed, and
when the base scan cannot get the model. A model file that is not valid
JSON is copied as it is, so both sides skip it with a warning and read the
rest. `--gradle-project-outputs` goes to the base scan naming this
checkout's file, so both sides resolve the same built project outputs, and
`--fail-on-degraded` goes to it too. The base scan gets its own state
directory, removed with the worktree, also under `KRIT_STATE_DIR`. `-v` shows
its log, each line marked `--delta base:`. Ctrl-C or SIGTERM during the base
scan stops it and removes the worktree and its temporary directories before
krit exits.

`--no-pr-mode` keeps the whole-repository compile. It also takes precedence
over `--daemon`'s resident oracle, and PR-mode scans (`--diff` and `--delta`)
with JVM work (FIR or the type oracle on, and a Java launcher) run
in-process rather than through the krit daemon. Module compiles are cached by content under
`.krit/module-facts`, so rescanning an unchanged module costs no JVM.

A module compile sees its own module and its dependencies, not the rest of
the repository, so a verdict can differ from the whole-repository compile
where module boundaries matter: smart casts across modules, `internal`
visibility, and classes the merged compile reported as redeclared between
variant source sets (which PR mode no longer sees). Under `--delta`, a
finding a source change causes in an unchanged file (a new error in a
dependent module, say) is not reported in PR mode; `--no-pr-mode` reports
it. Neither mode reports a finding a build change causes (see above).

Which rules are PR-safe: PR mode narrows only the JVM work. Go rules,
cross-file ones included (dead code, unused declarations), still run over
the whole repository with every reference index. Every FIR rule is PR-safe
because it reads only the file it reports on plus the signatures of what that
file resolves, which the module compile has; none looks for usages in other
files, so leaving dependent modules out of the compile cannot change its
verdict on a changed file. The usage-style FIR rules (`UnusedPrivate*`,
`UnusedVariable`, `VarCouldBeVal`) only judge private or local declarations,
and `UnusedParameter` and `RedundantSuspendModifier` read only the function's
own body. krit-fir's `FirRuleWholeCompilationGateTest` keeps it that way: it
fails a rule that iterates the compilation's files or reads another
declaration's body outside the checked file. A rule that ever needs the whole
compilation declares a `wholeCompilationTier` and would then have to keep
Go's verdict in PR mode. One gap remains: a dependency passed as a built jar
drops its `SOURCE`-retention annotations (see `FirRule.kt`), which a source
context compile keeps.

### `--max-cost TIER`

```bash
krit --max-cost ast .              # ast or below: trivial + line + ast
krit --max-cost crossfile .        # ast + crossfile
krit --max-cost oracle .           # everything except FIR
```

Rules are tagged by cost class. `--max-cost` excludes everything above the
given tier. Useful for pre-commit hooks (fast tiers only) or smoke checks
during development.

Tiers, cheapest to most expensive: `trivial` < `line` < `ast` < `crossfile`
< `oracle` < `fir`.

### `--j N`

```bash
krit -j 4 .                        # parallel job count
```

Defaults to `runtime.NumCPU()`. Lower it if you're sharing the machine; raise
it if you have headroom and Krit is CPU-bound.

## Disable subsystems for speed

These reduce precision in exchange for time. Off by default; flip when you
need the throughput more than the accuracy.

### `--no-type-oracle`

Skips the JVM-backed krit-fir type oracle entirely. Strictly faster
than `--no-cache-oracle`. Loses precision on rules tagged `NeedsOracle` —
they're skipped instead of running with degraded data. Source-level type
inference still runs: the index phase builds the resolver either way.

`--no-type-inference` is a deprecated alias: it does the same and prints a
warning naming `--no-type-oracle` (#1973).

### `--no-fir`

Disables the FIR checker pass (separate krit-fir JVM subprocess). FIR is
enabled by default; use this flag to disable it. Incremental FIR checking is
also on by default (see [Cache location](configuration.md#cache-location)):
it recompiles only changed files and their dependents when it can (for example,
when the previous module compile completed without errors); otherwise it falls
back to a full compile. See
[The `--fir` pass](fir-checker-candidates.md#the---fir-pass).

### `--no-fir-daemon`

Forces one-shot mode for the FIR checker and for the type oracle's cache-miss
analysis in an in-process scan. A scan delegated to the krit daemon still uses
that daemon's resident oracle, `--daemon` still starts one, and
already-running helpers are not stopped. See [Helper JVM lifetime and shutdown](#helper-jvm-lifetime-and-shutdown)
for combinations suitable for hermetic CI runners.

## On-disk caches

All caches live under `.krit/` and are safe to delete. Disabling them mostly
helps debug stale-cache symptoms; the perf cost of an enabled cache is
near-zero on a warm run.

| Flag | What it disables |
|---|---|
| `--no-cache` | Every cache that can change findings: the incremental analysis cache, the cross-file index and the cross-file findings cache, the findings bundle, the Android findings cache, the resource index, the file-walk cache, the tracked-files cache (the git file listing), the type-index and library-profile caches, the incremental oracle cache, the `--fir` check cache `.krit/fir-cache` and the incremental FIR bundle `.krit/fir-incremental`. None of these is read or written. The content-keyed parse cache (Kotlin, Java and XML trees) and the content-hash memo stay on, and a type-oracle run still writes its output, `.krit/types.json`. A daemon-delegated scan forwards the flag: the daemon also skips its on-disk parse cache for that call, and the type facts, resolver and code index it holds in memory, but not its resident parsed trees. A daemon that does not confirm the bypass gets no delegation (#1947). An in-process `--no-cache` scan is therefore not a cold baseline for a change to parsing, the grammar or tree repair: see [Cold baseline for parser changes](#cold-baseline-for-parser-changes) |
| `--no-parse-cache` | Tree-sitter parse-tree cache (Kotlin, Java and XML trees): the scan parses every file it does not replay from the findings or analysis cache, and the parse cache is neither read nor written. Without `--no-cache` the findings bundle still replays, in-process and delegated alike. A daemon-delegated scan forwards the flag, and the daemon also skips the parsed trees it holds in memory for that call. A daemon that does not confirm the bypass gets no delegation: the scan runs in process (#1919) |
| `--no-resource-cache` | Android values-XML ResourceIndex cache |
| `--no-cross-file-cache` | Cross-file index cache. Runs in-process unless `--no-cache` is set |
| `--no-cache-oracle` | Incremental oracle cache (forces full JVM run) |
| `--no-matrix-cache` | Experiment-matrix baseline cache |
| `--clear-cache` | Delete all caches (including `.krit/fir-cache` and `.krit/fir-incremental`) and exit |
| `--clear-matrix-cache` | Delete the experiment-matrix baseline cache and exit |
| `--cache-dir PATH` | Override incremental cache directory. Runs in-process |
| `--store-dir PATH` | Directory of the unified store (default `.krit/store`). It holds the oracle cache (the default directory only once it exists) and the per-file analysis cache under `KRIT_STORE_CACHE=1`. Runs in-process |

`KRIT_STORE_CACHE=1` is an experimental switch, off by default, that keeps the
per-file analysis findings in the unified store (`--store-dir`, else
`.krit/store` under the project root, created on first write) instead of the
`cache/` file, for the CLI and the daemon alike. The `cache/` file then keeps
only declaration facts and the rule set and content each path last held: a
store hit for a path another rule set last analyzed misses, and when a rule
reads the resolver so does a hit for other content (an edit reverted), so the
files that resolve through it are re-checked. Outside a marked project root,
entries key on each file's absolute path. `--clear-cache` empties the
store; nothing prunes it yet. Findings match the default backend; a scan with
the switch set runs in-process (#2243).

### Cache inventory and invalidation

Every cache below sits under `<repo>/.krit/` unless noted. "Build" means the
running Krit build: `buildid.Token()` is the VCS revision of a clean `go build`,
or a SHA-256 of the executable when the tree is dirty or carries no VCS data.
It is stable across runs of one binary and differs between any two builds, so
dev builds that all print `krit dev` still invalidate each other's caches. The
rule hash that keys findings is `cache.ComputeCacheKeyHash`: active rule IDs,
the resolved config, the editorconfig switch and the build, with the oracle jar
and schema identity mixed in.

Findings and rule-dependent derived data. A different build never reads these:

| Cache | Holds | Key inputs | Invalidated by |
|---|---|---|---|
| `cache/` (per-file analysis) | Per-file rule findings | File content hash and git blob ID, rule hash, oracle fact hash; paths are stored relative to the repository, so it survives a move to another checkout path | Rule hash: rules, config, build, oracle jar, and project facts (module SDK levels, Gradle library facts) |
| `findings-bundle-cache/` | Whole-run findings and delta manifests | Run fingerprint: rule hash, source set, cross-file structure, oracle facts, Gradle paths and library facts, compiler settings, XML inputs (manifests, resources, module SDK levels) | Any fingerprint field |
| `cross-findings-cache/` | Cross-file rule findings | Cross-file index fingerprint, rule hash | Index fingerprint (sources, XML inputs, build), rule hash |
| `cross-file-cache/` | Cross-file symbol and reference index | Source and XML content hashes, build, bloom library version | `CrossFileCacheVersion`, the shard version, the build |
| `android-findings-cache/` | Manifest, resource, icon, Gradle, resource-source and manifest-source findings, merged resource indexes | Rule hash (with module SDK levels and RTL main-project facts), library facts, Java semantic facts, content fingerprint of the unit (a manifest also keys on its path and the module's `res/` and build script; manifest and resource units also key on the build scripts and version catalogs their active rules read beyond the scan, a resource unit only when an active resource rule reads them, see `rules.ResourceBuildInfoReader`; a res directory keys on what such a rule reads for it, or for every res directory when the rule is not a `rules.ResourceBuildInfoLocalReader`) | `androidFindingsCacheVersion`, any key input |
| `fir-cache/`, `fir-incremental/` | FIR checker verdicts and incremental compiler state | Source hash, classpath, jar identity, rules and configs, per-file SDK levels, Kotlin settings; `fir-cache/` keys paths relative to the repository and jars by content, so it survives a move to another checkout path or `GRADLE_USER_HOME` | `FirCacheVersion`, the fingerprint, the build |
| `types.json`, `types-cache/` | Type oracle facts | File hashes, backend jar token, `CacheVersion`, fact schema | Jar contents, schema versions, build |
| `type-index-cache/` | Source type index (scopes, smart casts, declarations) | File path and content hash | `typeIndexCacheVersion`, the build (the directory is emptied when another build wrote it) |
| `librarymodel-cache/` | Gradle project profile (SDK levels, dependencies, catalogs) | Gradle and catalog file hashes | `projectProfileCacheVersion`, the build |
| `resource-cache/` | Parsed values, layout and drawable `ResourceIndex` per res dir | Content fingerprint of the dir, scan kinds | `resourceCacheVersion`, the build |
| `parse-cache/xml/` | Parsed XML node trees | File content hash | `xmlParseCacheVersion`, grammar version, the build |

Pure parse and discovery caches. They hold no rule output and change only with
the grammar or the repair code, so they invalidate by version constant and a
change to that code must bump it:

| Cache | Holds | Invalidated by |
|---|---|---|
| `parse-cache/kotlin/`, `parse-cache/java/` | Tree-sitter trees after pre-parse rewrites and repair | `parseCacheVersion`, tree-sitter and grammar version, `kotlinTreeRepairRevision` |
| `filewalk-cache/` | Directory listings per scan root | `filewalkCacheVersion`, filters, directory mtimes |
| `tracked-files-cache/` | `git ls-files` listing | `trackedFilesCacheVersion`, git HEAD and index state |
| `resource-graph-cache/` | Resource definition and reference graph | `resourceGraphVersion`, resource content |
| `gradle-model/` | Gradle export written by `kritExportModel`, not by Krit | Re-exporting the model |

Outside the repository: the experiment-matrix baseline cache
(`~/.cache/krit/matrix-baseline`, keyed on the executable hash), the
executable-hash memo (`buildid-hashes.json` in the user cache dir), and the AOT
and daemon state under the system temp dir.

Project-level inputs are part of the keys, not only file content. A layout's
findings can depend on a manifest (`supportsRtl`, `targetSdkVersion`), on which
apps include the module, and on a module's `minSdk` from `build.gradle(.kts)`,
none of which change the layout's own hash. The Android phase hashes the
module SDK levels and the RTL main-project facts into its rule hash, and the
per-file analysis cache adds the SDK levels and the Gradle library facts.

Classpath jars, class directories' files and the `krit-fir` jar are keyed by
path and content, never by size and modification time, so a key is the same
in every process for the same bytes. The hash memos make that cheap: the
in-process memo and `hash-memo.gob` (and `buildid-hashes.json` for the
`krit-fir` jar) serve an unchanged file's hash for one stat.

Discovering a Gradle module graph parses `settings.gradle.kts` with
tree-sitter, about 30 ms for 1,000 `include()` calls. The parse is memoized
by the build directory and the file's content, in process (the daemon, LSP
and MCP server keep it across scans) and in `.krit/cache/settings-memo.gob`
beside the hash memo, so a warm one-shot scan reuses it. The file is scoped to
the krit build that wrote it, `--no-cache` doesn't read it, and
`KRIT_NO_HASH_PERSIST=1` turns it off with the hash memo. A settings file whose includes come from a directory listing
(`listFiles()`, `walk()`) is parsed every time, since its modules depend on
more than its content. On a 1,000-module build, this halves the module-graph
part of the build-graph cache key (#1842).

Those memos, the per-file analysis cache's mtime fast path and directory
listings still trust a stat. Filesystems stamp mtimes from a coarse clock
(4 ms on ext4, a second on HFS+, 2 s on FAT), so a same-size rewrite in the
same tick keeps the stat. Krit applies git's racy-clean rule with a 2 s
window (`hashutil.RacyWindow`): a stat whose mtime is not at least 2 s older
than the moment it was taken is never memoized, and an analysis-cache entry
for such a file is recorded with an mtime no file has, so the next run checks
the content. "Now" is the clock of the filesystem holding `.krit/`, measured
each run by writing and stat-ing a file there, so a network or VM mount with
a skewed clock is judged by its own clock; on that filesystem an mtime more
than 2 s in the future is trusted too, since no write made now can reproduce
it. Files on other filesystems are judged by the local clock.

In a git checkout, `cache/` serves a file without a stat or a content hash
only when git vouches for it: `git diff` reports the file unchanged from the
index, and the index's blob ID equals the blob ID of the content the entry was
computed from. That is what makes a `cache/` written at another commit safe
to restore (a CI cache restored by prefix, or a checkout or pull between two
runs): a file that changed between the commits has another blob ID and is
re-analyzed. Dirty, unmerged, `--assume-unchanged`, skip-worktree, symlinked
and submodule paths fall back to the stat and content-hash check.

`cache/` in a repository's default location (`.krit/cache`) stores paths under
the repository relative to it and re-roots them on load, and its file name
and rule hash are computed from repository-relative paths, so a `.krit/`
restored into a checkout at another absolute path (another CI agent's
workspace) still hits for unchanged files, when the repository has a project
marker (a VCS root, a krit config or Gradle settings). That is safe because no
verdict depends on the folders above such a root: rule path heuristics,
test-source detection and per-rule `excludes` globs read the root-relative
path (`projectPath`, `scanner.RootRelativePath`), and a CLI test scans one tree
at two roots and requires the same findings. The few shared classifiers that
still see absolute paths (`/src/test/`, `/samples/`, `-test-utils/`, ...) are
covered by `cache.rulePathMarkers`, kept in sync with the rules by a test: a
cache moved from or to a root containing such a segment is discarded instead.
A cache under `--cache-dir` keeps absolute paths.

Some common checkout roots hold such a segment, so a cache restored there is
rebuilt rather than relocated:

| Checkout root | Segment |
|---|---|
| AWS CodeBuild `/codebuild/output/src…/src/github.com/…` | `/src/` |
| Bitbucket Pipelines `/opt/atlassian/pipelines/agent/build` | `/build/` |
| a developer clone under `~/src/…` | `/src/` |
| a repository folder such as `latest-app`, `test-infra`, `sample-app` | `test`, `sample` |

GitHub Actions (`/home/runner/work/<repo>/<repo>`), GitLab (`/builds/<group>/<project>`), Jenkins workspaces
(`<job>`, `<job>@2`), CircleCI (`~/project`) and Buildkite agent roots relocate.

If a scan with the default cache disagrees with `--no-cache`, that is a bug in
a key: run `krit --clear-cache` to recover, then report which cache held the
stale data (move cache directories aside one at a time to find it).

### Cold baseline for parser changes

In process, `--no-cache` keeps the parse cache, whose key is the file content
plus the grammar version and, for Kotlin, the tree-repair revision
(`kotlinTreeRepairRevision` in `internal/scanner/parse_cache.go`). A change to
parsing, the tree-sitter grammar or tree repair that forgets to bump that
version keeps serving the old trees, and a warm run and a `--no-cache` run
then agree on the same stale answer. For such a change, compare against:

```bash
krit --no-cache --no-parse-cache -f json .
```

A daemon-delegated scan honours both flags (#1919, #1947): it parses without
the daemon's parse cache and resident trees, and builds the type facts, type
resolver and code index afresh instead of reusing the ones earlier requests
kept in memory. A daemon too old to confirm that gets no delegation, and the
scan runs in-process. In the
#1904 review (#1912), a warm run and a `--no-cache` run both reported
17 findings; `--no-parse-cache` reported the correct 39.

### When the oracle cache re-runs the JVM

The oracle and FIR checker reuse a persistent helper only while its jar is
unchanged. Replacing the jar starts a fresh helper and stops the old one for
that project.

The oracle cache stores each Kotlin file's compiler facts and reuses them while
the file is unchanged. With incremental FIR checking enabled, krit-fir
recompiles only changed files and their dependents when it can (for example,
when the previous module compile completed without errors); otherwise it falls
back to a full compile. It reports facts for all source files, so any run can
refresh the whole cache.
Each cached entry also records the compilation it came from: every Kotlin
file's path and content, the classpath, and the krit-fir jar. When nothing krit
needs has changed but the compilation has (for example, a file outside the oracle
filter was edited or deleted, or a library was updated), krit runs the
compiler once to refresh the cache.

## Profiling

When something's slow and you want a fact instead of a theory:

```bash
krit --perf .                              # wall-clock timing in output
krit --perf-rules .                        # plus per-rule ranking (stderr table)
krit --profile-dispatch .                  # per-file dispatch distribution
krit --cpuprofile cpu.prof .               # standard pprof CPU profile
krit --memprofile mem.prof .               # heap profile
```

Then:

```bash
go tool pprof -http=:8080 cpu.prof
go tool pprof -http=:8080 mem.prof
```

Verbose `--fir` scans print an `incremental FIR:` line when planner or
compiler-error telemetry is available, and explain when `--no-cache` disables
snapshot persistence. The same message appears as the `incremental` detail on
the `firCheckOutcome` perf entry; an all-cache-hit run has no planner line.

In daemon mode `--cpuprofile` and `--memprofile` profile the daemon process,
not the short-lived CLI. Pair with `--no-daemon` if you want to profile a
single in-process run instead.

## Configuration-level perf

Most flags above have config-file equivalents. See `docs/configuration.md`
for the schema. The most useful for CI tuning:

- `excludes:` — global glob excludes prune files before they reach the
  dispatcher
- `rules.<RuleName>.excludes:` — per-rule excludes for noisy spots
- `strict: true` — drops `NoisinessNoisy` rules globally

## Recommended setups

**Pre-commit hook:** `krit --diff HEAD --max-cost ast --no-fir .`

**PR CI:** `krit --diff origin/main .` (PR mode compiles only the changed
modules; restore `.krit/` from the base branch to reuse its module cache)

**Full repo daily lint:** `krit --daemon .` (or no daemon if the runner is
ephemeral)

**Laptop dev daemon (battery-aware):** `krit serve --idle-timeout 10m
--max-parse-bytes 2147483648`

**Power-user setup on Linux:** `setcap` as above, then `krit serve` (auto
picks fanotify).

## Performance regression guard

Every pull request runs the `perf-guard` CI job (`scripts/perf-guard.sh`,
or `make perf-guard` locally). It builds krit at the PR's base and at its
head and times both **on the same runner**, alternating them for five
rounds and flipping which one goes first each round. It compares medians.
There is no stored baseline: shared CI runners vary by tens of percent
between machines, but two binaries timed side by side on one machine agree
within a few percent. An A/A run (base = head) differed by 0.3% on total
time.

The corpora are the pinned `nowinandroid` and `okhttp` commits from
`tests/corpus/repos.json`, a synthetic Android-shaped project (`perfguard
gen`: modules, manifests with activities/services/receivers/providers,
component classes behind base classes, Compose functions, resources), and
`playground/android-app`. Each scan is source-only and cold: `--no-fir --no-type-oracle --no-daemon`,
every on-disk cache off (`--no-cache --no-parse-cache`; it also passes
`--no-cross-file-cache --no-resource-cache`, which `--no-cache` now implies),
and the corpus's `.krit/` deleted before each run.

The job fails when head is slower than both thresholds of a gate:

| Metric | Gate |
|---|---|
| Total `durationMs` | > 15% and >= 300ms |
| A `perfTiming` phase | > 25% and >= 200ms |
| A rule (`perfRuleStats`) | > 30% and >= 100ms |
| A rule's share of rule time | newly above 25% (and >= 100ms slower) |
| A rule new in head | >= 250ms |

The **scaling check** times head on the synthetic project at two sizes, 6×
apart. It fails when a leaf phase or a rule that costs >= 500ms grows more
than 12× (2× worse than linear). It times the base binary at both sizes too, and a metric the base already scales as badly (exponent within 0.15) is reported but doesn't fail. A PR fails only for scaling it made worse, not for a borderline phase already on main. That catches O(n²) work, such as #1658's
per-call class map, independently of runner speed.
`androidPhase` runs its manifest, resource and Gradle sub-phases concurrently,
so on the large corpus a sub-phase's wall time also grows by waiting for a
core. Each leaf under `androidPhase` is judged instead by its share of
`androidPhase`'s wall time in the same run (median over runs): it fails when
that share grows more than 1.75× (a constant share is 1×), and `androidPhase`
itself keeps the 12× growth check (#2151). Linear leaves moved their share by
up to 1.55× across rounds, so the margin is thin; the median over rounds and
the confirmation rounds keep one noisy round from failing.
A few `resourceAnalysis` entries add up the wall times of the res-dir tasks
that run in parallel (`resourceDirScan`, `resourceRuleChecks`, `iconScan`,
`iconRuleChecks`, the scan breakdowns, and the older `...CPU` entries, which
are summed wall times too). Waiting for a core inflates such a sum, so the
gate judges each on the growth of its tasks' summed CPU time instead, the
`resourceDirScanCPUTime`, `resourceRuleChecksCPUTime`, `iconScanCPUTime` and
`iconRuleChecksCPUTime` entries, with the usual 12× check; the wall entry is
still listed. CPU time leaves out waiting, so it is far smaller than the wall
entries (about 65ms for the scan and 220ms for the resource rules on the
60-module corpus): a CPU entry is judged from 50ms on the large corpus
(`-cpu-min-ms`), not 500ms. A wall entry with a CPU entry is never judged by
its share of `androidPhase`, even while the CPU entry is under 50ms: a sum of
parallel task times can pass 100% of its parent under contention (#2289).
Only a run with no CPU entry, a binary from before #2151, judges the wall
entry by share.
The base-versus-head phase gate follows the same rule: a summed wall entry
is compared through its CPU entry (> 25% and >= 200ms more CPU time) when
both runs report one, so a real CPU increase still fails.
CPU time comes from each goroutine's OS thread clock
(`CLOCK_THREAD_CPUTIME_ID`, with the goroutine locked to its thread) on Linux
and macOS, and only with `--perf`: locking a goroutine to its thread costs
an OS thread per blocked task, so a run without `--perf` measures nothing.
On other platforms Measure falls back to wall
time, and the totals double count: a res-dir scan measures itself and the
per-dir and per-file goroutines it waits on, so the parent's wall time
(mostly waiting) and each child's wall time are both added, and the icon
scan does the same with its file goroutines. Those totals overstate CPU time
by about the scan's nesting depth, so judge scaling on Linux or macOS.
`internal/devtools/perfguard/known-superlinear.txt` lists the phases already
known to be super-linear, each with its issue. The list only shrinks: when
the fix lands, the guard fails until the fix's PR deletes the line.

The job posts the comparison as a sticky PR comment, showing the top phases
and rules with their deltas and the rules new in head, so reviewers see
what a rule port costs. When a regression is real but intended, say why in
the PR. The gates are flags on `perfguard compare` / `perfguard scale`.

### FIR and the type oracle (`perf-guard-fir`)

The `perf-guard-fir` job (#1729; `scripts/perf-guard.sh --fir` locally,
with a JDK 21) times the JVM work the source-only job leaves out. Base and
head each run the krit-fir jar built from their own sources
(`scripts/build-dev-jar.sh`, one jar per source hash, cached in CI), so a
krit-fir change is timed as well as a Go orchestration change. Every scan is
`--fir --no-fir-daemon --no-daemon --no-cache-oracle` with every other cache
off, in its own fresh `KRIT_STATE_DIR`: each run starts its own JVMs and
shares no compile with the other binary. A run in which FIR analyzed no
file (no jar, no JDK) fails the job instead of timing nothing, and so does a
run that analyzed a different number of files than base's warmup: a head
that makes FIR skip files would otherwise pass as faster. Pushes to main run
the job only to build and cache main's jar, which PRs restore; a PR that
changes krit-fir builds its head jar (about 2.5 minutes).

The corpus is generated: `perfguard gen -kind jvm` writes a JVM-only
project, a `core` module and 8 feature modules of 20 files that extend and
call it, with a Gradle model under `.krit/gradle-model`. It needs no Android
SDK, Gradle run or network, and it stays authoritative for FIR (no compile
errors), so the FIR check covers every file. Its compile is about 19s per run
on a 4-core machine; the FIR check rides on the type oracle's compile, so
`typeOracle/jvmAnalyze/oracleProcess` holds both.

| Metric | Gate |
|---|---|
| Total `durationMs` | > 15% and >= 2000ms |
| A `perfTiming` phase | > 25% and >= 1500ms |
| Rules | not gated |

Rules are not gated here: their timing is Go dispatch, which the source-only
job gates, and under FIR a one-time cost of a few hundred milliseconds
(loading the oracle's facts) lands on whichever rule asks first, so it moves
between rules in identical runs. Locally an A/A run agreed within 2% on the
total and on `oracleProcess`, and a JVM held to one CPU
(`KRIT_ORACLE_EXTRA_JVM_ARGS=-XX:ActiveProcessorCount=1`, about 16% slower)
failed the total gate. The report ends with the runner's CPU count and Java
version, for comparing runs across runners.

**The job is advisory.** It is not a required check, and stays that way until
it is calibrated on GitHub runners. A/A runs there (a PR that leaves the
binary alone, so base and head build the same krit) so far:

| Run | Total, base → head | Single runs |
|---|---|---|
| #1969, 559e8276 | 18174 → 17847ms, -1.8% | 17.65–18.52s |
| #1969, 559e8276, rerun | 17764 → 17367ms, -2.2% | 17.18–18.15s |
| #1969, 559e8276, rerun | 17752 → 17981ms, +1.3% | 17.21–18.18s |

Make it required once about ten A/A runs, across days, all stay within ±5%
on the total: a third of the 15% gate, so a slow runner cannot fail a PR on
its own. Until then, when it fails:

1. Look at the single runs: the report shows only medians, but the
   "Base vs head (FIR)" step log has a `round N base/head` line per run. If
   base's and head's overlap and only the medians differ, rerun the job once.
2. If it fails again, it is probably real. Reproduce with
   `scripts/perf-guard.sh --fir` and say in the PR why the cost is intended,
   or fix it.
3. A status-2 failure ("failed to run") is a setup error, not a timing: a
   jar or Go build failed, FIR analyzed no file, or the two sides analyzed
   different numbers of files. Read the "Base vs head (FIR)" step's log.

Like the other CI jobs it has no path filter, so a docs-only PR also pays
for it, about 7 minutes of runner time.

## When to file a perf issue

If a warm-daemon `analyze-project` takes more than ~300ms on a mid-sized repo,
that is likely a bug. Attach:

- `krit --perf-rules` output
- `krit --version`
- Daemon's first line on startup (`krit daemon: ready ...`)
- A reproducer if possible (or repo size + ratios)

File against [kaeawc/krit](https://github.com/kaeawc/krit/issues).
