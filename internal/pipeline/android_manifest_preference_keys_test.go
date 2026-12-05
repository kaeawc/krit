package pipeline

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	prefManifest = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" package=\"com.example\">\n    <application android:allowBackup=\"false\">\n        <activity android:name=\".Settings\" android:exported=\"true\" />\n        <activity android:name=\".Prefs\" android:exported=\"true\" />\n    </application>\n</manifest>\n"
	prefOtherRel = "charlie/src/main/java/com/example/other/Other.kt"
	prefNewRel   = "bravo/src/main/java/com/example/Prefs.kt"
)

func prefOther(n string) string {
	return "package com.example.other\n\nclass Other {\n    fun value() = " + n + "\n}\n"
}

// newPreferenceScopeProject is the scoping fixture with alpha's manifest exporting .Settings, which extends
// PreferenceActivity through a base class only the sources show, and .Prefs, which no source declares yet.
func newPreferenceScopeProject(t *testing.T) (*manifestSourceProject, *android.Project, []*api.Rule) {
	t.Helper()
	p, project := newScopeProject(t)
	p.write(scopeManifestRel("alpha"), prefManifest)
	p.write("alpha/src/main/java/com/example/Settings.kt", "package com.example\n\nclass Settings : BaseScreen()\n")
	p.write("alpha/src/main/java/com/example/BaseScreen.kt", "package com.example\n\nimport android.preference.PreferenceActivity\n\nopen class BaseScreen : PreferenceActivity()\n")
	p.write(prefOtherRel, prefOther("1"))
	return p, project, []*api.Rule{registeredRule(t, "ExportedPreferenceActivityManifest"), registeredRule(t, "DataExtractionRules")}
}

// preferenceScopeSources lists the fixture's Kotlin sources, build scripts included, as the source walk does.
func preferenceScopeSources(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && path != dir {
			return filepath.SkipDir
		}
		if !d.IsDir() && (strings.HasSuffix(path, ".kt") || strings.HasSuffix(path, ".kts")) {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	return paths
}

func parsePreferenceSources(paths []string) ([]*scanner.File, error) {
	files := make([]*scanner.File, 0, len(paths))
	for _, path := range paths {
		f, err := scanner.ParseFile(context.Background(), path)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// withPreferenceSources hands the phase every source path, parsed ones for the paths in parsed (all of them when
// parsed is nil), and, when parseRest is set, a parser for the rest, as a warm run that parsed its misses does.
func withPreferenceSources(t *testing.T, dir string, parsed []string, parseRest bool) func(*AndroidInput) {
	t.Helper()
	paths := preferenceScopeSources(t, dir)
	if parsed == nil {
		parsed = paths
	}
	files, err := parsePreferenceSources(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return func(in *AndroidInput) {
		in.SourceFiles, in.SourcePaths = files, paths
		if parseRest {
			in.ParseSources = parsePreferenceSources
		}
	}
}

func hasPreferenceFinding(findings []string) bool {
	for _, f := range findings {
		if strings.HasSuffix(f, " ExportedPreferenceActivityManifest") {
			return true
		}
	}
	return false
}

// With ExportedPreferenceActivityManifest active and every source parsed, the manifest keys cover the
// PreferenceActivity facts it reads, not the source bytes (#2223). A build-script edit misses its own module's
// manifest alone, a source edit that changes no class declaration misses none, and a new PreferenceActivity
// subclass in another module misses every manifest. Warm findings match a cache-free run after every edit.
func TestManifestKeys_PreferenceFactsNotSourceBytes(t *testing.T) {
	p, project, active := newPreferenceScopeProject(t)
	cacheDir := filepath.Join(p.dir, ".krit", "android-findings-cache")
	all := append([]string(nil), scopeModules...)
	cold, _ := runScopeManifestPhaseWith(t, project, active, "", withPreferenceSources(t, p.dir, nil, false))
	if !hasPreferenceFinding(cold) {
		t.Fatalf("cold findings %v, want .Settings reported through its base class", cold)
	}
	if _, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, nil, false)); !slices.Equal(missed, all) {
		t.Fatalf("cold run missed %v, want %v", missed, all)
	}
	for _, edit := range []struct {
		name, rel, body string
		want            []string
	}{
		{"one module's build script", "bravo/build.gradle.kts", scopeBuild(30), []string{"bravo"}},
		{"a source body", prefOtherRel, prefOther("2"), nil},
		{"a new PreferenceActivity subclass in another module", prefNewRel,
			"package com.example\n\nimport android.preference.PreferenceActivity\n\nclass Prefs : PreferenceActivity()\n", all},
	} {
		p.write(edit.rel, edit.body)
		want, _ := runScopeManifestPhaseWith(t, project, active, "", withPreferenceSources(t, p.dir, nil, false))
		got, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, nil, false))
		if !slices.Equal(missed, edit.want) {
			t.Errorf("edit of %s: missed %v, want %v", edit.name, missed, edit.want)
		}
		if !slices.Equal(got, want) {
			t.Errorf("edit of %s: warm findings %v, cache-free %v", edit.name, got, want)
		}
		if got, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, nil, false)); len(missed) != 0 || !slices.Equal(got, want) {
			t.Errorf("edit of %s: second warm run missed %v with findings %v, want no misses and %v", edit.name, missed, got, want)
		}
	}
}

// A warm run that parsed only its cache misses gets the facts from the whole source set, the unparsed files
// included, so its findings match a cache-free run (#2223). Without a parser for the rest it caches nothing.
func TestManifestKeys_PreferenceFactsFromWholeSourceSetOnPartialParse(t *testing.T) {
	p, project, active := newPreferenceScopeProject(t)
	cacheDir := filepath.Join(p.dir, ".krit", "android-findings-cache")
	runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, nil, false))
	p.write(prefOtherRel, prefOther("2"))
	want, _ := runScopeManifestPhaseWith(t, project, active, "", withPreferenceSources(t, p.dir, nil, false))
	if !hasPreferenceFinding(want) {
		t.Fatalf("cache-free findings %v, want .Settings reported", want)
	}
	partial := []string{p.path(prefOtherRel)}
	got, _ := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, partial, true))
	if !slices.Equal(got, want) {
		t.Errorf("partial-parse warm findings %v, cache-free %v", got, want)
	}
	if got, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, partial, true)); len(missed) != 0 || !slices.Equal(got, want) {
		t.Errorf("second partial-parse run missed %v with findings %v, want no misses and %v", missed, got, want)
	}

	p.write(prefOtherRel, prefOther("3"))
	runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, partial, false))
	if _, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withPreferenceSources(t, p.dir, partial, false)); len(missed) != len(scopeModules) {
		t.Errorf("without a parser for the unparsed files the next run missed %v, want every manifest (nothing cached)", missed)
	}
}

const prefJavaRel = "alpha/src/main/java/com/example/Settings.java"

func prefJavaSettings(super, imp string) string {
	return "package com.example;\n\nimport " + imp + ";\n\npublic class Settings extends " + super + " {\n}\n"
}

// A daemon run parses every Java file but only its Kotlin cache misses, and SourcePaths lists the Kotlin paths
// alone. The content key must still cover the Java files the facts read, so an edit to a Java PreferenceActivity
// subclass alone moves every manifest key and the warm findings match a cache-free run (#2223).
func TestManifestKeys_PreferenceFactsKeyCoversJavaOnPartialParse(t *testing.T) {
	p, project := newScopeProject(t)
	active := []*api.Rule{registeredRule(t, "ExportedPreferenceActivityManifest"), registeredRule(t, "DataExtractionRules")}
	p.write(scopeManifestRel("alpha"), prefManifest)
	p.write(prefOtherRel, prefOther("1"))
	p.write(prefJavaRel, prefJavaSettings("PreferenceActivity", "android.preference.PreferenceActivity"))
	cacheDir := filepath.Join(p.dir, ".krit", "android-findings-cache")
	withJava := func(parsed []string) func(*AndroidInput) {
		kotlin := withPreferenceSources(t, p.dir, parsed, true)
		java, err := scanner.ParseJavaFile(context.Background(), p.path(prefJavaRel))
		if err != nil {
			t.Fatal(err)
		}
		return func(in *AndroidInput) {
			kotlin(in)
			in.SourceFiles = append(slices.Clone(in.SourceFiles), java)
		}
	}
	partial := []string{p.path(prefOtherRel)}
	want, _ := runScopeManifestPhaseWith(t, project, active, "", withJava(nil))
	if !hasPreferenceFinding(want) {
		t.Fatalf("cache-free findings %v, want the Java .Settings reported", want)
	}
	if got, _ := runScopeManifestPhaseWith(t, project, active, cacheDir, withJava(partial)); !slices.Equal(got, want) {
		t.Fatalf("first partial-parse findings %v, cache-free %v", got, want)
	}

	p.write(prefJavaRel, prefJavaSettings("Activity", "android.app.Activity"))
	want, _ = runScopeManifestPhaseWith(t, project, active, "", withJava(nil))
	if hasPreferenceFinding(want) {
		t.Fatalf("cache-free findings %v, want no ExportedPreferenceActivityManifest once Settings extends Activity", want)
	}
	got, missed := runScopeManifestPhaseWith(t, project, active, cacheDir, withJava(partial))
	if !slices.Equal(missed, scopeModules) {
		t.Errorf("after the Java edit the partial-parse run missed %v, want every manifest %v", missed, scopeModules)
	}
	if !slices.Equal(got, want) {
		t.Errorf("after the Java edit partial-parse findings %v, cache-free %v", got, want)
	}
}
