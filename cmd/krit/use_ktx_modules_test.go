package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Without a Gradle model, UseKtx's library check reads the project's library facts, which merge every module's
// declared dependencies: a module depending only on androidx.core is reported when another module of the project
// declares core-ktx. With a stamped model, a module whose resolved classpath certainly lacks it is not reported
// (TestLibraryGatedRulesReadTheResolvedClasspath, #2108). This pins the behaviour without a model, and that no module
// is reported when none declares core-ktx.
func TestUseKtxLibraryCheckIsProjectWide(t *testing.T) {
	const source = "package com.example.%s\n\nimport android.net.Uri\n\nclass Links {\n" +
		"    fun home() = Uri.parse(\"https://example.com\")\n}\n"
	buildOf := func(plugin, namespace, dep string) string {
		return "plugins {\n    id(\"" + plugin + "\")\n}\n\nandroid {\n    namespace = \"" + namespace + "\"\n    compileSdk = 36\n}\n\n" +
			"dependencies {\n    implementation(\"" + dep + "\")\n}\n"
	}
	for _, tc := range []struct {
		name   string
		appDep string
		want   []string
	}{
		{"app declares core-ktx", "androidx.core:core-ktx:1.16.0", []string{"app", "lib"}},
		{"no module declares core-ktx", "androidx.core:core:1.16.0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			manifest := "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n"
			write("settings.gradle.kts", "include(\":app\", \":lib\")\n")
			write("app/build.gradle.kts", buildOf("com.android.application", "com.example.app", tc.appDep))
			write("app/src/main/AndroidManifest.xml", manifest)
			write("app/src/main/java/com/example/app/Links.kt", strings.Replace(source, "%s", "app", 1))
			write("lib/build.gradle.kts", buildOf("com.android.library", "com.example.lib", "androidx.core:core:1.16.0"))
			write("lib/src/main/AndroidManifest.xml", manifest)
			write("lib/src/main/java/com/example/lib/Links.kt", strings.Replace(source, "%s", "lib", 1))

			stdout, stderr, _ := runKrit(t, "--no-daemon", "--no-cache", "--enable-rules", "UseKtx", "-f", "json", project)
			var report struct {
				Findings []struct {
					File string `json:"file"`
					Rule string `json:"rule"`
				} `json:"findings"`
			}
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
			}
			var got []string
			for _, f := range report.Findings {
				if f.Rule != "UseKtx" {
					continue
				}
				rel, err := filepath.Rel(project, f.File)
				if err != nil {
					rel = f.File
				}
				got = append(got, strings.Split(filepath.ToSlash(rel), "/")[0])
			}
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("UseKtx reported in modules %v, want %v", got, tc.want)
			}
		})
	}
}
