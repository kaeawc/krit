package gradlemodel

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestArtifactOfReadsCoordinatesFromThePath(t *testing.T) {
	for _, tc := range []struct {
		name, entry string
		coord       string // one key Coordinates must hold; "" when none
		artifact    string // Name
		stem        string
	}{
		{name: "module cache", entry: "/home/u/.gradle/caches/modules-2/files-2.1/androidx.core/core-ktx/1.13.1/0a1b2c/core-ktx-1.13.1.jar", coord: "androidx.core:core-ktx"},
		{name: "module cache aar", entry: "/g/caches/modules-2/files-2.1/com.example.widgets/widgets/2.0/ff00/widgets-2.0.aar", coord: "com.example.widgets:widgets"},
		{name: "maven repository", entry: "/home/u/.m2/repository/androidx/appcompat/appcompat/1.7.0/appcompat-1.7.0.jar", coord: "androidx.appcompat:appcompat", artifact: "appcompat"},
		{name: "maven repository classifier", entry: "/repo/com/example/kit/kit-core/3.1/kit-core-3.1-sources.jar", coord: "com.example.kit:kit-core", artifact: "kit-core"},
		{name: "maven layout under libs", entry: "/work/app/libs/webkit/1.12.0/webkit-1.12.0.jar", coord: "libs:webkit", artifact: "webkit"},
		{name: "extracted aar api jar", entry: "/g/caches/8.14/transforms/9f8e/transformed/webkit-1.12.0-api.jar", artifact: "webkit"},
		{name: "project transforms", entry: "/work/lib/build/.transforms/ab12/transformed/webkit-release/jars/classes.jar", artifact: "webkit-release"},
		{name: "extracted aar", entry: "/g/caches/8.10/transforms/9f8e/transformed/core-ktx-1.13.1/jars/classes.jar", artifact: "core-ktx"},
		{name: "extracted aar libs", entry: "/g/caches/transforms-4/9f8e/transformed/window-1.3.0-alpha01/jars/libs/repackaged.jar", artifact: "window"},
		{name: "jetified jar", entry: "/g/caches/transforms-3/77aa/transformed/jetified-activity-ktx-1.9.0.jar", artifact: "activity-ktx"},
		{name: "local jar", entry: "/work/app/libs/vendor-sdk.jar", stem: "vendor-sdk"},
		{name: "class directory", entry: "/work/lib/build/intermediates/javac/debug/classes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ArtifactOf(filepath.FromSlash(tc.entry))
			if tc.coord == "" && got.Derived() || tc.coord != "" && !slices.Contains(got.Coordinates, tc.coord) {
				t.Fatalf("Coordinates = %v, want %q among them", got.Coordinates, tc.coord)
			}
			if got.Name != tc.artifact || got.Stem != tc.stem {
				t.Fatalf("Name, Stem = %q, %q, want %q, %q", got.Name, got.Stem, tc.artifact, tc.stem)
			}
		})
	}
}

func TestArtifactOfModuleCacheProvesOneCoordinate(t *testing.T) {
	got := ArtifactOf("/g/caches/modules-2/files-2.1/androidx.preference/preference-ktx/1.2.1/abcd/preference-ktx-1.2.1.aar")
	if !slices.Equal(got.Coordinates, []string{"androidx.preference:preference-ktx"}) {
		t.Fatalf("Coordinates = %v", got.Coordinates)
	}
}

func TestSourceSetsForPicksTheSourceSetsThatCompileThePath(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	mainJava := filepath.Join(lib, "src", "main", "java")
	project := &Project{Path: ":lib", Dir: lib, SourceSets: []SourceSet{
		{Name: "debug", Kind: "main", SourceDirs: []string{mainJava, filepath.Join(lib, "src", "debug", "java")}},
		{Name: "release", Kind: "main", SourceDirs: []string{mainJava}},
		{Name: "debugUnitTest", Kind: "test", SourceDirs: []string{filepath.Join(lib, "src", "test", "java")}},
	}}
	names := func(path string) []string {
		var out []string
		for _, set := range project.SourceSetsFor(path) {
			out = append(out, set.Name)
		}
		return out
	}
	for path, want := range map[string][]string{
		filepath.Join(mainJava, "A.kt"):                                    {"debug", "release"},
		filepath.Join(lib, "src", "debug", "java", "B.kt"):                 {"debug"},
		filepath.Join(lib, "src", "test", "java", "C.kt"):                  {"debugUnitTest"},
		filepath.Join(lib, "src", "main", "res", "menu", "m.xml"):          {"debug", "release"},
		filepath.Join(lib, "src", "main", "AndroidManifest.xml"):           {"debug", "release"},
		filepath.Join(lib, "src", "androidTest", "res", "values", "s.xml"): nil,
		filepath.Join(lib, "src", "debug", "res", "menu", "m.xml"):         {"debug"},
		// No exported source set compiles another variant's directories.
		filepath.Join(lib, "src", "paid", "java", "E.kt"):               nil,
		filepath.Join(lib, "src", "paid", "res", "menu", "m.xml"):       nil,
		filepath.Join(lib, "src", "release", "AndroidManifest.xml"):     nil,
		filepath.Join(lib, "build.gradle.kts"):                          nil,
		filepath.Join(root, "elsewhere", "src", "main", "java", "D.kt"): nil,
	} {
		if got := names(path); !slices.Equal(got, want) {
			t.Errorf("SourceSetsFor(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestSourceSetsForReadsSourceFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "A.kt"), filepath.Join(dir, "B.kt")
	project := &Project{Path: "//pkg", Dir: dir, SourceSets: []SourceSet{
		{Name: "a", Kind: "main", SourceDirs: []string{dir}, SourceFiles: []string{a}},
		{Name: "b", Kind: "main", SourceDirs: []string{dir}, SourceFiles: []string{b}},
	}}
	if got := project.SourceSetsFor(b); len(got) != 1 || got[0].Name != "b" {
		t.Fatalf("SourceSetsFor(B.kt) = %v, want [b]", got)
	}
}

func TestPlatformArtifactBase(t *testing.T) {
	for name, want := range map[string]string{
		"navigation-runtime-android": "navigation-runtime",
		"lifecycle-common-jvm":       "lifecycle-common",
		"collection-desktop":         "collection",
		"annotation-jvmstubs":        "annotation",
		"navigation-runtime":         "navigation-runtime",
		"android":                    "android",
	} {
		if got := PlatformArtifactBase(name); got != want {
			t.Errorf("PlatformArtifactBase(%q) = %q, want %q", name, got, want)
		}
	}
}
