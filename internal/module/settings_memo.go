package module

// settings_memo.go — the parsed module paths and projectDir overrides of a Kotlin-DSL settings file,
// memoized by the build directory and the file's content (#1842). Parsing a settings file of 1,000
// include() calls is a tree-sitter parse and a cgo walk of about 30 ms, most of what discovering an
// unchanged module graph costs, and the build-graph cache keys discover it on every run. A parse that
// listed directories (a listFiles()/walk() include) depends on more than the content and is never
// memoized. The memo lives for the process (the daemon's scans share it) and is persisted next to the
// hash memo, so a one-shot CLI scan reads the previous scan's parses (not under --no-cache).

import (
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/fsutil"
)

// SettingsMemoFile names the persisted memo, beside the hash memo in the analysis cache directory.
const SettingsMemoFile = "settings-memo.gob"

func init() { cacheutil.Register(settingsMemoRegistered{}) }

// settingsMemoRegistered lets --clear-cache and a daemon's cache clear drop the memo: the parses this
// process holds and the default cache directory's file.
type settingsMemoRegistered struct{}

func (settingsMemoRegistered) Name() string { return "settings-memo" }

func (settingsMemoRegistered) Clear(ctx cacheutil.ClearContext) error {
	resetSettingsMemo()
	if ctx.RepoDir == "" {
		return nil
	}
	if err := os.Remove(filepath.Join(fsutil.ProjectStateDir(ctx.RepoDir), "cache", SettingsMemoFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// settingsMemoVersion is the persisted memo's format. Persisted parses are also scoped to the krit
// build that wrote them (cacheutil.BuildScopedVersion), so a krit whose parser changed never reads
// another build's parses, version bump or not.
const settingsMemoVersion = "1"

// maxSettingsMemoEntries bounds the memo: each edit of a settings file adds an entry, so a long-lived
// daemon starts over once it holds this many.
const maxSettingsMemoEntries = 256

type settingsMemoEntry struct {
	Paths     []string
	Overrides map[string]string
}

// settingsParses counts the settings files parseSettingsKtsMemo parsed, memo misses (tests).
var settingsParses atomic.Int64

var settingsMemo = struct {
	mu      sync.Mutex
	entries map[string]settingsMemoEntry
	// used are the keys this process looked up or stored: the ones a save keeps, so entries of
	// settings files that no longer exist age out of the persisted memo.
	used map[string]bool
	// stores counts the parses this process stored.
	stores uint64
	// filePath, fileKeys and fileStores describe the persisted file as this process last read or wrote
	// it (and stores at that time), so a save that would write the same entries back leaves it alone.
	filePath   string
	fileKeys   map[string]bool
	fileStores uint64
}{entries: map[string]settingsMemoEntry{}, used: map[string]bool{}}

// settingsMemoKey identifies a parse: module paths resolve against rootDir, and everything else comes
// from the content.
func settingsMemoKey(rootDir, src string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(rootDir))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(src))
	return hex.EncodeToString(h.Sum(nil))
}

// parseSettingsKtsMemo is parseSettingsKts through the memo.
func parseSettingsKtsMemo(ctx context.Context, rootDir, src string) parsedSettings {
	key := settingsMemoKey(rootDir, src)
	settingsMemo.mu.Lock()
	entry, ok := settingsMemo.entries[key]
	if ok {
		settingsMemo.used[key] = true
	}
	settingsMemo.mu.Unlock()
	if ok {
		return parsedSettings{paths: slices.Clone(entry.Paths), overrides: maps.Clone(entry.Overrides)}
	}
	settingsParses.Add(1)
	parsed, memoizable := parseSettingsKtsListing(ctx, rootDir, src)
	if !memoizable {
		return parsed
	}
	settingsMemo.mu.Lock()
	defer settingsMemo.mu.Unlock()
	if len(settingsMemo.entries) >= maxSettingsMemoEntries {
		// Keep this run's parses, which the next save stores; drop the rest. A long-lived daemon uses
		// every entry it holds, so when all of them are used it starts over.
		maps.DeleteFunc(settingsMemo.entries, func(k string, _ settingsMemoEntry) bool { return !settingsMemo.used[k] })
		if len(settingsMemo.entries) >= maxSettingsMemoEntries {
			clear(settingsMemo.entries)
			clear(settingsMemo.used)
		}
	}
	settingsMemo.entries[key] = settingsMemoEntry{Paths: slices.Clone(parsed.paths), Overrides: maps.Clone(parsed.overrides)}
	settingsMemo.used[key] = true
	settingsMemo.stores++
	return parsed
}

// resetSettingsMemo empties the memo (tests, cache clearing).
func resetSettingsMemo() {
	settingsMemo.mu.Lock()
	defer settingsMemo.mu.Unlock()
	clear(settingsMemo.entries)
	clear(settingsMemo.used)
	settingsMemo.filePath = ""
	settingsMemo.fileKeys = nil
	settingsMemo.fileStores = settingsMemo.stores
}

type persistedSettingsMemo struct {
	Version string
	Entries map[string]settingsMemoEntry
}

// LoadPersistedSettings seeds the memo with the parses SavePersistedSettings stored at path. A missing,
// corrupt or older-version file loads nothing.
func LoadPersistedSettings(path string) {
	settingsMemo.mu.Lock()
	settingsMemo.filePath, settingsMemo.fileKeys = "", nil
	settingsMemo.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	var saved persistedSettingsMemo
	func() {
		// A corrupt file must not stop the scan.
		defer func() {
			if recover() != nil {
				saved = persistedSettingsMemo{}
			}
		}()
		if gob.NewDecoder(f).Decode(&saved) != nil {
			saved = persistedSettingsMemo{}
		}
	}()
	if saved.Version != cacheutil.BuildScopedVersion(settingsMemoVersion) {
		return
	}
	settingsMemo.mu.Lock()
	defer settingsMemo.mu.Unlock()
	settingsMemo.filePath = path
	settingsMemo.fileStores = settingsMemo.stores
	settingsMemo.fileKeys = make(map[string]bool, len(saved.Entries))
	for key := range saved.Entries {
		settingsMemo.fileKeys[key] = true
	}
	for key, entry := range saved.Entries {
		if len(settingsMemo.entries) >= maxSettingsMemoEntries {
			return
		}
		if _, ok := settingsMemo.entries[key]; !ok {
			settingsMemo.entries[key] = entry
		}
	}
}

// SavePersistedSettings stores the parses this process used at path, replacing it whole. It writes
// nothing when no parse was used, so a run that discovered no Gradle build keeps the previous file, and
// nothing when the run stored no parse and used exactly the entries the file holds (#2342): the file
// already has those bytes' content, and an unchanged warm run then skips the write.
func SavePersistedSettings(path string) error {
	settingsMemo.mu.Lock()
	saved := persistedSettingsMemo{Version: cacheutil.BuildScopedVersion(settingsMemoVersion), Entries: map[string]settingsMemoEntry{}}
	for key := range settingsMemo.used {
		if entry, ok := settingsMemo.entries[key]; ok {
			saved.Entries[key] = entry
		}
	}
	stores := settingsMemo.stores
	unchanged := stores == settingsMemo.fileStores && settingsMemo.filePath == path && len(saved.Entries) == len(settingsMemo.fileKeys)
	if unchanged {
		for key := range saved.Entries {
			if !settingsMemo.fileKeys[key] {
				unchanged = false
				break
			}
		}
	}
	settingsMemo.mu.Unlock()
	if len(saved.Entries) == 0 || unchanged {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.")
	if err != nil {
		return err
	}
	if err := gob.NewEncoder(tmp).Encode(&saved); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	settingsMemo.mu.Lock()
	settingsMemo.filePath = path
	settingsMemo.fileKeys = make(map[string]bool, len(saved.Entries))
	for key := range saved.Entries {
		settingsMemo.fileKeys[key] = true
	}
	settingsMemo.fileStores = stores
	settingsMemo.mu.Unlock()
	return nil
}
