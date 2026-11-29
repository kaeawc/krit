package trackedfiles

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
)

// Index provides the repository-relative paths of a root's files: tracked
// files and, for the git-backed index, untracked files that .gitignore does
// not exclude.
// Implementations return ok=false when callers should fall back to a
// filesystem walk.
type Index interface {
	Files(root string) ([]string, bool)
}

// Runner is the pluggable backend used by CachedIndex. Tests can supply a
// fake runner to assert that multiple consumers share one discovery result.
type Runner interface {
	List(root string) ([]string, bool)
}

// MetadataProvider snapshots the git metadata that determines whether a
// tracked-file listing can be reused without invoking git ls-files.
type MetadataProvider interface {
	Snapshot(root string) (Snapshot, bool)
}

// Snapshot is intentionally based on git metadata rather than worktree file
// mtimes. A modified tracked source file does not change the tracked-file set,
// while index or HEAD changes do.
type Snapshot struct {
	Root         string `json:"root"`
	GitDir       string `json:"gitDir"`
	IndexPath    string `json:"indexPath"`
	IndexSize    int64  `json:"indexSize"`
	IndexModTime int64  `json:"indexModTime"`
	Head         string `json:"head"`
}

// CachedIndex memoizes tracked file listings per root for one scan.
type CachedIndex struct {
	runner Runner
	// untracked, when set, lists files git does not track yet and does not
	// ignore. They are merged into every successful listing but never
	// persisted: the persisted listing is keyed on .git/index and HEAD,
	// which a new untracked file does not change.
	untracked func(root string) ([]string, error)

	mu    sync.Mutex
	cache map[string]cachedEntry
	// untrackedCache memoizes untracked's listing per root, shared by Files
	// and Untracked.
	untrackedCache map[string]untrackedListing
}

type untrackedListing struct {
	files []string
	err   error
}

// UntrackedIndex is an Index that also reports a root's untracked files on
// their own.
type UntrackedIndex interface {
	Index
	Untracked(root string) ([]string, bool, error)
}

type cachedEntry struct {
	files []string
	ok    bool
}

const (
	trackedFilesCacheDirName = "tracked-files-cache"
	trackedFilesCacheVersion = 2
)

var (
	trackedFilesHits      atomic.Int64
	trackedFilesMisses    atomic.Int64
	trackedFilesBytes     atomic.Int64
	trackedFilesLastWrite atomic.Int64
)

func init() {
	cacheutil.Register(trackedFilesCacheRegistered{})
}

type trackedFilesCacheRegistered struct{}

func (trackedFilesCacheRegistered) Name() string { return trackedFilesCacheDirName }
func (trackedFilesCacheRegistered) Clear(ctx cacheutil.ClearContext) error {
	return ClearCache(CacheDir(ctx.RepoDir))
}
func (trackedFilesCacheRegistered) Stats() cacheutil.CacheStats {
	return cacheutil.CacheStats{
		Bytes:         trackedFilesBytes.Load(),
		Hits:          trackedFilesHits.Load(),
		Misses:        trackedFilesMisses.Load(),
		LastWriteUnix: trackedFilesLastWrite.Load(),
	}
}

// NewGitIndex returns a per-run file index backed by git ls-files. A new
// file that has not been `git add`-ed is listed too (#1059); .gitignore'd
// files such as build outputs are not.
func NewGitIndex() *CachedIndex {
	index := NewCachedIndex(NewPersistentRunner(GitRunner{}, FileMetadataProvider{}))
	index.untracked = GitUntrackedFiles
	return index
}

// NewUncachedGitIndex is NewGitIndex without the persisted listing: every
// run asks git. --no-cache uses it, since the persisted listing is keyed on
// the stat of .git/index and HEAD, not their content, and a stale entry
// would decide which files a fresh-analysis baseline scans.
func NewUncachedGitIndex() *CachedIndex {
	index := NewCachedIndex(GitRunner{})
	index.untracked = GitUntrackedFiles
	return index
}

// NewCachedIndex returns a memoizing index around runner.
func NewCachedIndex(runner Runner) *CachedIndex {
	return &CachedIndex{
		runner:         runner,
		cache:          make(map[string]cachedEntry),
		untrackedCache: make(map[string]untrackedListing),
	}
}

// Untracked returns the files under root, relative to it, that git neither
// tracks nor ignores. git lists them at most once per root for the index's
// run, whether Files or Untracked asks first: --diff and --delta read the
// listing the file walk already made (#1958). ok is false when the index
// lists no untracked files. A failed listing is an error here, while Files
// goes on without the untracked files: --diff shows every finding then
// rather than drop those in new files (#2102 review).
func (i *CachedIndex) Untracked(root string) ([]string, bool, error) {
	if i == nil || i.untracked == nil {
		return nil, false, nil
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	listed := i.untrackedFor(root)
	if listed.err != nil {
		return nil, true, listed.err
	}
	return append([]string(nil), listed.files...), true, nil
}

// untrackedFor returns root's memoized untracked listing, listing it first
// when no caller has.
func (i *CachedIndex) untrackedFor(root string) untrackedListing {
	i.mu.Lock()
	listed, ok := i.untrackedCache[root]
	i.mu.Unlock()
	if ok {
		return listed
	}
	files, err := i.untracked(root)
	listed = untrackedListing{files: files, err: err}
	i.mu.Lock()
	i.untrackedCache[root] = listed
	i.mu.Unlock()
	return listed
}

// Files returns a defensive copy of the tracked files for root.
func (i *CachedIndex) Files(root string) ([]string, bool) {
	if i == nil || i.runner == nil {
		return nil, false
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	i.mu.Lock()
	if entry, ok := i.cache[root]; ok {
		i.mu.Unlock()
		return append([]string(nil), entry.files...), entry.ok
	}
	i.mu.Unlock()

	// Both listings are separate git processes that each walk the
	// worktree; run the untracked one alongside the tracked one instead
	// of after it. Its result is only used when the tracked listing works.
	var untracked chan []string
	if i.untracked != nil {
		untracked = make(chan []string, 1)
		go func() { untracked <- i.untrackedFor(root).files }()
	}
	files, ok := i.runner.List(root)
	files = append([]string(nil), files...)
	if untracked != nil {
		extra := <-untracked
		if ok {
			files = appendMissing(files, extra)
		}
	}
	entry := cachedEntry{files: files, ok: ok}

	i.mu.Lock()
	i.cache[root] = entry
	i.mu.Unlock()
	return append([]string(nil), entry.files...), entry.ok
}

// GitRunner lists files tracked by the git worktree rooted at root.
type GitRunner struct{}

func (GitRunner) List(root string) ([]string, bool) {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return nil, false
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, false
	}
	out, err := exec.CommandContext(context.Background(), gitBin, "-C", root, "ls-files", "-z").Output()
	if err != nil {
		return nil, false
	}
	return splitNULFiles(out), true
}

// GitUntrackedFiles lists the files under root that git does not track
// and .gitignore does not exclude, relative to root.
func GitUntrackedFiles(root string) ([]string, error) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(context.Background(), gitBin, "-C", root, "ls-files", "-z", "--others", "--exclude-standard").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("git ls-files --others in %s: %w: %s", root, err, bytes.TrimSpace(exitErr.Stderr))
		}
		return nil, fmt.Errorf("git ls-files --others in %s: %w", root, err)
	}
	return splitNULFiles(out), nil
}

// appendMissing appends the entries of extra that files does not contain.
func appendMissing(files, extra []string) []string {
	if len(extra) == 0 {
		return files
	}
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f] = true
	}
	for _, f := range extra {
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	return files
}

// FileMetadataProvider reads git metadata directly from .git so warm checks do
// not pay the cost of listing the full repository.
type FileMetadataProvider struct{}

func (FileMetadataProvider) Snapshot(root string) (Snapshot, bool) {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	gitDir, ok := gitDirForRoot(root)
	if !ok {
		return Snapshot{}, false
	}
	indexPath := filepath.Join(gitDir, "index")
	info, err := os.Stat(indexPath)
	if err != nil {
		return Snapshot{}, false
	}
	head, ok := readGitHead(gitDir)
	if !ok {
		return Snapshot{}, false
	}
	return Snapshot{
		Root:         root,
		GitDir:       gitDir,
		IndexPath:    indexPath,
		IndexSize:    info.Size(),
		IndexModTime: info.ModTime().UnixNano(),
		Head:         head,
	}, true
}

func gitDirForRoot(root string) (string, bool) {
	gitPath := filepath.Join(root, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return gitPath, true
	}
	raw, err := os.ReadFile(gitPath)
	if err != nil {
		return "", false
	}
	const prefix = "gitdir:"
	line := string(bytes.TrimSpace(raw))
	if len(line) < len(prefix) || line[:len(prefix)] != prefix {
		return "", false
	}
	dir := string(bytes.TrimSpace([]byte(line[len(prefix):])))
	if dir == "" {
		return "", false
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return filepath.Clean(dir), true
}

func readGitHead(gitDir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	return string(bytes.TrimSpace(raw)), true
}

// Store persists tracked-file listings by root. Implementations treat all
// decode, version, or metadata mismatches as cache misses.
type Store interface {
	Load(root string, snapshot Snapshot) ([]string, bool)
	Save(root string, snapshot Snapshot, files []string) error
}

// PersistentRunner wraps a Runner with a disk cache. It implements Runner so
// callers can keep using NewCachedIndex for per-run memoization.
type PersistentRunner struct {
	runner Runner
	meta   MetadataProvider
	store  Store
}

func NewPersistentRunner(runner Runner, meta MetadataProvider) *PersistentRunner {
	return NewPersistentRunnerWithStore(runner, meta, nil)
}

func NewPersistentRunnerWithStore(runner Runner, meta MetadataProvider, store Store) *PersistentRunner {
	if store == nil {
		store = DiskStore{}
	}
	return &PersistentRunner{runner: runner, meta: meta, store: store}
}

func (r *PersistentRunner) List(root string) ([]string, bool) {
	if r == nil || r.runner == nil || r.meta == nil || r.store == nil {
		return nil, false
	}
	snapshot, ok := r.meta.Snapshot(root)
	if !ok {
		trackedFilesMisses.Add(1)
		return r.runner.List(root)
	}
	if files, ok := r.store.Load(root, snapshot); ok {
		trackedFilesHits.Add(1)
		return files, true
	}
	trackedFilesMisses.Add(1)
	files, ok := r.runner.List(root)
	if !ok {
		return nil, false
	}
	_ = r.store.Save(root, snapshot, files)
	return files, true
}

// DiskStore stores one listing per repository root.
type DiskStore struct{}

type diskEntry struct {
	Version  int      `json:"version"`
	Snapshot Snapshot `json:"snapshot"`
	Files    []string `json:"files"`
	// Checksum covers Files. Entries are written without fsync, so a crash can leave one that
	// still parses but lists the wrong paths; Load treats a mismatch as a miss.
	Checksum string `json:"checksum"`
}

func filesChecksum(files []string) string {
	h := hashutil.Hasher().New()
	for _, f := range files {
		_, _ = h.Write([]byte(f))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func CacheDir(repoDir string) string {
	if repoDir == "" {
		return ""
	}
	return filepath.Join(fsutil.ProjectStateDir(repoDir), trackedFilesCacheDirName)
}

func ClearCache(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	trackedFilesBytes.Store(0)
	return nil
}

func (DiskStore) Load(root string, snapshot Snapshot) ([]string, bool) {
	path := diskEntryPath(root)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry diskEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, false
	}
	if entry.Version != trackedFilesCacheVersion || !sameSnapshot(entry.Snapshot, snapshot) || entry.Files == nil ||
		entry.Checksum != filesChecksum(entry.Files) {
		return nil, false
	}
	trackedFilesBytes.Add(int64(len(raw)))
	return append([]string(nil), entry.Files...), true
}

func (DiskStore) Save(root string, snapshot Snapshot, files []string) error {
	path := diskEntryPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	files = append([]string(nil), files...)
	raw, err := json.Marshal(diskEntry{
		Version:  trackedFilesCacheVersion,
		Snapshot: snapshot,
		Files:    files,
		Checksum: filesChecksum(files),
	})
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomicNoSync(path, raw, 0o644); err != nil {
		return err
	}
	trackedFilesBytes.Add(int64(len(raw)))
	trackedFilesLastWrite.Store(time.Now().Unix())
	return nil
}

func diskEntryPath(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	h := hashutil.Hasher().New()
	_, _ = h.Write([]byte(root))
	key := hex.EncodeToString(h.Sum(nil))
	dir := CacheDir(root)
	if len(key) >= 2 {
		return filepath.Join(dir, "entries", key[:2], key[2:]+".json")
	}
	return filepath.Join(dir, "entries", key+".json")
}

func sameSnapshot(a, b Snapshot) bool {
	return a.Root == b.Root &&
		a.GitDir == b.GitDir &&
		a.IndexPath == b.IndexPath &&
		a.IndexSize == b.IndexSize &&
		a.IndexModTime == b.IndexModTime &&
		a.Head == b.Head
}

func splitNULFiles(out []byte) []string {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	sc.Split(splitNUL)
	var files []string
	for sc.Scan() {
		if rel := sc.Text(); rel != "" {
			files = append(files, rel)
		}
	}
	return files
}

func splitNUL(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if i := bytes.IndexByte(data, 0); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}
