package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// cliFindings runs one in-process CLI scan (no daemon) with the caches on, so
// it adopts and writes the .krit caches a daemon later starts from.
func cliFindings(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"--no-fir", "--no-type-oracle", "-f", "json", "--no-daemon"}, args...)
	stdout, stderr, code := runKritInDir(t, dir, full...)
	if code > 1 {
		t.Fatalf("krit %v: exit=%d stderr=%q", full, code, stderr)
	}
	var report struct {
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("krit %v: invalid JSON: %v\nstdout=%q", full, err, stdout)
	}
	out, err := json.Marshal(report.Findings)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// noDuplicateFindings fails when a findings array holds one finding twice.
func noDuplicateFindings(t *testing.T, label, findings string) {
	t.Helper()
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(findings), &list); err != nil {
		t.Fatalf("%s: invalid findings: %v", label, err)
	}
	seen := map[string]bool{}
	for _, f := range list {
		if seen[string(f)] {
			t.Errorf("%s: duplicate finding %s", label, f)
		}
		seen[string(f)] = true
	}
}

// A daemon scan and the CLI warm runs around it report what a cold run reports
// after only the file declaring a typealias changes. Use.kt's findings read
// the alias through the resolver, so they must not outlive the alias edit.
// The CLI and the daemon share the per-file analysis cache but are separate
// binaries with separate cache keys and, scanning ".", separate bundle
// manifests: once the daemon had refreshed the cache after the edit, the CLI's
// next warm run found nothing to seed the resolver-dependents pass from and
// merged its bundle's older row for Use.kt (#1971). No run may report a finding
// twice either.
func TestDaemonAdoptingCLICachesFollowsAliasEdit(t *testing.T) {
	for _, root := range []string{"absolute", "dot"} {
		// restart: the daemon is stopped across the edit, a CLI scan refreshes
		// the caches, and a new daemon adopts them.
		for _, restart := range []bool{false, true} {
			name := root + "/live-daemon"
			if restart {
				name = root + "/restarted-daemon"
			}
			t.Run(name, func(t *testing.T) { checkDaemonAdoptingCLICachesFollowsAliasEdit(t, root == "dot", restart) })
		}
	}
}

func checkDaemonAdoptingCLICachesFollowsAliasEdit(t *testing.T, dot, restart bool) {
	const (
		viewClass = "package p\n\nimport android.content.Context\nimport android.view.View\n\nclass KView(c: Context) : View(c) {\n  override fun toString(): String = \"k\"\n}\n\nclass Plain\n"
		alias     = "package p\n\ntypealias KV = KView\n"
		use       = "package p\n\nfun KV.f() =\n  toString()\n"
	)
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "KView.kt", viewClass)
	writeRepoFile(t, repo, "Alias.kt", alias)
	writeRepoFile(t, repo, "Use.kt", use)
	scanRoot := repo
	if dot {
		scanRoot = "."
	}
	args := []string{"--enable-rules", "DoNotCallViewToString", scanRoot}

	cold := parityFindings(t, repo, false, args...)
	if !strings.Contains(cold, "DoNotCallViewToString") {
		t.Fatalf("cold run lacks the DoNotCallViewToString finding: %s", cold)
	}
	cliFindings(t, repo, args...) // CLI cold run writes the caches
	if warm := cliFindings(t, repo, args...); warm != cold {
		t.Fatalf("CLI warm run differs from cold:\nwarm: %s\ncold: %s", warm, cold)
	}
	startParityDaemon(t, repo)
	if got := parityFindings(t, repo, true, args...); got != cold {
		t.Fatalf("first daemon scan differs from cold:\ndaemon: %s\ncold:   %s", got, cold)
	}

	for _, edit := range []struct{ name, alias string }{
		{"nullable alias", "package p\n\ntypealias KV = KView?\n"},
		{"non-View alias", "package p\n\ntypealias KV = Plain\n"},
		{"View alias again", alias},
	} {
		// Scans with no edits replay the stored bundle without rebuilding the
		// resolver; they must keep the declarations the manifest records, or
		// the edit below is replayed stale.
		quiet := parityFindings(t, repo, false, args...)
		if got := cliFindings(t, repo, args...); got != quiet {
			t.Fatalf("%s: CLI warm run before the edit differs from cold:\nwarm: %s\ncold: %s", edit.name, got, quiet)
		}
		if got := parityFindings(t, repo, true, args...); got != quiet {
			t.Fatalf("%s: daemon scan before the edit differs from cold:\ndaemon: %s\ncold:   %s", edit.name, got, quiet)
		}
		if restart {
			if _, _, code := runKrit(t, "daemon", "stop", "--repo", repo); code != 0 {
				t.Fatalf("%s: daemon stop: exit=%d", edit.name, code)
			}
			writeRepoFile(t, repo, "Alias.kt", edit.alias)
			want := parityFindings(t, repo, false, args...)
			cliGot := cliFindings(t, repo, args...)
			noDuplicateFindings(t, edit.name+": CLI warm run", cliGot)
			if cliGot != want {
				t.Fatalf("%s: CLI warm run differs from cold:\nwarm: %s\ncold: %s", edit.name, cliGot, want)
			}
			startParityDaemon(t, repo)
			daemonGot := parityFindings(t, repo, true, args...)
			noDuplicateFindings(t, edit.name+": restarted daemon scan", daemonGot)
			if daemonGot != want {
				t.Fatalf("%s: restarted daemon scan differs from cold:\ndaemon: %s\ncold:   %s", edit.name, daemonGot, want)
			}
			continue
		}
		writeRepoFile(t, repo, "Alias.kt", edit.alias)
		waitDaemonSawEdit(t, repo)
		want := parityFindings(t, repo, false, args...)
		daemonGot := parityFindings(t, repo, true, args...)
		noDuplicateFindings(t, edit.name+": daemon scan", daemonGot)
		if daemonGot != want {
			t.Fatalf("%s: daemon scan differs from cold:\ndaemon: %s\ncold:   %s", edit.name, daemonGot, want)
		}
		cliGot := cliFindings(t, repo, args...)
		noDuplicateFindings(t, edit.name+": CLI warm run", cliGot)
		if cliGot != want {
			t.Fatalf("%s: CLI warm run differs from cold:\nwarm: %s\ncold: %s", edit.name, cliGot, want)
		}
	}
}
