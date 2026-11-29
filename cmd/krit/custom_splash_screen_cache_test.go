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

// CustomSplashScreen reads targetSdk from the build script. With no AndroidManifest.xml anywhere, a warm run after
// only targetSdk changes must report what a run without the cache does (#1891; the key fix is #1856).
func TestCustomSplashScreenWarmRunFollowsBuildScriptTargetSdk(t *testing.T) {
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
	script := func(target int) string {
		return fmt.Sprintf("plugins { id(\"com.android.application\") }\n\nandroid {\n    namespace = \"com.example\"\n"+
			"    compileSdk = 36\n    defaultConfig {\n        minSdk = 24\n        targetSdk = %d\n    }\n}\n", target)
	}
	write("settings.gradle.kts", "include(\":app\")\n")
	write("app/build.gradle.kts", script(30))
	write("app/src/main/java/com/example/SplashActivity.kt",
		"package com.example\n\nimport android.app.Activity\n\nclass SplashActivity : Activity()\n")
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--enable-rules", "CustomSplashScreen", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []struct {
				Rule string `json:"rule"`
				File string `json:"file"`
				Line int    `json:"line"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var got []string
		for _, f := range report.Findings {
			if f.Rule == "CustomSplashScreen" {
				got = append(got, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(got)
		return got
	}
	if cold := scan(); len(cold) != 0 {
		t.Fatalf("cold scan at targetSdk 30 = %v, want none", cold)
	}
	for _, target := range []int{31, 30} {
		write("app/build.gradle.kts", script(target))
		warm := scan()
		uncached := scan("--no-cache")
		if strings.Join(warm, " ") != strings.Join(uncached, " ") {
			t.Fatalf("targetSdk %d: warm %v, --no-cache %v", target, warm, uncached)
		}
		if target == 31 && strings.Join(uncached, " ") != "SplashActivity.kt:5" {
			t.Fatalf("targetSdk 31: --no-cache %v, want SplashActivity.kt:5", uncached)
		}
	}
}
