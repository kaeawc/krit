package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A daemon started with --repo naming a symlink to the checkout analyzes
// the tree, as a cold run through the same link does. Source collection and
// the watcher walked the link with filepath.WalkDir, which never descends
// into a root that is a symlink, so every scan reported 0 files (#1939).
func TestDaemonOnASymlinkedRepoMatchesColdRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	real := shortTempDir(t)
	writeRepoFile(t, real, "app/src/main/kotlin/demo/A.kt",
		"package demo\n\nfun example() {\n    val x = 1\n}\n")
	link := filepath.Join(shortTempDir(t), "repo")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	startParityDaemon(t, link)

	warm := parityFindings(t, link, true, link)
	cold := parityFindings(t, link, false, link)
	if !strings.Contains(cold, "A.kt") {
		t.Fatalf("cold run through the link lacks A.kt findings: %s", cold)
	}
	if warm != cold {
		t.Fatalf("daemon on a symlinked repo differs from a cold run:\ndaemon: %s\ncold:   %s", warm, cold)
	}

	// An edit below the root, made through the link, reaches the daemon:
	// its watcher watches the directories behind the link too.
	writeRepoFile(t, link, "app/src/main/kotlin/demo/A.kt",
		"package demo\n\nfun example() {\n    val x = 1\n    val y = 2\n}\n")
	waitDaemonSawEdit(t, link)
	before := cold
	warm = parityFindings(t, link, true, link)
	cold = parityFindings(t, link, false, link)
	if cold == before {
		t.Fatalf("the edit changed no cold-run finding; the check cannot see a missed edit: %s", cold)
	}
	if warm != cold {
		t.Fatalf("daemon scan after an edit through the link differs from a cold run:\ndaemon: %s\ncold:   %s", warm, cold)
	}
}
