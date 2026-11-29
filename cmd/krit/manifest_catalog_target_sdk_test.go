package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A targetSdk the build script takes from the version catalog is the module's target SDK for the manifest Lint ports
// (ScopedStorage, TranslucentOrientation, ...), as a literal one is: targetSdk 30 from the catalog gives what Lint
// 32.4.1 records for a literal 30 (ScopedStorage/target_30). The catalog is a cache input, so a warm run after only
// the catalog changes reports what a run without the cache does (#1891).
func TestManifestRulesReadTargetSdkFromVersionCatalog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	catalog := func(target int) string {
		return fmt.Sprintf("[versions]\ntargetSdk = \"%d\"\nminSdk = \"24\"\n", target)
	}
	write("settings.gradle.kts", "include(\":app\")\n")
	write("gradle/libs.versions.toml", catalog(30))
	write("app/build.gradle.kts", "plugins { id(\"com.android.application\") }\n\nandroid {\n    namespace = \"com.example\"\n"+
		"    compileSdk = 36\n    defaultConfig {\n        minSdk = libs.versions.minSdk.get().toInt()\n"+
		"        targetSdk = libs.versions.targetSdk.get().toInt()\n    }\n}\n")
	write("app/src/main/AndroidManifest.xml", "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\">\n"+
		"    <uses-permission android:name=\"android.permission.READ_EXTERNAL_STORAGE\" />\n"+
		"    <uses-permission android:name=\"android.permission.WRITE_EXTERNAL_STORAGE\" />\n"+
		"    <application android:label=\"App\" />\n</manifest>\n")
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--enable-rules", "ScopedStorage", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []struct {
				Rule    string `json:"rule"`
				Line    int    `json:"line"`
				Column  int    `json:"column"`
				Message string `json:"message"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var got []string
		for _, f := range report.Findings {
			if f.Rule == "ScopedStorage" {
				got = append(got, fmt.Sprintf("%d:%d: %s", f.Line, f.Column, f.Message))
			}
		}
		sort.Strings(got)
		return got
	}
	const want = "3:36: WRITE_EXTERNAL_STORAGE no longer provides write access when targeting Android 10+"
	if got := scan(); strings.Join(got, "\n") != want {
		t.Fatalf("targetSdk 30 from the catalog: got %q, want %q", got, want)
	}
	for _, target := range []int{28, 33} {
		write("gradle/libs.versions.toml", catalog(target))
		warm := scan()
		uncached := scan("--no-cache")
		if strings.Join(warm, "\n") != strings.Join(uncached, "\n") {
			t.Fatalf("catalog targetSdk %d: warm %q, --no-cache %q", target, warm, uncached)
		}
		if target == 28 && len(uncached) != 0 {
			t.Fatalf("catalog targetSdk 28: got %q, want none", uncached)
		}
	}
}
