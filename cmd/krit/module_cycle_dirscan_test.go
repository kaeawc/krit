package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A two-module Gradle cycle is reported when the build directory is scanned, as when a file in it is: the finding
// sits on a build script, and the Kotlin script policy dropped it as a finding of an architecture rule on a .kts
// file (#1761).
func TestModuleDependencyCycleIsReportedOnADirectoryScan(t *testing.T) {
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "android/settings.gradle.kts", "include(\":app\", \":lib\")\n")
	writeRepoFile(t, repo, "android/app/build.gradle.kts", "plugins { id(\"com.android.application\") }\n\ndependencies {\n  implementation(project(\":lib\"))\n}\n")
	writeRepoFile(t, repo, "android/lib/build.gradle.kts", "plugins { id(\"com.android.library\") }\n\ndependencies {\n  implementation(project(\":app\"))\n}\n")
	writeRepoFile(t, repo, "android/app/src/main/kotlin/A.kt", "package a\n\nclass A\n")
	writeRepoFile(t, repo, "android/lib/src/main/kotlin/L.kt", "package l\n\nclass L\n")

	for name, args := range map[string][]string{
		"directory":     {"--enable-rules", "ModuleDependencyCycle", "android"},
		"inside":        {"--enable-rules", "ModuleDependencyCycle", "."},
		"a Kotlin file": {"--enable-rules", "ModuleDependencyCycle", filepath.Join("android", "app", "src", "main", "kotlin", "A.kt")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo
			if name == "inside" {
				dir = filepath.Join(repo, "android")
			}
			got := parityFindings(t, dir, false, args...)
			if !strings.Contains(got, "ModuleDependencyCycle") {
				t.Fatalf("the cycle is not reported: %s", got)
			}
		})
	}
}
