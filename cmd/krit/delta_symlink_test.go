package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const deltaSymlinkClean = "package demo\n\nfun ok() = 1\n"

const deltaSymlinkSwallowed = "package demo\n\nfun ok() = 1\n\nfun bad() {\n    try {\n        ok()\n    } catch (e: Exception) {\n    }\n}\n"

// deltaSymlinkRepo is a repository whose last commit adds an empty catch
// block, and a symlink to it beside it.
func deltaSymlinkRepo(t *testing.T) (repo, link string) {
	t.Helper()
	// Physical, so only the link below is a symlinked spelling (macOS /tmp is one).
	base, err := filepath.EvalSymlinks(neutralTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(base, "repo")
	writeRepoFile(t, repo, "src/A.kt", deltaSymlinkClean)
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	writeRepoFile(t, repo, "src/A.kt", deltaSymlinkSwallowed)
	gitIn(t, repo, "commit", "-q", "-a", "-m", "change")
	link = filepath.Join(base, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	return repo, link
}

// runDeltaIn runs a --delta scan of the last commit from dir, with PWD set to
// dir as a shell sets it, and returns the reported findings as file:rule.
func runDeltaIn(t *testing.T, dir string, scanPath string) ([]string, string, int) {
	t.Helper()
	cmd := exec.Command(binPath, "--no-daemon", "--no-fir", "--no-type-oracle", "--no-cache", "-f", "json",
		"--delta", "HEAD~1", scanPath)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PWD="+dir)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run krit: %v", err)
		}
		code = exitErr.ExitCode()
	}
	if code > 1 {
		return nil, stderr.String(), code
	}
	var report struct {
		Findings []struct {
			File string `json:"file"`
			Rule string `json:"rule"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("parse JSON: %v\n%s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	var got []string
	for _, f := range report.Findings {
		got = append(got, f.File+":"+f.Rule)
	}
	slices.Sort(got)
	return got, stderr.String(), code
}

// --delta run from a directory reached through a symlink reports what the run
// from the physical path reports. git names the repository by its physical
// path, so the scan path did not map into the base worktree, the base scan
// scanned this checkout, and every new finding was filtered out (#2261).
func TestDeltaThroughASymlinkedDirectoryReportsNewFindings(t *testing.T) {
	repo, link := deltaSymlinkRepo(t)
	want, stderr, code := runDeltaIn(t, repo, ".")
	if code > 1 || len(want) == 0 {
		t.Fatalf("physical path: exit=%d findings=%v, want the new empty catch block\n%s", code, want, stderr)
	}
	for _, tc := range []struct{ name, dir, path string }{
		{"relative scan path", link, "."},
		{"symlinked absolute scan path", repo, link},
		{"symlinked working directory and scan path", link, link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, stderr, code := runDeltaIn(t, tc.dir, tc.path)
			if code > 1 {
				t.Fatalf("exit=%d\n%s", code, stderr)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("findings = %v, want %v as from the physical path\n%s", got, want, stderr)
			}
		})
	}
}

// A scan path outside the repository cannot be mapped into the base worktree.
// The base scan would scan this checkout and hide every finding, so --delta
// fails instead (#2261).
func TestDeltaFailsForAScanPathOutsideTheRepository(t *testing.T) {
	repo, _ := deltaSymlinkRepo(t)
	outside := filepath.Join(filepath.Dir(repo), "outside")
	writeRepoFile(t, outside, "B.kt", deltaSymlinkSwallowed)
	_, stderr, code := runDeltaIn(t, repo, outside)
	if code <= 1 || !strings.Contains(stderr, "outside the git repository") {
		t.Fatalf("exit=%d, want a --delta error naming the path outside the repository\n%s", code, stderr)
	}
}
