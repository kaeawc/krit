package module

import (
	"context"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/fsutil"
)

func writeBuildScript(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
}

func discoveredPaths(t *testing.T, root string) []string {
	t.Helper()
	g, err := DiscoverModuleLayout(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(func(yield func(string) bool) {
		for path := range g.Modules {
			if !yield(path) {
				return
			}
		}
	})
}

// An unchanged settings file of static includes is parsed once; the memoized discovery finds the same
// modules and projectDir overrides, and an edit parses again (#1842).
func TestSettingsMemoReusesAStaticParseUntilTheContentChanges(t *testing.T) {
	resetSettingsMemo()
	root := t.TempDir()
	writeBuildScript(t, filepath.Join(root, "a"))
	writeBuildScript(t, filepath.Join(root, "libs", "b"))
	writeSettings(t, root, "include(\":a\", \":b\")\nproject(\":b\").projectDir = file(\"libs/b\")\n")

	before := settingsParses.Load()
	first := discoveredPaths(t, root)
	second := discoveredPaths(t, root)
	if got := settingsParses.Load() - before; got != 1 {
		t.Fatalf("parsed %d times, want once", got)
	}
	if !reflect.DeepEqual(first, second) || !slices.Contains(first, ":b") {
		t.Fatalf("modules %v then %v", first, second)
	}
	g, _ := DiscoverModuleLayout(context.Background(), root)
	if dir := g.Modules[":b"].Dir; dir != filepath.Join(root, "libs", "b") {
		t.Fatalf(":b dir = %s; want the projectDir override from the memo", dir)
	}

	writeBuildScript(t, filepath.Join(root, "c"))
	writeSettings(t, root, "include(\":a\", \":b\", \":c\")\nproject(\":b\").projectDir = file(\"libs/b\")\n")
	if got := discoveredPaths(t, root); !slices.Contains(got, ":c") {
		t.Fatalf("modules after the edit = %v, want :c", got)
	}
	if got := settingsParses.Load() - before; got != 2 {
		t.Fatalf("parsed %d times, want twice", got)
	}
}

// A settings file that includes the directories a listFiles() call finds depends on the directory, so
// it is parsed on every discovery: a module created since is found.
func TestSettingsMemoSkipsADirectoryListingInclude(t *testing.T) {
	resetSettingsMemo()
	root := t.TempDir()
	writeBuildScript(t, filepath.Join(root, "features", "one"))
	writeSettings(t, root, "file(\"features\").listFiles().forEach { include(\":features:${it.name}\") }\n")
	if got := discoveredPaths(t, root); !slices.Contains(got, ":features:one") {
		t.Fatalf("modules = %v", got)
	}
	writeBuildScript(t, filepath.Join(root, "features", "two"))
	if got := discoveredPaths(t, root); !slices.Contains(got, ":features:two") {
		t.Fatalf("modules after adding a directory = %v, want :features:two", got)
	}
}

// The same content under another build directory resolves its modules there.
func TestSettingsMemoKeysOnTheBuildDirectory(t *testing.T) {
	resetSettingsMemo()
	content := "include(\":a\")\n"
	for _, root := range []string{t.TempDir(), t.TempDir()} {
		writeBuildScript(t, filepath.Join(root, "a"))
		writeSettings(t, root, content)
		g, err := DiscoverModuleLayout(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if dir := g.Modules[":a"].Dir; dir != filepath.Join(root, "a") {
			t.Fatalf(":a dir = %s under %s", dir, root)
		}
	}
}

// A memoized parse hands out copies: a caller that changes them doesn't change the next result.
func TestSettingsMemoReturnsCopies(t *testing.T) {
	resetSettingsMemo()
	src := "include(\":a\")\nproject(\":a\").projectDir = file(\"x\")\n"
	first := parseSettingsKtsMemo(context.Background(), "/r", src)
	first.paths[0] = ":changed"
	first.overrides[":a"] = "changed"
	second := parseSettingsKtsMemo(context.Background(), "/r", src)
	if second.paths[0] != ":a" || second.overrides[":a"] == "changed" {
		t.Fatalf("second = %+v; a caller's change leaked into the memo", second)
	}
}

// The persisted memo serves the next process's parses; a file from another memo version is ignored.
func TestSettingsMemoPersists(t *testing.T) {
	resetSettingsMemo()
	path := filepath.Join(t.TempDir(), "settings-memo.gob")
	src := "include(\":a\", \":b\")\nproject(\":b\").projectDir = file(\"libs/b\")\n"
	want := parseSettingsKtsMemo(context.Background(), "/r", src)
	if len(want.overrides) == 0 {
		t.Fatalf("parse %+v has no override to round-trip", want)
	}
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}

	resetSettingsMemo()
	LoadPersistedSettings(path)
	before := settingsParses.Load()
	if got := parseSettingsKtsMemo(context.Background(), "/r", src); !reflect.DeepEqual(got, want) {
		t.Fatalf("loaded parse = %+v, want %+v", got, want)
	}
	if settingsParses.Load() != before {
		t.Fatal("the persisted parse was not used")
	}

	resetSettingsMemo()
	if err := os.WriteFile(path, []byte("not a gob"), 0o644); err != nil {
		t.Fatal(err)
	}
	LoadPersistedSettings(path)
	parseSettingsKtsMemo(context.Background(), "/r", src)
	if settingsParses.Load() != before+1 {
		t.Fatal("a corrupt memo file should load nothing")
	}
}

// Only the parses this process used are saved, so a removed settings file's entry ages out.
func TestSettingsMemoSavesOnlyUsedEntries(t *testing.T) {
	resetSettingsMemo()
	path := filepath.Join(t.TempDir(), "settings-memo.gob")
	parseSettingsKtsMemo(context.Background(), "/old", "include(\":old\")\n")
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	resetSettingsMemo()
	LoadPersistedSettings(path)
	parseSettingsKtsMemo(context.Background(), "/new", "include(\":new\")\n")
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	resetSettingsMemo()
	LoadPersistedSettings(path)
	settingsMemo.mu.Lock()
	n := len(settingsMemo.entries)
	settingsMemo.mu.Unlock()
	if n != 1 {
		t.Fatalf("persisted %d entries, want only the one this run used", n)
	}
}

// Parses persisted by another krit build are not read: its parser may differ, version bump or not.
func TestSettingsMemoIgnoresAnotherBuildsParses(t *testing.T) {
	resetSettingsMemo()
	path := filepath.Join(t.TempDir(), "settings-memo.gob")
	src := "include(\":a\")\n"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	stale := persistedSettingsMemo{Version: settingsMemoVersion + "|build=another", Entries: map[string]settingsMemoEntry{
		settingsMemoKey("/r", src): {Paths: []string{":stale"}},
	}}
	if err := gob.NewEncoder(f).Encode(&stale); err != nil {
		t.Fatal(err)
	}
	f.Close()
	LoadPersistedSettings(path)
	if got := parseSettingsKtsMemo(context.Background(), "/r", src); !slices.Equal(got.paths, []string{":a"}) {
		t.Fatalf("paths = %v; another build's parse was served", got.paths)
	}
}

// A full memo makes room by dropping the parses this run did not use, so the next save keeps every
// parse the run used.
func TestSettingsMemoEvictsUnusedParsesFirst(t *testing.T) {
	resetSettingsMemo()
	used := "include(\":used\")\n"
	parseSettingsKtsMemo(context.Background(), "/r", used)
	settingsMemo.mu.Lock()
	for i := len(settingsMemo.entries); i < maxSettingsMemoEntries; i++ {
		settingsMemo.entries[fmt.Sprintf("unused-%d", i)] = settingsMemoEntry{}
	}
	settingsMemo.mu.Unlock()
	parseSettingsKtsMemo(context.Background(), "/r", "include(\":new\")\n")
	settingsMemo.mu.Lock()
	_, keptUsed := settingsMemo.entries[settingsMemoKey("/r", used)]
	_, keptNew := settingsMemo.entries[settingsMemoKey("/r", "include(\":new\")\n")]
	n := len(settingsMemo.entries)
	settingsMemo.mu.Unlock()
	if !keptUsed || !keptNew || n != 2 {
		t.Fatalf("after eviction: used kept %v, new stored %v, %d entries; want only the two used parses", keptUsed, keptNew, n)
	}
}

// A long-lived daemon uses every entry it holds; a full memo of used parses starts over rather than
// parsing every new settings content again on every discovery.
func TestSettingsMemoStartsOverWhenEveryEntryIsUsed(t *testing.T) {
	resetSettingsMemo()
	settingsMemo.mu.Lock()
	for i := range maxSettingsMemoEntries {
		key := fmt.Sprintf("used-%d", i)
		settingsMemo.entries[key] = settingsMemoEntry{}
		settingsMemo.used[key] = true
	}
	settingsMemo.mu.Unlock()
	src := "include(\":new\")\n"
	parseSettingsKtsMemo(context.Background(), "/r", src)
	before := settingsParses.Load()
	parseSettingsKtsMemo(context.Background(), "/r", src)
	if settingsParses.Load() != before {
		t.Fatal("the new parse was not memoized")
	}
}

// Clearing krit's caches drops the parses in memory and the default cache directory's memo file.
func TestSettingsMemoClearsWithTheCaches(t *testing.T) {
	resetSettingsMemo()
	repo := t.TempDir()
	t.Setenv(fsutil.StateDirEnv, "")
	path := filepath.Join(fsutil.ProjectStateDir(repo), "cache", SettingsMemoFile)
	src := "include(\":a\")\n"
	parseSettingsKtsMemo(context.Background(), "/r", src)
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	if err := (settingsMemoRegistered{}).Clear(cacheutil.ClearContext{RepoDir: repo}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("memo file after clearing: %v", err)
	}
	before := settingsParses.Load()
	parseSettingsKtsMemo(context.Background(), "/r", src)
	if settingsParses.Load() != before+1 {
		t.Fatal("a parse survived clearing the caches")
	}
}

// settingsMemoModTime is the persisted memo's mtime, after setting it to a past time so a rewrite shows.
func settingsMemoModTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func backdateSettingsMemo(t *testing.T, path string) time.Time {
	t.Helper()
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	return past
}

// A warm run that stored no parse and used exactly the persisted entries leaves the file alone; one
// that parsed a new settings file, or used fewer entries, rewrites it (#2342).
func TestSettingsMemoSkipsAnUnchangedSave(t *testing.T) {
	resetSettingsMemo()
	path := filepath.Join(t.TempDir(), "settings-memo.gob")
	parseSettingsKtsMemo(context.Background(), "/a", "include(\":a\")\n")
	parseSettingsKtsMemo(context.Background(), "/b", "include(\":b\")\n")
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}

	// An unchanged warm run.
	past := backdateSettingsMemo(t, path)
	resetSettingsMemo()
	LoadPersistedSettings(path)
	before := settingsParses.Load()
	parseSettingsKtsMemo(context.Background(), "/a", "include(\":a\")\n")
	parseSettingsKtsMemo(context.Background(), "/b", "include(\":b\")\n")
	if settingsParses.Load() != before {
		t.Fatal("the warm run parsed again")
	}
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	if got := settingsMemoModTime(t, path); !got.Equal(past) {
		t.Fatalf("an unchanged warm run rewrote the memo: mtime %v, want %v", got, past)
	}

	// A warm run that used only one of the entries rewrites the file without the other.
	resetSettingsMemo()
	LoadPersistedSettings(path)
	parseSettingsKtsMemo(context.Background(), "/a", "include(\":a\")\n")
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	if got := settingsMemoModTime(t, path); got.Equal(past) {
		t.Fatal("a run that used fewer entries did not rewrite the memo")
	}

	// A warm run that parsed a new settings file rewrites it, and the same process saving again after
	// no further parse does not.
	past = backdateSettingsMemo(t, path)
	resetSettingsMemo()
	LoadPersistedSettings(path)
	parseSettingsKtsMemo(context.Background(), "/a", "include(\":a\", \":c\")\n")
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	if got := settingsMemoModTime(t, path); got.Equal(past) {
		t.Fatal("a run that stored a new parse did not rewrite the memo")
	}
	past = backdateSettingsMemo(t, path)
	if err := SavePersistedSettings(path); err != nil {
		t.Fatal(err)
	}
	if got := settingsMemoModTime(t, path); !got.Equal(past) {
		t.Fatal("a second save with nothing new rewrote the memo")
	}

	// A save to another path still writes.
	other := filepath.Join(t.TempDir(), "settings-memo.gob")
	if err := SavePersistedSettings(other); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("a save to a new path wrote nothing: %v", err)
	}
}
