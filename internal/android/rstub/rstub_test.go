package rstub

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureRes writes a res tree that declares at least one resource of every
// type the stub supports.
func fixtureRes(t *testing.T, res string) {
	t.Helper()
	writeFile(t, filepath.Join(res, "values", "values.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Demo</string>
    <string name="greeting.title">Hi</string>
    <color name="brand_blue">#00f</color>
    <dimen name="gap-small">4dp</dimen>
    <style name="Theme.Demo.Dark" parent="Theme.Base"/>
    <bool name="is_tablet">false</bool>
    <integer name="max_items">3</integer>
    <fraction name="half">50%</fraction>
    <string-array name="planets"><item>a</item></string-array>
    <integer-array name="sizes"><item>1</item></integer-array>
    <array name="icons"><item>@drawable/ic_star</item></array>
    <plurals name="songs"><item quantity="one">one</item></plurals>
    <item type="id" name="declared_id"/>
    <id name="other_id"/>
    <item name="aliased_layout" type="layout">@layout/activity_main</item>
    <attr name="cornerSize" format="dimension"/>
    <attr name="mode">
        <enum name="mode_fast" value="0"/>
        <flag name="mode_slow" value="1"/>
    </attr>
    <declare-styleable name="FancyView">
        <attr name="cornerSize"/>
        <attr name="tint" format="color"/>
        <attr name="android:text"/>
    </declare-styleable>
    <declare-styleable name="Fancy.Child"/>
    <public name="app_name" type="string"/>
    <eat-comment/>
</resources>
`)
	writeFile(t, filepath.Join(res, "values-de", "strings.xml"), `<resources><string name="de_only">x</string></resources>`)
	writeFile(t, filepath.Join(res, "layout", "activity_main.xml"), `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/root">
    <TextView android:id="@+id/title.text" />
    <TextView android:layout_below="@id/root" />
</LinearLayout>`)
	writeFile(t, filepath.Join(res, "layout-land", "activity_main.xml"), `<FrameLayout xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/land_root"/>`)
	writeFile(t, filepath.Join(res, "menu", "main_menu.xml"), `<menu xmlns:android="http://schemas.android.com/apk/res/android"><item android:id="@+id/action_share"/></menu>`)
	writeFile(t, filepath.Join(res, "navigation", "nav_graph.xml"), `<navigation xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/nav"><fragment android:id="@+id/home"/></navigation>`)
	writeFile(t, filepath.Join(res, "drawable", "ic_star.xml"), `<vector/>`)
	writeFile(t, filepath.Join(res, "drawable-hdpi", "bg_tile.9.png"), "png")
	writeFile(t, filepath.Join(res, "mipmap-xxhdpi", "ic_launcher.png"), "png")
	writeFile(t, filepath.Join(res, "raw", "intro.mp3"), "mp3")
	writeFile(t, filepath.Join(res, "raw", "data.xml"), `<x a="@+id/not_an_id"/>`)
	writeFile(t, filepath.Join(res, "xml", "prefs.xml"), `<PreferenceScreen/>`)
	writeFile(t, filepath.Join(res, "anim", "fade_in.xml"), `<alpha/>`)
	writeFile(t, filepath.Join(res, "animator", "flip.xml"), `<set/>`)
	writeFile(t, filepath.Join(res, "color", "text_state.xml"), `<selector/>`)
	writeFile(t, filepath.Join(res, "font", "brand_sans.ttf"), "ttf")
	writeFile(t, filepath.Join(res, "transition", "slide.xml"), `<transitionSet/>`)
	writeFile(t, filepath.Join(res, "interpolator", "ease.xml"), `<pathInterpolator/>`)
	writeFile(t, filepath.Join(res, "unknown", "skip.xml"), `<x/>`)
}

func TestJavaSourceCoversEveryResourceType(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	fixtureRes(t, res)
	got := string(JavaSource("com.example.demo", Collect([]string{res})))

	want := map[string][]string{
		"string":       {"app_name", "greeting_title", "de_only"},
		"color":        {"brand_blue", "text_state"},
		"dimen":        {"gap_small"},
		"style":        {"Theme_Demo_Dark"},
		"bool":         {"is_tablet"},
		"integer":      {"max_items"},
		"fraction":     {"half"},
		"array":        {"planets", "sizes", "icons"},
		"plurals":      {"songs"},
		"id":           {"declared_id", "other_id", "root", "title_text", "land_root", "action_share", "nav", "home", "mode_fast", "mode_slow"},
		"layout":       {"activity_main", "aliased_layout"},
		"attr":         {"cornerSize", "mode", "tint"},
		"menu":         {"main_menu"},
		"navigation":   {"nav_graph"},
		"drawable":     {"ic_star", "bg_tile"},
		"mipmap":       {"ic_launcher"},
		"raw":          {"intro", "data"},
		"xml":          {"prefs"},
		"anim":         {"fade_in"},
		"animator":     {"flip"},
		"font":         {"brand_sans"},
		"transition":   {"slide"},
		"interpolator": {"ease"},
	}
	for typ, names := range want {
		body := nestedClass(t, got, typ)
		for _, name := range names {
			if !strings.Contains(body, "public static int "+name+";") {
				t.Errorf("R.%s lacks %s:\n%s", typ, name, body)
			}
		}
	}
	styleable := nestedClass(t, got, "styleable")
	for _, field := range []string{
		"public static int[] FancyView;",
		"public static int FancyView_android_text;",
		"public static int FancyView_cornerSize;",
		"public static int FancyView_tint;",
		"public static int[] Fancy_Child;",
	} {
		if !strings.Contains(styleable, field) {
			t.Errorf("R.styleable lacks %q:\n%s", field, styleable)
		}
	}
	for _, absent := range []string{"not_an_id", "class unknown", "class public", "skip"} {
		if strings.Contains(got, absent) {
			t.Errorf("stub declares %q:\n%s", absent, got)
		}
	}
	if strings.Contains(nestedClass(t, got, "attr"), "android_text") {
		t.Errorf("an android: attribute must not become R.attr:\n%s", got)
	}
	if !strings.HasPrefix(strings.SplitN(got, "\n", 2)[1], "package com.example.demo;") {
		t.Errorf("stub package:\n%s", got)
	}
}

// nestedClass returns the body of R's nested class typ.
func nestedClass(t *testing.T, src, typ string) string {
	t.Helper()
	start := strings.Index(src, "public static final class "+typ+" {")
	if start < 0 {
		t.Fatalf("R has no nested class %s:\n%s", typ, src)
	}
	end := strings.Index(src[start:], "\n    }\n")
	return src[start : start+end]
}

func TestJavaSourceIsDeterministic(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	fixtureRes(t, res)
	first := JavaSource("a.b", Collect([]string{res}))
	for range 5 {
		memoMu.Lock()
		memo = map[string]memoEntry{}
		memoMu.Unlock()
		if again := JavaSource("a.b", Collect([]string{res})); string(again) != string(first) {
			t.Fatalf("stub differs between runs:\n%s\n---\n%s", first, again)
		}
	}
}

func TestMergeAddsDependencyResources(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "app", "res")
	dep := filepath.Join(dir, "lib", "res")
	writeFile(t, filepath.Join(own, "values", "strings.xml"), `<resources><string name="own">x</string><declare-styleable name="Shared"><attr name="a"/></declare-styleable></resources>`)
	writeFile(t, filepath.Join(dep, "values", "strings.xml"), `<resources><string name="from_lib">y</string><declare-styleable name="Shared"><attr name="b"/></declare-styleable></resources>`)
	symbols := Collect([]string{own})
	symbols.Merge(Collect([]string{dep}))
	got := string(JavaSource("app", symbols))
	for _, field := range []string{"int own;", "int from_lib;", "int Shared_a;", "int Shared_b;"} {
		if !strings.Contains(got, field) {
			t.Errorf("merged stub lacks %q:\n%s", field, got)
		}
	}
}

func TestCollectRereadsAnEditedDirectory(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	path := filepath.Join(res, "values", "strings.xml")
	writeFile(t, path, `<resources><string name="before">x</string></resources>`)
	if got := string(JavaSource("p", Collect([]string{res}))); !strings.Contains(got, "int before;") {
		t.Fatalf("first collect:\n%s", got)
	}
	writeFile(t, path, `<resources><string name="after_edit">x</string></resources>`)
	got := string(JavaSource("p", Collect([]string{res})))
	if !strings.Contains(got, "int after_edit;") || strings.Contains(got, "int before;") {
		t.Fatalf("an edited values file must refresh the symbols:\n%s", got)
	}
}

func TestWriteIsContentAddressed(t *testing.T) {
	root := t.TempDir()
	key := ModuleKey("/repo", ":lib")
	first, err := Write(root, key, "com.example", []byte("package com.example;\npublic final class R {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(first, "com", "example", "R.java")); err != nil {
		t.Fatalf("R.java not written under its package: %v", err)
	}
	if filepath.Dir(first) != filepath.Join(root, key) {
		t.Fatalf("stub %s is not under its module's directory", first)
	}
	again, err := Write(root, key, "com.example", []byte("package com.example;\npublic final class R {}\n"))
	if err != nil || again != first {
		t.Fatalf("same content must reuse %s, got %s (%v)", first, again, err)
	}
	changed, err := Write(root, key, "com.example", []byte("package com.example;\npublic final class R { }\n"))
	if err != nil || changed == first {
		t.Fatalf("new content must get a new root, got %s (%v)", changed, err)
	}
}

func backdate(t *testing.T, age time.Duration, paths ...string) {
	t.Helper()
	old := time.Now().Add(-age)
	for _, path := range paths {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	slices.Sort(out)
	return out
}

// Publishing a root removes the module's other roots once they are ten
// minutes old; a younger one may still be compiled by another process. A
// reused root is touched, so it counts as new.
func TestWriteKeepsOneRootPerModuleAfterAGrace(t *testing.T) {
	root := t.TempDir()
	key, other := ModuleKey("/repo", ":lib"), ModuleKey("/repo", ":app")
	otherDir, err := Write(root, other, "com.example.app", []byte("class R {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	backdate(t, time.Hour, otherDir)
	first, err := Write(root, key, "com.example", []byte("class R { int a; }\n"))
	if err != nil {
		t.Fatal(err)
	}
	backdate(t, 61*time.Minute, first)
	second, err := Write(root, key, "com.example", []byte("class R { int b; }\n"))
	if err != nil {
		t.Fatal(err)
	}
	third, err := Write(root, key, "com.example", []byte("class R { int c; }\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Base(second), filepath.Base(third)}
	slices.Sort(want)
	if got := entryNames(t, filepath.Join(root, key)); !slices.Equal(got, want) {
		t.Fatalf("module dir holds %v, want the two roots younger than the grace %v", got, want)
	}

	backdate(t, 61*time.Minute, second, third)
	again, err := Write(root, key, "com.example", []byte("class R { int c; }\n"))
	if err != nil || again != third {
		t.Fatalf("same content must reuse %s, got %s (%v)", third, again, err)
	}
	if got := entryNames(t, filepath.Join(root, key)); !slices.Equal(got, []string{filepath.Base(third)}) {
		t.Fatalf("module dir holds %v, want only the reused %s", got, filepath.Base(third))
	}
	if info, err := os.Stat(third); err != nil || time.Since(info.ModTime()) > time.Minute {
		t.Fatalf("a reused root must be touched: %v %v", info, err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("another module's stub was removed: %v", err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(root, "*.tmp-*")); len(leftovers) != 0 {
		t.Fatalf("write left temporary directories: %v", leftovers)
	}
}

// A module directory nobody published to for 30 days, such as a deleted
// worktree's, is swept; a used one and temporaries are left alone.
func TestSweepModulesDeletesOnlyUnusedModules(t *testing.T) {
	root := t.TempDir()
	unused, err := Write(root, ModuleKey("/gone", ":lib"), "com.example", []byte("class R {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	used, err := Write(root, ModuleKey("/repo", ":lib"), "com.example", []byte("class R {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	reused, err := Write(root, ModuleKey("/repo", ":app"), "com.example.app", []byte("class R {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(root, "abc-def.tmp-1")
	if err := os.MkdirAll(temp, 0o755); err != nil {
		t.Fatal(err)
	}
	backdate(t, 31*24*time.Hour, unused, filepath.Dir(unused), reused, filepath.Dir(reused), temp)
	backdate(t, 29*24*time.Hour, filepath.Dir(used))
	Touch(reused)

	sweepModules(root, time.Now().Add(-staleModuleAge))
	if _, err := os.Stat(filepath.Dir(unused)); !os.IsNotExist(err) {
		t.Errorf("the unused module directory survived: %v", err)
	}
	for _, dir := range []string{used, reused, temp} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s was removed: %v", dir, err)
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(root, "discard.tmp-*")); len(leftovers) != 0 {
		t.Fatalf("sweep left %v", leftovers)
	}

	// The exported sweep runs once per root per process.
	backdate(t, 31*24*time.Hour, filepath.Dir(used))
	SweepModules(root)
	backdate(t, 31*24*time.Hour, filepath.Dir(reused))
	SweepModules(root)
	if _, err := os.Stat(filepath.Dir(used)); !os.IsNotExist(err) {
		t.Errorf("the first SweepModules must sweep: %v", err)
	}
	if _, err := os.Stat(reused); err != nil {
		t.Errorf("a second SweepModules in one process must not sweep: %v", err)
	}
}

func TestWriteRejectsUnsafeNames(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct{ key, namespace string }{
		{ModuleKey("/repo", ":lib"), "../escape"},
		{ModuleKey("/repo", ":lib"), "com.example..R"},
		{ModuleKey("/repo", ":lib"), "1com.example"},
		{"../outside", "com.example"},
	} {
		if dir, err := Write(root, c.key, c.namespace, []byte("x")); err == nil {
			t.Errorf("Write(%q, %q) = %s, want an error", c.key, c.namespace, dir)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("rejected writes left %v", entries)
	}
	for _, ok := range []string{"com.example", "a", "_x.y_2.Z"} {
		if !ValidNamespace(ok) {
			t.Errorf("ValidNamespace(%q) = false", ok)
		}
	}
}

// A writer that died leaves a temporary directory; a write pass deletes it
// once it is an hour old, and keeps a younger one, which may be in use.
func TestSweepTempDeletesOnlyStaleTemporaries(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "abc-def.tmp-1")
	fresh := filepath.Join(root, "abc-def.tmp-2")
	live := filepath.Join(root, ModuleKey("/repo", ":lib"))
	for _, dir := range []string{stale, fresh, live} {
		if err := os.MkdirAll(filepath.Join(dir, "com"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, dir := range []string{stale, live} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	SweepTemp(root)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale temporary survived: %v", err)
	}
	for _, dir := range []string{fresh, live} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s was removed: %v", dir, err)
		}
	}
	// A path another process already removed is not an error.
	discard(root, filepath.Join(root, "gone"))
	if leftovers, _ := filepath.Glob(filepath.Join(root, "discard.tmp-*")); len(leftovers) != 0 {
		t.Fatalf("discard left %v", leftovers)
	}
}

// The parse memo holds one entry per res directory, however often it changes.
func TestCollectMemoHoldsOneEntryPerDirectory(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	path := filepath.Join(res, "values", "strings.xml")
	before := memoSize()
	var prints []string
	for i, name := range []string{"one", "two", "three"} {
		writeFile(t, path, `<resources><string name="`+name+`">x</string></resources>`)
		mtime := time.Now().Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		_, fp := Scan([]string{res})
		prints = append(prints, fp)
	}
	if got := memoSize() - before; got != 1 {
		t.Fatalf("memo grew by %d entries for one directory, want 1", got)
	}
	if prints[0] == prints[1] || prints[1] == prints[2] {
		t.Fatalf("fingerprints must change with each edit: %v", prints)
	}
	if _, again := Scan([]string{res}); again != prints[2] {
		t.Fatalf("an unchanged directory must keep its fingerprint")
	}
}

func TestNamespacePrefersBuildScriptThenManifest(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "build.gradle.kts"), "android {\n    namespace = \"com.example.script\"\n}\n")
	writeFile(t, filepath.Join(dir, "src", "main", "AndroidManifest.xml"), `<manifest package="com.example.manifest"/>`)
	if got, err := Namespace(dir); err != nil || got != "com.example.script" {
		t.Fatalf("Namespace = %q, %v; want the build script's", got, err)
	}
	legacy := t.TempDir()
	writeFile(t, filepath.Join(legacy, "build.gradle"), "android { compileSdk 34 }\n")
	writeFile(t, filepath.Join(legacy, "src", "main", "AndroidManifest.xml"), `<manifest package="com.example.manifest"/>`)
	if got, err := Namespace(legacy); err != nil || got != "com.example.manifest" {
		t.Fatalf("Namespace = %q, %v; want the manifest package", got, err)
	}
	if _, err := Namespace(t.TempDir()); !errors.Is(err, ErrNoNamespace) {
		t.Fatalf("Namespace of a module with neither = %v, want ErrNoNamespace", err)
	}
}

func TestResDirsFollowSourceSetsAndBuildScript(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"src/main/res", "src/debug/res", "extra-res", "src/release/res"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "build.gradle"), "android {\n  sourceSets {\n    main {\n      res.srcDirs += ['extra-res']\n    }\n  }\n}\n")
	got := ResDirs(dir, []string{filepath.Join(dir, "src", "debug", "kotlin"), filepath.Join(dir, "src", "main", "java")}, nil)
	want := []string{filepath.Join(dir, "src", "main", "res"), filepath.Join(dir, "src", "debug", "res"), filepath.Join(dir, "extra-res")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ResDirs = %v, want %v", got, want)
	}
}

// countReads makes readFile count the res files it reads, until the test ends.
func countReads(t *testing.T) *int {
	t.Helper()
	reads := 0
	readFile = func(name string) ([]byte, error) {
		reads++
		return os.ReadFile(name)
	}
	t.Cleanup(func() { readFile = os.ReadFile })
	return &reads
}

// fixNow pins the clock Scan stamps its memo entries with, until the test ends.
func fixNow(t *testing.T, at time.Time) {
	t.Helper()
	now = func() time.Time { return at }
	t.Cleanup(func() { now = time.Now })
}

func setMtime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// A same-size edit that keeps the file's modification time, within the second the memo entry was
// written, still refreshes the symbols and the fingerprint: such a time is not trusted (racy git).
func TestScanRereadsASameSecondSameSizeEdit(t *testing.T) {
	for _, rel := range []string{filepath.Join("values", "strings.xml"), filepath.Join("layout", "screen.xml")} {
		t.Run(filepath.Dir(rel), func(t *testing.T) {
			res := filepath.Join(t.TempDir(), "res")
			path := filepath.Join(res, rel)
			body := func(name string) string {
				if filepath.Dir(rel) == "values" {
					return `<resources><string name="` + name + `">x</string></resources>`
				}
				return `<FrameLayout android:id="@+id/` + name + `"/>`
			}
			second := time.Now().Add(-time.Hour).Truncate(time.Second)
			stamp := second.Add(200 * time.Millisecond)
			fixNow(t, second.Add(700*time.Millisecond))
			writeFile(t, path, body("before"))
			setMtime(t, path, stamp)
			symbols, before := Scan([]string{res})
			if got := string(JavaSource("p", symbols)); !strings.Contains(got, "int before;") {
				t.Fatalf("first scan:\n%s", got)
			}
			writeFile(t, path, body("after_"))
			setMtime(t, path, stamp)
			fixNow(t, second.Add(10*time.Second))
			symbols, after := Scan([]string{res})
			if got := string(JavaSource("p", symbols)); !strings.Contains(got, "int after_;") || strings.Contains(got, "int before;") {
				t.Fatalf("a same-second same-size edit must refresh the symbols:\n%s", got)
			}
			if after == before {
				t.Fatal("a same-second same-size edit must change the fingerprint")
			}
		})
	}
}

// A warm load re-hashes no res file whose size and mtime are unchanged and older than its memo
// entry, and re-hashes a file whose size or mtime changed.
func TestScanTrustsSizeAndMtimeOfOldFiles(t *testing.T) {
	if !ctimeSupported {
		t.Skip("no ctime on this platform, so no file is trusted")
	}
	res := filepath.Join(t.TempDir(), "res")
	values := filepath.Join(res, "values", "strings.xml")
	layout := filepath.Join(res, "layout", "screen.xml")
	writeFile(t, values, `<resources><string name="one">x</string></resources>`)
	writeFile(t, layout, `<FrameLayout android:id="@+id/frame"/>`)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	setMtime(t, values, old)
	setMtime(t, layout, old)
	reads := countReads(t)
	symbols, first := Scan([]string{res})
	if *reads != 2 {
		t.Fatalf("cold scan read %d files, want 2", *reads)
	}
	*reads = 0
	again, second := Scan([]string{res})
	if *reads != 0 {
		t.Fatalf("warm scan of unchanged files read %d files, want 0", *reads)
	}
	if second != first || string(JavaSource("p", again)) != string(JavaSource("p", symbols)) {
		t.Fatal("a warm scan of unchanged files must keep the symbols and the fingerprint")
	}

	// Same mtime, new size.
	writeFile(t, values, `<resources><string name="one_more">x</string></resources>`)
	setMtime(t, values, old)
	*reads = 0
	symbols, sized := Scan([]string{res})
	if *reads != 1 || sized == second || !strings.Contains(string(JavaSource("p", symbols)), "int one_more;") {
		t.Fatalf("a size change: %d reads, want 1, and the new field:\n%s", *reads, JavaSource("p", symbols))
	}

	// Same size, new mtime.
	writeFile(t, layout, `<FrameLayout android:id="@+id/frank"/>`)
	setMtime(t, layout, old.Add(time.Minute))
	*reads = 0
	symbols, timed := Scan([]string{res})
	if *reads != 1 || timed == sized || !strings.Contains(string(JavaSource("p", symbols)), "int frank;") {
		t.Fatalf("an mtime change: %d reads, want 1, and the new field:\n%s", *reads, JavaSource("p", symbols))
	}
}

// A layout that cannot be read keeps its R.layout field, named after the file; only its ids are lost.
func TestCollectKeepsTheFieldOfAnUnreadableLayout(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	res := filepath.Join(t.TempDir(), "res")
	path := filepath.Join(res, "layout", "locked_screen.xml")
	writeFile(t, path, `<FrameLayout android:id="@+id/locked_root"/>`)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("the file system ignores the mode")
	}
	symbols, unreadable := Scan([]string{res})
	got := string(JavaSource("p", symbols))
	if !strings.Contains(got, "int locked_screen;") {
		t.Fatalf("an unreadable layout must keep its R.layout field:\n%s", got)
	}
	if strings.Contains(got, "locked_root") {
		t.Fatalf("an unreadable layout declares no ids:\n%s", got)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	symbols, readable := Scan([]string{res})
	if readable == unreadable || !strings.Contains(string(JavaSource("p", symbols)), "int locked_root;") {
		t.Fatalf("a layout readable again must add its ids and change the fingerprint:\n%s", JavaSource("p", symbols))
	}
}

// AAPT2 declares R.id fields for @+id/ references in values item text, such as a style item.
func TestCollectAddsIDsFromValuesItemText(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	writeFile(t, filepath.Join(res, "values", "styles.xml"), `<resources>
    <style name="Demo"><item name="android:id">@+id/from_style</item></style>
    <item type="id" name="plain_id"/>
    <string name="not_an_id">@id/referenced_only</string>
</resources>`)
	got := string(JavaSource("p", Collect([]string{res})))
	for _, field := range []string{"int Demo;", "int from_style;", "int plain_id;"} {
		if !strings.Contains(got, field) {
			t.Errorf("stub lacks %q:\n%s", field, got)
		}
	}
	if strings.Contains(got, "referenced_only") {
		t.Errorf("@id/ without + declares no id:\n%s", got)
	}
}

// A non-XML file in a values directory declares nothing, and a file whose name is not a Java
// identifier after AGP's mangling declares no field, so the stub stays valid Java.
func TestCollectSkipsValuesNotesAndInvalidFieldNames(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	writeFile(t, filepath.Join(res, "values", "notes.txt"), "not a resource")
	writeFile(t, filepath.Join(res, "values", "README.md"), "# not a resource")
	writeFile(t, filepath.Join(res, "drawable", "my icon.png"), "png")
	writeFile(t, filepath.Join(res, "drawable", "class.png"), "png")
	writeFile(t, filepath.Join(res, "raw", "9lives.txt"), "raw")
	writeFile(t, filepath.Join(res, "layout", "bad name.xml"), `<FrameLayout/>`)
	writeFile(t, filepath.Join(res, "drawable", "good_icon.png"), "png")
	writeFile(t, filepath.Join(res, "values", "strings.xml"), `<resources><string name="kept">x</string><string name="bad name">x</string></resources>`)
	got := string(JavaSource("p", Collect([]string{res})))
	for _, field := range []string{"int good_icon;", "int kept;"} {
		if !strings.Contains(got, field) {
			t.Fatalf("stub lost %q:\n%s", field, got)
		}
	}
	for _, bad := range []string{"class values", "notes", "README", "my icon", "int class;", "9lives", "bad name", "bad_name"} {
		if strings.Contains(got, bad) {
			t.Fatalf("stub declares %q:\n%s", bad, got)
		}
	}
}

// A same-size rewrite whose old mtime is restored still changes the file's ctime, so a platform
// with ctime reads the file again.
func TestScanRereadsAFileWhoseOnlyCtimeChanged(t *testing.T) {
	if !ctimeSupported {
		t.Skip("no ctime on this platform")
	}
	res := filepath.Join(t.TempDir(), "res")
	path := filepath.Join(res, "values", "strings.xml")
	writeFile(t, path, `<resources><string name="before">x</string></resources>`)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	setMtime(t, path, old)
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, fingerprint := Scan([]string{res}); fingerprint == "" {
		t.Fatal("empty fingerprint")
	}
	writeFile(t, path, `<resources><string name="after_">x</string></resources>`)
	setMtime(t, path, old)
	second, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if second.Size() != first.Size() || !second.ModTime().Equal(first.ModTime()) {
		t.Fatal("the rewrite must keep size and mtime")
	}
	if fileCtime(second) == fileCtime(first) {
		t.Skip("the file system did not change the ctime")
	}
	reads := countReads(t)
	symbols, _ := Scan([]string{res})
	got := string(JavaSource("p", symbols))
	if *reads != 1 || !strings.Contains(got, "int after_;") || strings.Contains(got, "int before;") {
		t.Fatalf("a ctime-only change: %d reads, want 1, and the new field:\n%s", *reads, got)
	}
}

// Without a ctime, a same-size rewrite that restores the old mtime is caught only by reading the
// file again, so no file is trusted.
func TestScanRereadsEveryFileWithoutCtime(t *testing.T) {
	ctimeSupported = false
	t.Cleanup(func() { ctimeSupported = platformCtime })
	res := filepath.Join(t.TempDir(), "res")
	path := filepath.Join(res, "values", "strings.xml")
	writeFile(t, path, `<resources><string name="before">x</string></resources>`)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	setMtime(t, path, old)
	_, first := Scan([]string{res})
	writeFile(t, path, `<resources><string name="after_">x</string></resources>`)
	setMtime(t, path, old)
	reads := countReads(t)
	symbols, second := Scan([]string{res})
	got := string(JavaSource("p", symbols))
	if *reads != 1 || !strings.Contains(got, "int after_;") || strings.Contains(got, "int before;") || second == first {
		t.Fatalf("without ctime: %d reads, want 1, a new fingerprint and the new field:\n%s", *reads, got)
	}
}

// AAPT2 and javac both accept a combining mark after the first character, so its field stays; a
// leading mark or a currency sign other than $ is rejected by AAPT2.
func TestCollectKeepsNamesWithCombiningMarks(t *testing.T) {
	res := filepath.Join(t.TempDir(), "res")
	writeFile(t, filepath.Join(res, "values", "strings.xml"), "<resources>"+
		`<string name="cafe`+"\u0301"+`_title">x</string>`+
		`<string name="`+"\u0301"+`lead">x</string>`+
		`<string name="price`+"\u20ac"+`">x</string>`+
		"</resources>")
	got := string(JavaSource("p", Collect([]string{res})))
	if !strings.Contains(got, "int cafe\u0301_title;") {
		t.Fatalf("stub lost the name with a combining mark:\n%s", got)
	}
	for _, bad := range []string{"\u0301lead", "price\u20ac"} {
		if strings.Contains(got, bad) {
			t.Fatalf("stub declares %q:\n%s", bad, got)
		}
	}
}

// A styleable array and another styleable's attr index can map to one field name, as can two
// spellings of one name; each class declares every field once, the styleable array first.
func TestJavaSourceDeclaresEachStyleableFieldOnce(t *testing.T) {
	symbols := NewSymbols()
	symbols.addStyleable("Widget", []string{"title", "android:text", "android_text"})
	symbols.addStyleable("Widget_title", []string{"size"})
	symbols.addStyleable("Theme.App", nil)
	symbols.addStyleable("Theme_App", nil)
	got := nestedClass(t, string(JavaSource("p", symbols)), "styleable")
	seen := map[string]bool{}
	for _, line := range strings.Split(got, "\n") {
		decl, ok := strings.CutPrefix(strings.TrimSpace(line), "public static ")
		if !ok || !strings.HasSuffix(decl, ";") {
			continue
		}
		_, field, _ := strings.Cut(strings.TrimSuffix(decl, ";"), " ")
		if seen[field] {
			t.Fatalf("styleable declares %s twice:\n%s", field, got)
		}
		seen[field] = true
	}
	for _, want := range []string{"int[] Widget_title;", "int Widget_title_size;", "int[] Theme_App;", "int Widget_android_text;"} {
		if !strings.Contains(got, want) {
			t.Fatalf("styleable lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "int Widget_title;") {
		t.Fatalf("the attr index must yield to the styleable array:\n%s", got)
	}
}

func TestParseRTxt(t *testing.T) {
	data := []byte(`int attr colorPrimary 0x7f040001
int string mtrl_title 0x7f0f0001
int style Theme_Material 0x7f100001
int[] styleable Chip { 0x010100b2, 0x7f040001, 0x7f040002 }
int styleable Chip_android_text 0
int styleable Chip_chipIcon 1
int[] styleable Chip_Group { 0x7f040003 }
int styleable Chip_Group_spacing 0
int styleable Orphan_attr 0
garbage
int string class 0x7f0f0002
`)
	got := string(JavaSource("com.example.lib", ParseRTxt(data)))
	for _, want := range []string{
		"public static int colorPrimary;", "public static int mtrl_title;", "public static int Theme_Material;",
		"public static int[] Chip;", "public static int Chip_android_text;", "public static int Chip_chipIcon;",
		"public static int[] Chip_Group;", "public static int Chip_Group_spacing;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stub lacks %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"Orphan", "garbage", " class;"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("stub holds %q:\n%s", unwanted, got)
		}
	}
	if strings.Count(got, "Chip_Group_spacing;") != 1 {
		t.Errorf("Chip_Group_spacing declared more than once:\n%s", got)
	}
}
