package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// RequiresFeature and RequiresWindowSdk read the annotations of androidx.webkit and androidx.window, so they report
// only when the module depends on the library. Adding or dropping the dependency edits only the build script; a warm
// run must follow it exactly as a cache-free run does, at the project and the module root. (Below the module root
// library facts do not see the build script yet, #2037.) Each step edits forward only, so a warm run can't pass by
// replaying an entry an earlier state wrote.
func TestAnnotatedAPIRulesWarmRunFollowsDependency(t *testing.T) {
	const source = "package com.example\n\nimport android.content.Context\nimport androidx.webkit.WebViewCompat\n" +
		"import androidx.window.layout.WindowInfoTracker\n\nclass Use(private val tracker: WindowInfoTracker) {\n" +
		"    fun f(context: Context) {\n        WebViewCompat.startSafeBrowsing(context, null)\n        tracker.supportedPostures\n    }\n}\n"
	buildOf := func(deps ...string) string {
		s := "plugins {\n    id(\"com.android.application\")\n}\n\nandroid {\n    namespace = \"com.example\"\n    compileSdk = 36\n}\n\ndependencies {\n"
		for _, d := range deps {
			s += "    implementation(\"" + d + "\")\n"
		}
		return s + "}\n"
	}
	const (
		webkit = "androidx.webkit:webkit:1.18.0"
		window = "androidx.window:window:1.5.1"
	)
	type counts struct{ feature, window int }
	for _, scan := range []string{"", "app"} {
		t.Run("scan /"+scan, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "project")
			write := func(rel, body string) {
				t.Helper()
				path := filepath.Join(project, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("settings.gradle.kts", "include(\":app\")\n")
			write("app/build.gradle.kts", buildOf())
			write("app/src/main/AndroidManifest.xml", "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n")
			write("app/src/main/java/com/example/Use.kt", source)
			count := func(args ...string) counts {
				t.Helper()
				stdout, stderr, _ := runKrit(t, append(append([]string{"--no-daemon", "--enable-rules",
					"RequiresFeature,RequiresWindowSdk", "-f", "json"}, args...), filepath.Join(project, scan))...)
				var report struct {
					Findings []struct {
						Rule string `json:"rule"`
					} `json:"findings"`
				}
				if err := json.Unmarshal([]byte(stdout), &report); err != nil {
					t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
				}
				var c counts
				for _, f := range report.Findings {
					switch f.Rule {
					case "RequiresFeature":
						c.feature++
					case "RequiresWindowSdk":
						c.window++
					}
				}
				return c
			}
			truth := func() counts { return count("--no-cache", "--no-cross-file-cache") }
			if warm, cold := count(), truth(); warm != (counts{}) || cold != (counts{}) {
				t.Fatalf("without the libraries: warm run %+v, cache-free %+v, want none", warm, cold)
			}
			for _, step := range []struct {
				deps []string
				want counts
			}{
				{[]string{webkit}, counts{feature: 1}},
				{[]string{webkit, window}, counts{feature: 1, window: 1}},
				{[]string{window}, counts{window: 1}},
			} {
				write("app/build.gradle.kts", buildOf(step.deps...))
				if warm, cold := count(), truth(); warm != cold || cold != step.want {
					t.Fatalf("with %v: warm run %+v, cache-free %+v, want %+v for both", step.deps, warm, cold, step.want)
				}
			}
		})
	}
}
