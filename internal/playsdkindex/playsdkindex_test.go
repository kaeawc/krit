package playsdkindex

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/playsdkindex/snapshottest"
)

func strp(s string) *string { return &s }

func sampleSdks() []snapshottest.Sdk {
	return []snapshottest.Sdk{{
		Name: "Example Ads", Developer: "Example", IndexURL: "https://play.google.com/sdks/details/example-ads",
		Libraries: []snapshottest.Library{
			{Group: "com.example", Artifact: "ads", Versions: []snapshottest.Version{
				{Version: "1.0.0", Severity: 1, Policies: []int{4}, Outdated: []string{"2.0.0"}},
				{Version: "1.1.0", Severity: 2, Critical: strp("crashes on start"), Vulnerabilities: []int{1, 19}},
				{Version: "2.0.0", Latest: true},
			}},
			{Group: "com.example", Artifact: "legacy", DeprecatedAt: 1728345600, Versions: []snapshottest.Version{
				{Version: "3.0", Latest: true},
			}},
		},
	}}
}

func TestDecodeReadsLabels(t *testing.T) {
	for name, data := range map[string][]byte{
		"gzip": snapshottest.EncodeGzip(sampleSdks()...),
		"raw":  snapshottest.Encode(sampleSdks()...),
	} {
		t.Run(name, func(t *testing.T) {
			idx, err := Decode(data)
			if err != nil {
				t.Fatal(err)
			}
			if idx.Len() != 2 {
				t.Fatalf("Len = %d, want 2", idx.Len())
			}
			ads, ok := idx.Library("com.example", "ads")
			if !ok {
				t.Fatal("com.example:ads missing")
			}
			if ads.SdkName != "Example Ads" || ads.Deprecation != nil {
				t.Fatalf("ads = %+v", ads)
			}
			v100 := ads.Versions["1.0.0"].Labels
			want100 := Labels{Severity: SeverityBlocking, Outdated: true, OutdatedRecommended: []VersionRange{{LowerBound: "2.0.0"}},
				PolicyIssue: true, PolicyViolations: []string{"SDK_POLICY_USER_DATA"}}
			if !reflect.DeepEqual(v100, want100) {
				t.Fatalf("1.0.0 labels = %+v\nwant %+v", v100, want100)
			}
			v110 := ads.Versions["1.1.0"].Labels
			if !v110.Critical || v110.CriticalDescription != "crashes on start" || !v110.SecurityIssue ||
				!reflect.DeepEqual(v110.Vulnerabilities, []string{"SDK_SECURITY_VULNERABILITY_TYPE_UNSAFE_TRUST_MANAGER", "SDK_SECURITY_VULNERABILITY_TYPE_VULNERABLE_LIBS"}) {
				t.Fatalf("1.1.0 labels = %+v", v110)
			}
			if v := ads.Versions["2.0.0"]; !v.Latest || !v.Labels.Empty() {
				t.Fatalf("2.0.0 = %+v", v)
			}
			legacy, _ := idx.Library("com.example", "legacy")
			if legacy.Deprecation == nil || legacy.Deprecation.TimestampSeconds != 1728345600 {
				t.Fatalf("legacy deprecation = %+v", legacy.Deprecation)
			}
		})
	}
}

func TestDecodeRejectsCorruptAndEmpty(t *testing.T) {
	good := snapshottest.Encode(sampleSdks()...)
	for name, data := range map[string][]byte{
		"empty":     {},
		"truncated": good[:len(good)-3],
		"bad gzip":  {0x1f, 0x8b, 0, 1, 2},
		"html":      []byte("<html>not found</html>"),
	} {
		if _, err := Decode(data); err == nil {
			t.Errorf("%s: Decode succeeded", name)
		}
	}
}

func TestLookupSkipsCleanVersionsAndUnknownLibraries(t *testing.T) {
	idx, err := Decode(snapshottest.Encode(sampleSdks()...))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.Lookup("com.example", "ads", "2.0.0"); ok {
		t.Error("clean latest version matched")
	}
	if _, ok := idx.Lookup("com.example", "ads", "9.9.9"); ok {
		t.Error("unindexed version of a non-deprecated library matched")
	}
	if _, ok := idx.Lookup("org.other", "ads", "1.0.0"); ok {
		t.Error("unknown library matched")
	}
	m, ok := idx.Lookup("com.example", "legacy", "3.0")
	if !ok || m.Deprecation == nil || !m.Labels.Empty() {
		t.Errorf("deprecated library lookup = %+v, %v", m, ok)
	}
}

type server struct {
	*httptest.Server
	hits atomic.Int32
	body atomic.Value
}

func newServer(t *testing.T, body []byte) *server {
	t.Helper()
	s := &server{}
	s.body.Store(body)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		b := s.body.Load().([]byte)
		if b == nil {
			http.Error(w, "gone", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestLoadFetchesCachesAndHonoursTTL(t *testing.T) {
	srv := newServer(t, snapshottest.EncodeGzip(sampleSdks()...))
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opts := Options{CacheDir: t.TempDir(), URL: srv.URL, TTL: 24 * time.Hour, Now: func() time.Time { return now }}
	ctx := context.Background()

	r, err := Load(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != SourceDownload || r.Index.Len() != 2 || r.SHA256 == "" || srv.hits.Load() != 1 {
		t.Fatalf("first load = %+v, hits %d", r, srv.hits.Load())
	}

	now = now.Add(time.Hour)
	r2, err := Load(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Source != SourceCache || r2.Stale || r2.SHA256 != r.SHA256 || srv.hits.Load() != 1 {
		t.Fatalf("fresh cache load = %+v, hits %d", r2, srv.hits.Load())
	}

	now = now.Add(48 * time.Hour)
	r3, err := Load(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if r3.Source != SourceDownload || srv.hits.Load() != 2 {
		t.Fatalf("expired cache was not refreshed: %+v, hits %d", r3, srv.hits.Load())
	}
}

func TestLoadOfflineNeverTouchesTheNetwork(t *testing.T) {
	srv := newServer(t, snapshottest.EncodeGzip(sampleSdks()...))
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opts := Options{CacheDir: t.TempDir(), URL: srv.URL, TTL: 24 * time.Hour, Now: func() time.Time { return now }}
	ctx := context.Background()

	offline := opts
	offline.Offline = true
	if _, err := Load(ctx, offline); !errors.Is(err, ErrNoCache) {
		t.Fatalf("offline with no cache: err = %v, want ErrNoCache", err)
	}
	if _, err := Fetch(ctx, offline); err == nil {
		t.Fatal("offline Fetch succeeded")
	}
	if srv.hits.Load() != 0 {
		t.Fatalf("offline made %d requests", srv.hits.Load())
	}

	if _, err := Fetch(ctx, opts); err != nil {
		t.Fatal(err)
	}
	now = now.Add(72 * time.Hour)
	r, err := Load(ctx, offline)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != SourceCache || !r.Stale || r.Warning == "" || r.Age != 72*time.Hour {
		t.Fatalf("offline stale load = %+v", r)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("offline load made a request: hits %d", srv.hits.Load())
	}
}

func TestLoadFallsBackToStaleCacheWhenRefreshFails(t *testing.T) {
	srv := newServer(t, snapshottest.EncodeGzip(sampleSdks()...))
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opts := Options{CacheDir: t.TempDir(), URL: srv.URL, TTL: time.Hour, Now: func() time.Time { return now }}
	ctx := context.Background()
	if _, err := Fetch(ctx, opts); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{"http error": nil, "invalid snapshot": []byte("<html>")} {
		t.Run(name, func(t *testing.T) {
			srv.body.Store(body)
			now = now.Add(2 * time.Hour)
			r, err := Load(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			if r.Source != SourceCache || !r.Stale || r.Warning == "" || r.Index.Len() != 2 {
				t.Fatalf("fallback = %+v", r)
			}
		})
	}
}

func TestCacheVerifiesDigest(t *testing.T) {
	srv := newServer(t, snapshottest.EncodeGzip(sampleSdks()...))
	opts := Options{CacheDir: t.TempDir(), URL: srv.URL}
	if _, err := Fetch(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	other := snapshottest.EncodeGzip(snapshottest.Sdk{Name: "x", Libraries: []snapshottest.Library{{Group: "a", Artifact: "b"}}})
	if err := os.WriteFile(filepath.Join(opts.CacheDir, snapshotFile), other, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Status(opts); !errors.Is(err, ErrNoCache) {
		t.Fatalf("tampered cache: err = %v, want ErrNoCache", err)
	}
}

func TestVendoredSnapshotIsHermetic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.gz")
	if err := os.WriteFile(path, snapshottest.EncodeGzip(sampleSdks()...), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{Snapshot: path, CacheDir: filepath.Join(t.TempDir(), "unused"), URL: "http://127.0.0.1:1/never"}
	r, err := Load(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != SourceVendored || r.Stale || r.Index.Len() != 2 {
		t.Fatalf("vendored = %+v", r)
	}
	if _, err := os.Stat(opts.CacheDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("vendored load created the cache dir: %v", err)
	}
}

func TestDefaultCacheDirFollowsKritHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KRIT_HOME", home)
	dir, err := Options{}.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "cache", "play-sdk-index"); dir != want {
		t.Fatalf("Dir = %s, want %s", dir, want)
	}
}
