package pipeline

import (
	"container/list"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// WorkspaceState is the long-lived in-memory parse cache shared by
// analysis requests in a long-running process (LSP, MCP, future
// krit-daemon). Keys are normalized file paths; values are content-hash
// gated *scanner.File entries.
//
// The map is unbounded. Callers are responsible for invalidating
// entries that are no longer relevant (the LSP server does this on
// didClose). All public methods are safe for concurrent use.
type WorkspaceState struct {
	repoRoot string

	mu     sync.RWMutex
	parsed map[string]parsedEntry
	// parsedLRU orders parsed entries by access recency; front = MRU,
	// back = LRU. Each element's Value is the entry's key (string).
	// Guarded by mu.
	parsedLRU *list.List
	// parsedBytes sums bytes across resident parsed entries
	// (approximated by file.Content length). Guarded by mu.
	parsedBytes int64
	// maxParsedBytes caps parsedBytes; when > 0, inserts that would
	// push the total over evict LRU entries until the new total fits.
	// Zero (the default) disables eviction. Read atomically on the
	// hot path so a cache hit can skip LRU promotion (and the write
	// lock) when no cap is active.
	maxParsedBytes  atomic.Int64
	parsedEvictions atomic.Int64
	// dirty tracks paths that have been invalidated since the last
	// DrainDirty call. Populated by Touch (intended to be called
	// alongside Invalidate from the file watcher); drained by daemon
	// verbs that report "files changed since last analyze" stats.
	// Guarded by mu so the dirty-set is consistent with the parsed
	// cache snapshot a verb sees.
	dirty map[string]struct{}

	hits   atomic.Int64
	misses atomic.Int64

	// Cross-file warm state. Each slot holds at most one value plus
	// the fingerprint it was built under; a request with a different
	// fingerprint discards the prior value and rebuilds. Slots are
	// independent so a libraryFacts rebuild doesn't drop the
	// (much more expensive) codeIndex.
	xfileMu        sync.Mutex
	libraryFacts   xfileSlot[*librarymodel.Facts]
	codeIndex      xfileSlot[*scanner.CodeIndex]
	dependents     xfileSlot[*scanner.DependentsIndex]
	resolver       xfileSlot[typeinfer.TypeResolver]
	androidProject xfileSlot[*android.Project]
	// androidProjectGen counts invalidations of androidProject, so a
	// detection that was running when one landed is not stored (#1911).
	androidProjectGen uint64

	gradleMu       sync.Mutex
	gradleFindings map[string]scanner.FindingColumns

	// sourceMTimeVersion is bumped on every source-path watcher event
	// (Kotlin / Java edits, Gradle / version-catalog edits — anything
	// that could shift a file's stat tuple). Daemon callers compare
	// the bundle-stats-clean memo against this version to decide
	// whether they can skip the per-file `os.Stat` sweep at the top
	// of preparseBundleFingerprint.
	sourceMTimeVersion atomic.Uint64

	statsCleanMu sync.Mutex
	// bundleStatsClean maps manifestKey → sourceMTimeVersion at which
	// fileStatsMatch last succeeded for that key. A later call with
	// the same key and the same version can skip the stat sweep
	// entirely. Entries are never explicitly removed — a stale entry
	// just fails the version check on the next call.
	bundleStatsClean map[string]uint64

	bundleOutputMu sync.Mutex
	// bundleOutput caches the pre-formatted findings JSON bytes
	// produced by a successful bundle-hit serve. Keyed by the
	// FindingsBundleKey (which already encodes rules, config, source
	// set, library facts) so a different fingerprint gets a fresh
	// entry naturally — no manual invalidation needed. The cached
	// bytes are content-derived, so two consecutive bundle-hits with
	// the same key produce byte-identical findings JSON and can
	// reuse the same buffer.
	bundleOutput map[string]*CachedBundleOutput

	residentBundleMu sync.Mutex
	// residentBundle is the in-memory mirror of the on-disk
	// FindingsBundleStore: keyed by FindingsBundleKey, value is the
	// decoded *scanner.FindingColumns. The preview and delta paths
	// otherwise re-decode the prior bundle
	// from zstd+gob on every warm+ABI analyze (~90 ms on
	// kotlin-corpus); consulting this map first cuts that to a map
	// lookup. The Save path also mirrors into here so the next
	// analyze's cacheHitFullBundle attempt picks up the alias without
	// a disk read.
	//
	// Bounded by residentBundleCapacity entries: each FindingColumns
	// can be 10-20MB on kotlin-corpus scale, so the daemon caps
	// memory growth at a few hundred MB worst case. Eviction uses a
	// FIFO insertion-order list — simple and adequate for the
	// observed access pattern (the latest 2-3 entries cover the
	// warm/warm+ABI/revert loop).
	residentBundle      map[string]*scanner.FindingColumns
	residentBundleOrder []string

	residentResourceManifestMu sync.Mutex
	// residentResourceManifest mirrors the on-disk resource-source bundle
	// manifest (internal/pipeline/android_bundle.go) in daemon memory,
	// keyed by the path-set+resource-fingerprint manifestKey. The Android
	// delta path otherwise re-reads + JSON-decodes the full manifest
	// (~30 ms) on every warm+ABI analyze and re-writes it synchronously
	// (~80-125 ms on kotlin-corpus scale). Mirroring the latest saved
	// manifest here lets the next analyze diff against it with a map
	// lookup while the disk write happens off the warm path via
	// EnqueueBackgroundSave.
	//
	// Unlike residentBundle (content-addressed, never stale), the manifest
	// key is path-set-addressed, so the value mutates across content edits.
	// Holding the latest saved value matches the on-disk overwrite
	// semantics exactly — the delta path always diffs the stored hashes
	// against this run's hashes and re-sweeps the difference, so a stale
	// (older) entry only widens the changed set, never serves wrong
	// findings. Bounded by residentResourceManifestCapacity.
	residentResourceManifest      map[string]resourceSourceBundleManifest
	residentResourceManifestOrder []string

	javaSourceMu sync.Mutex
	// javaSourceVersion is bumped on every .java watcher event. The
	// resident javaSourceIndex slot uses it to detect whether its
	// last build is still valid without re-hashing every Java file's
	// content (the SourceIndexForFiles path otherwise spends ~100 ms
	// per 2 k Java files just computing its content-hash key, even
	// on a warm cache hit).
	javaSourceVersion uint64
	// cachedJavaSourceIndex is the last successful build, valid while
	// cachedJavaSourceVersion == javaSourceVersion. A bump on the
	// watcher side rotates the version; the next lookup misses and
	// rebuilds via SourceIndexForFiles.
	cachedJavaSourceIndex   *javafacts.SourceIndex
	cachedJavaSourceVersion uint64

	xmlFilesMu sync.Mutex
	// xmlFilesVersion is bumped on every .xml watcher event. The
	// resident XMLCacheFile slot uses it to detect whether its last
	// build is still valid without re-walking the project for layouts
	// / manifests / navigation files (~200 ms on the kotlin compiler
	// corpus's 520 XMLs; many seconds on Android-heavy repos with
	// thousands of resource XMLs).
	xmlFilesVersion uint64
	// cachedXMLFiles is the last successful XML walk, valid while
	// cachedXMLFilesVersion == xmlFilesVersion. A bump on the watcher
	// side rotates the version; the next lookup misses and rebuilds
	// via scanner.LoadXMLFilesForCache.
	cachedXMLFiles        []*scanner.XMLCacheFile
	cachedXMLFilesVersion uint64

	codeIndexSnapshotMu sync.Mutex
	// codeIndexSnapshot is the last successfully built *CodeIndex,
	// retained across watcher invalidations of the fingerprint-keyed
	// codeIndex slot. scanner.BuildIndexCachedWithPrior consults it
	// via a host-provided loader so an overlay rebuild reuses the
	// in-memory prior instead of re-decoding the ~1M-symbol payload
	// from disk (~2.6 s on the kotlin corpus). BuildIndexIncremental
	// mutates the prior in place; per-project analyze serialization
	// keeps readers from observing a half-mutated snapshot.
	codeIndexSnapshot     *scanner.CodeIndex
	codeIndexSnapshotMeta scanner.CrossFileCacheMeta

	resolverFpMu sync.Mutex
	// cachedResolverFp is the last computed resolverFingerprint
	// string, valid while cachedResolverFpVersion ==
	// sourceMTimeVersion. Recomputing the fingerprint hashes 18 k
	// Kotlin file contents (~135 ms on the kotlin corpus), so a
	// resident memo gated on the watcher-driven source version skips
	// that work whenever no Kotlin / Java / Gradle event has fired
	// since the last successful compute. A nil receiver / empty
	// fingerprint always recomputes (no caching).
	cachedResolverFp        string
	cachedResolverFpVersion uint64
	cachedResolverFpPresent bool

	typeInfoMu sync.Mutex
	// typeInfo caches per-file *typeinfer.FileTypeInfo across analyzes.
	// The watcher's Invalidate(path) drops the corresponding entry —
	// same correctness contract as the resident parsed-trees cache.
	// On the kotlin corpus warm baseline this turns 18 k disk-cache
	// hits into 18 k map lookups: ~185 ms → ~5 ms in
	// typeIndex.perFileExtraction.
	typeInfo map[string]*typeinfer.FileTypeInfo

	// saveQueue is the single-worker background-save channel. Enqueued
	// closures run the ~300 ms findings-bundle + delta-manifest disk
	// writes off the warm analyze critical path. A single worker (not a
	// pool) matches the serialized per-project analyze model and keeps
	// disk-write concurrency bounded; the underlying writes are atomic
	// (temp file + rename) and content-addressed, so even the rare
	// inline-fallback overlap below is safe (distinct temp paths,
	// last-writer-wins on identical content). Lazily started on the
	// first enqueue (saveOnce). When the buffer is full the producer
	// runs the closure inline, applying natural back-pressure without
	// dropping a write. nil until the first enqueue.
	saveQueue chan func()
	saveOnce  sync.Once
	saveWG    sync.WaitGroup
}

// backgroundSaveQueueDepth bounds the buffered save channel. The
// serialized analyze model emits at most one bundle+manifest save per
// analyze, so a small buffer absorbs bursts while keeping memory
// bounded; a full buffer makes the producer run the save inline.
const backgroundSaveQueueDepth = 8

// CachedBundleOutput holds everything OutputPhase needs to assemble
// the JSON envelope on a warm bundle hit without re-formatting 87 k
// findings. findingsBytes is the pre-built compact JSON array; the
// summary fields (totals, by-ruleSet, by-rule, fixableCount) are
// derived from those findings and stable for the lifetime of the
// FindingsBundleKey.
type CachedBundleOutput struct {
	FindingsBytes []byte
	Total         int
	ByRuleSet     map[string]int
	ByRule        map[string]int
	FixableCount  int
	// ByProject is summary.byProject when the scan read a Gradle model (#1635).
	ByProject map[string]output.ProjectCounts
}

// xfileSlot pairs a fingerprint with a value. Zero value means
// "no cached entry yet".
type xfileSlot[T any] struct {
	fingerprint string
	value       T
	present     bool
}

type parsedEntry struct {
	contentHash string
	file        *scanner.File
	// bytes approximates the entry's resident cost via
	// len(file.Content). Walking the tree-sitter AST to size it
	// exactly would defeat the point of a fast cache; source size is
	// a monotonic proxy that's enough to bound growth.
	bytes int64
	elem  *list.Element
}

// NewWorkspaceState returns an empty workspace state rooted at repoRoot.
// repoRoot is informational today and reserved for future cross-file
// extension; passing "" is valid.
func NewWorkspaceState(repoRoot string) *WorkspaceState {
	return &WorkspaceState{
		repoRoot:  repoRoot,
		parsed:    make(map[string]parsedEntry),
		parsedLRU: list.New(),
	}
}

// EnqueueBackgroundSave runs fn on the daemon's single background-save
// worker, taking disk writes off the warm analyze critical path. The
// worker is started lazily on the first call. If the buffered queue is
// full the closure runs inline (back-pressure), so a save is never
// dropped. A nil receiver runs fn inline (CLI mode never constructs a
// WorkspaceState via the daemon path, but the guard keeps callers
// simple). Satisfies DaemonCaches.BackgroundSave.
func (w *WorkspaceState) EnqueueBackgroundSave(fn func()) {
	if w == nil || fn == nil {
		if fn != nil {
			fn()
		}
		return
	}
	w.saveOnce.Do(func() {
		w.saveQueue = make(chan func(), backgroundSaveQueueDepth)
		w.saveWG.Add(1)
		go func() {
			defer w.saveWG.Done()
			for job := range w.saveQueue {
				job()
			}
		}()
	})
	select {
	case w.saveQueue <- fn:
	default:
		// Queue full: run inline so the write still happens and the
		// producer is naturally throttled.
		fn()
	}
}

// DrainBackgroundSaves blocks until every currently-queued background
// save has completed, leaving the worker running so later analyzes can
// keep enqueueing. Callers that wipe the on-disk cache (clear-cache)
// drain first so a still-in-flight save can't resurrect a file under
// the directory being cleared. Relies on the FIFO worker: a barrier
// closure enqueued with a blocking send runs only after all prior
// queued jobs, so observing the barrier complete proves the queue
// drained. Must be called with no concurrent EnqueueBackgroundSave
// (clear-cache holds analyzeMu). No-op when no worker was started.
func (w *WorkspaceState) DrainBackgroundSaves() {
	if w == nil || w.saveQueue == nil {
		return
	}
	done := make(chan struct{})
	w.saveQueue <- func() { close(done) }
	<-done
}

// FlushBackgroundSaves drains any pending background saves and stops the
// worker. Call once on daemon shutdown so in-flight bundle/manifest
// disk writes complete before the process exits. Safe to call when no
// worker was ever started (no-op). Not safe to enqueue after Flush.
func (w *WorkspaceState) FlushBackgroundSaves() {
	if w == nil || w.saveQueue == nil {
		return
	}
	close(w.saveQueue)
	w.saveWG.Wait()
}

// SetMaxParsedBytes sets the resident byte cap for the parsed cache.
// n <= 0 disables eviction (unlimited, the default). Lowering n below
// the current parsedBytes evicts LRU entries until parsedBytes <= n.
func (w *WorkspaceState) SetMaxParsedBytes(n int64) {
	if w == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.maxParsedBytes.Store(n)
	w.evictLRULocked()
}

// evictLRULocked drops back-of-list entries until parsedBytes fits
// under maxParsedBytes. Caller holds w.mu. Cap of 0 disables.
func (w *WorkspaceState) evictLRULocked() {
	maxBytes := w.maxParsedBytes.Load()
	if maxBytes <= 0 {
		return
	}
	for w.parsedBytes > maxBytes {
		oldest := w.parsedLRU.Back()
		if oldest == nil {
			return
		}
		key := oldest.Value.(string)
		w.parsedLRU.Remove(oldest)
		if e, ok := w.parsed[key]; ok {
			w.parsedBytes -= e.bytes
			delete(w.parsed, key)
		}
		w.parsedEvictions.Add(1)
	}
}

// RepoRoot returns the repo root the state was constructed for.
func (w *WorkspaceState) RepoRoot() string { return w.repoRoot }

// ParseFile returns a parsed *scanner.File for (path, content). When a
// cached entry exists for path with a matching content hash, it's
// returned without re-parsing; otherwise ParseSingle runs and the
// result is stored. A nil receiver delegates to ParseSingle so callers
// can pass an optional cache without nil-checks.
func (w *WorkspaceState) ParseFile(ctx context.Context, path string, content []byte) (*scanner.File, error) {
	file, _, err := w.ParseFileWithHit(ctx, path, content)
	return file, err
}

// ParseFileWithHit is ParseFile that also reports whether the returned
// file came from the cache. Callers that need per-call attribution
// (logging, daemon protocol responses) should prefer this form over
// inspecting Stats(), which aggregates across all calls.
func (w *WorkspaceState) ParseFileWithHit(ctx context.Context, path string, content []byte) (*scanner.File, bool, error) {
	if w == nil {
		file, err := ParseSingle(ctx, path, content)
		return file, false, err
	}
	key := normalizeKey(path)
	hash := hashutil.Default().HashContent(key, content)

	w.mu.RLock()
	entry, ok := w.parsed[key]
	w.mu.RUnlock()
	if ok && entry.contentHash == hash {
		w.promoteLRU(key, entry.elem)
		w.hits.Add(1)
		return entry.file, true, nil
	}

	file, err := ParseSingle(ctx, path, content)
	if err != nil {
		return nil, false, err
	}

	w.mu.Lock()
	// Re-check so a racing winner's pointer is the one every caller
	// observes — important for callers that compare *scanner.File by
	// identity. The freshly parsed file is discarded; same content,
	// same content hash.
	if existing, ok := w.parsed[key]; ok && existing.contentHash == hash {
		if existing.elem != nil && w.maxParsedBytes.Load() > 0 {
			w.parsedLRU.MoveToFront(existing.elem)
		}
		w.mu.Unlock()
		w.hits.Add(1)
		return existing.file, true, nil
	}
	w.storeParsedLocked(key, parsedEntry{
		contentHash: hash,
		file:        file,
		bytes:       fileResidentBytes(file),
	})
	w.mu.Unlock()
	w.misses.Add(1)
	return file, false, nil
}

// promoteLRU moves the entry for key to the front of parsedLRU when
// the cached element identity still matches elem. Skips work entirely
// when no cap is active so the cache-hit fast path stays RLock-only —
// LRU order doesn't matter without eviction, and SetMaxParsedBytes
// rebuilds order from current insertion sequence if a cap is enabled
// later. The elem identity guard catches a racing Invalidate +
// re-insert between the RLock read and the Lock here.
func (w *WorkspaceState) promoteLRU(key string, elem *list.Element) {
	if w == nil || elem == nil || w.maxParsedBytes.Load() == 0 {
		return
	}
	w.mu.Lock()
	if e, ok := w.parsed[key]; ok && e.elem == elem {
		w.parsedLRU.MoveToFront(elem)
	}
	w.mu.Unlock()
}

// storeParsedLocked installs entry under key, replacing any prior
// entry's LRU node + byte accounting, then runs eviction. Caller
// holds w.mu.
func (w *WorkspaceState) storeParsedLocked(key string, entry parsedEntry) {
	if prior, ok := w.parsed[key]; ok {
		if prior.elem != nil {
			w.parsedLRU.Remove(prior.elem)
		}
		w.parsedBytes -= prior.bytes
	}
	entry.elem = w.parsedLRU.PushFront(key)
	w.parsedBytes += entry.bytes
	w.parsed[key] = entry
	w.evictLRULocked()
}

func fileResidentBytes(f *scanner.File) int64 {
	if f == nil {
		return 0
	}
	return int64(len(f.Content))
}

// LookupParsedByPath returns the cached *scanner.File for path
// without re-reading or re-hashing content. The watcher's Invalidate
// hook is the correctness boundary: if the file changed and fsnotify
// missed the event, the caller will replay a stale parse — same
// best-effort contract the watcher already promises.
//
// Returns (nil, false) when no entry exists for path. Pointer-stable:
// repeated calls return the same *scanner.File until Invalidate
// drops it.
func (w *WorkspaceState) LookupParsedByPath(path string) (*scanner.File, bool) {
	if w == nil {
		return nil, false
	}
	key := normalizeKey(path)
	w.mu.RLock()
	entry, ok := w.parsed[key]
	w.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return entry.file, true
}

// StoreParsed records file as the cached entry for path. content is
// hashed and stored alongside so ParseFileWithHit callers (LSP/MCP)
// can still content-gate. Idempotent: a second StoreParsed for the
// same (path, content hash) is a no-op.
func (w *WorkspaceState) StoreParsed(path string, content []byte, file *scanner.File) {
	if w == nil || file == nil {
		return
	}
	key := normalizeKey(path)
	hash := hashutil.Default().HashContent(key, content)
	w.mu.Lock()
	if existing, ok := w.parsed[key]; ok && existing.contentHash == hash {
		if existing.elem != nil && w.maxParsedBytes.Load() > 0 {
			w.parsedLRU.MoveToFront(existing.elem)
		}
		w.mu.Unlock()
		return
	}
	w.storeParsedLocked(key, parsedEntry{
		contentHash: hash,
		file:        file,
		bytes:       fileResidentBytes(file),
	})
	w.mu.Unlock()
}

// Invalidate drops the cached entry for path. Safe to call when no
// entry exists. Also drops the file's *typeinfer.FileTypeInfo —
// both caches share the watcher event source, so dropping them
// together keeps the resolver and parsed-tree views consistent.
func (w *WorkspaceState) Invalidate(path string) {
	if w == nil {
		return
	}
	key := normalizeKey(path)
	w.mu.Lock()
	if e, ok := w.parsed[key]; ok {
		if e.elem != nil {
			w.parsedLRU.Remove(e.elem)
		}
		w.parsedBytes -= e.bytes
		delete(w.parsed, key)
	}
	w.mu.Unlock()
	w.typeInfoMu.Lock()
	delete(w.typeInfo, key)
	w.typeInfoMu.Unlock()
}

// LookupFileTypeInfo returns the resident *typeinfer.FileTypeInfo
// for path, or (nil, false) on miss. Implements
// typeinfer.ResidentFileTypeInfoCache so the resolver's
// extractFilesParallelCached can short-circuit the disk read on
// warm runs.
func (w *WorkspaceState) LookupFileTypeInfo(path string) (*typeinfer.FileTypeInfo, bool) {
	if w == nil {
		return nil, false
	}
	key := normalizeKey(path)
	w.typeInfoMu.Lock()
	info, ok := w.typeInfo[key]
	w.typeInfoMu.Unlock()
	return info, ok
}

// StoreFileTypeInfo records info as the resident entry for path. A
// second store with the same path keeps the previously-stored
// pointer to preserve identity (rules that compare *FileTypeInfo by
// pointer need this).
func (w *WorkspaceState) StoreFileTypeInfo(path string, info *typeinfer.FileTypeInfo) {
	if w == nil || info == nil {
		return
	}
	key := normalizeKey(path)
	w.typeInfoMu.Lock()
	if w.typeInfo == nil {
		w.typeInfo = make(map[string]*typeinfer.FileTypeInfo)
	}
	if _, exists := w.typeInfo[key]; !exists {
		w.typeInfo[key] = info
	}
	w.typeInfoMu.Unlock()
}

// JavaSourceIndex returns the daemon-resident *javafacts.SourceIndex
// when its version still matches the watcher's javaSourceVersion;
// otherwise it invokes build, stores the result under the current
// version, and returns it. Caller-supplied build is what guards
// correctness (it sees the live parsed-file set); the slot just
// short-circuits the ~100 ms content-hash key SourceIndexForFiles
// pays on every warm call.
//
// nil receiver always builds (no caching) so the CLI's
// in-process path doesn't accidentally hit a stale resident slot.
func (w *WorkspaceState) JavaSourceIndex(build func() *javafacts.SourceIndex) *javafacts.SourceIndex {
	if w == nil {
		return build()
	}
	w.javaSourceMu.Lock()
	if w.cachedJavaSourceIndex != nil && w.cachedJavaSourceVersion == w.javaSourceVersion {
		v := w.cachedJavaSourceIndex
		w.javaSourceMu.Unlock()
		return v
	}
	currentVersion := w.javaSourceVersion
	w.javaSourceMu.Unlock()

	idx := build()

	w.javaSourceMu.Lock()
	// Only store when the version we observed is still current —
	// a watcher event during build() advances the counter and the
	// next call must rebuild.
	if w.javaSourceVersion == currentVersion {
		w.cachedJavaSourceIndex = idx
		w.cachedJavaSourceVersion = currentVersion
	}
	w.javaSourceMu.Unlock()
	return idx
}

// BumpJavaSourceVersion advances the version counter so the next
// JavaSourceIndex call rebuilds. Called by the watcher on every
// .java file event.
func (w *WorkspaceState) BumpJavaSourceVersion() {
	if w == nil {
		return
	}
	w.javaSourceMu.Lock()
	w.javaSourceVersion++
	w.javaSourceMu.Unlock()
}

// XMLFiles returns the daemon-resident []*scanner.XMLCacheFile when
// its version still matches the watcher's xmlFilesVersion; otherwise
// it invokes build, stores the result under the current version, and
// returns it. The build closure runs without the slot mutex held so
// concurrent readers (none today — analyze is per-project serial)
// would not block; a watcher event mid-build advances the counter and
// the would-be store is skipped so the next call rebuilds.
//
// XML files contribute reference data to the cross-file index;
// build() must scan the same root set scanner.LoadXMLFilesForCache
// does so the cache is content-equivalent to a fresh walk. nil
// receiver always builds — same safety contract as the other
// resident caches.
func (w *WorkspaceState) XMLFiles(build func() []*scanner.XMLCacheFile) []*scanner.XMLCacheFile {
	if w == nil {
		return build()
	}
	w.xmlFilesMu.Lock()
	if w.cachedXMLFiles != nil && w.cachedXMLFilesVersion == w.xmlFilesVersion {
		v := w.cachedXMLFiles
		w.xmlFilesMu.Unlock()
		return v
	}
	currentVersion := w.xmlFilesVersion
	w.xmlFilesMu.Unlock()

	files := build()

	w.xmlFilesMu.Lock()
	if w.xmlFilesVersion == currentVersion {
		w.cachedXMLFiles = files
		w.cachedXMLFilesVersion = currentVersion
	}
	w.xmlFilesMu.Unlock()
	return files
}

// BumpXMLFilesVersion advances the version counter so the next
// XMLFiles call rebuilds. Called by the watcher on every .xml file
// event (layout/manifest/navigation changes can rotate the CodeIndex
// fingerprint and the rule-set's XML reference targets).
func (w *WorkspaceState) BumpXMLFilesVersion() {
	if w == nil {
		return
	}
	w.xmlFilesMu.Lock()
	w.xmlFilesVersion++
	w.xmlFilesMu.Unlock()
}

// Touch records that path has changed on disk since the last
// DrainDirty. Intended to be called alongside Invalidate from the
// file watcher so consumers can later ask "what changed since I last
// looked?" — useful for daemon verbs that want to report DirtyFiles
// in their response stats and for incremental analysis paths.
//
// Touch never blocks on parse work and is safe under concurrent
// callers; it grabs the same mu the parsed cache uses so a snapshot
// pair (DrainDirty + Stats) can be observed atomically by holding mu.
func (w *WorkspaceState) Touch(path string) {
	if w == nil {
		return
	}
	key := normalizeKey(path)
	w.mu.Lock()
	if w.dirty == nil {
		w.dirty = make(map[string]struct{})
	}
	w.dirty[key] = struct{}{}
	w.mu.Unlock()
}

// DirtyCount returns the number of paths currently in the dirty
// set without draining it. Useful for tests and observability that
// need to peek without consuming.
func (w *WorkspaceState) DirtyCount() int {
	if w == nil {
		return 0
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return len(w.dirty)
}

// DrainDirty returns the paths Touch'd since the last call, in
// sorted order, and clears the internal dirty-set. The sort is the
// determinism contract: callers (verb response payloads, log lines,
// cache fingerprints) need stable iteration order regardless of map
// iteration randomness.
//
// Returns nil when no Touch has occurred since the last drain.
func (w *WorkspaceState) DrainDirty() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if len(w.dirty) == 0 {
		w.mu.Unlock()
		return nil
	}
	paths := make([]string, 0, len(w.dirty))
	for p := range w.dirty {
		paths = append(paths, p)
	}
	w.dirty = nil
	w.mu.Unlock()
	sort.Strings(paths)
	return paths
}

// RestoreDirty puts paths DrainDirty returned back into the dirty set, for a run that drained them and then failed
// or was cancelled before it analyzed them (#2162). Paths touched since the drain stay dirty too.
func (w *WorkspaceState) RestoreDirty(paths []string) {
	if w == nil || len(paths) == 0 {
		return
	}
	w.mu.Lock()
	if w.dirty == nil {
		w.dirty = make(map[string]struct{}, len(paths))
	}
	for _, p := range paths {
		w.dirty[p] = struct{}{}
	}
	w.mu.Unlock()
}

// InvalidateAll drops every cached entry. Used when the workspace
// itself becomes stale (e.g. a future fsnotify path detects a config
// change that affects all parses).
func (w *WorkspaceState) InvalidateAll() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.parsed = make(map[string]parsedEntry)
	w.parsedLRU.Init()
	w.parsedBytes = 0
	w.dirty = nil
	w.mu.Unlock()

	w.xfileMu.Lock()
	w.libraryFacts = xfileSlot[*librarymodel.Facts]{}
	w.codeIndex = xfileSlot[*scanner.CodeIndex]{}
	w.dependents = xfileSlot[*scanner.DependentsIndex]{}
	w.resolver = xfileSlot[typeinfer.TypeResolver]{}
	w.dropAndroidProjectLocked()
	w.xfileMu.Unlock()
	w.gradleMu.Lock()
	w.gradleFindings = nil
	w.gradleMu.Unlock()
	w.typeInfoMu.Lock()
	w.typeInfo = nil
	w.typeInfoMu.Unlock()
	w.javaSourceMu.Lock()
	w.cachedJavaSourceIndex = nil
	w.javaSourceVersion++
	w.javaSourceMu.Unlock()
	w.xmlFilesMu.Lock()
	w.cachedXMLFiles = nil
	w.xmlFilesVersion++
	w.xmlFilesMu.Unlock()
	w.resolverFpMu.Lock()
	w.cachedResolverFp = ""
	w.cachedResolverFpPresent = false
	w.resolverFpMu.Unlock()
	w.codeIndexSnapshotMu.Lock()
	w.codeIndexSnapshot = nil
	w.codeIndexSnapshotMeta = scanner.CrossFileCacheMeta{}
	w.codeIndexSnapshotMu.Unlock()
	w.residentResourceManifestMu.Lock()
	w.residentResourceManifest = nil
	w.residentResourceManifestOrder = nil
	w.residentResourceManifestMu.Unlock()
}

// LibraryFacts returns the cached *librarymodel.Facts when its
// fingerprint matches; otherwise build is invoked, the result is
// stored, and returned. A nil receiver always builds (no caching).
//
// build runs without xfileMu held to keep parallel readers
// non-blocking; the second writer with the same fingerprint sees its
// own value discarded in favour of the winning entry. fingerprint ""
// disables caching for this call so callers can opt out without a
// type-side change.
func (w *WorkspaceState) LibraryFacts(fingerprint string, build func() *librarymodel.Facts) *librarymodel.Facts {
	if w == nil || fingerprint == "" {
		return build()
	}
	w.xfileMu.Lock()
	if w.libraryFacts.present && w.libraryFacts.fingerprint == fingerprint {
		v := w.libraryFacts.value
		w.xfileMu.Unlock()
		return v
	}
	w.xfileMu.Unlock()

	v := build()

	w.xfileMu.Lock()
	if w.libraryFacts.present && w.libraryFacts.fingerprint == fingerprint {
		// Lost the race; return the winning entry for pointer
		// stability.
		v = w.libraryFacts.value
	} else {
		w.libraryFacts = xfileSlot[*librarymodel.Facts]{fingerprint: fingerprint, value: v, present: true}
	}
	w.xfileMu.Unlock()
	return v
}

// CodeIndex is LibraryFacts for *scanner.CodeIndex. Same semantics:
// build only fires on a fingerprint mismatch; concurrent races
// converge on a single cached pointer.
func (w *WorkspaceState) CodeIndex(fingerprint string, build func() *scanner.CodeIndex) *scanner.CodeIndex {
	if w == nil || fingerprint == "" {
		return build()
	}
	w.xfileMu.Lock()
	if w.codeIndex.present && w.codeIndex.fingerprint == fingerprint {
		v := w.codeIndex.value
		w.xfileMu.Unlock()
		return v
	}
	w.xfileMu.Unlock()

	v := build()

	w.xfileMu.Lock()
	if w.codeIndex.present && w.codeIndex.fingerprint == fingerprint {
		v = w.codeIndex.value
	} else {
		w.codeIndex = xfileSlot[*scanner.CodeIndex]{fingerprint: fingerprint, value: v, present: true}
	}
	w.xfileMu.Unlock()
	return v
}

// Dependents is LibraryFacts for *scanner.DependentsIndex. Same
// semantics: build only fires on a fingerprint mismatch; concurrent
// races converge on a single cached pointer. The fingerprint should be
// the same one driving CodeIndex so the two slots stay aligned.
func (w *WorkspaceState) Dependents(fingerprint string, build func() *scanner.DependentsIndex) *scanner.DependentsIndex {
	if w == nil || fingerprint == "" {
		return build()
	}
	w.xfileMu.Lock()
	if w.dependents.present && w.dependents.fingerprint == fingerprint {
		v := w.dependents.value
		w.xfileMu.Unlock()
		return v
	}
	w.xfileMu.Unlock()

	v := build()

	w.xfileMu.Lock()
	if w.dependents.present && w.dependents.fingerprint == fingerprint {
		v = w.dependents.value
	} else {
		w.dependents = xfileSlot[*scanner.DependentsIndex]{fingerprint: fingerprint, value: v, present: true}
	}
	w.xfileMu.Unlock()
	return v
}

// InvalidateDependents drops the cached DependentsIndex so the next
// Dependents call rebuilds from current sources. Called by the file
// watcher whenever a Kotlin file changes — the dependents map is
// affected by edits to import_header nodes.
func (w *WorkspaceState) InvalidateDependents() {
	if w == nil {
		return
	}
	w.xfileMu.Lock()
	w.dependents = xfileSlot[*scanner.DependentsIndex]{}
	w.xfileMu.Unlock()
}

// CrossFileStats reports whether the cross-file slots are populated.
// Used by tests and verbose diagnostics.
type CrossFileStats struct {
	HasLibraryFacts bool
	HasCodeIndex    bool
	HasDependents   bool
	HasResolver     bool
}

// CrossFileStats returns a snapshot of the cross-file slots.
func (w *WorkspaceState) CrossFileStats() CrossFileStats {
	if w == nil {
		return CrossFileStats{}
	}
	w.xfileMu.Lock()
	defer w.xfileMu.Unlock()
	return CrossFileStats{
		HasLibraryFacts: w.libraryFacts.present,
		HasCodeIndex:    w.codeIndex.present,
		HasDependents:   w.dependents.present,
		HasResolver:     w.resolver.present,
	}
}

// InvalidateLibraryFacts drops the cached *librarymodel.Facts. Called
// when a Gradle build script or version catalog changes — the next
// LibraryFacts call rebuilds. Also drops the AndroidProject cache
// since its GradlePaths set could have changed.
func (w *WorkspaceState) InvalidateLibraryFacts() {
	if w == nil {
		return
	}
	w.xfileMu.Lock()
	w.libraryFacts = xfileSlot[*librarymodel.Facts]{}
	w.dropAndroidProjectLocked()
	w.xfileMu.Unlock()
	w.gradleMu.Lock()
	w.gradleFindings = nil
	w.gradleMu.Unlock()
}

// InvalidateAndroidProjectFor drops the cached Android project detection when
// path, a file that was created, removed or renamed, changes what detection
// finds (android.Project.ShapeChangedBy): a manifest arriving or leaving, or
// the first file of a new src/main/res directory, whatever its type. Only a
// build-script edit dropped the slot before (#1903). Edits, atomic saves of
// files the project already accounts for, and files in directories detection
// skips (hidden ones, build outputs) keep it. When no detection is cached,
// one may be running, so it is told not to store its result.
func (w *WorkspaceState) InvalidateAndroidProjectFor(path string) {
	if w == nil || !android.AffectsDetection(path) || w.detectionSkips(path) {
		return
	}
	exists := exactPathExists(path)
	w.xfileMu.Lock()
	if !w.androidProject.present || w.androidProject.value.ShapeChangedBy(path, exists) {
		w.dropAndroidProjectLocked()
	}
	w.xfileMu.Unlock()
}

// InvalidateAndroidProjectUnder drops the cached Android project detection
// when a manifest, res directory or build script it lists lies under dir,
// which left the tree, or when no detection is cached (one may be running).
func (w *WorkspaceState) InvalidateAndroidProjectUnder(dir string) {
	if w == nil {
		return
	}
	w.xfileMu.Lock()
	if !w.androidProject.present || w.androidProject.value.HasPathsUnder(dir) {
		w.dropAndroidProjectLocked()
	}
	w.xfileMu.Unlock()
}

// dropAndroidProjectLocked clears the Android project slot and bumps its
// generation. The caller holds xfileMu.
func (w *WorkspaceState) dropAndroidProjectLocked() {
	w.androidProject = xfileSlot[*android.Project]{}
	w.androidProjectGen++
}

// detectionSkips reports whether a directory between the repo root and path
// is one android.DetectProject does not descend into, so a manifest there is
// never listed and its arrival changes nothing.
func (w *WorkspaceState) detectionSkips(path string) bool {
	if w.repoRoot == "" {
		return false
	}
	rel, err := filepath.Rel(w.repoRoot, filepath.Dir(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if android.DetectionSkipsDir(name) {
			return true
		}
	}
	return false
}

// exactPathExists reports whether path names an existing file. For a
// manifest it also requires the directory entry to match the base name's
// case, so a case-only rename on a case-insensitive filesystem
// (AndroidManifest.xml to androidmanifest.xml) reads as the manifest leaving.
func exactPathExists(path string) bool {
	if _, err := os.Stat(path); err != nil {
		return false
	}
	base := filepath.Base(path)
	if base != "AndroidManifest.xml" {
		return true
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return true
	}
	for _, e := range entries {
		if e.Name() == base {
			return true
		}
	}
	return false
}

// HasAndroidProject reports whether the Android project detection is cached.
// Used by tests.
func (w *WorkspaceState) HasAndroidProject() bool {
	if w == nil {
		return false
	}
	w.xfileMu.Lock()
	defer w.xfileMu.Unlock()
	return w.androidProject.present
}

// GradleFindings memoizes per-file gradle rule findings across
// analyzes, keyed by (content hash + rule hash). On a monorepo with many gradle files
// the per-file Read+Parse+Dispatch cost is several ms
// each, adding up per warm analyze — even though gradle files
// rarely change. Memoizing the findings drops this to near zero on warm
// reruns.
//
// The watcher's InvalidateLibraryFacts hook (fired on build.gradle /
// version-catalog edits) clears the whole map, so any gradle dependency
// change forces re-run of every gradle rule. nil receiver disables
// caching. A build result marked non-cacheable is returned without being
// memoized, allowing recovered rule panics to retry on the next analyze.
func (w *WorkspaceState) GradleFindings(key string, build func() (scanner.FindingColumns, bool)) (scanner.FindingColumns, bool) {
	if w == nil || key == "" {
		return build()
	}
	w.gradleMu.Lock()
	if w.gradleFindings != nil {
		if cached, ok := w.gradleFindings[key]; ok {
			w.gradleMu.Unlock()
			return cached, true
		}
	}
	w.gradleMu.Unlock()

	v, cacheable := build()
	if !cacheable {
		return v, false
	}

	w.gradleMu.Lock()
	if w.gradleFindings == nil {
		w.gradleFindings = make(map[string]scanner.FindingColumns)
	}
	w.gradleFindings[key] = v
	w.gradleMu.Unlock()
	return v, true
}

// BumpSourceMTimeVersion increments the watcher-driven version
// counter that bundle-stats-clean memos compare against. The file
// watcher calls this on every source-path event (Kotlin / Java /
// Gradle / version-catalog) so the next analyze knows whether its
// "stats matched" memo is still valid. Safe for concurrent use.
func (w *WorkspaceState) BumpSourceMTimeVersion() {
	if w == nil {
		return
	}
	w.sourceMTimeVersion.Add(1)
}

// SourceMTimeVersion returns the current value of the version
// counter. Callers snapshot this before computing fileStatsMatch and
// hand it back to MarkBundleStatsClean — that way a watcher event
// fired DURING the stat sweep correctly invalidates the memo.
func (w *WorkspaceState) SourceMTimeVersion() uint64 {
	if w == nil {
		return 0
	}
	return w.sourceMTimeVersion.Load()
}

// BundleStatsClean reports whether fileStatsMatch last succeeded for
// bundleKey at the current sourceMTimeVersion — i.e. nothing has
// fired the watcher since the last successful sweep, so the 18k
// os.Stat calls would necessarily produce the same answer. Returns
// false on any miss (key never seen, or a watcher event has fired);
// the caller falls through to the real stat sweep.
func (w *WorkspaceState) BundleStatsClean(bundleKey string) bool {
	if w == nil || bundleKey == "" {
		return false
	}
	currentVersion := w.sourceMTimeVersion.Load()
	w.statsCleanMu.Lock()
	stored, ok := w.bundleStatsClean[bundleKey]
	w.statsCleanMu.Unlock()
	return ok && stored == currentVersion
}

// MarkBundleStatsClean records that fileStatsMatch succeeded for
// bundleKey at version. Pair with SourceMTimeVersion() at the start
// of the sweep: a concurrent watcher event between the snapshot and
// the mark advances the counter, the stored version no longer
// matches, and the next call re-stats — closing the race window.
func (w *WorkspaceState) MarkBundleStatsClean(bundleKey string, version uint64) {
	if w == nil || bundleKey == "" {
		return
	}
	w.statsCleanMu.Lock()
	if w.bundleStatsClean == nil {
		w.bundleStatsClean = make(map[string]uint64)
	}
	w.bundleStatsClean[bundleKey] = version
	w.statsCleanMu.Unlock()
}

// BundleOutput returns the cached formatted-bytes envelope for the
// given bundle key, or nil on miss. Callers (the bundle-hit
// fast path in tryLoadFindingsBundleBeforeParse) use the cached
// bytes verbatim and only re-emit the dynamic envelope fields
// (durationMs, perf stats) around them.
func (w *WorkspaceState) BundleOutput(bundleKey string) *CachedBundleOutput {
	if w == nil || bundleKey == "" {
		return nil
	}
	w.bundleOutputMu.Lock()
	defer w.bundleOutputMu.Unlock()
	return w.bundleOutput[bundleKey]
}

// StoreBundleOutput records the freshly-formatted findings bytes +
// summary so the next bundle-hit for the same key can skip the
// ~24 ms format pass entirely. The cache is content-keyed by
// fingerprint; a rules-config change rotates the key, so a stale
// entry can never serve a different rule set's findings.
func (w *WorkspaceState) StoreBundleOutput(bundleKey string, output *CachedBundleOutput) {
	if w == nil || bundleKey == "" || output == nil {
		return
	}
	w.bundleOutputMu.Lock()
	if w.bundleOutput == nil {
		w.bundleOutput = make(map[string]*CachedBundleOutput)
	}
	w.bundleOutput[bundleKey] = output
	w.bundleOutputMu.Unlock()
}

// residentBundleCapacity caps the in-memory bundle mirror. 4 entries
// is enough to cover the typical warm cycle (cold + warm-no-change +
// warm+ABI + revert) without holding multiple GB of decoded
// FindingColumns on kotlin-corpus-scale repos.
const residentBundleCapacity = 4

// ResidentBundle looks up the decoded FindingColumns mirrored by a
// successful disk Load or Save. Returns nil on miss. Callers in
// previewPostParseBundleHit consult it before
// FindingsBundleStore.Load to skip the ~90 ms zstd+gob decode when
// the same bundle was already loaded by an earlier analyze in this
// daemon session.
//
// Bundle keys are content-addressed (FindingsBundleKey of a
// RunFingerprint) so there's no stale-value risk: any input change
// rotates the key, leaving the prior entry unreachable rather than
// returning wrong findings.
func (w *WorkspaceState) ResidentBundle(bundleKey string) *scanner.FindingColumns {
	if w == nil || bundleKey == "" {
		return nil
	}
	w.residentBundleMu.Lock()
	defer w.residentBundleMu.Unlock()
	return w.residentBundle[bundleKey]
}

// StoreResidentBundle mirrors a freshly loaded or freshly saved
// bundle into the in-memory cache. Inserts at the head of the FIFO
// order and evicts from the tail when capacity is exceeded — simple
// and adequate for the observed access pattern where the latest 2-3
// entries cover the warm-no-change / warm+ABI / revert loop.
func (w *WorkspaceState) StoreResidentBundle(bundleKey string, cols *scanner.FindingColumns) {
	if w == nil || bundleKey == "" || cols == nil {
		return
	}
	w.residentBundleMu.Lock()
	defer w.residentBundleMu.Unlock()
	if w.residentBundle == nil {
		w.residentBundle = make(map[string]*scanner.FindingColumns, residentBundleCapacity)
	}
	if _, exists := w.residentBundle[bundleKey]; exists {
		// Refresh the slot but keep its position in the FIFO — the
		// caller is re-storing the same key (e.g. the delta path
		// refreshing a bundle we already mirrored).
		w.residentBundle[bundleKey] = cols
		return
	}
	w.residentBundle[bundleKey] = cols
	w.residentBundleOrder = append(w.residentBundleOrder, bundleKey)
	for len(w.residentBundleOrder) > residentBundleCapacity {
		evict := w.residentBundleOrder[0]
		w.residentBundleOrder = w.residentBundleOrder[1:]
		delete(w.residentBundle, evict)
	}
}

// residentResourceManifestCapacity caps the in-memory resource-source
// manifest mirror. A handful of entries covers the typical warm cycle
// across a small number of Android source sets; each entry is a path→hash
// map that is cheap relative to a decoded FindingColumns bundle.
const residentResourceManifestCapacity = 4

// ResidentResourceSourceManifest returns the daemon-resident mirror of the
// resource-source bundle manifest for key, or ok=false on miss. Consulted
// by the Android delta path before the on-disk JSON read.
// Satisfies DaemonCaches.ResidentResourceSourceManifest.
//
// The return type is package-private by design — callers in other packages
// only assign this method value to the DaemonCaches hook, never name the type.
//
//nolint:revive // unexported-return: the manifest type is intentionally internal; this accessor is exported solely to wire the daemon hook.
func (w *WorkspaceState) ResidentResourceSourceManifest(key string) (resourceSourceBundleManifest, bool) {
	if w == nil || key == "" {
		return resourceSourceBundleManifest{}, false
	}
	w.residentResourceManifestMu.Lock()
	defer w.residentResourceManifestMu.Unlock()
	m, ok := w.residentResourceManifest[key]
	return m, ok
}

// StoreResidentResourceSourceManifest mirrors a freshly loaded or saved
// manifest into the in-memory cache, evicting the oldest entry past
// capacity. Re-storing an existing key refreshes the value in place.
// Satisfies DaemonCaches.StoreResidentResourceSourceManifest.
func (w *WorkspaceState) StoreResidentResourceSourceManifest(key string, manifest resourceSourceBundleManifest) {
	if w == nil || key == "" {
		return
	}
	w.residentResourceManifestMu.Lock()
	defer w.residentResourceManifestMu.Unlock()
	if w.residentResourceManifest == nil {
		w.residentResourceManifest = make(map[string]resourceSourceBundleManifest, residentResourceManifestCapacity)
	}
	if _, exists := w.residentResourceManifest[key]; exists {
		w.residentResourceManifest[key] = manifest
		return
	}
	w.residentResourceManifest[key] = manifest
	w.residentResourceManifestOrder = append(w.residentResourceManifestOrder, key)
	for len(w.residentResourceManifestOrder) > residentResourceManifestCapacity {
		evict := w.residentResourceManifestOrder[0]
		w.residentResourceManifestOrder = w.residentResourceManifestOrder[1:]
		delete(w.residentResourceManifest, evict)
	}
}

// AndroidProject memoizes the detected Android project across calls.
// fingerprint must capture every input that affects detection (today
// just the project root, since DetectProject is path-only and the
// watcher invalidates this slot whenever a build.gradle / version
// catalog changes, or a manifest or res file arrives or leaves). nil
// receiver always builds (no caching).
func (w *WorkspaceState) AndroidProject(fingerprint string, build func() *android.Project) *android.Project {
	if w == nil || fingerprint == "" {
		return build()
	}
	w.xfileMu.Lock()
	if w.androidProject.present && w.androidProject.fingerprint == fingerprint {
		v := w.androidProject.value
		w.xfileMu.Unlock()
		return v
	}
	gen := w.androidProjectGen
	w.xfileMu.Unlock()

	v := build()

	w.xfileMu.Lock()
	switch {
	case w.androidProject.present && w.androidProject.fingerprint == fingerprint:
		v = w.androidProject.value
	case w.androidProjectGen == gen:
		// An invalidation that landed during build() may describe a file the
		// walk had already passed, so only a detection no invalidation
		// overlapped is stored. This call still returns what it built.
		w.androidProject = xfileSlot[*android.Project]{fingerprint: fingerprint, value: v, present: true}
	}
	w.xfileMu.Unlock()
	return v
}

// InvalidateCodeIndex drops the cached *scanner.CodeIndex. Called
// when any source file changes — the cross-file index aggregates
// across all sources, so any edit invalidates it. The next CodeIndex
// call rebuilds.
func (w *WorkspaceState) InvalidateCodeIndex() {
	if w == nil {
		return
	}
	w.xfileMu.Lock()
	w.codeIndex = xfileSlot[*scanner.CodeIndex]{}
	w.xfileMu.Unlock()
}

// Resolver memoizes a typeinfer.TypeResolver across calls. Same
// semantics as CodeIndex: build only fires on a fingerprint mismatch;
// concurrent races converge on a single cached pointer. The
// fingerprint must capture every input that affects resolver state
// (Kotlin file paths + content hashes today). A nil receiver always
// builds (no caching).
func (w *WorkspaceState) Resolver(fingerprint string, build func() typeinfer.TypeResolver) typeinfer.TypeResolver {
	if w == nil || fingerprint == "" {
		return build()
	}
	w.xfileMu.Lock()
	if w.resolver.present && w.resolver.fingerprint == fingerprint {
		v := w.resolver.value
		w.xfileMu.Unlock()
		return v
	}
	w.xfileMu.Unlock()

	v := build()

	w.xfileMu.Lock()
	if w.resolver.present && w.resolver.fingerprint == fingerprint {
		v = w.resolver.value
	} else {
		w.resolver = xfileSlot[typeinfer.TypeResolver]{fingerprint: fingerprint, value: v, present: true}
	}
	w.xfileMu.Unlock()
	return v
}

// LoadCodeIndexSnapshot returns the daemon's last-successfully-built
// CodeIndex plus the meta it was built from. The third return value
// is false when no snapshot has been stored yet. Unlike the
// fingerprint-keyed CodeIndex slot, this snapshot survives watcher
// invalidations — scanner.BuildIndexCachedWithPrior uses it to skip
// the disk decode of the prior payload during the overlay rebuild.
//
// Callers must NOT mutate the returned index outside the
// scanner.BuildIndexIncremental code path that is documented to
// adopt the prior in place. The daemon's per-project analyze mutex
// keeps that mutation exclusive to one in-flight build.
func (w *WorkspaceState) LoadCodeIndexSnapshot() (*scanner.CodeIndex, scanner.CrossFileCacheMeta, bool) {
	if w == nil {
		return nil, scanner.CrossFileCacheMeta{}, false
	}
	w.codeIndexSnapshotMu.Lock()
	defer w.codeIndexSnapshotMu.Unlock()
	if w.codeIndexSnapshot == nil {
		return nil, scanner.CrossFileCacheMeta{}, false
	}
	return w.codeIndexSnapshot, w.codeIndexSnapshotMeta, true
}

// StoreCodeIndexSnapshot records the just-built CodeIndex and its
// meta as the new resident snapshot. The daemon's runCodeIndexBuild
// calls this on every successful BuildIndexCachedWithPrior return so
// the next analyze can skip the disk decode of the prior payload.
//
// nil idx clears the snapshot — useful for InvalidateAll-style
// resets when the workspace state itself becomes stale.
func (w *WorkspaceState) StoreCodeIndexSnapshot(idx *scanner.CodeIndex, meta scanner.CrossFileCacheMeta) {
	if w == nil {
		return
	}
	w.codeIndexSnapshotMu.Lock()
	w.codeIndexSnapshot = idx
	w.codeIndexSnapshotMeta = meta
	w.codeIndexSnapshotMu.Unlock()
}

// ResolverFingerprint returns the resolver fingerprint string,
// reusing the last successful compute when no source-path watcher
// event has fired since (i.e. sourceMTimeVersion is unchanged). On
// a miss it snapshots the current version, invokes build (without
// holding the mutex), and stores the result if the version is still
// the snapshot — a concurrent watcher event between snapshot and
// store invalidates the would-be entry so the next call recomputes.
//
// build must produce a fingerprint string deterministic in its
// inputs; the cache only short-circuits when nothing watched has
// changed, so build's inputs are guaranteed identical on a hit. A
// nil receiver always builds (no caching).
func (w *WorkspaceState) ResolverFingerprint(build func() string) string {
	if w == nil {
		return build()
	}
	currentVersion := w.sourceMTimeVersion.Load()
	w.resolverFpMu.Lock()
	if w.cachedResolverFpPresent && w.cachedResolverFpVersion == currentVersion {
		v := w.cachedResolverFp
		w.resolverFpMu.Unlock()
		return v
	}
	w.resolverFpMu.Unlock()

	fp := build()

	w.resolverFpMu.Lock()
	if w.sourceMTimeVersion.Load() == currentVersion {
		w.cachedResolverFp = fp
		w.cachedResolverFpVersion = currentVersion
		w.cachedResolverFpPresent = true
	}
	w.resolverFpMu.Unlock()
	return fp
}

// InvalidateResolver drops the cached resolver. Called when any
// Kotlin source file changes — typeinfer's ImportTable / class /
// extension state aggregates across files, so any edit invalidates
// the whole slot. Belt-and-suspenders alongside the fingerprint
// check.
func (w *WorkspaceState) InvalidateResolver() {
	if w == nil {
		return
	}
	w.xfileMu.Lock()
	w.resolver = xfileSlot[typeinfer.TypeResolver]{}
	w.xfileMu.Unlock()
}

// WorkspaceStats is a point-in-time snapshot of cache utilisation,
// useful for testing and verbose logging.
type WorkspaceStats struct {
	ParsedEntries   int
	ParsedBytes     int64
	MaxParsedBytes  int64
	ParsedEvictions int64
	Hits            int64
	Misses          int64
}

// Stats returns a snapshot of the current cache state.
func (w *WorkspaceState) Stats() WorkspaceStats {
	if w == nil {
		return WorkspaceStats{}
	}
	w.mu.RLock()
	n := len(w.parsed)
	bytes := w.parsedBytes
	w.mu.RUnlock()
	return WorkspaceStats{
		ParsedEntries:   n,
		ParsedBytes:     bytes,
		MaxParsedBytes:  w.maxParsedBytes.Load(),
		ParsedEvictions: w.parsedEvictions.Load(),
		Hits:            w.hits.Load(),
		Misses:          w.misses.Load(),
	}
}

// normalizeKey collapses different spellings of the same path so two
// callers that disagree on absolute-vs-relative form share one entry.
// Empty paths pass through (in-memory buffers without a real file).
func normalizeKey(path string) string {
	if path == "" {
		return path
	}
	return filepath.Clean(path)
}
