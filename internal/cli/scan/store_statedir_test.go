package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/store"
)

// With KRIT_STATE_DIR set, an existing ./.krit/store in the project must not
// receive writes; the default store lives under the state directory.
func TestResolvedStoreDefaultFollowsStateDir(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := os.MkdirAll(filepath.Join(".krit", "store"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fsutil.StateDirEnv, t.TempDir())
	empty := ""
	if st := resolvedStore(&empty); st != nil {
		t.Fatalf("resolvedStore used the project's .krit/store under KRIT_STATE_DIR")
	}
	if err := os.MkdirAll(filepath.Join(fsutil.ProjectStateDir("."), "store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := resolvedStore(&empty); st == nil {
		t.Fatalf("resolvedStore ignored the store under KRIT_STATE_DIR")
	}
}

func TestResolvedStoreDefaultUnderProjectWithoutStateDir(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(fsutil.StateDirEnv, "")
	empty := ""
	if st := resolvedStore(&empty); st != nil {
		t.Fatalf("resolvedStore returned a store with no .krit/store")
	}
	if err := os.MkdirAll(filepath.Join(".krit", "store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := resolvedStore(&empty); st == nil {
		t.Fatalf("resolvedStore ignored ./.krit/store")
	}
}

// KRIT_STORE_CACHE=1 picks the per-file cache backend: --store-dir, else the
// project root's default store, which need not exist yet. Unset, there is
// none (#2243).
func TestStoreCacheBackend(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "app", "src")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv(fsutil.StateDirEnv, "")
	empty := ""
	paths := []string{"."}
	t.Setenv(pipeline.StoreCacheEnv, "")
	if st := storeCacheBackend(&empty, paths); st != nil {
		t.Fatal("storeCacheBackend returned a store with KRIT_STORE_CACHE unset")
	}
	t.Setenv(pipeline.StoreCacheEnv, "1")
	key := store.Key{Kind: store.KindIncremental}
	st := storeCacheBackend(&empty, paths)
	if st == nil {
		t.Fatal("storeCacheBackend returned no store with KRIT_STORE_CACHE=1")
	}
	if err := st.Put(key, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".krit", "store")); err != nil {
		t.Fatalf("default store not under the project root's .krit/store: %v", err)
	}
	explicit := filepath.Join(t.TempDir(), "elsewhere")
	if err := storeCacheBackend(&explicit, paths).Put(key, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(explicit); err != nil {
		t.Fatalf("--store-dir not used: %v", err)
	}
}

// --clear-cache empties the store the switch selects, and leaves a store
// alone when the switch is off (#2243).
func TestClearStoreCacheBackend(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	key := store.Key{Kind: store.KindIncremental}
	if err := store.New(dir).Put(key, []byte("x")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(pipeline.StoreCacheEnv, "")
	if err := clearStoreCacheBackend(&dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.New(dir).Get(key); !ok {
		t.Fatal("--clear-cache without KRIT_STORE_CACHE emptied the store")
	}
	t.Setenv(pipeline.StoreCacheEnv, "1")
	if err := clearStoreCacheBackend(&dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.New(dir).Get(key); ok {
		t.Fatal("--clear-cache left the store cache entry")
	}
}

// The switch is read from this process's environment, so a scan with it set
// runs in-process instead of on a daemon that may not have it.
func TestStoreCacheRunsInProcess(t *testing.T) {
	f := freshScanFlags(t)
	t.Setenv(pipeline.StoreCacheEnv, "")
	if localCacheFlagsSet(f) {
		t.Fatal("default flags reported as local cache flags")
	}
	t.Setenv(pipeline.StoreCacheEnv, "1")
	if !localCacheFlagsSet(f) {
		t.Fatal("KRIT_STORE_CACHE=1 did not keep the scan in-process")
	}
}

// --clear-cache with no paths, run from a project subdirectory, empties the
// project root's store, the one a scan with no paths reads (#2243).
func TestClearStoreCacheBackendDefaultsToTheCurrentDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "app", "src")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv(fsutil.StateDirEnv, "")
	t.Setenv(pipeline.StoreCacheEnv, "1")
	key := store.Key{Kind: store.KindIncremental}
	rootStore := filepath.Join(root, ".krit", "store")
	if err := store.New(rootStore).Put(key, []byte("x")); err != nil {
		t.Fatal(err)
	}
	empty := ""
	if err := clearStoreCacheBackend(&empty, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.New(rootStore).Get(key); ok {
		t.Fatal("--clear-cache with no paths left the project root's store entry")
	}
}
