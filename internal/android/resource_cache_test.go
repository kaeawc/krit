package android

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/cacheutil"
)

const sampleValuesXML = `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="hello">Hello</string>
    <string name="world" translatable="false">World</string>
    <string name="fmt" formatted="false">Weird %{var}</string>
    <color name="primary">#FF0000</color>
    <dimen name="pad">16dp</dimen>
    <integer name="count">7</integer>
    <bool name="flag">true</bool>
    <string-array name="fruits">
        <item>apple</item>
        <item>banana</item>
    </string-array>
    <plurals name="items">
        <item quantity="one">%d item</item>
        <item quantity="other">%d items</item>
    </plurals>
    <style name="AppTheme" parent="Theme.Material">
        <item name="colorPrimary">@color/primary</item>
    </style>
</resources>
`

const sampleColorsXML = `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <color name="accent">#00FF00</color>
    <color name="background">#FFFFFF</color>
</resources>
`

const sampleLayoutXML = `<?xml version="1.0" encoding="utf-8"?>
<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:orientation="vertical"
    android:layout_width="match_parent"
    android:layout_height="match_parent">
    <TextView android:id="@+id/title"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
</LinearLayout>
`

const changedLayoutXML = `<?xml version="1.0" encoding="utf-8"?>
<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:orientation="vertical"
    android:layout_width="match_parent"
    android:layout_height="match_parent">
    <TextView android:id="@+id/changed_title"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
</LinearLayout>
`

const sampleDrawableSelectorXML = `<?xml version="1.0" encoding="utf-8"?>
<selector xmlns:android="http://schemas.android.com/apk/res/android">
    <item android:state_pressed="true" android:drawable="@drawable/button_pressed" />
    <item android:drawable="@drawable/button_default" />
</selector>
`

const changedDrawableSelectorXML = `<?xml version="1.0" encoding="utf-8"?>
<selector xmlns:android="http://schemas.android.com/apk/res/android">
    <item android:state_checked="true" android:drawable="@drawable/button_checked" />
    <item android:drawable="@drawable/button_default" />
</selector>
`

func writeSampleValuesDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	valuesDir := filepath.Join(dir, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values: %v", err)
	}
	if err := os.WriteFile(filepath.Join(valuesDir, "strings.xml"), []byte(sampleValuesXML), 0o644); err != nil {
		t.Fatalf("write strings.xml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(valuesDir, "colors.xml"), []byte(sampleColorsXML), 0o644); err != nil {
		t.Fatalf("write colors.xml: %v", err)
	}
	return valuesDir
}

func writeSampleLayoutDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	layoutDir := filepath.Join(dir, "layout")
	if err := os.MkdirAll(layoutDir, 0o755); err != nil {
		t.Fatalf("mkdir layout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(layoutDir, "main.xml"), []byte(sampleLayoutXML), 0o644); err != nil {
		t.Fatalf("write main.xml: %v", err)
	}
	return layoutDir
}

func writeSampleDrawableDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	drawableDir := filepath.Join(dir, "drawable")
	if err := os.MkdirAll(drawableDir, 0o755); err != nil {
		t.Fatalf("mkdir drawable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(drawableDir, "button.xml"), []byte(sampleDrawableSelectorXML), 0o644); err != nil {
		t.Fatalf("write button.xml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(drawableDir, "logo.png"), []byte("png-bytes"), 0o644); err != nil {
		t.Fatalf("write logo.png: %v", err)
	}
	return drawableDir
}

// withResourceCache installs a fresh cache rooted at repoDir and
// restores the previous active cache on cleanup.
func withResourceCache(t *testing.T, repoDir string) *ResourceIndexCache {
	t.Helper()
	prev := ActiveResourceIndexCache()
	c, err := NewResourceIndexCache(repoDir)
	if err != nil {
		t.Fatalf("NewResourceIndexCache: %v", err)
	}
	SetActiveResourceIndexCache(c)
	t.Cleanup(func() {
		_ = c.Close()
		SetActiveResourceIndexCache(prev)
	})
	return c
}

// sortStringSlice returns a copy sorted ascending so Drawables /
// ExtraText comparisons don't fail on scan order.
func sortStringSlice(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestResourceIndexCache_RoundTripFindingEquivalence(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)

	// Cold run (no cache)
	prev := ActiveResourceIndexCache()
	SetActiveResourceIndexCache(nil)
	cold, _, err := scanValuesDirIndexKinds(valuesDir, runtime.NumCPU(), ValuesScanAll, nil)
	if err != nil {
		t.Fatalf("cold scan: %v", err)
	}
	SetActiveResourceIndexCache(prev)

	// Prime cache
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	warm1, _, err := scanValuesDirIndexKinds(valuesDir, runtime.NumCPU(), ValuesScanAll, nil)
	if err != nil {
		t.Fatalf("prime scan: %v", err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime scan: %v", err)
	}
	if s := cache.Stats(); s.Hits != 0 || s.Misses != 1 {
		t.Errorf("after prime: hits=%d misses=%d (want 0/1)", s.Hits, s.Misses)
	}

	// Warm hit
	warm2, _, err := scanValuesDirIndexKinds(valuesDir, runtime.NumCPU(), ValuesScanAll, nil)
	if err != nil {
		t.Fatalf("warm scan: %v", err)
	}
	if s := cache.Stats(); s.Hits != 1 || s.Misses != 1 {
		t.Errorf("after warm hit: hits=%d misses=%d (want 1/1)", s.Hits, s.Misses)
	}
	assertAnyResourceCacheEntryZstd(t, cache)

	// Normalize slice order for comparison (maps are map-order already).
	normalize := func(r *ResourceIndex) {
		r.Drawables = sortStringSlice(r.Drawables)
	}
	normalize(cold)
	normalize(warm1)
	normalize(warm2)

	if !reflect.DeepEqual(cold.Strings, warm2.Strings) {
		t.Errorf("Strings drift cold vs warm:\n cold=%#v\n warm=%#v", cold.Strings, warm2.Strings)
	}
	if !reflect.DeepEqual(cold.StringsLocation, warm2.StringsLocation) {
		t.Errorf("StringsLocation drift (position info must round-trip):\n cold=%#v\n warm=%#v",
			cold.StringsLocation, warm2.StringsLocation)
	}
	if !reflect.DeepEqual(cold.Colors, warm2.Colors) {
		t.Errorf("Colors drift: cold=%v warm=%v", cold.Colors, warm2.Colors)
	}
	if !reflect.DeepEqual(cold.Dimensions, warm2.Dimensions) {
		t.Errorf("Dimensions drift: cold=%v warm=%v", cold.Dimensions, warm2.Dimensions)
	}
	if !reflect.DeepEqual(cold.Integers, warm2.Integers) {
		t.Errorf("Integers drift: cold=%v warm=%v", cold.Integers, warm2.Integers)
	}
	if !reflect.DeepEqual(cold.Booleans, warm2.Booleans) {
		t.Errorf("Booleans drift: cold=%v warm=%v", cold.Booleans, warm2.Booleans)
	}
	if !reflect.DeepEqual(cold.StringArrays, warm2.StringArrays) {
		t.Errorf("StringArrays drift: cold=%v warm=%v", cold.StringArrays, warm2.StringArrays)
	}
	if !reflect.DeepEqual(cold.Plurals, warm2.Plurals) {
		t.Errorf("Plurals drift: cold=%v warm=%v", cold.Plurals, warm2.Plurals)
	}
	if !reflect.DeepEqual(cold.StringsNonTranslate, warm2.StringsNonTranslate) {
		t.Errorf("StringsNonTranslate drift: cold=%v warm=%v",
			cold.StringsNonTranslate, warm2.StringsNonTranslate)
	}
	if !reflect.DeepEqual(cold.StringsNonFormatted, warm2.StringsNonFormatted) {
		t.Errorf("StringsNonFormatted drift: cold=%v warm=%v",
			cold.StringsNonFormatted, warm2.StringsNonFormatted)
	}
	if len(cold.Styles) != len(warm2.Styles) {
		t.Errorf("Styles count drift: cold=%d warm=%d", len(cold.Styles), len(warm2.Styles))
	}
	for name, s := range cold.Styles {
		w := warm2.Styles[name]
		if w == nil {
			t.Errorf("Styles[%q] missing on warm", name)
			continue
		}
		if s.Name != w.Name || s.Parent != w.Parent || !reflect.DeepEqual(s.Items, w.Items) {
			t.Errorf("Styles[%q] drift: cold=%#v warm=%#v", name, s, w)
		}
	}
}

func TestResourceIndexCache_LayoutRoundTripFindingEquivalence(t *testing.T) {
	layoutDir := writeSampleLayoutDir(t)

	prev := ActiveResourceIndexCache()
	SetActiveResourceIndexCache(nil)
	cold := newResourceIndex()
	if err := cold.scanLayoutDir(layoutDir, runtime.NumCPU(), nil); err != nil {
		t.Fatalf("cold scan: %v", err)
	}
	SetActiveResourceIndexCache(prev)

	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	warm1 := newResourceIndex()
	if err := warm1.scanLayoutDir(layoutDir, runtime.NumCPU(), nil); err != nil {
		t.Fatalf("prime scan: %v", err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime scan: %v", err)
	}
	if s := cache.Stats(); s.Hits != 0 || s.Misses != 1 {
		t.Errorf("after prime: hits=%d misses=%d (want 0/1)", s.Hits, s.Misses)
	}

	warm2 := newResourceIndex()
	if err := warm2.scanLayoutDir(layoutDir, runtime.NumCPU(), nil); err != nil {
		t.Fatalf("warm scan: %v", err)
	}
	if s := cache.Stats(); s.Hits != 1 || s.Misses != 1 {
		t.Errorf("after warm hit: hits=%d misses=%d (want 1/1)", s.Hits, s.Misses)
	}

	if !reflect.DeepEqual(cold.Layouts, warm2.Layouts) {
		t.Errorf("Layouts drift cold vs warm:\n cold=%#v\n warm=%#v", cold.Layouts, warm2.Layouts)
	}
	if !reflect.DeepEqual(cold.LayoutConfigs, warm2.LayoutConfigs) {
		t.Errorf("LayoutConfigs drift cold vs warm:\n cold=%#v\n warm=%#v", cold.LayoutConfigs, warm2.LayoutConfigs)
	}
	if !reflect.DeepEqual(cold.IDs, warm2.IDs) {
		t.Errorf("IDs drift cold vs warm: cold=%#v warm=%#v", cold.IDs, warm2.IDs)
	}
}

func TestResourceIndexCache_DrawableRoundTripFindingEquivalence(t *testing.T) {
	drawableDir := writeSampleDrawableDir(t)

	prev := ActiveResourceIndexCache()
	SetActiveResourceIndexCache(nil)
	cold := newResourceIndex()
	cold.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	SetActiveResourceIndexCache(prev)

	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	warm1 := newResourceIndex()
	warm1.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime scan: %v", err)
	}
	if s := cache.Stats(); s.Hits != 0 || s.Misses != 1 {
		t.Errorf("after prime: hits=%d misses=%d (want 0/1)", s.Hits, s.Misses)
	}

	warm2 := newResourceIndex()
	warm2.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	if s := cache.Stats(); s.Hits != 1 || s.Misses != 1 {
		t.Errorf("after warm hit: hits=%d misses=%d (want 1/1)", s.Hits, s.Misses)
	}

	if !reflect.DeepEqual(sortStringSlice(cold.Drawables), sortStringSlice(warm2.Drawables)) {
		t.Errorf("Drawables drift cold vs warm: cold=%#v warm=%#v", cold.Drawables, warm2.Drawables)
	}
	if !reflect.DeepEqual(cold.DrawableSelectors, warm2.DrawableSelectors) {
		t.Errorf("DrawableSelectors drift cold vs warm:\n cold=%#v\n warm=%#v", cold.DrawableSelectors, warm2.DrawableSelectors)
	}
}

func TestResourceIndexCache_HasWritesExcludesReadHits(t *testing.T) {
	repo := t.TempDir()
	fingerprint := strings.Repeat("a", 64)
	idx := newResourceIndex()
	idx.Strings["hello"] = "Hello"

	cache, err := NewResourceIndexCache(repo)
	if err != nil {
		t.Fatalf("NewResourceIndexCache: %v", err)
	}
	if err := cache.SaveAsync(fingerprint, ValuesScanAll, "res", idx); err != nil {
		t.Fatalf("SaveAsync: %v", err)
	}
	if !cache.HasWrites() {
		t.Fatal("expected async save to record cache writes")
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	fresh, err := NewResourceIndexCache(repo)
	if err != nil {
		t.Fatalf("NewResourceIndexCache fresh: %v", err)
	}
	if _, ok := fresh.Load(fingerprint, ValuesScanAll, "res"); !ok {
		t.Fatal("expected cache hit")
	}
	if fresh.HasWrites() {
		t.Fatal("read-only cache hit should not require a full close flush")
	}
	if err := fresh.CloseIdle(); err != nil {
		t.Fatalf("CloseIdle: %v", err)
	}
}

func assertAnyResourceCacheEntryZstd(t *testing.T, cache *ResourceIndexCache) {
	t.Helper()
	var checked bool
	err := filepath.WalkDir(cache.entriesDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || filepath.Ext(path) != resourceCacheExt || checked {
			return nil //nolint:nilerr // Walk callback skip-and-continue: per-entry error means skip this entry
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read resource cache entry: %v", err)
		}
		if !cacheutil.IsZstdFrame(data) {
			t.Fatalf("resource cache entry is not zstd-framed: %x", data[:min(4, len(data))])
		}
		checked = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk resource cache entries: %v", err)
	}
	if !checked {
		t.Fatal("expected at least one resource cache entry")
	}
}

func TestResourceIndexCache_InvalidatesOnFileChange(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatalf("prime: %v", err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime: %v", err)
	}
	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatalf("warm1: %v", err)
	}
	if s := cache.Stats(); s.Hits != 1 {
		t.Fatalf("warm1 hits: got %d want 1", s.Hits)
	}

	// Mutate one file — fingerprint changes → must miss.
	mutated := `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="hello">CHANGED</string>
</resources>
`
	if err := os.WriteFile(filepath.Join(valuesDir, "strings.xml"), []byte(mutated), 0o644); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	idx, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil)
	if err != nil {
		t.Fatalf("after-mutate: %v", err)
	}
	if got := idx.Strings["hello"]; got != "CHANGED" {
		t.Errorf("Strings[hello] after mutation = %q want CHANGED (stale cache served)", got)
	}
	if s := cache.Stats(); s.Misses != 2 {
		t.Errorf("after mutation expected misses=2 (prime + post-mutate), got %d", s.Misses)
	}
}

func TestResourceIndexCache_LayoutInvalidatesOnFileChange(t *testing.T) {
	layoutDir := writeSampleLayoutDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	idx := newResourceIndex()
	if err := idx.scanLayoutDir(layoutDir, 2, nil); err != nil {
		t.Fatalf("prime: %v", err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime: %v", err)
	}
	warm := newResourceIndex()
	if err := warm.scanLayoutDir(layoutDir, 2, nil); err != nil {
		t.Fatalf("warm1: %v", err)
	}
	if s := cache.Stats(); s.Hits != 1 {
		t.Fatalf("warm1 hits: got %d want 1", s.Hits)
	}

	if err := os.WriteFile(filepath.Join(layoutDir, "main.xml"), []byte(changedLayoutXML), 0o644); err != nil {
		t.Fatalf("mutate layout: %v", err)
	}
	after := newResourceIndex()
	if err := after.scanLayoutDir(layoutDir, 2, nil); err != nil {
		t.Fatalf("after-mutate: %v", err)
	}
	if !after.IDs["changed_title"] {
		t.Fatalf("changed layout id missing after mutation; IDs=%#v", after.IDs)
	}
	if after.IDs["title"] {
		t.Fatalf("stale layout id served from cache after mutation; IDs=%#v", after.IDs)
	}
	if s := cache.Stats(); s.Misses != 2 {
		t.Errorf("after mutation expected misses=2 (prime + post-mutate), got %d", s.Misses)
	}
}

func TestResourceIndexCache_DrawableInvalidatesOnSelectorChange(t *testing.T) {
	drawableDir := writeSampleDrawableDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	idx := newResourceIndex()
	idx.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime: %v", err)
	}
	warm := newResourceIndex()
	warm.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	if s := cache.Stats(); s.Hits != 1 {
		t.Fatalf("warm1 hits: got %d want 1", s.Hits)
	}

	if err := os.WriteFile(filepath.Join(drawableDir, "button.xml"), []byte(changedDrawableSelectorXML), 0o644); err != nil {
		t.Fatalf("mutate selector: %v", err)
	}
	after := newResourceIndex()
	after.scanDrawableDir(drawableDir, runtime.NumCPU(), nil)
	items := after.DrawableSelectors["button"]
	if len(items) == 0 {
		t.Fatalf("selector metadata missing after mutation: %#v", after.DrawableSelectors)
	}
	if _, ok := items[0].StateAttrs["android:state_checked"]; !ok {
		t.Fatalf("changed selector state missing after mutation: %#v", items[0].StateAttrs)
	}
	if _, ok := items[0].StateAttrs["android:state_pressed"]; ok {
		t.Fatalf("stale selector state served from cache after mutation: %#v", items[0].StateAttrs)
	}
	if s := cache.Stats(); s.Misses != 2 {
		t.Errorf("after mutation expected misses=2 (prime + post-mutate), got %d", s.Misses)
	}
}

func TestResourceIndexCache_InvalidatesOnNewFile(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatalf("prime: %v", err)
	}

	// Adding a new values XML must shift the fingerprint.
	extra := `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <color name="late_add">#123456</color>
</resources>
`
	if err := os.WriteFile(filepath.Join(valuesDir, "late.xml"), []byte(extra), 0o644); err != nil {
		t.Fatalf("add file: %v", err)
	}
	idx, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil)
	if err != nil {
		t.Fatalf("post-add: %v", err)
	}
	if got := idx.Colors["late_add"]; got != "#123456" {
		t.Errorf("new file Colors[late_add] = %q want #123456 (stale cache?)", got)
	}
	if s := cache.Stats(); s.Misses != 2 {
		t.Errorf("adding a file must miss; got misses=%d", s.Misses)
	}
}

func TestResourceIndexCache_KindMaskInKey(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatalf("scan all: %v", err)
	}
	// Different kinds mask → should miss, not reuse the all-kinds entry.
	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanStrings, nil); err != nil {
		t.Fatalf("scan strings: %v", err)
	}
	if s := cache.Stats(); s.Hits != 0 || s.Misses != 2 {
		t.Errorf("kind-separated keys expected hits=0 misses=2, got hits=%d misses=%d",
			s.Hits, s.Misses)
	}
}

func TestResourceIndexCache_SaveAsyncFlushesClonedIndex(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	files, err := readValuesDirFiles(valuesDir, 2, nil)
	if err != nil {
		t.Fatalf("readValuesDirFiles: %v", err)
	}
	fingerprint := computeValuesDirFingerprint(valuesDir, ValuesScanAll, files)
	idx := newResourceIndex()
	idx.Strings["hello"] = "Hello"
	idx.Styles["Theme"] = &Style{Items: map[string]string{"colorPrimary": "@color/primary"}}

	if err := cache.SaveAsync(fingerprint, ValuesScanAll, valuesDir, idx); err != nil {
		t.Fatalf("SaveAsync: %v", err)
	}
	idx.Strings["hello"] = "MUTATED"
	idx.Styles["Theme"].Items["colorPrimary"] = "@color/mutated"
	if err := cache.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got, ok := cache.Load(fingerprint, ValuesScanAll, valuesDir)
	if !ok {
		t.Fatal("expected flushed async cache hit")
	}
	if got.Strings["hello"] != "Hello" {
		t.Fatalf("cached string = %q, want original clone", got.Strings["hello"])
	}
	if got.Styles["Theme"].Items["colorPrimary"] != "@color/primary" {
		t.Fatalf("cached style item = %q, want original clone", got.Styles["Theme"].Items["colorPrimary"])
	}
}

func TestResourceIndexCache_ResDirInKey(t *testing.T) {
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	// Two temp dirs with identical content → different resDir → distinct keys.
	make := func() string {
		d := t.TempDir()
		values := filepath.Join(d, "values")
		_ = os.MkdirAll(values, 0o755)
		_ = os.WriteFile(filepath.Join(values, "strings.xml"), []byte(sampleValuesXML), 0o644)
		return values
	}
	a, b := make(), make()
	if _, _, err := scanValuesDirIndexKinds(a, 2, ValuesScanAll, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := scanValuesDirIndexKinds(b, 2, ValuesScanAll, nil); err != nil {
		t.Fatal(err)
	}
	if s := cache.Stats(); s.Misses != 2 {
		t.Errorf("identical content in different dirs must key separately (StringsLocation paths differ); got misses=%d", s.Misses)
	}
}

func TestResourceIndexCache_ClearWipesEntries(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	cache := withResourceCache(t, repo)

	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("Close after prime: %v", err)
	}
	if s := cache.Stats(); s.Entries == 0 {
		t.Fatalf("expected non-zero entries after prime, got %d", s.Entries)
	}
	if err := cache.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if s := cache.Stats(); s.Entries != 0 {
		t.Errorf("Clear should zero entries, got %d", s.Entries)
	}
	// A post-Clear scan must miss.
	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatal(err)
	}
	// 1 prime-miss + 1 post-clear miss = 2 total misses; hits stays 0.
	if s := cache.Stats(); s.Hits != 0 {
		t.Errorf("Clear did not invalidate on-disk entries; hits=%d", s.Hits)
	}
}

func TestClearResourceIndexCache_RegisteredClearsDir(t *testing.T) {
	valuesDir := writeSampleValuesDir(t)
	repo := t.TempDir()
	_ = withResourceCache(t, repo)
	if _, _, err := scanValuesDirIndexKinds(valuesDir, 2, ValuesScanAll, nil); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(repo, ".krit", resourceCacheDirName)
	if _, err := os.Stat(cacheDir); err != nil {
		t.Fatalf("cache dir missing after prime: %v", err)
	}
	if err := ClearResourceIndexCache(repo); err != nil {
		t.Fatalf("ClearResourceIndexCache: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Errorf("cache dir not removed: %v", err)
	}
}

func TestComputeValuesDirFingerprint_StableAndSensitive(t *testing.T) {
	f := []valuesDirFile{
		{path: "/r/values/a.xml", content: []byte("a")},
		{path: "/r/values/b.xml", content: []byte("b")},
	}
	base := computeValuesDirFingerprint("/r/values", ValuesScanAll, f)
	if base == "" {
		t.Fatal("empty fingerprint")
	}
	// Same inputs → same fingerprint.
	if again := computeValuesDirFingerprint("/r/values", ValuesScanAll, f); again != base {
		t.Errorf("unstable: %q vs %q", base, again)
	}
	// Different resDir.
	if diff := computeValuesDirFingerprint("/r/values-night", ValuesScanAll, f); diff == base {
		t.Error("resDir change did not shift fingerprint")
	}
	// Different kinds.
	if diff := computeValuesDirFingerprint("/r/values", ValuesScanStrings, f); diff == base {
		t.Error("kinds change did not shift fingerprint")
	}
	// Different content.
	f2 := []valuesDirFile{
		{path: "/r/values/a.xml", content: []byte("a")},
		{path: "/r/values/b.xml", content: []byte("b2")},
	}
	if diff := computeValuesDirFingerprint("/r/values", ValuesScanAll, f2); diff == base {
		t.Error("content change did not shift fingerprint")
	}
	// Added file.
	f3 := append(append([]valuesDirFile(nil), f...), valuesDirFile{path: "/r/values/c.xml", content: []byte("c")})
	if diff := computeValuesDirFingerprint("/r/values", ValuesScanAll, f3); diff == base {
		t.Error("new file did not shift fingerprint")
	}
}

func TestComputeLayoutDirFingerprint_StableAndSensitive(t *testing.T) {
	f := []layoutDirFile{
		{name: "a", path: "/r/layout/a.xml", content: []byte("a")},
		{name: "b", path: "/r/layout/b.xml", content: []byte("b")},
	}
	base := computeLayoutDirFingerprint("/r/layout", f)
	if base == "" {
		t.Fatal("empty fingerprint")
	}
	if again := computeLayoutDirFingerprint("/r/layout", f); again != base {
		t.Errorf("unstable: %q vs %q", base, again)
	}
	if diff := computeLayoutDirFingerprint("/r/layout-land", f); diff == base {
		t.Error("dir change did not shift fingerprint")
	}
	f2 := []layoutDirFile{
		{name: "a", path: "/r/layout/a.xml", content: []byte("a")},
		{name: "b", path: "/r/layout/b.xml", content: []byte("b2")},
	}
	if diff := computeLayoutDirFingerprint("/r/layout", f2); diff == base {
		t.Error("content change did not shift fingerprint")
	}
	f3 := append(append([]layoutDirFile(nil), f...), layoutDirFile{name: "c", path: "/r/layout/c.xml", content: []byte("c")})
	if diff := computeLayoutDirFingerprint("/r/layout", f3); diff == base {
		t.Error("new file did not shift fingerprint")
	}
	valuesShape := []valuesDirFile{
		{path: "/r/layout/a.xml", content: []byte("a")},
		{path: "/r/layout/b.xml", content: []byte("b")},
	}
	if diff := computeValuesDirFingerprint("/r/layout", ValuesScanNone, valuesShape); diff == base {
		t.Error("layout and values fingerprints should not share key space")
	}
}

func TestComputeDrawableDirFingerprint_StableAndSensitive(t *testing.T) {
	f := []drawableDirFile{
		{name: "a", path: "/r/drawable/a.xml", ext: ".xml", content: []byte("a")},
		{name: "b", path: "/r/drawable/b.png", ext: ".png"},
	}
	base := computeDrawableDirFingerprint("/r/drawable", f)
	if base == "" {
		t.Fatal("empty fingerprint")
	}
	if again := computeDrawableDirFingerprint("/r/drawable", f); again != base {
		t.Errorf("unstable: %q vs %q", base, again)
	}
	if diff := computeDrawableDirFingerprint("/r/drawable-night", f); diff == base {
		t.Error("dir change did not shift fingerprint")
	}
	f2 := []drawableDirFile{
		{name: "a", path: "/r/drawable/a.xml", ext: ".xml", content: []byte("a2")},
		{name: "b", path: "/r/drawable/b.png", ext: ".png"},
	}
	if diff := computeDrawableDirFingerprint("/r/drawable", f2); diff == base {
		t.Error("xml content change did not shift fingerprint")
	}
	f3 := append(append([]drawableDirFile(nil), f...), drawableDirFile{name: "c", path: "/r/drawable/c.webp", ext: ".webp"})
	if diff := computeDrawableDirFingerprint("/r/drawable", f3); diff == base {
		t.Error("new file did not shift fingerprint")
	}
	layoutShape := []layoutDirFile{
		{name: "a", path: "/r/drawable/a.xml", content: []byte("a")},
	}
	if diff := computeLayoutDirFingerprint("/r/drawable", layoutShape); diff == base {
		t.Error("drawable and layout fingerprints should not share key space")
	}
}

func TestResourceIndexCache_MissesAcrossBuilds(t *testing.T) {
	repo := t.TempDir()
	open := func() *ResourceIndexCache {
		c, err := NewResourceIndexCache(repo)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	idx := &ResourceIndex{}

	buildid.OverrideTokenForTest(t, "rev:build-a")
	if err := open().Save("fp", 0, "", idx); err != nil {
		t.Fatal(err)
	}
	if _, ok := open().Load("fp", 0, ""); !ok {
		t.Fatal("same build must hit")
	}
	buildid.OverrideTokenForTest(t, "rev:build-b")
	if _, ok := open().Load("fp", 0, ""); ok {
		t.Fatal("an index written by another build must miss: the resource parser may have changed")
	}
}

// TestResourceIndexCache_TornEntryIsMiss covers an entry damaged by a crash
// (cache writes skip fsync): empty, truncated, zero-filled, or garbage entries
// must be misses.
func TestResourceIndexCache_TornEntryIsMiss(t *testing.T) {
	repo := t.TempDir()
	fingerprint := strings.Repeat("b", 64)
	idx := newResourceIndex()
	idx.Strings["hello"] = "Hello"
	cache, err := NewResourceIndexCache(repo)
	if err != nil {
		t.Fatalf("NewResourceIndexCache: %v", err)
	}
	defer cache.Close()
	if err := cache.Save(fingerprint, ValuesScanAll, "res", idx); err != nil {
		t.Fatalf("Save: %v", err)
	}
	entry := cache.entryPath(fingerprint)
	valid, err := os.ReadFile(entry)
	if err != nil {
		t.Fatalf("read entry: %v", err)
	}
	if _, ok := cache.Load(fingerprint, ValuesScanAll, "res"); !ok {
		t.Fatal("valid entry did not load")
	}
	for name, damaged := range map[string][]byte{
		"empty":       {},
		"truncated":   valid[:len(valid)/2],
		"zero-filled": make([]byte, len(valid)),
		"garbage":     []byte("not a zstd gob payload"),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(entry, damaged, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, ok := cache.Load(fingerprint, ValuesScanAll, "res"); ok {
				t.Fatal("damaged entry loaded as a hit")
			}
		})
	}
}
