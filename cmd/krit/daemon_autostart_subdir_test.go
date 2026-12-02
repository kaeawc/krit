package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// autostartFindings runs one scan from dir with daemon autostart on and returns its findings array and whether
// the daemon served it.
func autostartFindings(t *testing.T, dir string, args ...string) (string, bool) {
	t.Helper()
	full := append([]string{"--no-fir", "--no-type-oracle", "-f", "json"}, args...)
	cmd := exec.Command(binPath, full...)
	cmd.Dir = dir
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "KRIT_NO_DAEMON_AUTOSTART=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()
	var report struct {
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("krit %v: invalid JSON: %v\nstdout=%q stderr=%q", full, err, stdout.String(), stderr.String())
	}
	out, err := json.Marshal(report.Findings)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), strings.Contains(stderr.String(), "info: using daemon")
}

// A daemon autostarted by a scan from a subdirectory serves the next scan the
// findings of an edit made right after the autostart (#1862).
func TestDaemonAutostartedFromSubdirectoryFollowsAnImmediateEdit(t *testing.T) {
	buildDaemonBinary(t)
	for i := 0; i < 3; i++ {
		repo := shortTempDir(t)
		sub := filepath.Join(repo, "sub")
		writeRepoFile(t, repo, "sub/A.kt", "package p\n\nfun a() {}\n")
		writeRepoFile(t, repo, "B.kt", "package p\n\nfun b() {}\n")
		t.Cleanup(func() { _, _, _ = runKrit(t, "daemon", "stop", "--repo", repo) })
		args := []string{"--enable-rules", "EmptyFunctionBlock", ".."}

		if _, daemon := autostartFindings(t, sub, args...); !daemon {
			t.Skip("autostart did not serve the scan through a daemon")
		}
		writeRepoFile(t, repo, "B.kt", "package p\n\nfun b() {}\n\nfun c() {}\n")
		got, daemon := autostartFindings(t, sub, args...)
		if !daemon {
			t.Fatalf("round %d: second scan was not served by the daemon", i)
		}
		want := parityFindings(t, sub, false, args...)
		if got != want {
			t.Fatalf("round %d: daemon scan after the edit differs from cold:\ndaemon: %s\ncold:   %s", i, got, want)
		}
	}
}
