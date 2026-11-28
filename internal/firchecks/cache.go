package firchecks

// cache.go — on-disk content-hash cache of FIR finding results.
//
// Each entry is keyed by the source file's path, content hash, and closure
// fingerprint and stored at:
//   {repo}/.krit/fir-cache/entries/{pathKey[:2]}/{pathKey[2:]}/{key}.json
// The path is part of the key: a verdict depends on where the file sits in
// the compilation, and two files with identical content (common for small
// files) must not share or overwrite one entry.
//
// Entries record the finding list plus a closure fingerprint so
// dep-closure edits invalidate downstream entries without overwriting prior
// compilation verdicts. Poison markers for
// checker-crash files are supported via Crashed/CrashError. This is
// directly parallel to internal/oracle/cache.go.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/iterutil"
)

// FirCacheVersion is bumped when the on-disk entry layout changes incompatibly.
// Logic-only changes are covered by the build and jar tokens in the fingerprint.
// 4: entries record the advertised rules and compiler-error gating, are keyed
// by path and content, and the fingerprint covers the whole compilation.
// 5: the fingerprint covers the request's test-file classification.
// 6: entries record per-rule checker exceptions (RuleErrors).
// 7: the fingerprint covers each file's resolved minSdk / targetSdk
// (FileFacts.SDKLevels), which checkers can now read. Entries written before
// that never saw a build.gradle / AndroidManifest.xml edit, so drop them.
// 8: storage keys include the closure fingerprint to retain prior verdicts.
// 9: entries are grouped by path to bound fingerprint history on write.
// 10: entries are keyed by the repository-relative path (relocatable).
const FirCacheVersion = 10

// FirCacheEntry is one file's cached FIR findings.
type FirCacheEntry struct {
	V                  int          `json:"v"`
	ContentHash        string       `json:"content_hash"`
	FilePath           string       `json:"file_path"`
	Findings           []FirFinding `json:"findings"`
	ClosureFingerprint string       `json:"closure_fingerprint,omitempty"`
	// Crashed marks a poison entry: the file deterministically crashes the FIR checker.
	Crashed    bool   `json:"crashed,omitempty"`
	CrashError string `json:"crash_error,omitempty"`
	// ErrorMessage, when non-empty, records why the checker verdict for this
	// file is not authoritative (CheckResponse.ErrorFiles).
	ErrorMessage string `json:"error_message,omitempty"`
	// Rules is the response's advertised rule set (rules the jar has a
	// checker for, among those requested). Identical for every entry written
	// under one fingerprint; kept per entry so an all-hit run knows it too.
	Rules []string `json:"rules,omitempty"`
	// RuleErrors maps rule ID -> the exception that rule's checker threw on
	// this file (CheckResponse.RuleErrors). It is cached, not treated as a
	// reason to skip the entry: the error is a function of the same inputs the
	// fingerprint covers (file content, whole compilation, classpath, jar
	// identity, rules, rule options), so a hit replays the uncached run's
	// output exactly (Go's findings for that rule on this file), and
	// rebuilding the jar with a fixed checker or editing the source
	// invalidates it. Not caching it would instead relaunch the whole-module
	// compile on every warm run for as long as the checker stays broken.
	RuleErrors map[string]string `json:"rule_errors,omitempty"`
}

// Hot-path counters.
var (
	firCacheHits    atomic.Int64
	firCacheMisses  atomic.Int64
	firCacheWrites  atomic.Int64
	firCacheWriteMu sync.Mutex
)

// FirCacheStats holds snapshot counters.
type FirCacheStats struct {
	Hits   int64
	Misses int64
	Writes int64
}

// CacheDir returns (and creates) {repoDir}/.krit/fir-cache.
func CacheDir(repoDir string) (string, error) {
	dir := filepath.Join(fsutil.ProjectStateDir(repoDir), "fir-cache")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create fir cache dir: %w", err)
	}
	return dir, nil
}

// IncrementalDir returns {repoDir}/.krit/fir-incremental, where krit-fir
// persists its incremental-checking bundle. It is not created here: krit-fir
// creates it when it first writes. Empty repoDir yields "" (no persistence).
func IncrementalDir(repoDir string) string {
	if repoDir == "" {
		return ""
	}
	return filepath.Join(fsutil.ProjectStateDir(repoDir), "fir-incremental")
}

func init() {
	cacheutil.Register(incrementalBundleCache{})
	cacheutil.Register(findingCache{})
}

type findingCache struct{}

func (findingCache) Name() string { return "fir-cache" }
func (findingCache) Clear(ctx cacheutil.ClearContext) error {
	if ctx.RepoDir == "" {
		return nil
	}
	return os.RemoveAll(filepath.Join(fsutil.ProjectStateDir(ctx.RepoDir), "fir-cache"))
}

// incrementalBundleCache lets --clear-cache remove the persisted incremental
// bundles ({repo}/.krit/fir-incremental). os.RemoveAll does not follow links.
type incrementalBundleCache struct{}

func (incrementalBundleCache) Name() string { return "fir-incremental" }
func (incrementalBundleCache) Clear(ctx cacheutil.ClearContext) error {
	dir := IncrementalDir(ctx.RepoDir)
	if dir == "" {
		return nil
	}
	return os.RemoveAll(dir)
}

// entryPath returns the sharded JSON path for a file's entry.
func entryPath(cacheDir, filePath, contentHash, fingerprint string) string {
	pathKey := hashutil.HashHex([]byte(filePath))
	key := hashutil.HashHex([]byte(filePath + "\x00" + contentHash + "\x00" + fingerprint))
	return filepath.Join(cacheDir, "entries", pathKey[:2], pathKey[2:], key+".json")
}

// firCacheStore is the FIR finding cache in dir. Entries are keyed and named
// by each file's path relative to root, so a .krit/ restored into a checkout
// at another absolute path (a CI cache from another agent) still hits for
// unchanged files. Paths outside root, and every path when root is "", keep
// their absolute spelling.
type firCacheStore struct {
	dir  string
	root string
}

// newFirCacheStore returns the store for cacheDir, rooted at the repository
// that owns it when cacheDir is that repository's CacheDir. A cache dir
// elsewhere (a relocated state dir) keys absolute paths.
func newFirCacheStore(cacheDir string) firCacheStore {
	repo := filepath.Dir(filepath.Dir(filepath.Clean(cacheDir)))
	if filepath.Join(fsutil.ProjectStateDir(repo), "fir-cache") != filepath.Clean(cacheDir) {
		return firCacheStore{dir: cacheDir}
	}
	return firCacheStore{dir: cacheDir, root: cacheRoot(repo)}
}

// cacheRoot is the root firCacheStore keys paths under for repoDir: the
// absolute repository directory, or "" (absolute keys) when it cannot be
// resolved.
func cacheRoot(repoDir string) string {
	if repoDir == "" {
		return ""
	}
	abs, err := filepath.Abs(repoDir)
	if err != nil {
		return ""
	}
	return abs
}

// key spells path for the cache: root-relative with forward slashes when
// path lies under root, otherwise path itself.
func (s firCacheStore) key(path string) string {
	if s.root == "" {
		return path
	}
	return fsutil.RelSlash(s.root, path)
}

// LoadCacheEntry reads the cache entry for filePath at the given content
// hash and closure fingerprint. Returns (nil, nil) on miss.
func LoadCacheEntry(cacheDir, filePath, hash, fingerprint string) (*FirCacheEntry, error) {
	return newFirCacheStore(cacheDir).load(filePath, hash, fingerprint)
}

// load is LoadCacheEntry for s. A hit is returned spelled for filePath: its
// FilePath and its findings' paths name filePath, whatever root wrote it.
func (s firCacheStore) load(filePath, hash, fingerprint string) (*FirCacheEntry, error) {
	key := s.key(filePath)
	cacheDir := s.dir
	path := entryPath(cacheDir, key, hash, fingerprint)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var entry FirCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		// A corrupt entry is a miss; remove it so it is rewritten.
		reporter().Verbosef("verbose: fir cache: corrupt entry %s: %v\n", path, err)
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			reporter().Warnf("warning: fir cache: cannot remove corrupt entry %s: %v\n", path, rmErr)
		}
		return nil, nil //nolint:nilerr // a corrupt entry is a cache miss, not a failure
	}
	if entry.V != FirCacheVersion || entry.ContentHash != hash || entry.FilePath != key || entry.ClosureFingerprint != fingerprint {
		os.Remove(path)
		return nil, nil
	}
	entry.FilePath = filePath
	for i := range entry.Findings {
		// Every finding in an entry is in the entry's file.
		entry.Findings[i].Path = filePath
	}
	return &entry, nil
}

// writeFileRename writes data to a temp file and renames it into place, so a
// concurrent reader or a crash never sees a truncated entry. It skips fsync
// because entries are rebuilt on a miss.
func writeFileRename(path string, data []byte) error {
	// 0644 less the umask, as os.WriteFile would create it.
	tmp, err := fsutil.CreateTempMode(filepath.Dir(path), tempEntryPrefix+"*"+tempEntrySuffix, 0o644)
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// WriteCacheEntry writes a cache entry to disk.
func WriteCacheEntry(cacheDir string, entry *FirCacheEntry) error {
	return newFirCacheStore(cacheDir).write(entry)
}

// write is WriteCacheEntry for s: the stored entry and its findings name the
// file by its cache key.
func (s firCacheStore) write(entry *FirCacheEntry) error {
	firCacheWriteMu.Lock()
	defer firCacheWriteMu.Unlock()

	cacheDir := s.dir
	if key := s.key(entry.FilePath); key != entry.FilePath {
		stored := *entry
		stored.FilePath = key
		stored.Findings = slices.Clone(entry.Findings)
		for i := range stored.Findings {
			stored.Findings[i].Path = key
		}
		entry = &stored
	}
	path := entryPath(cacheDir, entry.FilePath, entry.ContentHash, entry.ClosureFingerprint)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("mkdir fir cache: %w", err)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal fir cache entry: %w", err)
	}
	if err := writeFileRename(path, data); err != nil {
		return fmt.Errorf("write fir cache entry: %w", err)
	}
	firCacheWrites.Add(1)
	return pruneCacheEntries(cacheDir, entry.FilePath)
}

const retainedFingerprintsPerPath = 3

const (
	tempEntryPrefix = ".entry-"
	tempEntrySuffix = ".tmp"
	// abandonedTempAge is far beyond any single entry write, so an older
	// tempfile was left by a killed process rather than an active writer.
	abandonedTempAge = time.Hour
)

func pruneCacheEntries(cacheDir, filePath string) error {
	type retainedEntry struct {
		path        string
		fingerprint string
		modified    time.Time
	}
	var entries []retainedEntry
	err := filepath.WalkDir(filepath.Dir(entryPath(cacheDir, filePath, "", "")), func(path string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if item.IsDir() {
			return nil
		}
		if name := item.Name(); strings.HasPrefix(name, tempEntryPrefix) && strings.HasSuffix(name, tempEntrySuffix) {
			removeAbandonedTemp(path, item)
			return nil
		}
		if filepath.Ext(path) != ".json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		entry, valid := decodeCacheEntry(data)
		if !valid || entry.FilePath != filePath {
			// Malformed or unrelated entries are not candidates for pruning.
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		entries = append(entries, retainedEntry{path, entry.ClosureFingerprint, info.ModTime()})
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(entries, func(first, second int) bool {
		if entries[first].modified.Equal(entries[second].modified) {
			return entries[first].path < entries[second].path
		}
		return entries[first].modified.After(entries[second].modified)
	})
	retained := make(map[string]bool)
	for _, entry := range entries {
		if !retained[entry.fingerprint] && len(retained) < retainedFingerprintsPerPath {
			retained[entry.fingerprint] = true
		}
		if !retained[entry.fingerprint] {
			if err := os.Remove(entry.path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// removeAbandonedTemp deletes a tempfile left by an interrupted write.
func removeAbandonedTemp(path string, item os.DirEntry) {
	info, err := item.Info()
	if err != nil || time.Since(info.ModTime()) < abandonedTempAge {
		return
	}
	_ = os.Remove(path)
}

func decodeCacheEntry(data []byte) (FirCacheEntry, bool) {
	var entry FirCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return FirCacheEntry{}, false
	}
	return entry, true
}

// ContentHash returns the hex content hash for the file at path.
func ContentHash(path string) (string, error) {
	return hashutil.Default().HashFile(path, nil)
}

// ClasspathFingerprint returns a stable fingerprint for classpath entries.
// Existing files are fingerprinted by content so replacing a JAR invalidates
// cached FIR findings even when source files are unchanged. Paths are left
// out, so the same jars under another GRADLE_USER_HOME or checkout match; the
// fingerprint is the sorted multiset of entry identities.
func ClasspathFingerprint(classpath []string) string {
	if len(classpath) == 0 {
		return ""
	}
	ids := make([]string, 0, len(classpath))
	for _, p := range classpath {
		if hashutil.IsDir(p) {
			// A class-output directory: its contents, not the directory
			// entry (ContentHash cannot read a directory) (#2007).
			if h, err := hashutil.DirTreeHash(p); err == nil {
				ids = append(ids, "dir:"+h)
			} else {
				ids = append(ids, "missing")
			}
			continue
		}
		if h, err := ContentHash(p); err == nil {
			ids = append(ids, h)
		} else {
			ids = append(ids, "missing")
		}
	}
	sort.Strings(ids)
	return hashutil.HashHex([]byte(strings.Join(ids, "\n")))
}

// ClassifyFiles partitions files into cache hits and misses. Hits carry
// their CacheEntry; misses need JVM analysis.
func ClassifyFiles(cacheDir string, files []string) (hits []*FirCacheEntry, misses []string) {
	return ClassifyFilesForFingerprint(cacheDir, files, "")
}

// ClassifyFilesForFingerprint is ClassifyFiles plus dependency/classpath
// fingerprint validation. A non-matching cache entry is treated as a miss.
func ClassifyFilesForFingerprint(cacheDir string, files []string, fingerprint string) (hits []*FirCacheEntry, misses []string) {
	hits, misses = newFirCacheStore(cacheDir).classify(files, fingerprint)
	firCacheHits.Add(int64(len(hits)))
	firCacheMisses.Add(int64(len(misses)))
	return hits, misses
}

// classifyFor is ClassifyFilesForFingerprint for s.
func (s firCacheStore) classifyFor(files []string, fingerprint string) (hits []*FirCacheEntry, misses []string) {
	hits, misses = s.classify(files, fingerprint)
	firCacheHits.Add(int64(len(hits)))
	firCacheMisses.Add(int64(len(misses)))
	return hits, misses
}

// classify is ClassifyFilesForFingerprint without touching the cache
// statistics, for a look-ahead that the real classification repeats.
func (s firCacheStore) classify(files []string, fingerprint string) (hits []*FirCacheEntry, misses []string) {
	for _, p := range files {
		hash, err := ContentHash(p)
		if err != nil {
			misses = append(misses, p)
			continue
		}
		entry, err := s.load(p, hash, fingerprint)
		if err != nil || entry == nil {
			misses = append(misses, p)
			continue
		}
		hits = append(hits, entry)
	}
	return hits, misses
}

// WriteFreshEntriesForFingerprint writes fresh cache entries and records the
// dependency/classpath fingerprint used to validate future hits.
func WriteFreshEntriesForFingerprint(cacheDir string, files []string, resp *CheckResponse, fingerprint string) int {
	return newFirCacheStore(cacheDir).writeFresh(files, resp, fingerprint)
}

// writeFresh is WriteFreshEntriesForFingerprint for s.
func (s firCacheStore) writeFresh(files []string, resp *CheckResponse, fingerprint string) int {
	// Build per-path finding index from the response.
	byPath := map[string][]FirFinding{}
	for _, f := range resp.Findings {
		byPath[f.Path] = append(byPath[f.Path], f)
	}

	// Each file hashes once and writes its own entry directory, so the workers share nothing but the
	// response, which they only read.
	var written atomic.Int64
	iterutil.ForEachParallel(files, func(p string) {
		hash, err := ContentHash(p)
		if err != nil {
			return
		}
		// Poison marker for crashed files.
		if crashMsg, crashed := resp.Crashed[p]; crashed {
			entry := &FirCacheEntry{
				V:                  FirCacheVersion,
				ContentHash:        hash,
				FilePath:           p,
				ClosureFingerprint: fingerprint,
				Crashed:            true,
				CrashError:         crashMsg,
				Rules:              resp.Rules,
			}
			if s.write(entry) == nil {
				written.Add(1)
			}
			return
		}
		findings := byPath[p] // nil → empty slice, still a valid cache entry
		entry := &FirCacheEntry{
			V:                  FirCacheVersion,
			ContentHash:        hash,
			FilePath:           p,
			Findings:           findings,
			ClosureFingerprint: fingerprint,
			ErrorMessage:       errorFileMessage(resp.ErrorFiles, p),
			Rules:              resp.Rules,
			RuleErrors:         ruleErrorsForFile(resp.RuleErrors, p),
		}
		if s.write(entry) == nil {
			written.Add(1)
		}
	})
	return int(written.Load())
}

// ruleErrorsForFile returns rule ID -> checker exception for path, or nil.
// Every recorded rule keeps a non-empty message so the entry cannot lose it.
func ruleErrorsForFile(ruleErrors map[string]map[string]string, path string) map[string]string {
	var out map[string]string
	for rule, byPath := range ruleErrors {
		msg, ok := byPath[path]
		if !ok {
			continue
		}
		if msg == "" {
			msg = "checker threw"
		}
		if out == nil {
			out = map[string]string{}
		}
		out[rule] = msg
	}
	return out
}

// errorFileMessage returns the gating reason for path, or "" when the file is
// not gated. A gated file always gets a non-empty reason so the cache entry
// cannot lose the gate.
func errorFileMessage(errorFiles map[string]string, path string) string {
	msg, ok := errorFiles[path]
	if !ok {
		return ""
	}
	if msg == "" {
		return "compiler error"
	}
	return msg
}
