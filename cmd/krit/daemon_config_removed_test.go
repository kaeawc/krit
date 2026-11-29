package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// After krit.yml is deleted, a daemon scan that dispatches again (here
// because a new source file arrived) must not apply the deleted file's rule
// excludes, and must not write findings computed under them to the on-disk
// cache: a later --no-daemon warm run replayed them (#2045).
func TestDaemonForgetsTheExcludesOfADeletedConfig(t *testing.T) {
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "src/main/kotlin/a/A.kt",
		"package a\n\nimport java.io.Serializable\n\nclass A : Serializable\n")
	startParityDaemon(t, repo)

	rules := []string{"--enable-rules", "SerialVersionUIDInSerializableClass", repo}
	reportsA := func(findings string) int { return strings.Count(findings, "A.kt") }

	if got := parityFindings(t, repo, true, rules...); reportsA(got) != 1 {
		t.Fatalf("no config: want A.kt reported once, got %s", got)
	}
	writeRepoFile(t, repo, "krit.yml",
		"style:\n  SerialVersionUIDInSerializableClass:\n    excludes: [\"**/A.kt\"]\n")
	waitDaemonSawEdit(t, repo)
	if got := parityFindings(t, repo, true, rules...); reportsA(got) != 0 {
		t.Fatalf("with the exclude: want no A.kt finding, got %s", got)
	}
	if err := os.Remove(filepath.Join(repo, "krit.yml")); err != nil {
		t.Fatal(err)
	}
	waitDaemonSawEdit(t, repo)
	if got := parityFindings(t, repo, true, rules...); reportsA(got) != 1 {
		t.Fatalf("config removed: want A.kt reported once, got %s", got)
	}
	writeRepoFile(t, repo, "src/main/kotlin/a/New.kt", "package a\n\nval y = 1\n")
	waitDaemonSawEdit(t, repo)

	warm := parityFindings(t, repo, true, rules...)
	cold := parityFindings(t, repo, false, rules...)
	if reportsA(cold) != 1 {
		t.Fatalf("cold run: want A.kt reported once, got %s", cold)
	}
	if warm != cold {
		t.Fatalf("daemon scan after a new file differs from a cold run:\ndaemon: %s\ncold:   %s", warm, cold)
	}

	// The daemon's scans wrote the on-disk caches; a CLI warm run reads them.
	if _, _, code := runKrit(t, "daemon", "stop", "--repo", repo); code != 0 {
		t.Fatalf("daemon stop: exit=%d", code)
	}
	args := append([]string{"--no-fir", "--no-type-oracle", "-f", "json", "--no-daemon"}, rules...)
	stdout, stderr, code := runKritInDir(t, repo, args...)
	if code > 1 {
		t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
	}
	var report struct {
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid JSON: %v\nstdout=%q", err, stdout)
	}
	cliWarm, err := json.Marshal(report.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if string(cliWarm) != cold {
		t.Fatalf("--no-daemon warm run differs from a cold run:\nwarm: %s\ncold: %s", cliWarm, cold)
	}
}
