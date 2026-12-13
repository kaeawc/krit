package playsdkindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/fsutil"
)

// DefaultURL is where Google publishes the snapshot; Android Lint reads the
// same file.
const DefaultURL = "https://dl.google.com/play-sdk/index/snapshot.gz"

// URLEnv overrides the download URL, for a mirror or a test server.
const URLEnv = "KRIT_PLAY_SDK_INDEX_URL"

// DefaultTTL is how long a downloaded snapshot counts as fresh.
const DefaultTTL = 7 * 24 * time.Hour

// fetchTimeout caps one download. The snapshot is about 100 KiB compressed.
const fetchTimeout = 60 * time.Second

const (
	snapshotFile = "snapshot.gz"
	metaFile     = "snapshot.json"
)

// ErrNoCache reports that no usable cached snapshot exists and the caller
// asked for one without a download (offline, or status).
var ErrNoCache = errors.New("no cached Play SDK Index snapshot")

// Options selects where the snapshot comes from. The zero value reads the
// default cache directory and downloads from DefaultURL when the cache is
// missing or older than DefaultTTL.
type Options struct {
	// CacheDir holds snapshot.gz and its metadata. Empty means
	// <user state dir>/cache/play-sdk-index ($KRIT_HOME or ~/.krit).
	CacheDir string
	// URL to download from. Empty means $KRIT_PLAY_SDK_INDEX_URL, else
	// DefaultURL.
	URL string
	// TTL after which a cached snapshot is stale. Zero means DefaultTTL.
	TTL time.Duration
	// Offline forbids any network call: only the cache is read, and a
	// stale cache is returned with Result.Stale set.
	Offline bool
	// Snapshot is a vendored snapshot file (gzip or raw protobuf). When set
	// it is the only source: no cache, no network, no expiry. This is the
	// hermetic mode for CI.
	Snapshot string
	// Client performs the download. Nil means a client with fetchTimeout.
	Client *http.Client
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Source says where a Result's snapshot came from.
type Source string

const (
	SourceVendored Source = "vendored"
	SourceCache    Source = "cache"
	SourceDownload Source = "download"
)

// Meta is the cache's record of a downloaded snapshot.
type Meta struct {
	URL       string    `json:"url"`
	FetchedAt time.Time `json:"fetchedAt"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	Libraries int       `json:"libraries"`
}

// Result is a loaded snapshot and how it was obtained.
type Result struct {
	Index  *Index
	Source Source
	// Path is the snapshot file read or written.
	Path string
	// FetchedAt is when the cached copy was downloaded; zero for a vendored
	// snapshot.
	FetchedAt time.Time
	// SHA256 is the hex digest of the snapshot file's bytes. A consumer
	// that caches findings derived from the index keys them on it.
	SHA256 string
	// Stale is set when a cached copy older than the TTL was used, because
	// the run was offline or the refresh download failed.
	Stale bool
	Age   time.Duration
	// Warning explains a degraded load, such as a failed refresh that fell
	// back to the stale cache.
	Warning string
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o Options) ttl() time.Duration {
	if o.TTL > 0 {
		return o.TTL
	}
	return DefaultTTL
}

func (o Options) url() string {
	if o.URL != "" {
		return o.URL
	}
	if u := strings.TrimSpace(os.Getenv(URLEnv)); u != "" {
		return u
	}
	return DefaultURL
}

// Dir returns the cache directory the options resolve to.
func (o Options) Dir() (string, error) {
	if o.CacheDir != "" {
		return o.CacheDir, nil
	}
	state, err := fsutil.UserStateDir()
	if err != nil {
		return "", fmt.Errorf("play sdk index: locate cache: %w", err)
	}
	return filepath.Join(state, "cache", "play-sdk-index"), nil
}

// Load returns the snapshot: the vendored file when Options.Snapshot is set,
// else the cached copy when it is fresh, else a new download. Offline, a
// stale cache is returned with Stale set and a missing one is ErrNoCache.
// Online, a failed download falls back to the stale cache with a Warning.
func Load(ctx context.Context, opts Options) (*Result, error) {
	if opts.Snapshot != "" {
		return loadVendored(opts.Snapshot)
	}
	cached, cacheErr := readCache(opts)
	if cacheErr == nil && !cached.Stale {
		return cached, nil
	}
	if opts.Offline {
		if cacheErr != nil {
			return nil, cacheErr
		}
		cached.Warning = fmt.Sprintf("cached snapshot is stale (fetched %s ago, TTL %s); run `krit play-sdk-index fetch` online to refresh",
			roundAge(cached.Age), opts.ttl())
		return cached, nil
	}
	fetched, err := Fetch(ctx, opts)
	if err == nil {
		return fetched, nil
	}
	if cacheErr == nil {
		cached.Warning = fmt.Sprintf("refresh failed, using stale snapshot fetched %s ago: %v", roundAge(cached.Age), err)
		return cached, nil
	}
	return nil, err
}

// Status reads the cache without any network call. A missing or corrupt
// cache is an error wrapping ErrNoCache.
func Status(opts Options) (*Result, error) {
	if opts.Snapshot != "" {
		return loadVendored(opts.Snapshot)
	}
	return readCache(opts)
}

// Fetch downloads the snapshot, verifies that it decodes to a non-empty
// index, and replaces the cached copy. It refuses when Options.Offline is set.
func Fetch(ctx context.Context, opts Options) (*Result, error) {
	if opts.Offline {
		return nil, errors.New("play sdk index: download refused: offline")
	}
	dir, err := opts.Dir()
	if err != nil {
		return nil, err
	}
	url := opts.url()
	data, err := download(ctx, opts, url)
	if err != nil {
		return nil, err
	}
	idx, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("play sdk index: downloaded snapshot from %s is invalid: %w", url, err)
	}
	sum := sha256.Sum256(data)
	meta := Meta{
		URL:       url,
		FetchedAt: opts.now().UTC(),
		SHA256:    hex.EncodeToString(sum[:]),
		Size:      int64(len(data)),
		Libraries: idx.Len(),
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("play sdk index: create cache: %w", err)
	}
	snap := filepath.Join(dir, snapshotFile)
	// The snapshot goes first: a reader that sees the new metadata with the
	// old snapshot fails the digest check and treats the cache as missing.
	if err := fsutil.WriteFileAtomic(snap, data, 0o644); err != nil {
		return nil, fmt.Errorf("play sdk index: write cache: %w", err)
	}
	metaJSON, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, metaFile), append(metaJSON, '\n'), 0o644); err != nil {
		return nil, fmt.Errorf("play sdk index: write cache: %w", err)
	}
	return &Result{Index: idx, Source: SourceDownload, Path: snap, FetchedAt: meta.FetchedAt, SHA256: meta.SHA256}, nil
}

func download(ctx context.Context, opts Options, url string) ([]byte, error) {
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: fetchTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("play sdk index: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("play sdk index: download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("play sdk index: download %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil {
		return nil, fmt.Errorf("play sdk index: download %s: %w", url, err)
	}
	if len(data) > maxSnapshotBytes {
		return nil, fmt.Errorf("play sdk index: download %s: larger than %d bytes", url, maxSnapshotBytes)
	}
	return data, nil
}

func loadVendored(path string) (*Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("play sdk index: read vendored snapshot: %w", err)
	}
	idx, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("play sdk index: vendored snapshot %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	return &Result{Index: idx, Source: SourceVendored, Path: path, SHA256: hex.EncodeToString(sum[:])}, nil
}

// readCache loads and verifies the cached snapshot: the metadata must parse,
// the snapshot's digest must match it, and the snapshot must decode.
func readCache(opts Options) (*Result, error) {
	dir, err := opts.Dir()
	if err != nil {
		return nil, err
	}
	metaJSON, err := os.ReadFile(filepath.Join(dir, metaFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w in %s", ErrNoCache, dir)
		}
		return nil, fmt.Errorf("%w: %w", ErrNoCache, err)
	}
	var meta Meta
	if err := json.Unmarshal(metaJSON, &meta); err != nil || meta.SHA256 == "" {
		return nil, fmt.Errorf("%w: corrupt metadata in %s", ErrNoCache, dir)
	}
	snap := filepath.Join(dir, snapshotFile)
	data, err := os.ReadFile(snap)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoCache, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != meta.SHA256 {
		return nil, fmt.Errorf("%w: %s does not match its recorded sha256", ErrNoCache, snap)
	}
	idx, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoCache, err)
	}
	age := opts.now().Sub(meta.FetchedAt)
	if age < 0 {
		age = 0
	}
	return &Result{
		Index:     idx,
		Source:    SourceCache,
		Path:      snap,
		FetchedAt: meta.FetchedAt,
		SHA256:    meta.SHA256,
		Age:       age,
		Stale:     age > opts.ttl(),
	}, nil
}

func roundAge(d time.Duration) time.Duration {
	if d >= time.Hour {
		return d.Round(time.Hour)
	}
	return d.Round(time.Second)
}
