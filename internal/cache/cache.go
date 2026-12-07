package cache

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/experiment"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/projectroot"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

const CacheFileName = "incremental.cache"

// racyModTime is the ModTime recorded for a file modified within
// hashutil.RacyWindow of being cached. No file has it, so the mtime fast path
// in NeedsReanalysis misses and the content hash decides, the way git smudges
// a racily clean index entry.
const racyModTime = math.MinInt64

// cachePayloadVersion is mixed into ComputeConfigHash so that a change to
// the on-disk payload schema (FileEntry / FindingColumns JSON shape, the
// columnar binary format, etc.) automatically invalidates older entries
// instead of silently failing to deserialize at read time.
//
// Bump only for incompatible on-disk payload changes. Logic-only changes are
// covered by the build token in ComputeCacheKeyHash; oracle backend changes
// are covered by the jar token in the oracle cache.
//
// v2: paired with oracle.CacheVersion 3 — krit-fir now emits smart-cast
// nullability (OracleSmartCastChecker), so previously-cached findings (and
// the declared-type facts they were computed from) are stale.
// v3: structural false-positive fixes to EmptyFunctionBlock,
// ImplicitPendingIntent, ComposePainterResourceInLoop, and InjectDispatcher
// change those rules' findings for unchanged source.
// v4: structural false-positive fixes to InstanceOfCheckForException
// (caught-variable / cause-unwrap narrowing) and SwallowedException
// (exception passed/wrapped/cause-inspected, recovery bodies, empty-body
// deferral) change those rules' findings for unchanged source.
// v5: oracle-confirmation tightening — ServiceCast, ShowToast, LongLogTag,
// CommitPrefEdits, CommitTransaction, CheckResult, CollectInOnCreateWithoutLifecycle, and
// ComposeRememberWithoutKey no longer treat an
// available-but-unresolved oracle call target as confirmation, and
// ImplicitDefaultLocale now consults oracle call targets — these change
// those rules' findings for unchanged source.
// v6: null-safety rules (UnnecessaryNotNullCheck/Operator/SafeCall,
// UselessElvisOnNonNull, CastNullableToNonNullableType,
// UselessCallOnNotNull) now require a genuinely resolved type before
// claiming redundancy or non-null, changing their findings for unchanged
// source.
// v7: DependenciesInRootProject now distinguishes nested and included builds
// from the outermost root, changing its findings for unchanged source.
// v8: Test source-set convention detection changes findings for
// unchanged source across rules that skip test files.
// VarCouldBeVal default config now skips lateinit var declarations, changing
// findings for unchanged source.
// v9: Source type scopes now honor declaration and smart-cast positions plus
// accessor boundaries, changing null-safety findings for unchanged source.
// v10: UnnecessarySafeCall now honors generic and nullable function parameters,
// changing its findings for unchanged source.
// v11: Per-file cache entries now store findings after parse-error-region
// filtering, invalidating stale entries that could replay unsafe findings.
// v12: Setter and initializer-block smart casts are now scoped to their own
// body instead of leaking class-wide, changing null-safety findings for
// unchanged source.
// v13: UselessElvisOnNonNull now projects the compiler's USELESS_ELVIS verdict
// (anchored to the tightest same-typed node, and for non-local operands),
// changing its findings for unchanged source.
// v14: UnsafeCast anchors the compiler's CAST_NEVER_SUCCEEDS verdict to the
// tightest enclosing cast, so a nested cast no longer double-flags the outer
// one — changing its findings for unchanged source.
// v15: Deprecation's same-file path matches @Deprecated by exact annotation
// name, so declarations annotated with e.g. @OptIn(DeprecatedFor…::class) are
// no longer reported deprecated — changing findings for unchanged source whose
// oracle facts (and so fact hash) did not change. The same bump covers two
// projection fixes: a DEPRECATION projection no longer borrows a same-named
// overload's ReplaceWith, and diagnostics without byte offsets anchor by UTF-16
// column instead of byte column.
//
// Note: the oracle fact hash is folded into the per-file store key directly
// (foldOracleBlobHash, versioned by its own "v1" suffix + FactSchemaVersion),
// so a semantic fact change invalidates oracle-on entries without a payload
// bump — and a bump here would needlessly cold-start every non-oracle user,
// whose keys are byte-identical to before.
// v16: normalized Kotlin annotations change findings for unchanged source.
// v17: version catalogs are parsed as spec-compliant TOML, so catalog-derived
// findings change for unchanged source.
// v18: Java semantic facts with unresolved types fall back to AST heuristics.
// v19: IntoSetOnNonSetReturn's message no longer names Dagger for every DI
// framework, so its findings change for unchanged source.
// v20: property declarations initialized from a bare identifier
// (`val f: T = x`) are indexed under their own name instead of the
// initializer's, changing dead-code / unused-symbol findings for unchanged
// source.
// v21: @SuppressLint and @Suppress(names = [...]) suppress findings, CRLF line
// breaks and a leading BOM no longer hide line-based findings, and
// EqualsOnSignatureLine/UnusedImport fixes change, so findings differ for
// unchanged source.
// v22: entries name files absolute, and an entry in the content-keyed store
// names its own file by a placeholder a hit fills in with the request's
// spelling, so entries written under the old relative names are dropped (#2144).
const cachePayloadVersion = "v22"

// DefaultDir returns Krit's repo-local incremental cache directory.
func DefaultDir(repoDir string) string {
	if repoDir == "" {
		repoDir = "."
	}
	return filepath.Join(fsutil.ProjectStateDir(repoDir), "cache")
}

// FileEntry holds cached analysis results for a single file.
type FileEntry struct {
	Hash string `json:"hash"`
	// ModTime is the file's mtime in Unix milliseconds when the entry was
	// recorded, or racyModTime when that mtime was too recent to vouch for
	// the content (see hashutil.StatTrusted).
	ModTime int64                  `json:"modTime"`
	Size    int64                  `json:"size"`
	Columns scanner.FindingColumns `json:"-"`
	// OracleBlobHash is the canonical oracle fact hash the findings were
	// computed against, or "" when no oracle was active. The in-memory / JSON
	// cache path checks it so a dependent whose content is unchanged but whose
	// oracle facts changed is not served as a stale hit; the store-backed path
	// folds the same hash into its key instead (foldOracleBlobHash).
	OracleBlobHash string `json:"-"`
	// GitBlob is the git object ID of the content the findings were
	// computed from, or "" outside a git checkout. The git-clean shortcut
	// serves the entry only while it equals the file's index blob.
	GitBlob string `json:"-"`
	// Decls records what the file contributed to the resolution of other
	// files when the entry was written (typeinfer.CrossFileFacts), so the
	// next run can tell which cached files a declaration change can reach
	// (#1778). Zero when the run had no resolver or the file has none.
	Decls DeclFacts `json:"-"`
}

// DeclFacts is a file's contribution to cross-file resolution
// (typeinfer.CrossFileFacts): Hash identifies the declarations other files
// can see, Names maps each name a lookup for them goes by to a hash of what
// that lookup sees.
type DeclFacts struct {
	Hash  string
	Names map[string]string
}

type fileEntryJSON struct {
	Hash           string                  `json:"hash"`
	ModTime        int64                   `json:"modTime"`
	Size           int64                   `json:"size"`
	OracleBlobHash string                  `json:"oracleBlobHash,omitempty"`
	GitBlob        string                  `json:"gitBlob,omitempty"`
	DeclHash       string                  `json:"declHash,omitempty"`
	DeclNames      map[string]string       `json:"declNames,omitempty"`
	Findings       []scanner.Finding       `json:"findings,omitempty"`
	Columns        *scanner.FindingColumns `json:"columns,omitempty"`
}

// MarshalJSON persists the cache in columnar form.
func (e FileEntry) MarshalJSON() ([]byte, error) {
	payload := fileEntryJSON{
		Hash:           e.Hash,
		ModTime:        e.ModTime,
		Size:           e.Size,
		OracleBlobHash: e.OracleBlobHash,
		GitBlob:        e.GitBlob,
		DeclHash:       e.Decls.Hash,
		DeclNames:      e.Decls.Names,
	}
	if e.Columns.Len() > 0 {
		clone := e.Columns.Clone()
		payload.Columns = &clone
	}
	return json.Marshal(payload)
}

// UnmarshalJSON accepts both the new columnar cache encoding and the legacy
// findings array so older cache files still load cleanly.
func (e *FileEntry) UnmarshalJSON(data []byte) error {
	var payload fileEntryJSON
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}

	e.Hash = payload.Hash
	e.ModTime = payload.ModTime
	e.Size = payload.Size
	e.OracleBlobHash = payload.OracleBlobHash
	e.GitBlob = payload.GitBlob
	e.Decls = DeclFacts{Hash: payload.DeclHash, Names: payload.DeclNames}
	e.Columns = scanner.FindingColumns{}
	if payload.Columns != nil {
		e.Columns = payload.Columns.Clone()
		return nil
	}
	if len(payload.Findings) > 0 {
		e.Columns = scanner.CollectFindings(payload.Findings)
	}
	return nil
}

// Cache holds the entire incremental analysis cache.
//
// Files, Version, RuleHash, and ScanPaths are guarded by filesMu: the
// daemon shares a single *Cache across concurrent analyze RPCs (see
// internal/cli/serve/serve.go), and a background periodic-flush
// goroutine may iterate the map and serialise the header while a
// pipeline run mutates them. All access to those fields must go
// through the exported methods, which take filesMu read/write as
// appropriate.
type Cache struct {
	Version   string               `json:"version"`
	RuleHash  string               `json:"ruleHash"`
	ScanPaths []string             `json:"scanPaths,omitempty"`
	Files     map[string]FileEntry `json:"files"`
	// SavedRoot is the repository the cache file was written under with
	// repository-relative paths, "" for absolute paths (relocate.go).
	SavedRoot string `json:"savedRoot,omitempty"`

	// root is the repository this cache is stored under (relocationRoot of
	// the file it was loaded from), "" to store absolute paths.
	root string

	// filesMu guards Files plus the Version, RuleHash, and ScanPaths
	// header fields. Heavy I/O (file hashing, os.Stat) is performed
	// outside the lock; only the map and header reads/writes are
	// serialised.
	filesMu sync.RWMutex

	// store, when non-nil, holds the findings instead of the in-memory
	// Files map, persisted per file; Files then only carries declaration
	// facts (FileEntry.Decls), which Save writes. Set via AttachStore after
	// loading.
	backingStore     *store.FileStore
	storeRuleSetHash [16]byte
	// storeRoot is the scan's marked project root, "" when unmarked. Store
	// keys fold each file's root-relative path, else its absolute path
	// (SetStoreRoot).
	storeRoot string
	// storeNeedsPathRecord limits store hits to paths whose Files entry
	// records the same content (RequireStorePathRecord).
	storeNeedsPathRecord bool

	// mutated flags any UpdateEntryColumns since the last MarkFlushed, as
	// MutatedSinceFlush reports. Nothing in production reads it yet: every
	// run saves the cache (#1994), so there is no idle flush to skip.
	mutated atomic.Bool

	// gitHexLen is the object ID length of the git repository the last
	// CheckFiles call read (40 or 64), or 0 when it found none. Entries are
	// stamped with a GitBlob only inside a git checkout.
	gitHexLen atomic.Int32
}

// Result holds the outcome of checking files against the cache.
type Result struct {
	CachedColumns scanner.FindingColumns
	CachedPaths   map[string]bool // paths that were cache hits
	CachedHashes  map[string]string
	TotalCached   int
	TotalFiles    int
	// GitDirtyPathsKnown and GitDirtyPathCount record whether CheckFiles read
	// the git checkout's dirty paths and how many there were. Nothing in
	// production branches on them since every run saves the cache (#1994);
	// the git-shortcut tests read them to prove the git state was consulted.
	GitDirtyPathsKnown bool
	GitDirtyPathCount  int
}

// Stats records cache hit/miss statistics for reporting.
type Stats struct {
	HitRate   float64 `json:"hitRate"`
	Cached    int     `json:"cached"`
	Total     int     `json:"total"`
	LoadDurMs int64   `json:"loadDurationMs,omitempty"`
	SaveDurMs int64   `json:"saveDurationMs,omitempty"`
}

// FilePath returns the full path to the cache file for the given directory
// and scan paths. When cacheDir is non-empty and scanPaths are provided, the
// filename is derived from a hash of the scan paths to avoid collisions.
func FilePath(cacheDir string, scanPaths []string) string {
	return filePathKeyed(cacheDir, scanPaths, "")
}

// filePathKeyed is FilePath with rootKey (see MarkedRootKey) folded into the
// file name when non-empty.
func filePathKeyed(cacheDir string, scanPaths []string, rootKey string) string {
	if cacheDir == "" {
		return ""
	}
	if len(scanPaths) == 0 {
		return filepath.Join(cacheDir, CacheFileName)
	}
	// Use sorted absolute paths for deterministic hashing, relative to the
	// repository when cacheDir is its default cache directory, so the same
	// checkout at another absolute path finds the same file (relocate.go).
	repo := repoOfCacheDir(cacheDir)
	sorted := make([]string, len(scanPaths))
	for i, p := range scanPaths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		sorted[i] = relocatePath(repo, abs)
	}
	sort.Strings(sorted)
	key := strings.Join(sorted, "\x00")
	if rootKey != "" {
		key += "\x00root=" + rootKey
	}
	hash := hashutil.HashHex([]byte(key))[:12]
	return filepath.Join(cacheDir, "krit-"+hash+".cache")
}

// MarkedRootKey returns the marked project root of scanPaths, spelled for a
// cache stored in dir, or "" when the root is unmarked or dir lies under the
// root's own state directory. Rule excludes match root-relative paths, so a
// cache whose location does not follow the root must key on the root, or a
// root that moves between nested markers replays stale verdicts (#1855). A
// cache in some repository's default cache directory spells the root relative
// to that repository so it still relocates (#1814); any other is absolute.
// The root comes from the first scan path only, as in projectroot.Find.
func MarkedRootKey(dir string, scanPaths []string) string {
	root, marked := projectroot.FindMarked(scanPaths)
	if !marked || dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if rel, err := filepath.Rel(fsutil.ProjectStateDir(root), dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return relocatePath(repoOfCacheDir(dir), root)
}

// ResolveCacheDir returns the cache directory and file path to use. If cacheDir
// is set via --cache-dir, it is used with a hashed filename that also keys on
// the marked project root (MarkedRootKey). Otherwise Krit writes under the
// repo-local .krit/cache directory, whose location already follows the root.
func ResolveCacheDir(cacheDir string, scanPaths []string) (dir string, filePath string) {
	if cacheDir != "" {
		return cacheDir, filePathKeyed(cacheDir, scanPaths, MarkedRootKey(cacheDir, scanPaths))
	}
	dir = DefaultDir(projectroot.Find(scanPaths))
	filePath = FilePath(dir, scanPaths)
	removeLegacyCacheFile(dir, scanPaths, filePath)
	return dir, filePath
}

// legacyFilePath is the name FilePath gave a default-directory cache before
// it hashed repository-relative scan paths: a hash of the absolute ones.
func legacyFilePath(cacheDir string, scanPaths []string) string {
	if cacheDir == "" || len(scanPaths) == 0 {
		return ""
	}
	sorted := make([]string, len(scanPaths))
	for i, p := range scanPaths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		sorted[i] = abs
	}
	sort.Strings(sorted)
	return filepath.Join(cacheDir, "krit-"+hashutil.HashHex([]byte(strings.Join(sorted, "\x00")))[:12]+".cache")
}

// removeLegacyCacheFile deletes the cache file an older build wrote under
// the absolute-path name. No build reads it any more, so it would only take
// space in .krit/cache forever.
func removeLegacyCacheFile(cacheDir string, scanPaths []string, current string) {
	if legacy := legacyFilePath(cacheDir, scanPaths); legacy != "" && legacy != current {
		_ = os.Remove(legacy)
	}
}

// Load reads the cache file from the given path.
// Returns an empty cache if the file does not exist or is invalid, or if it
// was moved from or to a root a rule path heuristic could match.
func Load(cacheFilePath string) *Cache {
	empty := func() *Cache {
		return &Cache{Files: make(map[string]FileEntry), root: relocationRoot(cacheFilePath)}
	}
	data, err := os.ReadFile(cacheFilePath)
	if err != nil {
		return empty()
	}
	var c *Cache
	if hasBinaryMagic(data) {
		decoded, ok := decodeBinary(data)
		if !ok {
			return empty()
		}
		c = decoded
	} else {
		c = &Cache{}
		if err := json.Unmarshal(data, c); err != nil {
			return empty()
		}
	}
	if c.Files == nil {
		c.Files = make(map[string]FileEntry)
	}
	if !relocateLoaded(c, cacheFilePath) {
		return empty()
	}
	return c
}

// LoadFromDir reads the cache file from the given directory (legacy API).
// Deprecated: Use Load with a full file path from ResolveCacheDir.
func LoadFromDir(dir string) *Cache {
	return Load(filepath.Join(dir, CacheFileName))
}

// Save writes the cache file atomically to the given path.
// It writes to a temporary file first, then renames for crash safety
// and safe concurrent access.  When a store is attached, findings are
// persisted individually on each UpdateEntry call and Save writes only the
// declaration facts, or nothing when there are none.
//
// Save holds Cache.filesMu read-locked across encodeBinary so concurrent
// writers cannot tear the map mid-iteration. The compressed byte buffer
// is written to disk after the lock is released.
func (c *Cache) Save(cacheFilePath string) error {
	// Stored relative to the repository it is saved under (relocate.go).
	c.filesMu.Lock()
	c.root = relocationRoot(cacheFilePath)
	c.filesMu.Unlock()
	data, shouldWrite, err := c.EncodeSnapshot()
	if err != nil {
		return err
	}
	if !shouldWrite {
		return nil
	}
	return WriteSnapshot(cacheFilePath, data)
}

// EncodeSnapshot serializes the cache to a compressed byte buffer under
// Cache.filesMu read-locked, producing an immutable snapshot that is
// safe to write to disk from another goroutine even while the cache
// keeps being mutated by later analyzes. shouldWrite is false (with nil
// data/err) when the cache is backed by an external store — entries are
// persisted individually on UpdateEntry, so there is nothing to flush.
// Pair with WriteSnapshot, which performs the actual atomic disk write.
func (c *Cache) EncodeSnapshot() (data []byte, shouldWrite bool, err error) {
	c.filesMu.RLock()
	if c.backingStore != nil && !c.hasDeclEntries() {
		c.filesMu.RUnlock()
		return nil, false, nil
	}
	data, err = encodeBinary(c)
	c.filesMu.RUnlock()
	if err != nil {
		return nil, false, fmt.Errorf("encode cache: %w", err)
	}
	return data, true, nil
}

// WriteSnapshot atomically writes a buffer produced by EncodeSnapshot to
// cacheFilePath (temp file + rename for crash safety). The buffer is
// immutable, so this is safe to call from a background goroutine while
// the originating Cache continues to be mutated.
func WriteSnapshot(cacheFilePath string, data []byte) error {
	dir := filepath.Dir(cacheFilePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create cache dir: %w", err)
	}
	if err := fsutil.WriteFileAtomicNoSync(cacheFilePath, data, 0644); err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	return nil
}

// SaveToDir writes the cache file to the given directory (legacy API).
// Deprecated: Use Save with a full file path from ResolveCacheDir.
func (c *Cache) SaveToDir(dir string) error {
	return c.Save(filepath.Join(dir, CacheFileName))
}

// Clear removes the cache file at the given path.
func Clear(cacheFilePath string) error {
	err := os.Remove(cacheFilePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ClearDir removes the cache file from the given directory (legacy API).
func ClearDir(dir string) error {
	return Clear(filepath.Join(dir, CacheFileName))
}

// ClearSharedCache removes all cache files from a shared cache directory.
func ClearSharedCache(cacheDir string) error {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.Name() == CacheFileName || (strings.HasPrefix(e.Name(), "krit-") && strings.HasSuffix(e.Name(), ".cache")) {
			os.Remove(filepath.Join(cacheDir, e.Name()))
		}
	}
	return nil
}

// ComputeRuleHash computes a hash from the sorted list of active rule names.
// This ensures cache invalidation when rules change.
// Deprecated: Use ComputeCacheKeyHash for config-aware cache invalidation.
func ComputeRuleHash(ruleNames []string) string {
	sorted := make([]string, len(ruleNames))
	copy(sorted, ruleNames)
	sort.Strings(sorted)
	return hashutil.HashHex([]byte(strings.Join(sorted, ",")))[:16]
}

// ComputeConfigHash computes the stable rule-set identity from active rule
// names, resolved config, and editorconfig enablement. Snapshots compare this
// across builds, so the running build token must not be included here.
func ComputeConfigHash(ruleNames []string, cfg *config.Config, editorConfigEnabled bool) string {
	sorted := make([]string, len(ruleNames))
	copy(sorted, ruleNames)
	sort.Strings(sorted)

	h := hashutil.Hasher().New()
	h.Write([]byte(strings.Join(sorted, ",")))

	h.Write([]byte("|payload="))
	h.Write([]byte(cachePayloadVersion))

	// Include editorconfig marker so "with editorconfig" and "without" produce different hashes
	if editorConfigEnabled {
		h.Write([]byte("|editorconfig=true"))
	}

	// Include the full resolved config data so threshold changes invalidate the cache.
	if cfg != nil {
		mixConfigData(h, cfg.Data())
	}

	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ComputeCacheKeyHash adds the running build identity to the stable config
// identity. Use it for cache reuse, never for snapshot rule-set identity.
func ComputeCacheKeyHash(ruleNames []string, cfg *config.Config, editorConfigEnabled bool) string {
	return computeCacheKeyHashWithToken(ruleNames, cfg, editorConfigEnabled, buildid.Token())
}

func computeCacheKeyHashWithToken(ruleNames []string, cfg *config.Config, editorConfigEnabled bool, token string) string {
	return hashutil.HashHex([]byte(ComputeConfigHash(ruleNames, cfg, editorConfigEnabled) + "|build=" + token + experimentsKey()))[:16]
}

// experimentsKey names the process's active experiment set
// (--experiment / --experiment-off), which rules read while they run. Every
// findings cache derives its key from ComputeCacheKeyHash, so a warm run
// under another experiment set misses instead of replaying findings
// computed without it (#1972). The names are sorted, so the key is the same
// in every process.
func experimentsKey() string {
	names := experiment.Current().Names()
	if len(names) == 0 {
		return ""
	}
	return "|experiments=" + strings.Join(names, ",")
}

// mixConfigData mixes the resolved config map into h. On marshal
// failure a sentinel that includes the error string is mixed in
// instead — silently dropping the config bytes would make a marshal
// failure indistinguishable from "no config" and a stale hash would
// let the cache report fresh findings against a changed config.
func mixConfigData(h hash.Hash, data map[string]interface{}) {
	if data == nil {
		return
	}
	serialized, err := json.Marshal(data)
	if err == nil {
		_, _ = h.Write([]byte("|config="))
		_, _ = h.Write(serialized)
		return
	}
	_, _ = h.Write([]byte("|config-marshal-error="))
	_, _ = h.Write([]byte(err.Error()))
}

// NeedsReanalysis checks whether a file needs to be re-analyzed.
// Fast path: compare modtime + size. Slow path: content hash.
func NeedsReanalysis(path string, entry FileEntry) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	// Fast path: same modtime and size means same content
	if info.ModTime().UnixMilli() == entry.ModTime && info.Size() == entry.Size {
		return false
	}
	// Slow path: compute content hash
	hash := ComputeFileHash(path)
	return hash != entry.Hash
}

// ComputeFileHash computes a SHA-256 hash of the file content (truncated to 16 hex chars).
// Routed through the shared hashutil.Memo so a file hashed by other
// cache subsystems in the same run pays SHA-256 once.
func ComputeFileHash(path string) string {
	hx, err := hashutil.Default().HashFile(path, nil)
	if err != nil {
		return ""
	}
	return hx[:16]
}

// computeFileHash32 returns the full 32-byte SHA-256 of a file's content.
// Used as the FileHash component of a store.Key.
func computeFileHash32(path string) ([32]byte, error) {
	return hashutil.Default().HashFileRaw(path, nil)
}

// foldOracleBlobHash implements the store-key formula
// H(contentHash || blobHash || "v1"). An absent oracle deliberately returns
// the raw content hash so no-oracle store keys remain byte-identical.
func foldOracleBlobHash(contentHash [32]byte, blobHash string) [32]byte {
	if blobHash == "" {
		return contentHash
	}
	h := hashutil.Hasher().New()
	_, _ = h.Write(contentHash[:])
	_, _ = h.Write([]byte(blobHash))
	_, _ = h.Write([]byte("v1"))
	var folded [32]byte
	copy(folded[:], h.Sum(nil))
	return folded
}

// ParseRuleSetHash converts a 32-hex-char config hash string (from
// ComputeCacheKeyHash) into the 16-byte form used in store.Key.
func ParseRuleSetHash(hexStr string) [16]byte {
	b, _ := hex.DecodeString(hexStr)
	var out [16]byte
	copy(out[:], b)
	return out
}

// AttachStore configures c to read and write all incremental cache entries
// through s instead of the in-memory Files map.  ruleSetHash must be the
// parsed form of ComputeCacheKeyHash (use ParseRuleSetHash).
//
// Once attached, CheckFiles consults the store; UpdateEntryColumns writes
// findings to the store and declaration facts to Files, which Save writes.
// The cache file's findings are no longer read after AttachStore — the first
// warm run regenerates entries in the store.
func (c *Cache) AttachStore(s *store.FileStore, ruleSetHash [16]byte) {
	c.backingStore = s
	c.storeRuleSetHash = ruleSetHash
}

// SetStoreRoot keys every store entry on its file's path relative to root,
// the scan's marked project root ("" when unmarked keys on the absolute path).
// Rule excludes match root-relative paths, so a root that moves between
// nested markers must miss entries written under the earlier root, while a
// checkout moved whole, or workspaces at different absolute paths sharing a
// --store-dir, still hit (#1855, #1814).
func (c *Cache) SetStoreRoot(root string) {
	c.storeRoot = root
}

// RequireStorePathRecord makes a store hit need a Files entry that records the
// same content for the path, as its last analysis read it. The declaration
// facts other files resolve against are kept per path, so a hit for content
// the path did not last hold (an edit reverted, a file restored) would leave
// them stale and skip re-checking the files that depend on it (#2243). The
// pipeline turns it on when a rule reads the resolver.
func (c *Cache) RequireStorePathRecord(on bool) {
	c.storeNeedsPathRecord = on
}

// storeEntryHashPrefix marks FileEntry.Hash of a store-backed entry, which
// holds no findings: a run without the store skips such an entry, and its
// content-hash compare never matches it either.
const storeEntryHashPrefix = "store:"

// storeEntryHash records the rule set that analyzed a path, the content the
// path held and a digest of the store entry this cache file wrote for it.
func storeEntryHash(ruleSetHash [16]byte, contentHash [32]byte, data []byte) string {
	return storeRecordPrefix(ruleSetHash) + hex.EncodeToString(contentHash[:]) + ":" + storeDataDigest(data)
}

// storeRecordPrefix is the start of every record ruleSetHash writes.
func storeRecordPrefix(ruleSetHash [16]byte) string {
	return storeEntryHashPrefix + hex.EncodeToString(ruleSetHash[:]) + ":"
}

func storeDataDigest(data []byte) string {
	d := hashutil.HashBytes(data)
	return hex.EncodeToString(d[:16])
}

// storeHitAllowed reports whether data, the store entry for contentHash, may
// serve path. Another cache file sharing the store can overwrite the entry
// with findings from another file set, so an entry other than the one this
// cache file recorded misses. A record another rule set wrote misses too: its
// declaration facts are not the ones this rule set's last run compared, and
// two rule sets can write identical entries. Without a record for contentHash,
// it misses only under RequireStorePathRecord.
func (c *Cache) storeHitAllowed(path string, contentHash [32]byte, data []byte) bool {
	c.filesMu.RLock()
	prior, ok := c.Files[absPath(path)]
	c.filesMu.RUnlock()
	ruleSet := storeRecordPrefix(c.storeRuleSetHash)
	if ok && strings.HasPrefix(prior.Hash, storeEntryHashPrefix) && !strings.HasPrefix(prior.Hash, ruleSet) {
		return false
	}
	content := ruleSet + hex.EncodeToString(contentHash[:]) + ":"
	if !ok || !strings.HasPrefix(prior.Hash, content) {
		return !c.storeNeedsPathRecord
	}
	return prior.Hash == content+storeDataDigest(data)
}

// storeFileHash returns the store-key FileHash for path's content hash,
// folding in the root-relative path when a marked root is set, else the
// absolute path, so files with the same content never share an entry.
func (c *Cache) storeFileHash(contentHash [32]byte, path string) [32]byte {
	rel := absPath(path)
	if c.storeRoot != "" {
		if r, err := filepath.Rel(c.storeRoot, rel); err == nil {
			rel = r
		}
	}
	h := hashutil.Hasher().New()
	_, _ = h.Write(contentHash[:])
	_, _ = h.Write([]byte("\x00rootrel="))
	_, _ = h.Write([]byte(filepath.ToSlash(rel)))
	var folded [32]byte
	copy(folded[:], h.Sum(nil))
	return folded
}

// SetHeader updates the cache header fields (Version, RuleHash, and
// optionally ScanPaths) atomically with respect to concurrent Save and
// CheckFiles readers. If scanPaths is empty, ScanPaths is left
// unchanged; non-empty slices are defensively copied.
func (c *Cache) SetHeader(version, ruleHash string, scanPaths []string) {
	c.filesMu.Lock()
	defer c.filesMu.Unlock()
	c.Version = version
	c.RuleHash = ruleHash
	if len(scanPaths) > 0 {
		c.ScanPaths = append([]string(nil), scanPaths...)
	}
}

// headerMatches reports whether the cached header is compatible with
// the requested ruleHash and scanPaths, under filesMu.RLock. Returns
// false if the rule hash differs, or (when both sides are non-empty)
// if the scan paths diverge.
func (c *Cache) headerMatches(ruleHash string, scanPaths []string) bool {
	c.filesMu.RLock()
	defer c.filesMu.RUnlock()
	if c.RuleHash != ruleHash {
		return false
	}
	if len(scanPaths) > 0 && len(c.ScanPaths) > 0 {
		if !scanPathsMatch(c.ScanPaths, scanPaths) {
			return false
		}
	}
	return true
}

// CheckFiles checks which files can use cached results and which need reanalysis.
// Returns cached findings and a set of paths that are cache hits.
// When scanPaths is non-empty, the cache is invalidated if the scan paths differ.
func (c *Cache) CheckFiles(filePaths []string, ruleHash string, scanPaths ...string) *Result {
	return c.CheckFilesWithOracle(filePaths, ruleHash, nil, scanPaths...)
}

// CheckFilesWithOracle is CheckFiles with an optional per-path canonical
// oracle fact hash lookup for store-backed cache keys.
func (c *Cache) CheckFilesWithOracle(filePaths []string, ruleHash string, blobHash func(string) string, scanPaths ...string) *Result {
	result := &Result{
		CachedPaths:  make(map[string]bool),
		CachedHashes: make(map[string]string),
		TotalFiles:   len(filePaths),
	}
	collector := scanner.NewFindingCollector(0)

	if c.backingStore != nil {
		return c.checkFilesFromStore(filePaths, result, collector, blobHash)
	}

	if !c.headerMatches(ruleHash, scanPaths) {
		return result
	}
	git, gitOK := readGitWorktree(scanPaths)
	result.GitDirtyPathsKnown = gitOK
	result.GitDirtyPathCount = git.dirtyCount
	if gitOK && git.hexLen == 0 {
		git.hexLen = 40 // an empty index: assume SHA-1 until git shows otherwise
	}
	c.gitHexLen.Store(int32(git.hexLen))

	for _, path := range filePaths {
		abs, _ := filepath.Abs(path)
		c.filesMu.RLock()
		entry, ok := c.Files[abs]
		c.filesMu.RUnlock()
		// A store-written entry holds no findings (storeEntryHashPrefix).
		if !ok || strings.HasPrefix(entry.Hash, storeEntryHashPrefix) {
			continue
		}
		// A dependent whose content is unchanged can still have stale findings
		// when an oracle fact it was computed against changed. Miss before any
		// content-only fast path (including the git-clean shortcut below), which
		// would otherwise serve the stale entry without even a stat.
		if blobHash != nil && entry.OracleBlobHash != blobHash(path) {
			continue
		}
		if entry.GitBlob != "" && git.blobs[abs] == entry.GitBlob {
			result.CachedPaths[path] = true
			result.CachedHashes[path] = entry.Hash
			appendSpelled(collector, &entry.Columns, abs, path)
			result.TotalCached++
			continue
		}
		if !NeedsReanalysis(path, entry) {
			result.CachedPaths[path] = true
			result.CachedHashes[path] = entry.Hash
			appendSpelled(collector, &entry.Columns, abs, path)
			result.TotalCached++
		}
	}
	result.CachedColumns = *collector.Columns()

	return result
}

// CheckFilesIncremental is CheckFiles but stats only the paths in the
// dirty set; non-dirty paths skip the os.Stat/hash check and are
// reported as cache hits whenever they have a cache entry. Returns the
// same shape as CheckFiles.
//
// Callers MUST be holding a WorkspaceState whose watcher has been
// running continuously since the last invocation — otherwise the dirty
// set is incomplete and findings drift silently.
//
// The backing-store path is unaffected (entries there are content-hash
// keyed and the lookup already amortizes to O(1) per file).
func (c *Cache) CheckFilesIncremental(
	filePaths []string,
	dirty []string,
	ruleHash string,
	scanPaths ...string,
) *Result {
	return c.CheckFilesIncrementalWithOracle(filePaths, dirty, ruleHash, nil, scanPaths...)
}

// CheckFilesIncrementalWithOracle is CheckFilesIncremental with an optional
// per-path canonical oracle fact hash lookup for store-backed cache keys.
func (c *Cache) CheckFilesIncrementalWithOracle(
	filePaths []string,
	dirty []string,
	ruleHash string,
	blobHash func(string) string,
	scanPaths ...string,
) *Result {
	result := &Result{
		CachedPaths:  make(map[string]bool),
		CachedHashes: make(map[string]string),
		TotalFiles:   len(filePaths),
	}
	collector := scanner.NewFindingCollector(0)

	if c.backingStore != nil {
		return c.checkFilesFromStore(filePaths, result, collector, blobHash)
	}

	if !c.headerMatches(ruleHash, scanPaths) {
		return result
	}

	dirtySet := make(map[string]struct{}, len(dirty))
	for _, p := range dirty {
		dirtySet[absPath(p)] = struct{}{}
	}

	for _, path := range filePaths {
		abs := absPath(path)
		c.filesMu.RLock()
		entry, ok := c.Files[abs]
		c.filesMu.RUnlock()
		// A store-written entry holds no findings (storeEntryHashPrefix).
		if !ok || strings.HasPrefix(entry.Hash, storeEntryHashPrefix) {
			continue
		}
		// See CheckFilesWithOracle: an unchanged dependent with changed oracle
		// facts must miss before the not-dirty fast path serves it stale.
		if blobHash != nil && entry.OracleBlobHash != blobHash(path) {
			continue
		}
		if _, isDirty := dirtySet[abs]; !isDirty {
			result.CachedPaths[path] = true
			result.CachedHashes[path] = entry.Hash
			appendSpelled(collector, &entry.Columns, abs, path)
			result.TotalCached++
			continue
		}
		if !NeedsReanalysis(path, entry) {
			result.CachedPaths[path] = true
			result.CachedHashes[path] = entry.Hash
			appendSpelled(collector, &entry.Columns, abs, path)
			result.TotalCached++
		}
	}
	result.CachedColumns = *collector.Columns()
	return result
}

// MutatedSinceFlush reports whether UpdateEntryColumns has been called
// since the last MarkFlushed.
func (c *Cache) MutatedSinceFlush() bool {
	if c == nil {
		return false
	}
	return c.mutated.Load()
}

// MarkFlushed clears the mutation flag. Call after a successful Save.
func (c *Cache) MarkFlushed() {
	if c == nil {
		return
	}
	c.mutated.Store(false)
}

// absPath returns filepath.Abs(path) but short-circuits when path is
// already absolute. CheckFilesIncremental iterates tens of thousands
// of paths per call on warm daemons; skipping the Getwd+Clean for the
// already-canonical case is measurable.
func absPath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}

// absoluteColumnFiles returns columns with every relative file name made
// absolute against the working directory. An entry stores the findings of
// one scan, and a relative name is meaningful only from the directory that
// scan ran in: the daemon serves callers from any directory, so a later scan
// of the same file from another one would read "app/A.kt" as a different
// path (#1975). The file table is copied, so columns is not modified.
func absoluteColumnFiles(columns scanner.FindingColumns) scanner.FindingColumns {
	return mapColumnFiles(columns, func(f string) string {
		if f == "" {
			return f
		}
		return absPath(f)
	})
}

// storeSelfFile stands for the entry's own file in a content-keyed store entry.
// The store is keyed by content only, so two files with the same bytes share an
// entry; naming the file by a placeholder lets each hit fill in its own
// spelling instead of carrying the name of whichever file wrote the entry.
const storeSelfFile = "\x00self"

// appendSpelled adds an entry's columns to collector with the file at abs
// named as the request spelled it (path), so a hit carries the same file names
// a fresh analysis of this request would, whichever spelling or directory the
// run that wrote the entry used. Other files an entry names are stored
// absolute and are respelled the same way: relative to the working directory
// when the request spelled path relative.
func appendSpelled(collector *scanner.FindingCollector, columns *scanner.FindingColumns, abs, path string) {
	if spelled, changed := spellColumns(*columns, abs, path); changed {
		columns = &spelled
	}
	collector.AppendColumns(columns)
}

// spellColumns names the entry's own file (abs, or the storeSelfFile
// placeholder) as path, and any other absolute name relative to the working
// directory when path is relative. It reports whether any name changed;
// columns is not modified.
func spellColumns(columns scanner.FindingColumns, abs, path string) (scanner.FindingColumns, bool) {
	relative := !filepath.IsAbs(path)
	cwd, haveCwd := "", false
	spell := func(f string) string {
		switch {
		case f == abs || f == storeSelfFile:
			return path
		case relative && filepath.IsAbs(f):
			// The working directory is read once per call, and only for a name that may need it.
			if !haveCwd {
				cwd, _ = os.Getwd()
				haveCwd = true
			}
			if cwd == "" {
				return f
			}
			if rel, err := filepath.Rel(cwd, f); err == nil {
				return rel
			}
		}
		return f
	}
	for _, f := range columns.Files {
		if spell(f) != f {
			return mapColumnFiles(columns, spell), true
		}
	}
	return columns, false
}

// selfNamedColumns names the file at abs (which spellings may reach as path)
// by storeSelfFile and every other file absolute, the form a store entry is
// written in. columns is not modified.
func selfNamedColumns(columns scanner.FindingColumns, abs, path string) scanner.FindingColumns {
	return mapColumnFiles(columns, func(f string) string {
		if f == "" {
			return f
		}
		if f == path || absPath(f) == abs {
			return storeSelfFile
		}
		return absPath(f)
	})
}

func normalizeAbsPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// checkFilesFromStore performs cache lookup via the unified store.
// Each file is keyed by its full SHA-256 content hash + the active rule-set
// hash, so a content change or rule change automatically produces a miss.
func (c *Cache) checkFilesFromStore(filePaths []string, result *Result, collector *scanner.FindingCollector, blobHash func(string) string) *Result {
	for _, path := range filePaths {
		fh, err := computeFileHash32(path)
		if err != nil {
			continue
		}
		keyHash := c.storeFileHash(fh, path)
		if blobHash != nil {
			keyHash = foldOracleBlobHash(keyHash, blobHash(path))
		}
		key := store.Key{
			FileHash:    keyHash,
			RuleSetHash: c.storeRuleSetHash,
			Kind:        store.KindIncremental,
		}
		data, ok := c.backingStore.Get(key)
		if !ok || !c.storeHitAllowed(path, fh, data) {
			continue
		}
		var cols scanner.FindingColumns
		if err := json.Unmarshal(data, &cols); err != nil {
			continue
		}
		result.CachedPaths[path] = true
		result.CachedHashes[path] = hex.EncodeToString(fh[:])
		appendSpelled(collector, &cols, absPath(path), path)
		result.TotalCached++
	}
	result.CachedColumns = *collector.Columns()
	return result
}

// scanPathsMatch returns true if two sets of scan paths are equivalent
// (same absolute paths after sorting).
func scanPathsMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aa := make([]string, len(a))
	bb := make([]string, len(b))
	for i, p := range a {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		aa[i] = abs
	}
	for i, p := range b {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		bb[i] = abs
	}
	sort.Strings(aa)
	sort.Strings(bb)
	for i := range aa {
		if aa[i] != bb[i] {
			return false
		}
	}
	return true
}

// UpdateEntryColumns updates the cache for a single file after analysis using
// columnar findings without reconstituting []Finding.
func (c *Cache) UpdateEntryColumns(path string, columns *scanner.FindingColumns) {
	c.UpdateEntryColumnsWithOracle(path, columns, "")
}

// UpdateEntryColumnsWithOracle updates a per-file entry using blobHash in the
// store key. Empty blobHash preserves the historical content-only key. The
// file is read again to identify the content; UpdateEntryFromContent avoids
// that when the analyzed bytes are at hand.
func (c *Cache) UpdateEntryColumnsWithOracle(path string, columns *scanner.FindingColumns, blobHash string) {
	c.UpdateEntryFromContent(path, nil, columns, blobHash, DeclFacts{})
}

// UpdateEntryFromContent records columns as the findings for content, the
// bytes the analysis read from path. The entry is keyed by those bytes, not
// by whatever path holds by now, so an edit between the analysis and this
// call cannot pair the old findings with the new content. A nil content
// reads path. decls is the file's contribution to cross-file resolution
// (see FileEntry.Decls).
func (c *Cache) UpdateEntryFromContent(path string, content []byte, columns *scanner.FindingColumns, blobHash string, decls DeclFacts) {
	cols := scanner.FindingColumns{}
	if columns != nil {
		cols = columns.Clone()
	}
	c.updateEntry(path, content, cols, decls, blobHash)
}

// PriorDecls returns the declaration facts recorded for path by the run
// that wrote its entry.
func (c *Cache) PriorDecls(path string) (DeclFacts, bool) {
	if c == nil {
		return DeclFacts{}, false
	}
	abs := absPath(path)
	c.filesMu.RLock()
	defer c.filesMu.RUnlock()
	e, ok := c.Files[abs]
	return e.Decls, ok
}

// hasDeclEntries reports whether any entry records declaration facts; the
// caller holds filesMu.
func (c *Cache) hasDeclEntries() bool {
	for _, e := range c.Files {
		if e.Decls.Hash != "" {
			return true
		}
	}
	return false
}

// VanishedDecls returns the declaration facts of entries for files that are
// not in present (absolute paths): a deleted declaration can change how
// cached files resolve. The cache header ties entries to the scan paths, so
// an entry outside the current file set belongs to a deleted file.
func (c *Cache) VanishedDecls(present map[string]bool) []DeclFacts {
	if c == nil {
		return nil
	}
	c.filesMu.RLock()
	defer c.filesMu.RUnlock()
	var out []DeclFacts
	for path, e := range c.Files {
		if len(e.Decls.Names) > 0 && !present[path] {
			out = append(out, e.Decls)
		}
	}
	return out
}

func (c *Cache) updateEntry(path string, content []byte, columns scanner.FindingColumns, decls DeclFacts, blobHash ...string) {
	if content == nil {
		var err error
		if content, err = os.ReadFile(path); err != nil {
			return
		}
	}
	analyzed := hashutil.HashBytes(content)
	if c.backingStore != nil {
		abs, _ := filepath.Abs(path)
		data, err := json.Marshal(selfNamedColumns(columns, abs, path))
		if err != nil {
			return
		}
		keyHash := c.storeFileHash(analyzed, path)
		if len(blobHash) > 0 {
			keyHash = foldOracleBlobHash(keyHash, blobHash[0])
		}
		key := store.Key{
			FileHash:    keyHash,
			RuleSetHash: c.storeRuleSetHash,
			Kind:        store.KindIncremental,
		}
		_ = c.backingStore.Put(key, data)
		// The store holds findings by content; the cache file keeps the
		// declaration facts the next run's #1778 pass compares and which
		// entry this path's last analysis wrote. A run without the store
		// skips the entry, which holds no findings.
		c.filesMu.Lock()
		if c.Files == nil {
			c.Files = make(map[string]FileEntry)
		}
		c.Files[abs] = FileEntry{Hash: storeEntryHash(c.storeRuleSetHash, analyzed, data), ModTime: racyModTime, Decls: decls}
		c.filesMu.Unlock()
		c.mutated.Store(true)
		return
	}
	abs, _ := filepath.Abs(path)
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	columns = absoluteColumnFiles(columns)
	oracleBlobHash := ""
	if len(blobHash) > 0 {
		oracleBlobHash = blobHash[0]
	}
	// The stat vouches for the analyzed bytes only if it is old enough to
	// prove the file's content (see hashutil.StatTrustedNow) and that content
	// is still what was analyzed. Otherwise record an mtime no file has, so
	// the next run compares content hashes. Hashing happens outside the lock:
	// file I/O can take tens of milliseconds and would stall every reader.
	analyzedHex := hex.EncodeToString(analyzed[:])
	modTime := info.ModTime().UnixMilli()
	if !hashutil.StatTrustedNow(info) {
		modTime = racyModTime
	} else if current, err := hashutil.Default().HashFile(path, nil); err != nil || current != analyzedHex {
		modTime = racyModTime
	}
	entry := FileEntry{
		Hash:           analyzedHex[:16],
		ModTime:        modTime,
		Size:           int64(len(content)),
		Columns:        columns,
		OracleBlobHash: oracleBlobHash,
		Decls:          decls,
	}
	if hexLen := int(c.gitHexLen.Load()); hexLen != 0 {
		entry.GitBlob = gitBlobID(content, hexLen)
	}
	c.filesMu.Lock()
	if prev, ok := c.Files[abs]; ok && entry.GitBlob == "" && prev.Hash == entry.Hash {
		// Same content as the previous entry, so its blob ID still holds
		// (a daemon run that never read git state keeps the shortcut).
		entry.GitBlob = prev.GitBlob
	}
	c.Files[abs] = entry
	c.filesMu.Unlock()
	c.mutated.Store(true)
}

// Prune removes entries for files that no longer exist.
//
// Stat calls are performed outside the cache lock so concurrent readers
// and writers are not blocked on disk I/O; only the snapshot and the
// final delete pass hold the lock.
func (c *Cache) Prune() {
	c.filesMu.RLock()
	paths := make([]string, 0, len(c.Files))
	for path := range c.Files {
		paths = append(paths, path)
	}
	c.filesMu.RUnlock()

	stale := make([]string, 0)
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			stale = append(stale, path)
		}
	}
	if len(stale) == 0 {
		return
	}
	c.filesMu.Lock()
	for _, path := range stale {
		delete(c.Files, path)
	}
	c.filesMu.Unlock()
}
