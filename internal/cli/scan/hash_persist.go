package scan

import (
	"os"
	"path/filepath"

	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/module"
)

// hashMemoPath is where the content-hash memo lives, next to the analysis cache file. KRIT_NO_HASH_PERSIST=1
// turns the persisted memo off.
func hashMemoPath(cacheFilePath string) string {
	if cacheFilePath == "" || os.Getenv("KRIT_NO_HASH_PERSIST") == "1" {
		return ""
	}
	return filepath.Join(filepath.Dir(cacheFilePath), "hash-memo.gob")
}

// settingsMemoPath is where the parsed Gradle settings memo lives, beside the hash memo (#1842).
func settingsMemoPath(cacheFilePath string) string {
	if path := hashMemoPath(cacheFilePath); path != "" {
		return filepath.Join(filepath.Dir(path), module.SettingsMemoFile)
	}
	return ""
}

// loadPersistedHashes seeds the run's hash memo with the previous run's hashes, so unchanged files are
// not read again. Entries for files modified close to the save time are left out (see hashutil). Unless
// noCache, it also seeds the parsed Gradle settings memo (module.LoadPersistedSettings): a module graph
// from a stored parse can change findings, so --no-cache parses every settings file again.
func loadPersistedHashes(cacheFilePath string, noCache bool) {
	if path := hashMemoPath(cacheFilePath); path != "" {
		hashutil.Default().LoadPersisted(path)
		if !noCache {
			module.LoadPersistedSettings(settingsMemoPath(cacheFilePath))
		}
	}
}

// savePersistedHashes stores the run's hash memo and, unless noCache, its parsed settings for the
// next run: a --no-cache run neither reads nor rewrites the settings memo.
func savePersistedHashes(cacheFilePath string, noCache bool) {
	if path := hashMemoPath(cacheFilePath); path != "" {
		_ = hashutil.Default().SavePersisted(path)
		if !noCache {
			_ = module.SavePersistedSettings(settingsMemoPath(cacheFilePath))
		}
	}
}
