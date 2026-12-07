package android

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/threadcpu"
)

// setupTestResDir creates a temporary res/ directory with sample XML fixtures.
func setupTestResDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	resDir := filepath.Join(root, "res")

	// layout/
	layoutDir := filepath.Join(resDir, "layout")
	os.MkdirAll(layoutDir, 0o755)

	writeFile(t, filepath.Join(layoutDir, "activity_main.xml"), `<?xml version="1.0" encoding="utf-8"?>
<LinearLayout
    xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent"
    android:layout_height="match_parent"
    android:orientation="vertical"
    android:background="@color/white">

    <TextView
        android:id="@+id/title"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content"
        android:text="Hello World" />

    <ImageView
        android:id="@+id/icon"
        android:layout_width="48dp"
        android:layout_height="48dp"
        android:src="@drawable/ic_launcher" />

    <Button
        android:id="@+id/submit"
        android:layout_width="match_parent"
        android:layout_height="wrap_content"
        android:text="@string/submit" />

</LinearLayout>
`)

	writeFile(t, filepath.Join(layoutDir, "nested_scroll.xml"), `<?xml version="1.0" encoding="utf-8"?>
<ScrollView
    xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent"
    android:layout_height="match_parent">

    <LinearLayout
        android:layout_width="match_parent"
        android:layout_height="wrap_content">

        <ScrollView
            android:layout_width="match_parent"
            android:layout_height="200dp">

            <TextView
                android:layout_width="match_parent"
                android:layout_height="wrap_content"
                android:text="Nested content" />

        </ScrollView>

    </LinearLayout>

</ScrollView>
`)

	writeFile(t, filepath.Join(layoutDir, "single_child.xml"), `<?xml version="1.0" encoding="utf-8"?>
<FrameLayout
    xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent"
    android:layout_height="match_parent">

    <LinearLayout
        android:layout_width="match_parent"
        android:layout_height="match_parent">

        <TextView
            android:layout_width="wrap_content"
            android:layout_height="wrap_content"
            android:text="@string/hello" />

    </LinearLayout>

</FrameLayout>
`)

	// values/
	valuesDir := filepath.Join(resDir, "values")
	os.MkdirAll(valuesDir, 0o755)

	writeFile(t, filepath.Join(valuesDir, "strings.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">My Application</string>
    <string name="submit">Submit</string>
    <string name="cancel">Cancel</string>
    <string name="hello">Hello, %s!</string>

    <string-array name="planets">
        <item>Mercury</item>
        <item>Venus</item>
        <item>Earth</item>
    </string-array>

    <plurals name="items_count">
        <item quantity="one">%d item</item>
        <item quantity="other">%d items</item>
    </plurals>
</resources>
`)

	writeFile(t, filepath.Join(valuesDir, "colors.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <color name="primary">#6200EE</color>
    <color name="primary_dark">#3700B3</color>
    <color name="accent">#03DAC5</color>
    <color name="white">#FFFFFF</color>
</resources>
`)

	writeFile(t, filepath.Join(valuesDir, "dimens.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <dimen name="margin_small">8dp</dimen>
    <dimen name="margin_medium">16dp</dimen>
    <dimen name="text_size_body">14sp</dimen>
</resources>
`)

	writeFile(t, filepath.Join(valuesDir, "styles.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <style name="AppTheme" parent="Theme.MaterialComponents.Light.DarkActionBar">
        <item name="colorPrimary">@color/primary</item>
        <item name="colorPrimaryDark">@color/primary_dark</item>
        <item name="colorAccent">@color/accent</item>
    </style>

    <style name="AppTheme.NoActionBar">
        <item name="windowActionBar">false</item>
        <item name="windowNoTitle">true</item>
    </style>
</resources>
`)

	writeFile(t, filepath.Join(valuesDir, "integers.xml"), `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <integer name="max_retries">3</integer>
    <bool name="is_tablet">false</bool>
</resources>
`)

	// drawable/
	drawableDir := filepath.Join(resDir, "drawable")
	os.MkdirAll(drawableDir, 0o755)
	writeFile(t, filepath.Join(drawableDir, "ic_launcher.xml"), `<?xml version="1.0" encoding="utf-8"?>
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="24dp"
    android:height="24dp"
    android:viewportWidth="24"
    android:viewportHeight="24">
    <path android:fillColor="#000" android:pathData="M12,2L2,22h20z"/>
</vector>
`)
	writeFile(t, filepath.Join(drawableDir, "bg_rounded.xml"), `<?xml version="1.0" encoding="utf-8"?>
<shape xmlns:android="http://schemas.android.com/apk/res/android">
    <corners android:radius="8dp"/>
    <solid android:color="@color/white"/>
</shape>
`)

	return resDir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func writeValuesFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	writeFile(t, path, content)
	return path
}

func TestScanResourceDir(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	// Verify layouts
	if len(idx.Layouts) != 3 {
		t.Errorf("expected 3 layouts, got %d", len(idx.Layouts))
	}
	if _, ok := idx.Layouts["activity_main"]; !ok {
		t.Error("missing layout: activity_main")
	}
	if _, ok := idx.Layouts["nested_scroll"]; !ok {
		t.Error("missing layout: nested_scroll")
	}

	// Verify strings
	if idx.Strings["app_name"] != "My Application" {
		t.Errorf("expected string app_name='My Application', got %q", idx.Strings["app_name"])
	}
	if idx.Strings["submit"] != "Submit" {
		t.Errorf("expected string submit='Submit', got %q", idx.Strings["submit"])
	}
	if len(idx.Strings) != 4 {
		t.Errorf("expected 4 strings, got %d", len(idx.Strings))
	}

	// Verify colors
	if idx.Colors["primary"] != "#6200EE" {
		t.Errorf("expected color primary='#6200EE', got %q", idx.Colors["primary"])
	}
	if len(idx.Colors) != 4 {
		t.Errorf("expected 4 colors, got %d", len(idx.Colors))
	}

	// Verify dimensions
	if idx.Dimensions["margin_small"] != "8dp" {
		t.Errorf("expected dimen margin_small='8dp', got %q", idx.Dimensions["margin_small"])
	}
	if len(idx.Dimensions) != 3 {
		t.Errorf("expected 3 dimensions, got %d", len(idx.Dimensions))
	}

	// Verify styles
	if len(idx.Styles) != 2 {
		t.Errorf("expected 2 styles, got %d", len(idx.Styles))
	}
	appTheme := idx.Styles["AppTheme"]
	if appTheme == nil {
		t.Fatal("missing style: AppTheme")
	}
	if appTheme.Parent != "Theme.MaterialComponents.Light.DarkActionBar" {
		t.Errorf("expected AppTheme parent, got %q", appTheme.Parent)
	}
	if appTheme.Items["colorPrimary"] != "@color/primary" {
		t.Errorf("expected colorPrimary item, got %q", appTheme.Items["colorPrimary"])
	}

	// Verify drawables
	if len(idx.Drawables) != 2 {
		t.Errorf("expected 2 drawables, got %d", len(idx.Drawables))
	}

	// Verify string arrays
	planets := idx.StringArrays["planets"]
	if len(planets) != 3 {
		t.Errorf("expected 3 planets, got %d", len(planets))
	}
	if len(planets) >= 3 && planets[2] != "Earth" {
		t.Errorf("expected planets[2]='Earth', got %q", planets[2])
	}

	// Verify plurals
	itemsCount := idx.Plurals["items_count"]
	if itemsCount == nil {
		t.Fatal("missing plural: items_count")
	}
	if itemsCount["one"] != "%d item" {
		t.Errorf("expected plural one='%%d item', got %q", itemsCount["one"])
	}
	if itemsCount["other"] != "%d items" {
		t.Errorf("expected plural other='%%d items', got %q", itemsCount["other"])
	}

	// Verify integers and booleans
	if idx.Integers["max_retries"] != "3" {
		t.Errorf("expected integer max_retries='3', got %q", idx.Integers["max_retries"])
	}
	if idx.Booleans["is_tablet"] != "false" {
		t.Errorf("expected bool is_tablet='false', got %q", idx.Booleans["is_tablet"])
	}

	// Verify IDs
	if !idx.IDs["title"] {
		t.Error("missing ID: title")
	}
	if !idx.IDs["icon"] {
		t.Error("missing ID: icon")
	}
	if !idx.IDs["submit"] {
		t.Error("missing ID: submit")
	}
}

func TestLayoutParsing(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	layout := idx.Layouts["activity_main"]
	if layout == nil {
		t.Fatal("missing layout: activity_main")
	}

	root := layout.RootView
	if root.Type != "LinearLayout" {
		t.Errorf("expected root type LinearLayout, got %s", root.Type)
	}
	if root.Line != 2 {
		t.Errorf("expected root line 2, got %d", root.Line)
	}
	if root.LayoutWidth != "match_parent" {
		t.Errorf("expected layout_width match_parent, got %s", root.LayoutWidth)
	}
	if root.Background != "@color/white" {
		t.Errorf("expected background @color/white, got %s", root.Background)
	}

	if len(root.Children) != 3 {
		t.Fatalf("expected 3 children, got %d", len(root.Children))
	}

	// TextView
	tv := root.Children[0]
	if tv.Type != "TextView" {
		t.Errorf("expected child 0 type TextView, got %s", tv.Type)
	}
	if tv.ID != "@+id/title" {
		t.Errorf("expected id @+id/title, got %s", tv.ID)
	}
	if tv.Text != "Hello World" {
		t.Errorf("expected text 'Hello World', got %q", tv.Text)
	}
	if tv.Line != 9 {
		t.Errorf("expected TextView line 9, got %d", tv.Line)
	}

	// ImageView
	iv := root.Children[1]
	if iv.Type != "ImageView" {
		t.Errorf("expected child 1 type ImageView, got %s", iv.Type)
	}
	if iv.ContentDescription != "" {
		t.Errorf("expected no contentDescription, got %q", iv.ContentDescription)
	}

	// Button
	btn := root.Children[2]
	if btn.Type != "Button" {
		t.Errorf("expected child 2 type Button, got %s", btn.Type)
	}
	if btn.Text != "@string/submit" {
		t.Errorf("expected text '@string/submit', got %q", btn.Text)
	}
	if btn.Line != 21 {
		t.Errorf("expected Button line 21, got %d", btn.Line)
	}
}

func TestHardcodedText(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	layout := idx.Layouts["activity_main"]
	tv := layout.RootView.Children[0]
	btn := layout.RootView.Children[2]

	if !tv.HasHardcodedText() {
		t.Error("expected hardcoded text on TextView with 'Hello World'")
	}
	if btn.HasHardcodedText() {
		t.Error("Button with @string/submit should not be hardcoded text")
	}
}

func TestMissingContentDescription(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	layout := idx.Layouts["activity_main"]
	iv := layout.RootView.Children[1]

	if iv.HasContentDescription() {
		t.Error("ImageView should not have contentDescription set")
	}
}

func TestNestedScrollDetection(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	layout := idx.Layouts["nested_scroll"]
	scrollViews := layout.FindViewsByType("ScrollView")
	if len(scrollViews) != 2 {
		t.Errorf("expected 2 ScrollViews, got %d", len(scrollViews))
	}
	for _, sv := range scrollViews {
		if !IsScrollableView(sv.Type) {
			t.Errorf("expected %s to be scrollable", sv.Type)
		}
	}
}

func TestViewCountAndDepth(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	main := idx.Layouts["activity_main"]
	if main.ViewCount() != 4 {
		t.Errorf("expected 4 views in activity_main, got %d", main.ViewCount())
	}
	if main.MaxDepth() != 2 {
		t.Errorf("expected max depth 2 in activity_main, got %d", main.MaxDepth())
	}

	nested := idx.Layouts["nested_scroll"]
	if nested.MaxDepth() != 4 {
		t.Errorf("expected max depth 4 in nested_scroll, got %d", nested.MaxDepth())
	}
}

func TestUselessParent(t *testing.T) {
	resDir := setupTestResDir(t)
	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	// single_child layout has FrameLayout -> LinearLayout -> TextView
	layout := idx.Layouts["single_child"]
	root := layout.RootView

	if len(root.Children) != 1 {
		t.Fatalf("expected 1 child on root, got %d", len(root.Children))
	}
	if !IsLayoutView(root.Type) {
		t.Errorf("expected root %s to be a layout view", root.Type)
	}
	child := root.Children[0]
	if !IsLayoutView(child.Type) {
		t.Errorf("expected child %s to be a layout view", child.Type)
	}
	// A FrameLayout with a single layout child is a candidate for UselessParent
	if len(child.Children) != 1 {
		t.Errorf("expected single-child LinearLayout to have 1 child, got %d", len(child.Children))
	}
}

func TestScanResourceDir_NotExist(t *testing.T) {
	_, err := ScanResourceDir("/nonexistent/res")
	if err == nil {
		t.Error("expected error for nonexistent directory")
	}
}

func TestScanResourceDir_NotDir(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "notadir")
	os.WriteFile(f, []byte("x"), 0o644)
	_, err := ScanResourceDir(f)
	if err == nil {
		t.Error("expected error for non-directory path")
	}
}

func TestParseValuesFile_StreamingParserPreservesResourceData(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "mixed.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="headline">  Hello world  </string>
    <style name="AppTheme" parent="Theme.App">
        <item name="colorPrimary">@color/primary</item>
        <item name="windowActionBar">false</item>
    </style>
    <string-array name="planets">
        <item> Mercury </item>
        <item>Venus</item>
    </string-array>
    <plurals name="songs">
        <item quantity="one">%d song</item>
        <item quantity="other">%d songs</item>
    </plurals>
    <integer name="max_retries">7</integer>
    <bool name="enabled">true</bool>
    <color name="accent">#00FF00</color>
    <dimen name="gutter">12dp</dimen>
</resources>
`)

	idx := &ResourceIndex{
		Strings:      make(map[string]string),
		Colors:       make(map[string]string),
		Dimensions:   make(map[string]string),
		Styles:       make(map[string]*Style),
		StringArrays: make(map[string][]string),
		Plurals:      make(map[string]map[string]string),
		Integers:     make(map[string]string),
		Booleans:     make(map[string]string),
	}
	if _, err := idx.scanValuesDir(valuesDir); err != nil {
		t.Fatalf("scanValuesDir: %v", err)
	}

	if got := idx.Strings["headline"]; got != "Hello world" {
		t.Fatalf("expected trimmed string, got %q", got)
	}
	if got := idx.Colors["accent"]; got != "#00FF00" {
		t.Fatalf("expected color, got %q", got)
	}
	if got := idx.Dimensions["gutter"]; got != "12dp" {
		t.Fatalf("expected dimen, got %q", got)
	}
	if got := idx.Integers["max_retries"]; got != "7" {
		t.Fatalf("expected integer, got %q", got)
	}
	if got := idx.Booleans["enabled"]; got != "true" {
		t.Fatalf("expected bool, got %q", got)
	}
	if got := idx.StringArrays["planets"]; len(got) != 2 || got[0] != "Mercury" || got[1] != "Venus" {
		t.Fatalf("unexpected string-array contents: %#v", got)
	}
	if got := idx.Plurals["songs"]; got["one"] != "%d song" || got["other"] != "%d songs" {
		t.Fatalf("unexpected plurals contents: %#v", got)
	}
	if loc := idx.PluralsLocation["songs"]; loc.FilePath == "" {
		t.Fatalf("expected recorded plurals location, got %#v", loc)
	}
	style := idx.Styles["AppTheme"]
	if style == nil {
		t.Fatal("expected AppTheme style")
	}
	if style.Parent != "Theme.App" {
		t.Fatalf("expected parent Theme.App, got %q", style.Parent)
	}
	if style.Items["colorPrimary"] != "@color/primary" || style.Items["windowActionBar"] != "false" {
		t.Fatalf("unexpected style items: %#v", style.Items)
	}
}

func TestParseValuesFile_TracksDimenAndStyleItemLines(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "dimens_styles.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <dimen name="gutter">12dp</dimen>
    <dimen name="title_size">14dp</dimen>
    <style name="TextAppearance.Title" parent="@android:style/TextAppearance">
        <item name="android:textSize">14dp</item>
        <item name="android:textColor">#000</item>
    </style>
</resources>
`)

	idx := newResourceIndex()
	if _, err := idx.scanValuesDir(valuesDir); err != nil {
		t.Fatalf("scanValuesDir: %v", err)
	}

	gutterLoc, ok := idx.DimensionsLocation["gutter"]
	if !ok {
		t.Fatalf("expected DimensionsLocation entry for gutter; got %#v", idx.DimensionsLocation)
	}
	if gutterLoc.Line != 3 {
		t.Errorf("expected gutter dimen on line 3, got %d", gutterLoc.Line)
	}
	if gutterLoc.FilePath == "" {
		t.Error("expected DimensionsLocation to record file path")
	}

	style := idx.Styles["TextAppearance.Title"]
	if style == nil {
		t.Fatal("expected TextAppearance.Title style")
	}
	if style.FilePath == "" {
		t.Error("expected Style.FilePath to be recorded")
	}
	if style.Line != 5 {
		t.Errorf("expected style declaration on line 5, got %d", style.Line)
	}
	if got := style.ItemLines["android:textSize"]; got != 6 {
		t.Errorf("expected textSize item on line 6, got %d", got)
	}
	if got := style.ItemLines["android:textColor"]; got != 7 {
		t.Errorf("expected textColor item on line 7, got %d", got)
	}
}

func TestParseValuesFile_TracksAliasItems(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "aliases.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <item name="mismatch" type="string">@layout/other</item>
    <item name="plain" type="string">Plain String</item>
    <item name="ok" type="string">@string/indirect</item>
    <item type="id" name="generated" />
</resources>
`)

	idx := newResourceIndex()
	if _, err := idx.scanValuesDir(valuesDir); err != nil {
		t.Fatalf("scanValuesDir: %v", err)
	}

	byName := make(map[string]AliasItem, len(idx.AliasItems))
	for _, it := range idx.AliasItems {
		byName[it.Name] = it
	}

	// Typed items with a name are all recorded (the rule decides which fire).
	for _, want := range []string{"mismatch", "plain", "ok", "generated"} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("expected alias item %q to be recorded; got %#v", want, idx.AliasItems)
		}
	}

	if got := byName["mismatch"]; got.Type != "string" || got.Value != "@layout/other" {
		t.Errorf("mismatch alias: got type=%q value=%q", got.Type, got.Value)
	}
	if got := byName["mismatch"].Line; got != 3 {
		t.Errorf("expected mismatch alias on line 3, got %d", got)
	}
	if got := byName["plain"]; got.Value != "Plain String" {
		t.Errorf("plain alias: got value=%q", got.Value)
	}
	if got := byName["generated"]; got.Type != "id" || got.Value != "" {
		t.Errorf("generated alias: got type=%q value=%q", got.Type, got.Value)
	}
}

func TestParseValuesFile_TracksExtraTextLine(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "extra_text.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="hello">Hello</string>
    stray text
    <string name="goodbye">Goodbye</string>
</resources>
`)

	idx := &ResourceIndex{
		Strings:      make(map[string]string),
		Colors:       make(map[string]string),
		Dimensions:   make(map[string]string),
		Styles:       make(map[string]*Style),
		StringArrays: make(map[string][]string),
		Plurals:      make(map[string]map[string]string),
		Integers:     make(map[string]string),
		Booleans:     make(map[string]string),
	}
	if _, err := idx.scanValuesDir(valuesDir); err != nil {
		t.Fatalf("scanValuesDir: %v", err)
	}

	if len(idx.ExtraTexts) != 1 {
		t.Fatalf("expected 1 extra text entry, got %d", len(idx.ExtraTexts))
	}
	if got := idx.ExtraTexts[0].Text; got != "stray text" {
		t.Fatalf("expected stray text entry, got %q", got)
	}
	if got := idx.ExtraTexts[0].Line; got != 4 {
		t.Fatalf("expected stray text on line 4, got %d", got)
	}
}

func TestScanValuesDir_SkipsNonResourcesRootAndKeepsOtherFiles(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "bad.xml", `<not-resources><string name="bad">x</string></not-resources>`)
	writeValuesFile(t, valuesDir, "good.xml", `<resources><string name="good">y</string></resources>`)

	idx := newResourceIndex()
	if _, err := idx.scanValuesDir(valuesDir); err != nil {
		t.Fatalf("an unparsable file must not fail the whole directory: %v", err)
	}
	if idx.Strings["good"] != "y" {
		t.Errorf("good.xml was dropped along with bad.xml: %v", idx.Strings)
	}
	if _, ok := idx.Strings["bad"]; ok {
		t.Errorf("bad.xml should be skipped")
	}
}

func TestScanResourceDir_ValuesLastWriteWinsInFilenameOrder(t *testing.T) {
	tmp := t.TempDir()
	resDir := filepath.Join(tmp, "res")
	valuesDir := filepath.Join(resDir, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "a.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Alpha</string>
</resources>
`)
	writeValuesFile(t, valuesDir, "b.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Beta</string>
</resources>
`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	if got := idx.Strings["app_name"]; got != "Beta" {
		t.Fatalf("expected later file to win, got %q", got)
	}
}

// Regression: a string-array declared empty in a locale overlay
// (e.g. values-fr/arrays.xml with `<string-array name="colors"/>`) must not
// erase the populated default from values/arrays.xml when partial indexes are
// merged. Without this guarantee the InconsistentArraysResource rule fires on
// arrays that ARE fully populated in the default configuration.
func TestMergeResourceIndexes_StringArrayEmptyLocaleDoesNotEraseDefault(t *testing.T) {
	defaultIdx := newResourceIndex()
	defaultIdx.StringArrays["colors"] = []string{"Red", "Green", "Blue"}

	localeIdx := newResourceIndex()
	localeIdx.StringArrays["colors"] = []string{}

	// Default scanned first, locale overlay scanned after (lexicographic order
	// of values/ < values-fr/ in os.ReadDir output).
	merged := MergeResourceIndexes(defaultIdx, localeIdx)
	if got := merged.StringArrays["colors"]; len(got) != 3 {
		t.Fatalf("expected populated default to survive empty locale overlay, got %#v", got)
	}

	// Reverse merge order: still must not erase the populated configuration.
	reversed := MergeResourceIndexes(localeIdx, defaultIdx)
	if got := reversed.StringArrays["colors"]; len(got) != 3 {
		t.Fatalf("expected populated configuration to survive in either merge order, got %#v", got)
	}
}

// Regression: an empty `<plurals name="songs"/>` overlay in a locale config
// must not erase the populated default. Without this guarantee the
// MissingQuantityResource rule would fire on plurals that ARE fully defined in
// the default configuration.
func TestMergeResourceIndexes_PluralsEmptyLocaleDoesNotEraseDefault(t *testing.T) {
	defaultIdx := newResourceIndex()
	defaultIdx.Plurals["songs"] = map[string]string{"one": "%d song", "other": "%d songs"}

	localeIdx := newResourceIndex()
	localeIdx.Plurals["songs"] = map[string]string{}

	merged := MergeResourceIndexes(defaultIdx, localeIdx)
	if got := merged.Plurals["songs"]; len(got) != 2 {
		t.Fatalf("expected populated default plurals to survive empty locale overlay, got %#v", got)
	}

	reversed := MergeResourceIndexes(localeIdx, defaultIdx)
	if got := reversed.Plurals["songs"]; len(got) != 2 {
		t.Fatalf("expected populated plurals to survive in either merge order, got %#v", got)
	}
}

// Regression: an end-to-end scan of a res/ tree where values-fr/arrays.xml
// declares an empty `<string-array name="colors"/>` and values/arrays.xml is
// populated must yield a merged ResourceIndex with the default array intact.
func TestScanResourceDir_LocaleEmptyArrayDoesNotEraseDefault(t *testing.T) {
	tmp := t.TempDir()
	resDir := filepath.Join(tmp, "res")
	defaultValues := filepath.Join(resDir, "values")
	frValues := filepath.Join(resDir, "values-fr")
	if err := os.MkdirAll(defaultValues, 0o755); err != nil {
		t.Fatalf("mkdir default values: %v", err)
	}
	if err := os.MkdirAll(frValues, 0o755); err != nil {
		t.Fatalf("mkdir fr values: %v", err)
	}
	writeValuesFile(t, defaultValues, "arrays.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string-array name="colors">
        <item>Red</item>
        <item>Green</item>
        <item>Blue</item>
    </string-array>
</resources>
`)
	writeValuesFile(t, frValues, "arrays.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string-array name="colors"/>
</resources>
`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	if got := idx.StringArrays["colors"]; len(got) != 3 {
		t.Fatalf("expected populated default colors to survive empty French overlay, got %#v", got)
	}
}

func TestLazyValuesScan_LoadIntoPreservesValuesSemantics(t *testing.T) {
	tmp := t.TempDir()
	valuesDir := filepath.Join(tmp, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir values dir: %v", err)
	}

	writeValuesFile(t, valuesDir, "a.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Alpha</string>
    <bool name="enabled">true</bool>
</resources>
`)
	writeValuesFile(t, valuesDir, "b.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Beta</string>
    stray text
</resources>
`)

	provider := NewLazyValuesScan(valuesDir, 1)
	provider.Start()

	first := newResourceIndex()
	stats, err := provider.LoadInto(first)
	if err != nil {
		t.Fatalf("LoadInto first: %v", err)
	}
	if got := first.Strings["app_name"]; got != "Beta" {
		t.Fatalf("expected later file to win, got %q", got)
	}
	if got := first.Booleans["enabled"]; got != "true" {
		t.Fatalf("expected bool resource, got %q", got)
	}
	if len(first.ExtraTexts) != 1 || first.ExtraTexts[0].Text != "stray text" {
		t.Fatalf("unexpected extra texts: %#v", first.ExtraTexts)
	}
	if stats.ValuesReadMs < 0 || stats.ValuesParseMs < 0 || stats.ValuesIndexMs < 0 {
		t.Fatalf("expected non-negative stats, got %#v", stats)
	}

	second := newResourceIndex()
	stats2, err := provider.LoadInto(second)
	if err != nil {
		t.Fatalf("LoadInto second: %v", err)
	}
	if got := second.Strings["app_name"]; got != "Beta" {
		t.Fatalf("expected cached provider to remain reusable, got %q", got)
	}
	if stats != stats2 {
		t.Fatalf("expected stable cached stats, got %#v vs %#v", stats, stats2)
	}
}

func TestIsScrollableView(t *testing.T) {
	scrollable := []string{"ScrollView", "HorizontalScrollView", "NestedScrollView",
		"androidx.core.widget.NestedScrollView"}
	for _, v := range scrollable {
		if !IsScrollableView(v) {
			t.Errorf("expected %s to be scrollable", v)
		}
	}
	if IsScrollableView("LinearLayout") {
		t.Error("LinearLayout should not be scrollable")
	}
}

func TestScanResourceDir_ParsesDrawableSelectors(t *testing.T) {
	tmp := t.TempDir()
	resDir := filepath.Join(tmp, "res")
	drawableDir := filepath.Join(resDir, "drawable")
	os.MkdirAll(drawableDir, 0o755)

	writeFile(t, filepath.Join(drawableDir, "button.xml"), `<?xml version="1.0" encoding="utf-8"?>
<selector xmlns:android="http://schemas.android.com/apk/res/android">
    <item android:drawable="@drawable/normal" />
    <item android:state_pressed="true" android:drawable="@drawable/pressed" />
</selector>
`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	items := idx.DrawableSelectors["button"]
	if len(items) != 2 {
		t.Fatalf("expected 2 selector items, got %d", len(items))
	}
	if items[0].Line != 3 {
		t.Fatalf("first item line = %d, want 3", items[0].Line)
	}
	if len(items[0].StateAttrs) != 0 {
		t.Fatalf("first item state attrs = %#v, want none", items[0].StateAttrs)
	}
	if got := items[1].StateAttrs["android:state_pressed"]; got != "true" {
		t.Fatalf("second item pressed state = %q, want true", got)
	}
	if _, present := items[1].StateAttrs["android:drawable"]; present {
		t.Fatalf("bare android:drawable should not be tracked as a state qualifier: %#v", items[1].StateAttrs)
	}
}

func TestScanResourceDir_DrawableSelectorCustomNamespaceState(t *testing.T) {
	tmp := t.TempDir()
	resDir := filepath.Join(tmp, "res")
	drawableDir := filepath.Join(resDir, "drawable")
	os.MkdirAll(drawableDir, 0o755)

	writeFile(t, filepath.Join(drawableDir, "tile.xml"), `<?xml version="1.0" encoding="utf-8"?>
<selector xmlns:android="http://schemas.android.com/apk/res/android"
          xmlns:app="http://schemas.android.com/apk/res-auto">
    <item app:state_custom="true" android:drawable="@drawable/custom" />
    <item android:drawable="@drawable/normal" />
</selector>
`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	items := idx.DrawableSelectors["tile"]
	if len(items) != 2 {
		t.Fatalf("expected 2 selector items, got %d", len(items))
	}
	if got := items[0].StateAttrs["app:state_custom"]; got != "true" {
		t.Fatalf("custom-namespace state attr not tracked: %#v", items[0].StateAttrs)
	}
	if _, present := items[0].StateAttrs["android:drawable"]; present {
		t.Fatalf("bare android:drawable should not be tracked: %#v", items[0].StateAttrs)
	}
}

func TestIsLayoutView(t *testing.T) {
	layouts := []string{"LinearLayout", "RelativeLayout", "FrameLayout",
		"ConstraintLayout", "CoordinatorLayout"}
	for _, v := range layouts {
		if !IsLayoutView(v) {
			t.Errorf("expected %s to be a layout view", v)
		}
	}
	if IsLayoutView("TextView") {
		t.Error("TextView should not be a layout view")
	}
}

func TestEmptyLayout(t *testing.T) {
	tmp := t.TempDir()
	resDir := filepath.Join(tmp, "res")
	layoutDir := filepath.Join(resDir, "layout")
	os.MkdirAll(layoutDir, 0o755)

	writeFile(t, filepath.Join(layoutDir, "empty.xml"), `<?xml version="1.0" encoding="utf-8"?>
<FrameLayout
    xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent"
    android:layout_height="match_parent" />
`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}

	layout := idx.Layouts["empty"]
	if layout == nil {
		t.Fatal("missing layout: empty")
	}
	if layout.ViewCount() != 1 {
		t.Errorf("expected 1 view, got %d", layout.ViewCount())
	}
	if len(layout.RootView.Children) != 0 {
		t.Errorf("expected 0 children, got %d", len(layout.RootView.Children))
	}
}

// TestParseDrawableSelectorBytes pins the structured-XML indexing of selector
// drawables that feeds the StateListReachableResource rule. These cases are
// regression guards against (a) misreading the idiomatic
// constrained-states-first / unconstrained-default-last ordering and (b)
// counting <item> elements nested inside non-selector containers
// (layer-list, inset, animated containers, or a nested <layer-list> inside a
// selector item) as if they were selector items.
func TestParseDrawableSelectorBytes(t *testing.T) {
	const ns = `xmlns:android="http://schemas.android.com/apk/res/android"`

	type want struct {
		count    int
		stateLen []int // length of StateAttrs per indexed item, in order
	}

	cases := []struct {
		name string
		xml  string
		want want
	}{
		{
			// Idiomatic ordering: constrained state first, unconstrained
			// default last. Both direct children must be indexed, and the
			// default must carry an EMPTY state set (android:drawable is not a
			// state qualifier).
			name: "constrained_then_default_indexes_two_items",
			xml: `<selector ` + ns + `>
  <item android:state_pressed="true" android:drawable="@color/a"/>
  <item android:drawable="@color/b"/>
</selector>`,
			want: want{count: 2, stateLen: []int{1, 0}},
		},
		{
			// A layer-list root is not a selector: none of its <item> children
			// are selector items.
			name: "layer_list_root_indexes_nothing",
			xml: `<layer-list ` + ns + `>
  <item android:drawable="@color/a"/>
  <item android:drawable="@color/b"/>
</layer-list>`,
			want: want{count: 0},
		},
		{
			// An inset root (with a nested selector) is not itself a selector
			// root, so nothing is indexed.
			name: "inset_root_indexes_nothing",
			xml: `<inset ` + ns + ` android:insetLeft="4dp">
  <selector>
    <item android:state_pressed="true" android:drawable="@color/a"/>
    <item android:drawable="@color/b"/>
  </selector>
</inset>`,
			want: want{count: 0},
		},
		{
			// Only the DIRECT <item> children of <selector> count. The
			// <layer-list> nested inside the first selector item contributes
			// zero items, so the selector still indexes exactly two items.
			name: "nested_layer_list_items_not_counted",
			xml: `<selector ` + ns + `>
  <item android:state_pressed="true">
    <layer-list>
      <item android:drawable="@color/x"/>
      <item android:drawable="@color/y"/>
    </layer-list>
  </item>
  <item android:drawable="@color/b"/>
</selector>`,
			want: want{count: 2, stateLen: []int{1, 0}},
		},
		{
			// Genuine-bug shape: unconstrained default FIRST, constrained item
			// after it. Both index; the second carries a non-empty state set.
			name: "default_first_then_constrained",
			xml: `<selector ` + ns + `>
  <item android:drawable="@color/b"/>
  <item android:state_pressed="true" android:drawable="@color/a"/>
</selector>`,
			want: want{count: 2, stateLen: []int{0, 1}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			idx := newResourceIndex()
			idx.parseDrawableSelectorBytes("res/drawable/"+c.name+".xml", c.name, []byte(c.xml))
			items := idx.DrawableSelectors[c.name]
			if len(items) != c.want.count {
				t.Fatalf("indexed %d items, want %d: %#v", len(items), c.want.count, items)
			}
			for i, wantLen := range c.want.stateLen {
				if got := len(items[i].StateAttrs); got != wantLen {
					t.Errorf("item[%d] StateAttrs len = %d, want %d (%v)",
						i, got, wantLen, items[i].StateAttrs)
				}
			}
		})
	}
}

func TestIsTranslationValuesPath(t *testing.T) {
	cases := map[string]bool{
		"res/values/strings.xml":            false,
		"res/values-v21/strings.xml":        false,
		"res/values-night/strings.xml":      false,
		"res/values-sw600dp/strings.xml":    false,
		"res/values-land/strings.xml":       false,
		"res/values-tv/strings.xml":         false,
		"res/values-fr/strings.xml":         true,
		"res/values-zh-rTW/strings.xml":     true,
		"res/values-b+sr+Latn/strings.xml":  true,
		"res/values-fil/strings.xml":        true,
		"res/layout/values-fr-not-dir.xml":  false,
		"C:\\app\\res\\values-de\\s.xml":    true,
		"C:\\app\\res\\values-night\\s.xml": false,
	}
	for path, want := range cases {
		if got := IsTranslationValuesPath(path); got != want {
			t.Errorf("IsTranslationValuesPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestStringSourcesTracksDefaultLocaleOnly(t *testing.T) {
	tmp := t.TempDir()
	for dir, body := range map[string]string{
		"values":        `<resources><string name="link">https://example.com</string></resources>`,
		"values-zh-rTW": `<resources><string name="link">https://example.com/tw</string><string name="only_tw">VIP</string></resources>`,
		"values-v21":    `<resources><string name="api21">PDF</string></resources>`,
	} {
		d := filepath.Join(tmp, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeValuesFile(t, d, "strings.xml", body)
	}
	idx, err := ScanResourceDir(tmp)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if src, ok := idx.StringSources["link"]; !ok || src.Value != "https://example.com" {
		t.Errorf("link source = %+v, %v; want default value", src, ok)
	}
	if _, ok := idx.StringSources["only_tw"]; ok {
		t.Errorf("translation-only string must not be a default source")
	}
	if _, ok := idx.StringSources["api21"]; !ok {
		t.Errorf("API-qualified values dir is default locale")
	}
}

func TestScanValuesDir_PluralsOnlyRecordsLineAndTranslatable(t *testing.T) {
	valuesDir := filepath.Join(t.TempDir(), "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeValuesFile(t, valuesDir, "plurals.xml", `<resources>
    <plurals name="songs">
        <item quantity="one">%d song</item>
    </plurals>
    <plurals name="ids" translatable="false">
        <item quantity="one">id</item>
    </plurals>
</resources>
`)
	idx := newResourceIndex()
	if _, err := idx.scanValuesDirKinds(valuesDir, 1, ValuesScanPlurals, nil); err != nil {
		t.Fatalf("scanValuesDirKinds: %v", err)
	}
	if loc := idx.PluralsLocation["songs"]; loc.Line != 2 || loc.FilePath == "" {
		t.Fatalf("expected songs at line 2, got %#v", loc)
	}
	if loc := idx.PluralsLocation["ids"]; loc.Line != 5 {
		t.Fatalf("expected ids at line 5, got %#v", loc)
	}
	if idx.PluralsNonTranslate["songs"] || !idx.PluralsNonTranslate["ids"] {
		t.Fatalf("unexpected non-translatable plurals: %#v", idx.PluralsNonTranslate)
	}
}

func TestScanValuesDir_StringTextIncludesChildElements(t *testing.T) {
	valuesDir := filepath.Join(t.TempDir(), "values-de")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeValuesFile(t, valuesDir, "strings.xml", `<resources>
    <string name="greet">Hello <b>%1$s</b>, <xliff:g id="n" xmlns:xliff="urn:oasis:names:tc:xliff:document:1.2">%2$d</xliff:g></string>
    <string name="url">https://example.com/de</string>
    <string name="phrase">two words</string>
</resources>
`)
	idx := newResourceIndex()
	if _, err := idx.scanValuesDirKinds(valuesDir, 1, ValuesScanStrings, nil); err != nil {
		t.Fatalf("scanValuesDirKinds: %v", err)
	}
	if got := idx.Strings["greet"]; got != "Hello %1$s, %2$d" {
		t.Fatalf("expected child text in the value, got %q", got)
	}
	if got := idx.TranslatedTokens["url"]; len(got) != 1 || got[0] != "https://example.com/de" {
		t.Fatalf("expected translated URL token, got %#v", got)
	}
	if _, ok := idx.TranslatedTokens["phrase"]; ok {
		t.Fatalf("multi-word translations must not be recorded as tokens")
	}
}

func TestScanValuesDir_StringsWithMarkup(t *testing.T) {
	valuesDir := filepath.Join(t.TempDir(), "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeValuesFile(t, valuesDir, "strings.xml", `<resources>
    <string name="styled">Hello <b>bold</b></string>
    <string name="placeholder">Hi <xliff:g id="n" xmlns:xliff="urn:oasis:names:tc:xliff:document:1.2">%1$s</xliff:g></string>
    <string name="plain">Hello</string>
</resources>
`)
	idx := newResourceIndex()
	if _, err := idx.scanValuesDirKinds(valuesDir, 1, ValuesScanStrings, nil); err != nil {
		t.Fatalf("scanValuesDirKinds: %v", err)
	}
	if !idx.StringsWithMarkup["styled"] || idx.StringsWithMarkup["placeholder"] || idx.StringsWithMarkup["plain"] {
		t.Fatalf("unexpected markup set: %#v", idx.StringsWithMarkup)
	}
}

func TestReferencedViewClasses(t *testing.T) {
	root := &View{Type: "LinearLayout", Children: []*View{
		{Type: "com.example.ui.CustomView"},
		{Type: "view", Attributes: map[string]string{"class": "com.example.Other$Inner"}},
		{Type: "fragment", Attributes: map[string]string{"android:name": "com.example.Pane"}},
		{Type: "TextView"},
	}}
	layout := &Layout{Name: "a", RootView: root}
	idx := &ResourceIndex{Layouts: map[string]*Layout{"a": layout}, LayoutConfigs: map[string]map[string]*Layout{"a": {"land": layout}}}
	got := idx.ReferencedViewClasses()
	for _, want := range []string{"com.example.ui.CustomView", "com.example.Other.Inner", "com.example.Pane"} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if got["TextView"] || got["LinearLayout"] {
		t.Errorf("platform tags must not be listed: %v", got)
	}
	var nilIdx *ResourceIndex
	if len(nilIdx.ReferencedViewClasses()) != 0 {
		t.Error("nil index must yield an empty set")
	}
}

func TestScanResourceDirKeepsDefaultStringWhenTranslationsExist(t *testing.T) {
	resDir := t.TempDir()
	write := func(rel, body string) {
		path := filepath.Join(resDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The directory names sort so that translations are scanned both before and after the default.
	write("values-de/strings.xml", `<resources><string name="greet">Hallo %s</string></resources>`)
	write("values/strings.xml", `<resources><string name="greet">Hello</string></resources>`)
	write("values-fr/strings.xml", `<resources><string name="greet">Bonjour %s</string></resources>`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	if got := idx.Strings["greet"]; got != "Hello" {
		t.Errorf("Strings[greet] = %q, want the default-locale value", got)
	}
	if loc := idx.StringsLocation["greet"]; !strings.Contains(filepath.ToSlash(loc.FilePath), "values/strings.xml") {
		t.Errorf("location = %s, want the default file", loc.FilePath)
	}
	if got := len(idx.StringTranslations["greet"]); got != 2 {
		t.Errorf("StringTranslations[greet] has %d entries, want 2", got)
	}
}

func TestScanResourceDir_SkipsMalformedLayoutAndKeepsOthers(t *testing.T) {
	resDir := filepath.Join(t.TempDir(), "res")
	layoutDir := filepath.Join(resDir, "layout")
	if err := os.MkdirAll(layoutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(layoutDir, "broken.xml"), `<LinearLayout><TextView`)
	writeFile(t, filepath.Join(layoutDir, "fine.xml"), `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"/>`)

	idx, err := ScanResourceDir(resDir)
	if err != nil {
		t.Fatalf("ScanResourceDir: %v", err)
	}
	if idx.Layouts["fine"] == nil || idx.Layouts["broken"] != nil {
		t.Errorf("expected only the well-formed layout to be indexed, got %v", idx.Layouts)
	}
}

func TestParseLayoutBytesRecordsStrayText(t *testing.T) {
	layout, err := parseLayoutBytes([]byte("<a>\n  hello &lt;b&gt; there <!-- c -->\n  <c/>\n  tail\n</a>"))
	if err != nil {
		t.Fatal(err)
	}
	texts := layout.RootView.TextNodes
	if len(texts) != 2 {
		t.Fatalf("expected 2 text runs, got %+v", texts)
	}
	if texts[0].Text != "hello <b> there  \n  " && !strings.HasPrefix(texts[0].Text, "hello <b> there") {
		t.Errorf("entities must be decoded, got %q", texts[0].Text)
	}
	if texts[0].Line != 2 || texts[0].Col != 3 || texts[1].Line != 4 {
		t.Errorf("unexpected positions %+v", texts)
	}
}

func TestPluralsDefinitionLineIsWhereTheTagOpens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "values-ja", "strings.xml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "<resources>\n    <plurals\n        name=\"spread\"\n    >\n        <item quantity=\"one\">x</item>\n    </plurals>\n</resources>\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := ScanResourceDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.PluralDefinitions) != 1 || idx.PluralDefinitions[0].Line != 2 {
		t.Fatalf("expected the plurals definition at line 2, got %+v", idx.PluralDefinitions)
	}
}

// writeCPUTestRes writes a res dir with enough layouts and values for the
// scan's worker goroutines to use measurable CPU time.
func writeCPUTestRes(t *testing.T) string {
	t.Helper()
	res := t.TempDir()
	for _, d := range []string{"layout", "values"} {
		if err := os.MkdirAll(filepath.Join(res, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var strs strings.Builder
	strs.WriteString("<resources>")
	for i := range 500 {
		fmt.Fprintf(&strs, `<string name="s%d">Hello %d</string>`, i, i)
	}
	strs.WriteString("</resources>")
	for i := range 40 {
		layout := fmt.Sprintf(`<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/root%d"><TextView android:id="@+id/title%d"/></LinearLayout>`, i, i)
		if err := os.WriteFile(filepath.Join(res, "layout", fmt.Sprintf("screen%d.xml", i)), []byte(layout), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(res, "values", fmt.Sprintf("strings%d.xml", i)), []byte(strs.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

// The scan reports the CPU time its goroutines used when asked, so perf can
// judge summed parallel scans on CPU rather than summed wall time (#2151).
func TestScanResourceDirReportsCPUTime(t *testing.T) {
	if !threadcpu.Supported() {
		t.Skip("no per-thread CPU clock on this platform")
	}
	res := writeCPUTestRes(t)
	_, stats, err := ScanLayoutResourcesWithStatsWorkersCPU(res, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	if stats.CPUTimeNs <= 0 {
		t.Fatalf("CPUTimeNs = %d, want > 0", stats.CPUTimeNs)
	}
	_, stats, err = ScanValuesResourcesWithStatsKindsWorkersCPU(res, 4, ValuesScanEvery, true)
	if err != nil {
		t.Fatal(err)
	}
	if stats.CPUTimeNs <= 0 {
		t.Fatalf("values CPUTimeNs = %d, want > 0", stats.CPUTimeNs)
	}
}

// The worker goroutines report into the Counter themselves: with no outer
// Measure around the scan, the Counter still collects their CPU time.
func TestScanResourceDirChildGoroutinesReportCPUTime(t *testing.T) {
	if !threadcpu.Supported() {
		t.Skip("no per-thread CPU clock on this platform")
	}
	var cpu threadcpu.Counter
	if _, _, err := scanResourceDirCounted(writeCPUTestRes(t), 4, true, true, true, ValuesScanEvery, &cpu); err != nil {
		t.Fatal(err)
	}
	if cpu.Total() <= 0 {
		t.Fatalf("child goroutines reported %v CPU time, want > 0", cpu.Total())
	}
}

// Without measureCPU, which callers set only for perf runs, the scan reports
// no CPU time: it passed a nil Counter, so nothing was measured.
func TestScanResourceDirSkipsCPUTimeUnlessAsked(t *testing.T) {
	res := writeCPUTestRes(t)
	for name, scan := range map[string]func() (ResourceScanStats, error){
		"default": func() (ResourceScanStats, error) { _, s, err := ScanResourceDirWithStatsWorkers(res, 4); return s, err },
		"layouts": func() (ResourceScanStats, error) {
			_, s, err := ScanLayoutResourcesWithStatsWorkersCPU(res, 4, false)
			return s, err
		},
		"values": func() (ResourceScanStats, error) {
			_, s, err := ScanValuesResourcesWithStatsKindsWorkersCPU(res, 4, ValuesScanEvery, false)
			return s, err
		},
	} {
		stats, err := scan()
		if err != nil {
			t.Fatal(err)
		}
		if stats.CPUTimeNs != 0 {
			t.Errorf("%s: CPUTimeNs = %d, want 0 when CPU time was not asked for", name, stats.CPUTimeNs)
		}
	}
}
