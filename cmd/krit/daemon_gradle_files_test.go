package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// gradleFilesProject writes a one-module project whose Kotlin version is
// known, so ObsoleteKotlinVersionFlags reads its gradle.properties.
func gradleFilesProject(t *testing.T) string {
	t.Helper()
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "settings.gradle.kts", "rootProject.name = \"demo\"\ninclude(\":app\")\n")
	writeRepoFile(t, repo, "build.gradle.kts", "plugins { kotlin(\"jvm\") version \"2.4.21\" }\n")
	writeRepoFile(t, repo, "app/build.gradle.kts", "plugins { kotlin(\"jvm\") }\n")
	writeRepoFile(t, repo, "app/src/main/kotlin/Main.kt", "package app\n\nfun main() {}\n")
	return repo
}

// A daemon scan after a gradle.properties edit reports what a cold run
// reports. The watcher had no case for the file, so removing
// kotlin.experimental.tryK2 kept its ObsoleteKotlinVersionFlags finding on
// every warm run (#1975).
func TestDaemonScanAfterGradlePropertiesEditMatchesColdRun(t *testing.T) {
	repo := gradleFilesProject(t)
	writeRepoFile(t, repo, "gradle.properties", "org.gradle.jvmargs=-Xmx2g\nkotlin.experimental.tryK2=true\n")
	startParityDaemon(t, repo)

	args := []string{"--enable-rules", "ObsoleteKotlinVersionFlags", repo}
	if got := parityFindings(t, repo, true, args...); !strings.Contains(got, "kotlin.experimental.tryK2") {
		t.Fatalf("first daemon scan lacks the tryK2 finding: %s", got)
	}
	writeRepoFile(t, repo, "gradle.properties", "org.gradle.jvmargs=-Xmx2g\n")
	waitDaemonSawEdit(t, repo)
	warm := parityFindings(t, repo, true, args...)
	cold := parityFindings(t, repo, false, args...)
	if strings.Contains(cold, "kotlin.experimental.tryK2") {
		t.Fatalf("cold run still reports the removed property: %s", cold)
	}
	if warm != cold {
		t.Fatalf("daemon scan after the edit differs from a cold run:\ndaemon: %s\ncold:   %s", warm, cold)
	}
}

// A daemon scan after a libs.versions.toml content edit reports what a cold
// run reports. The findings bundle did not track the catalog, so the
// VersionCatalogDuplicateVersion finding survived the edit, even on a daemon
// started after it (#1975).
func TestDaemonScanAfterVersionCatalogEditMatchesColdRun(t *testing.T) {
	repo := gradleFilesProject(t)
	catalog := "[versions]\nfoo = \"1.0.0\"\nbar = \"1.0.0\"\n"
	writeRepoFile(t, repo, "gradle/libs.versions.toml", catalog)
	startParityDaemon(t, repo)

	args := []string{"--enable-rules", "VersionCatalogDuplicateVersion", repo}
	if got := parityFindings(t, repo, true, args...); !strings.Contains(got, "VersionCatalogDuplicateVersion") {
		t.Fatalf("first daemon scan lacks the duplicate-version finding: %s", got)
	}
	writeRepoFile(t, repo, "gradle/libs.versions.toml", "[versions]\nfoo = \"1.0.0\"\nbar = \"2.0.0\"\n")
	waitDaemonSawEdit(t, repo)
	warm := parityFindings(t, repo, true, args...)
	cold := parityFindings(t, repo, false, args...)
	if strings.Contains(cold, "VersionCatalogDuplicateVersion") {
		t.Fatalf("cold run still reports the removed duplicate: %s", cold)
	}
	if warm != cold {
		t.Fatalf("daemon scan after the edit differs from a cold run:\ndaemon: %s\ncold:   %s", warm, cold)
	}
}

// A daemon scan reports paths relative to its own scan root, whatever roots
// earlier scans used. Scanning ".", then the absolute path, then ".." from
// inside lib/ left paths such as lib/app/src/main/kotlin/Main.kt, which do not
// exist (#1975).
func TestDaemonScansOfMixedRootsMatchColdRuns(t *testing.T) {
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "settings.gradle.kts", "include(\":app\", \":lib\")\n")
	for _, m := range []string{"app", "lib"} {
		writeRepoFile(t, repo, m+"/build.gradle.kts", "plugins { kotlin(\"jvm\") }\n")
	}
	writeRepoFile(t, repo, "lib/src/main/kotlin/Unused.kt", "package lib\n\nclass Unused\n")
	writeRepoFile(t, repo, "app/src/main/kotlin/Main.kt", "package app\n\nfun main() {}\n")
	startParityDaemon(t, repo)

	rules := []string{"--enable-rules", "ModuleDeadCode"}
	scans := []struct {
		name, dir, root string
	}{
		{"dot", repo, "."},
		{"absolute", repo, repo},
		{"parent from lib", filepath.Join(repo, "lib"), ".."},
	}
	for _, s := range scans {
		args := append(append([]string{}, rules...), s.root)
		warm := parityFindings(t, s.dir, true, args...)
		cold := parityFindings(t, s.dir, false, args...)
		if !strings.Contains(cold, "Unused") {
			t.Fatalf("%s: cold run lacks the Unused finding: %s", s.name, cold)
		}
		if warm != cold {
			t.Fatalf("%s: daemon scan differs from a cold run:\ndaemon: %s\ncold:   %s", s.name, warm, cold)
		}
	}
}

// A daemon scan after a build file adds or removes a module dependency reports what a cold run reports:
// DenyListedApi reads the module graph per file, so the daemon's per-file cache and findings bundle must miss
// (#2229).
func TestDaemonDenyListedApiAfterModuleDependencyEditMatchesColdRun(t *testing.T) {
	repo := shortTempDir(t)
	denyModuleProject(t, repo, "")
	startParityDaemon(t, repo)

	args := []string{"--enable-rules", "DenyListedApi", repo}
	if got := parityFindings(t, repo, true, args...); !strings.Contains(got, "DenyListedApi") {
		t.Fatalf("first daemon scan lacks the DenyListedApi finding: %s", got)
	}
	for _, deps := range []string{
		"dependencies { implementation(project(\":lib\")) }\n",
		"dependencies { testImplementation(project(\":lib\")) }\n",
	} {
		writeRepoFile(t, repo, "app/build.gradle.kts", "plugins { kotlin(\"jvm\") }\n"+deps)
		waitDaemonSawEdit(t, repo)
		warm := parityFindings(t, repo, true, args...)
		cold := parityFindings(t, repo, false, args...)
		if warm != cold {
			t.Fatalf("daemon scan after\n%s\ndiffers from a cold run:\ndaemon: %s\ncold:   %s", deps, warm, cold)
		}
		if want := strings.Contains(deps, "test"); strings.Contains(cold, "DenyListedApi") != want {
			t.Fatalf("cold run after\n%s\nreports DenyListedApi = %v, want %v: %s", deps, !want, want, cold)
		}
	}
}
