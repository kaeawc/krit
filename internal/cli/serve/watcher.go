package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/pipeline"
)

// watcherState is the subset of pipeline.WorkspaceState the file watcher
// calls. The interface lets tests substitute a counting fake.
type watcherState interface {
	Invalidate(path string)
	InvalidateCodeIndex()
	InvalidateDependents()
	InvalidateLibraryFacts()
	InvalidateResolver()
	// InvalidateAndroidProjectFor drops the cached Android project detection
	// when a file created, removed or renamed at path changes it.
	InvalidateAndroidProjectFor(path string)
	// InvalidateAndroidProjectUnder drops it when the project lists a path
	// under dir, which left the tree.
	InvalidateAndroidProjectUnder(dir string)
	Touch(path string)
	// BumpSourceMTimeVersion drives the daemon-resident
	// bundle-stats-clean memo. Called once per coalesced source-path
	// event so the next analyze knows a `os.Stat` sweep is required.
	BumpSourceMTimeVersion()
	// BumpJavaSourceVersion drives the daemon-resident
	// javafacts.SourceIndex cache. Called on every .java file event;
	// Kotlin edits don't affect the Java source index so the two
	// version counters are intentionally separate.
	BumpJavaSourceVersion()
	// BumpXMLFilesVersion drives the daemon-resident XMLCacheFile
	// slot. Called on every .xml file event (layout/manifest/
	// navigation). Kotlin/Java edits don't move XML hashes so the
	// counter is kept independent.
	BumpXMLFilesVersion()
}

const defaultDebounceWindow = 50 * time.Millisecond

// fileWatcher pushes filesystem-change events into a daemon's
// WorkspaceState invalidation API. It watches the project root
// recursively (one watch per directory, populated on creation) and
// drops cache entries for any .kt / .kts file the OS reports
// changed, removed, or renamed.
//
// The watcher is best-effort: a missed event causes a stale parse
// at worst, which the next request's content-hash compare in
// WorkspaceState catches. Errors are logged via a Reporter and never
// crash the daemon.
type fileWatcher struct {
	w        watcherBackend
	root     string
	state    watcherState
	reporter *diag.Reporter
	// backendKind records which backend implementation w wraps. Pure
	// diagnostic — used by the daemon's status verb so operators can
	// confirm the configured backend is active.
	backendKind watcherBackendKind
	// onConfigChange fires when the watcher observes an edit to a
	// krit.yml / .krit.yml file. Daemon callers wire this to
	// daemonState.InvalidateConfig so the next analyze-project verb
	// reloads. Nil is allowed (no daemon, no callback).
	onConfigChange func()

	closeOnce sync.Once
	done      chan struct{}
	// ready closes once the initial recursive walk has finished. The
	// walk runs asynchronously after startFileWatcher returns so the
	// daemon's startup latency is bounded by NewWatcher() + a single
	// root Add() rather than by a full project tree walk. Callers who
	// need a fully primed watcher (tests on sub-dirs, e.g.) can wait
	// on Ready() — production callers don't need to: events arriving
	// before the walk completes for a still-unwatched subtree are
	// covered by the watcher's documented best-effort contract.
	ready chan struct{}

	// debounce coalesces rapid Write+Write+Chmod sequences that editors
	// emit on a single logical save. Each path gets its own sliding timer;
	// events within debounceWindow of each other are collapsed into one
	// Invalidate+Touch call.
	//
	// debounceGen is a per-path generation counter that guards against the
	// time.Timer.Stop() race: when a timer's callback goroutine has already
	// been scheduled but hasn't acquired debounceMu yet, Stop() returns
	// false and the callback will still run. Without a guard, both the
	// stale callback and the freshly-installed timer fire Invalidate. Each
	// scheduleKotlinInvalidate bumps the gen and the callback no-ops if
	// its captured gen no longer matches.
	debounceMu     sync.Mutex
	debounce       map[string]*time.Timer
	debounceGen    map[string]uint64
	debounceWindow time.Duration

	// fdBudget caps the descriptors the backend may hold; 0 means no
	// cap. kqueue (macOS, BSD) opens one descriptor per watched
	// directory and per file inside it, so on a large checkout an
	// uncapped walk exhausts the process limit and every later open in
	// the daemon fails with EMFILE. fdUsed is the running estimate.
	fdBudget int64
	fdUsed   atomic.Int64
	// dirs holds every directory the watcher has walked, so a path that
	// is removed or renamed away can be told apart from a file once it
	// no longer exists to stat. A directory leaves it, with every
	// subdirectory, when it is reported gone: a directory moved out of
	// the tree delivers no events for what is inside it (#1965).
	// children indexes dirs by parent, so forgetting one costs its
	// subtree rather than a scan of every walked directory, which rm -rf
	// would pay once per directory it deletes.
	dirsMu   sync.Mutex
	dirs     map[string]struct{}
	children map[string]map[string]struct{}
	// degraded is set once a watch could not be added (budget reached
	// or backend error). The watcher then no longer sees every change
	// under root, so CoversTree reports false for the daemon's life.
	degraded atomic.Bool
}

// errWatchBudget reports that adding a watch would exceed fdBudget.
var errWatchBudget = errors.New("watch descriptor budget reached")

// startFileWatcher returns a started watcher rooted at root. Callers
// must call Stop to release the underlying fsnotify resources.
// Returns nil + error when the watcher couldn't be created (e.g. on
// platforms without inotify/kqueue or when the root doesn't exist).
func startFileWatcher(ctx context.Context, root string, state *pipeline.WorkspaceState, reporter *diag.Reporter, opts ...watcherOption) (*fileWatcher, error) {
	return startFileWatcherWithState(ctx, root, state, reporter, opts...)
}

func startFileWatcherWithState(ctx context.Context, root string, state watcherState, reporter *diag.Reporter, opts ...watcherOption) (*fileWatcher, error) {
	fw := &fileWatcher{
		root:           root,
		state:          state,
		reporter:       reporter,
		done:           make(chan struct{}),
		ready:          make(chan struct{}),
		debounce:       make(map[string]*time.Timer),
		debounceGen:    make(map[string]uint64),
		debounceWindow: defaultDebounceWindow,
		backendKind:    kindAuto,
		fdBudget:       -1,
		dirs:           make(map[string]struct{}),
		children:       make(map[string]map[string]struct{}),
	}
	for _, opt := range opts {
		opt(fw)
	}
	w, resolved, err := newWatcherBackend(fw.backendKind, root, reporter)
	if err != nil {
		return nil, err
	}
	fw.w = w
	fw.backendKind = resolved
	if fw.fdBudget < 0 {
		fw.fdBudget = 0
		if resolved == kindFsnotify {
			fw.fdBudget = kqueueWatchBudget()
		}
	}
	// Add the root synchronously so files written directly under it
	// are caught from t=0. The recursive descent runs in a goroutine —
	// on a large repo a sync walk is slow, which is
	// the daemon's first-call latency budget. For fanotify the first
	// Add marks the containing filesystem; subsequent Adds during the
	// recursive walk are no-ops handled inside the backend.
	if err := fw.addWatch(root); err != nil {
		_ = fw.w.Close()
		return nil, err
	}
	go fw.populate()
	go fw.run(ctx)
	return fw, nil
}

// withBackendKind selects the watcherBackend implementation. Defaults
// to kindFsnotify; serve.go wires this from --watch-backend.
func withBackendKind(k watcherBackendKind) watcherOption {
	return func(fw *fileWatcher) { fw.backendKind = k }
}

// populate walks the project tree and registers each directory with
// the underlying watcher. Closes fw.ready when done. Errors are
// logged via the reporter — a partial registration just means the
// usual best-effort fallback (next request rehashes contents).
func (fw *fileWatcher) populate() {
	defer close(fw.ready)
	if err := fw.addRecursiveSkip(fw.root, true); err != nil {
		fw.warn("watch populate: %v\n", err)
	}
}

// CoversTree reports whether the watcher vouches for every change under
// root: the initial walk has finished and every watch was added. Until
// then, and for good once a watch fails, a warm analyze must not read
// an empty dirty set as "nothing changed".
func (fw *fileWatcher) CoversTree() bool {
	select {
	case <-fw.ready:
		return !fw.degraded.Load()
	default:
		return false
	}
}

// withWatchBudget overrides the platform descriptor budget; tests use
// it to exercise the cap on backends that don't need one.
func withWatchBudget(n int64) watcherOption {
	return func(fw *fileWatcher) { fw.fdBudget = n }
}

// addWatch adds path to the backend, charging its estimated descriptor
// cost (the directory plus each entry in it) against fdBudget. Any
// failure marks the watcher degraded.
func (fw *fileWatcher) addWatch(path string) error {
	if fw.fdBudget > 0 {
		cost := int64(1)
		if entries, err := os.ReadDir(path); err == nil {
			cost += int64(len(entries))
		}
		if fw.fdUsed.Add(cost) > fw.fdBudget {
			fw.fdUsed.Add(-cost)
			fw.markDegraded(fmt.Errorf("%s: %w (%d descriptors)", path, errWatchBudget, fw.fdBudget))
			return errWatchBudget
		}
	}
	if err := fw.w.Add(path); err != nil {
		fw.markDegraded(fmt.Errorf("%s: %w", path, err))
		return err
	}
	fw.rememberDir(path)
	return nil
}

// rememberDir records path as a walked directory.
func (fw *fileWatcher) rememberDir(path string) {
	fw.dirsMu.Lock()
	defer fw.dirsMu.Unlock()
	fw.dirs[path] = struct{}{}
	if parent := filepath.Dir(path); parent != path {
		siblings := fw.children[parent]
		if siblings == nil {
			siblings = make(map[string]struct{})
			fw.children[parent] = siblings
		}
		siblings[path] = struct{}{}
	}
}

// createdDirectory handles the creation of path when it is a directory,
// or a symlink to one, and reports whether it was.
func (fw *fileWatcher) createdDirectory(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.IsDir() {
		if err := fw.addRecursive(path); err != nil {
			fw.warn("watch new dir %s: %v\n", path, err)
		}
		// A directory that arrives populated (mv, cp -r, git stash pop)
		// delivers no events for what is inside it, and a file created
		// between the mkdir and the new watch is missed too. Report every
		// file already there as created.
		fw.touchExistingSources(path)
		return true
	}
	// Source collection and Android detection do not follow a symlinked
	// directory below the scan root, so neither does the watcher. Walking one reported the link again, without end when it
	// points at an ancestor (#1911). A symlink to a file is collected, so
	// it is handled as one.
	if info.Mode()&os.ModeSymlink != 0 {
		if target, err := os.Stat(path); err == nil && target.IsDir() {
			return true
		}
	}
	return false
}

// forgetDir reports whether path is a directory the watcher walked, and
// forgets it and every walked directory under it.
func (fw *fileWatcher) forgetDir(path string) bool {
	fw.dirsMu.Lock()
	defer fw.dirsMu.Unlock()
	_, ok := fw.dirs[path]
	fw.forgetTreeLocked(path)
	parent := filepath.Dir(path)
	if siblings := fw.children[parent]; siblings != nil {
		delete(siblings, path)
		if len(siblings) == 0 {
			delete(fw.children, parent)
		}
	}
	return ok
}

// forgetTreeLocked drops path and the walked directories under it. The
// watcher does not walk symlinked directories, so the tree is finite.
func (fw *fileWatcher) forgetTreeLocked(path string) {
	delete(fw.dirs, path)
	for child := range fw.children[path] {
		fw.forgetTreeLocked(child)
	}
	delete(fw.children, path)
}

// markDegraded records that the watcher no longer covers the tree,
// logging the first cause only.
func (fw *fileWatcher) markDegraded(cause error) {
	if fw.degraded.CompareAndSwap(false, true) {
		fw.warn("filesystem watcher covers only part of the project (%v); analyses check files on disk instead\n", cause)
	}
}

// Ready returns a channel that closes once the initial recursive
// walk has finished. Tests that exercise pre-existing subtrees can
// wait on it; production callers don't need to.
func (fw *fileWatcher) Ready() <-chan struct{} { return fw.ready }

// BackendKind returns the watcher backend that was actually
// resolved by the dispatcher. For kindAuto callers this is the
// only way to tell whether fanotify or fsnotify is live — serve.go
// logs it at startup so users see whether their setcap setup
// took effect.
func (fw *fileWatcher) BackendKind() watcherBackendKind { return fw.backendKind }

// watcherOption tunes startFileWatcher. Variadic so callers without a
// daemonState (e.g. unit tests of the watcher itself) don't need to
// pass a no-op callback.
type watcherOption func(*fileWatcher)

// withConfigChangeCallback wires fw.onConfigChange. Used by serve.Run
// to flag the daemon's cached config stale on krit.yml edits.
func withConfigChangeCallback(fn func()) watcherOption {
	return func(fw *fileWatcher) { fw.onConfigChange = fn }
}

// withDebounceWindow overrides the Kotlin-file debounce window. Used by
// tests that need a shorter window to avoid slow test runs.
func withDebounceWindow(d time.Duration) watcherOption {
	return func(fw *fileWatcher) { fw.debounceWindow = d }
}

// Stop releases the watcher. Safe to call multiple times.
func (fw *fileWatcher) Stop() {
	fw.closeOnce.Do(func() {
		if fw.w != nil {
			_ = fw.w.Close()
		}
		<-fw.done
	})
}

// run is the event loop. It exits when the watcher closes or ctx is
// cancelled.
func (fw *fileWatcher) run(ctx context.Context) {
	defer close(fw.done)
	events := fw.w.Events()
	errs := fw.w.Errors()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			fw.handle(event)
		case err, ok := <-errs:
			if !ok {
				return
			}
			fw.warn("watcher error: %v\n", err)
		}
	}
}

// handle dispatches a single normalized backendEvent. Newly created
// directories get a fresh watch so additions in subtrees don't slip
// past (fsnotify only — fanotify's filesystem mark catches them
// automatically); .kt/.kts file events invalidate the per-file parse
// cache and the cross-file CodeIndex; Gradle / version-catalog edits
// also invalidate the cached LibraryFacts since they describe the
// project's dependency closure.
func (fw *fileWatcher) handle(ev backendEvent) {
	if ev.Op&opCreate != 0 && fw.createdDirectory(ev.Path) {
		return
	}
	// Chmod alone never changes file content. On macOS, kqueue emits
	// spurious Chmod events when other processes stat or open watched
	// files (Spotlight, git, finder previews, anti-virus tools). On a
	// busy repo that meant every analyze drained a
	// burst of Chmod events for build.gradle.kts and unrelated .kt
	// paths, each one triggering InvalidateLibraryFacts /
	// scheduleKotlinInvalidate. That blew the AndroidProject /
	// LibraryFacts / resolver / per-file parsed-tree slots and forced
	// a full ~1 s rebuild on every call.
	//
	// Drop Chmod entirely: content-changing edits always also emit
	// Write, Create, Remove, or Rename (modern editors' atomic-save
	// dance is rename+create, never bare chmod).
	relevant := ev.Op & (opWrite | opCreate | opRemove | opRename)
	if relevant == 0 {
		return
	}
	// A directory moved or deleted out of the tree delivers one event for the
	// directory, and none for the files in it (rm -rf deletes them one by one,
	// mv does not). Report the directory so the next analyze notices that the
	// source set shrank. The path no longer exists to stat, so whether it was
	// a directory comes from the walked set: a name says nothing (com.example
	// is a directory, gradlew a file).
	if relevant&(opRemove|opRename) != 0 && !isPrunedDir(filepath.Base(ev.Path)) {
		if _, err := os.Lstat(ev.Path); err != nil && fw.forgetDir(ev.Path) {
			fw.directoryGone(ev.Path)
			return
		}
	}
	// A manifest or res file (a drawable or font as much as an XML file)
	// that arrives or leaves can change the detected project (its
	// ManifestPaths and ResDirs), which only a build-script edit dropped
	// before (#1903). A content edit cannot.
	if relevant&(opCreate|opRemove|opRename) != 0 {
		fw.state.InvalidateAndroidProjectFor(ev.Path)
	}
	// Library-config paths come first: build.gradle.kts also matches
	// isKotlinPath because of its extension. It drives library facts, and
	// it is also a Kotlin source the rules analyze, so a .gradle.kts edit
	// drops its resident parse too, or a later scan of it reuses the old
	// tree (#1968).
	switch {
	case isKritConfigPath(ev.Path):
		// krit.yml / .krit.yml drives rule selection. The cached
		// config on the daemon is now stale; the next analyze-project
		// call rebuilds.
		if fw.onConfigChange != nil {
			fw.onConfigChange()
		}
		fw.state.Touch(ev.Path)
	case isLibraryConfigPath(ev.Path):
		fw.state.InvalidateLibraryFacts()
		fw.state.InvalidateCodeIndex()
		fw.state.InvalidateDependents()
		// Touch the path so daemon verbs reporting "files changed
		// since last analyze" see Gradle/version-catalog edits.
		fw.state.Touch(ev.Path)
		// Gradle files contribute to the bundle manifest's
		// FileStats sweep, so any change invalidates the
		// stats-clean memo just like a .kt edit.
		fw.state.BumpSourceMTimeVersion()
		if isKotlinPath(ev.Path) {
			fw.kotlinChanged(ev.Path, relevant)
		}
	case isGradlePropertiesPath(ev.Path):
		// gradle.properties holds no source, but the Gradle rules read it
		// (ObsoleteKotlinVersionFlags reports its keys). Reporting the edit
		// stops the stats-clean memo vouching for the bundle that holds the
		// old findings, and lists the file as changed since the last analyze
		// (#1975). The scan's gradle-file fingerprint then sees the content.
		fw.state.Touch(ev.Path)
		fw.state.BumpSourceMTimeVersion()
	case isKotlinPath(ev.Path):
		// Editors emit Write+Write+Chmod on a single logical save.
		// Create, Remove and Rename change the file SET, not just a file's
		// content: they are reported at once, because an analyze that arrives
		// inside the debounce window would otherwise see no dirty path and
		// trust source-path lists that predate the change.
		//
		// A Write invalidates at once for the first event of a burst, and
		// once more after debounceWindow of silence for a burst of several,
		// so a later write in it is covered too. See kotlinEdited.
		fw.kotlinChanged(ev.Path, relevant)
	case isJavaPath(ev.Path):
		// .java edits invalidate the daemon-resident
		// javafacts.SourceIndex cache. Kotlin and Java live on
		// separate version counters so a Kotlin edit doesn't
		// needlessly invalidate the Java source index (which is
		// expensive to rebuild: ~100 ms of content hashing).
		fw.invalidateBothForms(ev.Path)
		fw.state.InvalidateCodeIndex()
		fw.state.InvalidateDependents()
		fw.state.InvalidateResolver()
		fw.state.Touch(ev.Path)
		fw.state.BumpSourceMTimeVersion()
		fw.state.BumpJavaSourceVersion()
	case isXMLPath(ev.Path):
		// .xml edits (layouts/manifests/navigation) contribute to
		// CodeIndex reference data, so drop the same downstream
		// slots a .kt/.java edit drops AND rotate the dedicated
		// XML version counter. Kotlin/Java edits don't move XML
		// hashes so the counter stays independent — same shape
		// as the .java case above.
		fw.invalidateBothForms(ev.Path)
		fw.state.InvalidateCodeIndex()
		fw.state.InvalidateDependents()
		fw.state.Touch(ev.Path)
		fw.state.BumpSourceMTimeVersion()
		fw.state.BumpXMLFilesVersion()
	}
}

// directoryGone records that path, which no longer exists and has no file
// extension (so most likely a directory), left the tree.
func (fw *fileWatcher) directoryGone(path string) {
	fw.state.BumpSourceMTimeVersion()
	fw.state.InvalidateAndroidProjectUnder(path)
	fw.state.InvalidateCodeIndex()
	fw.state.InvalidateDependents()
	fw.state.InvalidateResolver()
	fw.state.Touch(path)
}

// invalidateKotlinNow is the undebounced form of scheduleKotlinInvalidate's
// callback: it cancels any pending debounced invalidation for path and
// invalidates and Touches it immediately.
func (fw *fileWatcher) invalidateKotlinNow(path string) {
	fw.state.BumpSourceMTimeVersion()
	fw.debounceMu.Lock()
	if t, ok := fw.debounce[path]; ok {
		t.Stop()
		delete(fw.debounce, path)
	}
	fw.debounceGen[path]++
	fw.debounceMu.Unlock()
	fw.invalidateKotlinState(path)
}

// touchExistingSources reports every file already under dir as created:
// sources, and the manifests, resources and build scripts that shape the
// detected Android project.
func (fw *fileWatcher) touchExistingSources(dir string) {
	_ = fsutil.WalkDirFollowingRoot(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			fw.warn("walk %s: %v\n", path, err)
			return nil
		}
		if d.IsDir() {
			if path != dir && isPrunedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		// Every file counts: manifests, resources of any type and build
		// scripts change the detected Android project and the library facts.
		// A symlink is a file here too; handle skips one to a directory.
		fw.handle(backendEvent{Path: path, Op: opCreate})
		return nil
	})
}

// scheduleKotlinInvalidate coalesces rapid fsnotify events for path into a
// single Invalidate+Touch call fired after fw.debounceWindow of silence.
// Each new event within the window restarts the timer (sliding debounce).
//
// The source-mtime version bump is intentionally NOT part of the debounced
// body: it fires eagerly on every event so the daemon's
// BundleStatsClean memo invalidates within microseconds of the first
// write rather than waiting for the 50 ms quiescence window. Without the
// eager bump, an analyze-project call within the debounce window of a
// file write would see BundleStatsClean=true (no event has fired yet —
// the watcher's timer is still ticking) and serve STALE findings from
// the pre-parse bundle. Demonstrated against ~/github/kotlin: a probe
// appended to iterators.kt immediately before analyze-project produced
// byte-identical findings to the no-probe call, both serving findings
// for a `__kritItem3` function from a prior session's probe. Bumping
// eagerly is safe because (a) the bump is just an atomic counter
// increment, and (b) the invalidations that follow it are idempotent drops
// of resident state.
//
// The first event of a burst also invalidates at once (see kotlinEdited, the
// entry point for Kotlin writes); this debounced pass is the repeat that
// covers later writes. With skipIfSingle, a burst that saw exactly one event
// skips the repeat, because the immediate pass already did all of it.
func (fw *fileWatcher) scheduleKotlinInvalidate(path string) {
	fw.scheduleKotlinInvalidateOpt(path, false)
}

func (fw *fileWatcher) scheduleKotlinInvalidateOpt(path string, skipIfSingle bool) {
	// Eager bump: invalidate BundleStatsClean on the very first event
	// so the pre-parse bundle layer cannot serve stale findings within
	// the debounce window.
	fw.state.BumpSourceMTimeVersion()
	fw.debounceMu.Lock()
	if t, ok := fw.debounce[path]; ok {
		t.Stop()
	}
	fw.debounceGen[path]++
	gen := fw.debounceGen[path]
	fw.debounce[path] = time.AfterFunc(fw.debounceWindow, func() {
		fw.debounceMu.Lock()
		if fw.debounceGen[path] != gen {
			fw.debounceMu.Unlock()
			return
		}
		delete(fw.debounce, path)
		delete(fw.debounceGen, path)
		fw.debounceMu.Unlock()
		if skipIfSingle && gen == 1 {
			return
		}
		fw.invalidateKotlinState(path)
	})
	fw.debounceMu.Unlock()
}

// invalidateKotlinState drops every resident slot a changed Kotlin file feeds
// and reports the path dirty.
func (fw *fileWatcher) invalidateKotlinState(path string) {
	fw.invalidateBothForms(path)
	fw.state.InvalidateCodeIndex()
	fw.state.InvalidateDependents()
	fw.state.InvalidateResolver()
	fw.state.Touch(path)
}

// kotlinChanged invalidates what a Kotlin source event makes stale: at once
// for a change to the file set, through kotlinEdited for a content write.
func (fw *fileWatcher) kotlinChanged(path string, relevant backendOp) {
	if relevant&(opCreate|opRemove|opRename) != 0 {
		fw.invalidateKotlinNow(path)
	} else {
		fw.kotlinEdited(path)
	}
}

// kotlinEdited handles a Write to a Kotlin file. The first event of a burst
// invalidates at once; scheduleKotlinInvalidate then repeats the invalidation
// once the burst has been quiet for the debounce window, so a later write in
// the same burst is covered too.
//
// The eager step exists because the source-mtime bump is already eager: it
// stops the pre-parse bundle shortcut serving the old findings, so an analyze
// inside the window parses. With the resident parse, the code index and the
// dirty set all still holding the old file, that analyze would reuse the old
// tree, hash the old content, and record it under the new on-disk stat.
// Nothing after it would tell the bundle that the file changed (#832).
func (fw *fileWatcher) kotlinEdited(path string) {
	first := !fw.burstPending(path)
	// Arming the timer bumps the version, which must precede the invalidation.
	fw.scheduleKotlinInvalidateOpt(path, first)
	if first {
		fw.invalidateKotlinState(path)
	}
}

// burstPending reports whether a debounced invalidation for path is armed,
// i.e. whether this event continues a burst rather than starting one.
func (fw *fileWatcher) burstPending(path string) bool {
	fw.debounceMu.Lock()
	defer fw.debounceMu.Unlock()
	_, ok := fw.debounce[path]
	return ok
}

// invalidateBothForms drops the WorkspaceState parse-cache entry for
// path under BOTH the absolute and the relative forms (relative to the
// working directory and to the root).
// fsnotify hands us absolute paths, but the parse-phase resident
// cache (WorkspaceState.parsed, queried by scanWithResident via
// LookupParsedByPath) is keyed under whatever form callers used at
// StoreParsed time — relative when the CLI invokes `krit .` (the
// common daemon-driven case), absolute when paths come in
// absolutized.
//
// Without the dual call, a file edited while the daemon is running
// retains its stale *scanner.File in the resident cache: the
// absolute-keyed entry is invalidated, the relative-keyed entry
// isn't, and the next warm analyze's scanWithResident.LookupParsedByPath
// returns the pre-edit FlatTree + bytes. Downstream
// FileStructuralFingerprint hashes the OLD symbols, the cross-file
// structural FP appears unchanged, the CrossFile fingerprint matches the
// prior run, the delta planner proceeds with the stale parse, and prior
// findings get served for content
// they no longer reflect. Demonstrated against ~/github/kotlin: a
// probe that adds 3 top-level declarations to libraries/stdlib/
// src/kotlin/Unit.kt produces 84623 findings (== cold baseline)
// instead of 84630 (cold + 7 probe-triggered findings).
func (fw *fileWatcher) invalidateBothForms(absPath string) {
	fw.state.Invalidate(absPath)
	// A relative scan path is spelled against the caller's working
	// directory, which the daemon enters for the scan (enterCallerCwd)
	// and which need not be the root: `krit ../lib` keys its files as
	// "../lib/...", so a path outside the working directory is still a
	// live key.
	cwdRel := ""
	if cwd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(cwd, absPath); err == nil {
			cwdRel = rel
			fw.state.Invalidate(rel)
		}
	}
	if fw.root == "" {
		return
	}
	// Same spelling as above when the daemon runs at the root.
	if rel, err := filepath.Rel(fw.root, absPath); err == nil && !strings.HasPrefix(rel, "..") && rel != cwdRel {
		fw.state.Invalidate(rel)
	}
}

// addRecursive walks dir and adds every directory to the watcher.
// Pruned dirs (.git, build, .gradle) are skipped: the daemon never
// analyses files under them, so receiving events for them just
// burns descriptors and CPU.
func (fw *fileWatcher) addRecursive(dir string) error {
	return fw.addRecursiveSkip(dir, false)
}

// addRecursiveSkip is addRecursive with a hook to skip the root Add —
// startFileWatcher adds the root synchronously and only the async
// descendant walk should skip re-adding it.
//
// Only the daemon's root is ever a symlink here (a symlinked directory that
// appears later is not walked, #1911); a root reached through one is walked
// with its paths spelled through the link, as source collection spells
// them (#1939).
func (fw *fileWatcher) addRecursiveSkip(dir string, skipRoot bool) error {
	return fsutil.WalkDirFollowingRoot(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			// Skip unreadable entries — the daemon shouldn't crash
			// because one subtree has bad permissions. Log so the
			// operator can fix it.
			fw.warn("walk %s: %v\n", path, err)
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		base := filepath.Base(path)
		if isPrunedDir(base) && path != dir {
			return filepath.SkipDir
		}
		if skipRoot && path == dir {
			return nil
		}
		if err := fw.addWatch(path); err != nil {
			if errors.Is(err, errWatchBudget) {
				return filepath.SkipAll
			}
			fw.warn("watch %s: %v\n", path, err)
		}
		return nil
	})
}

func (fw *fileWatcher) warn(format string, args ...any) {
	if fw.reporter == nil {
		return
	}
	fw.reporter.Warnf(format, args...)
}

// isKotlinPath reports whether the path's basename ends in .kt or
// .kts. Mirrors the precommit/cli filter.
func isKotlinPath(p string) bool {
	return strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".kts")
}

// isJavaPath reports whether the path's basename ends in .java. Java
// edits invalidate the daemon's resident javafacts.SourceIndex cache;
// they're routed through a dedicated case in fileWatcher.handle so
// the bump can hit a separate JavaSourceVersion counter (Kotlin
// edits don't need to invalidate the Java source index).
func isJavaPath(p string) bool {
	return strings.HasSuffix(p, ".java")
}

// isXMLPath reports whether the path's basename ends in .xml. XML
// edits invalidate the daemon's resident XMLCacheFile slot via a
// separate XMLFilesVersion counter — Kotlin/Java edits don't touch
// XML content so the slot can stay across most edits.
func isXMLPath(p string) bool {
	return strings.HasSuffix(p, ".xml")
}

// isKritConfigPath reports whether the path is the krit.yml /
// .krit.yml the daemon honours for rule selection. Editing one
// invalidates the daemon's cached *config.Config.
func isKritConfigPath(p string) bool {
	base := filepath.Base(p)
	for _, name := range config.Filenames {
		if base == name {
			return true
		}
	}
	return false
}

// isLibraryConfigPath reports whether the path is a Gradle build
// script or a version catalog whose contents drive
// librarymodel.Facts. Editing one of these flips the entire library
// fingerprint, so the cached LibraryFacts must drop.
func isLibraryConfigPath(p string) bool {
	base := filepath.Base(p)
	switch base {
	case "build.gradle", "build.gradle.kts",
		"settings.gradle", "settings.gradle.kts":
		return true
	}
	return strings.HasSuffix(base, ".versions.toml")
}

// isGradlePropertiesPath reports whether the path is a gradle.properties file,
// at the project root or in any module.
func isGradlePropertiesPath(p string) bool {
	return filepath.Base(p) == "gradle.properties"
}

// isPrunedDir is a superset of fileignore.DefaultPrunedDir plus
// `build`/`node_modules` — those project-output dirs would
// otherwise flood the watcher with fsnotify events even when
// gitignore covers them.
func isPrunedDir(name string) bool {
	switch name {
	case ".git", "build", "node_modules",
		".krit", ".krit-cache", ".krit-types",
		".gradle", ".idea", ".kotlin",
		".claude", ".codex", ".grit":
		return true
	}
	return false
}
