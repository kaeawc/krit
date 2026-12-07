package serve

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/store"
)

// With KRIT_STORE_CACHE=1 the daemon keeps per-file findings in the store, so
// clear-cache must empty it too (#2243).
func TestClearCacheEmptiesTheStoreCache(t *testing.T) {
	repo := t.TempDir()
	t.Setenv(fsutil.StateDirEnv, "")
	t.Setenv(pipeline.StoreCacheEnv, "1")
	state := newDaemonState(repo)
	state.repoDir = repo
	t.Cleanup(state.closeAndroidCacheWriter)

	key := store.Key{FileHash: [32]byte{1}, RuleSetHash: [16]byte{2}, Kind: store.KindIncremental}
	if err := daemonStoreCacheBackend(repo).Put(key, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := handleClearCache(context.Background(), state, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("clear-cache: %v", err)
	}
	if _, ok := daemonStoreCacheBackend(repo).Get(key); ok {
		t.Fatal("the store cache entry survived clear-cache")
	}
}
