package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/module"
)

// A --no-cache scan neither reads nor rewrites the persisted settings memo; another scan saves it (#1842).
func TestNoCacheScanLeavesTheSettingsMemoAlone(t *testing.T) {
	t.Setenv("KRIT_NO_HASH_PERSIST", "")
	cacheFile := filepath.Join(t.TempDir(), "cache", "krit-x.cache")
	memo := settingsMemoPath(cacheFile)
	if err := os.MkdirAll(filepath.Dir(memo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memo, []byte("previous run"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A parse this process used, so a save has something to write.
	build := t.TempDir()
	if err := os.WriteFile(filepath.Join(build, "settings.gradle.kts"), []byte("include(\":a\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := module.DiscoverModuleLayout(context.Background(), build); err != nil {
		t.Fatal(err)
	}
	savePersistedHashes(cacheFile, true)
	if data, err := os.ReadFile(memo); err != nil || string(data) != "previous run" {
		t.Fatalf("--no-cache rewrote the settings memo: %q, %v", data, err)
	}
	savePersistedHashes(cacheFile, false)
	if data, err := os.ReadFile(memo); err != nil || string(data) == "previous run" {
		t.Fatalf("a cached scan did not save the settings memo: %v", err)
	}
}
