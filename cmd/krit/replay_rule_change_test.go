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

// The findings manifest is keyed on the repo and scan paths only, so a warm
// run after a krit.yml edit loads the bundle the old config produced. A
// multi-file edit in the same run must not replay that bundle: the files
// outside the affected set would keep the old config's verdicts (#2212).
func TestWarmReplayAfterConfigEditMatchesFresh(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("A.kt", "package p\n\nfun helper(): Int = 1\n")
	write("B.kt", "package p\n\nfun caller(): Int = helper()\n")
	write("C.kt", "package p\n\nfun other(): Int = 2\n")
	for _, name := range []string{"D", "E", "F", "G", "H"} {
		write(name+".kt", fmt.Sprintf("package p\n\nfun magic%s(n: Int): Int {\n    return n * 42\n}\n", name))
	}
	cfg := filepath.Join(t.TempDir(), "krit.yml")
	writeConfig := func(ignore string) {
		t.Helper()
		body := fmt.Sprintf("style:\n  MagicNumber:\n    ignoreNumbers: [%s]\n", ignore)
		if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	scan := func(extra ...string) (string, string) {
		t.Helper()
		args := append([]string{"--no-fir", "--no-daemon", "--no-type-oracle", "--enable-rules", "DeadCode,MagicNumber", "--config", cfg, "-f", "json", "-q", "--perf"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit %v exited %d: %s", extra, code, stderr)
		}
		var report struct {
			Findings []scopeFinding    `json:"findings"`
			Perf     []json.RawMessage `json:"perfTiming"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON for %v: %v", extra, err)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "MagicNumber" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, " "), perfAttrIn(report.Perf, "dispatchAffectedSetPath", "reason")
	}

	writeConfig(`"-1", "0", "1", "2", "42"`)
	scan()

	// Pin: a multi-file edit under the same config replays.
	write("A.kt", "package p\n\nfun helper(): Int = 1\n\nfun added(): Int = 1\n")
	write("C.kt", "package p\n\nfun other(): Int = 3\n")
	if warm, reason := scan(); reason != "hit" {
		t.Fatalf("same config: affected-set reason %q, want \"hit\" (findings [%s]); the test no longer exercises the replay", reason, warm)
	}

	// The config edit makes 42 a magic number again in every file.
	writeConfig(`"-1", "0", "1", "2"`)
	write("A.kt", "package p\n\nfun helper(): Int = 1\n\nfun added(): Int = 1\n\nfun added2(): Int = 2\n")
	write("C.kt", "package p\n\nfun other(): Int = 4\n")
	warm, reason := scan()
	fresh, _ := scan("--no-cache", "--no-cross-file-cache")
	if !strings.Contains(fresh, "H.kt") {
		t.Fatalf("fresh run misses the unedited files' MagicNumber findings: [%s]", fresh)
	}
	if warm != fresh {
		t.Fatalf("warm run after a config edit (affected-set reason %q): [%s], fresh: [%s]", reason, warm, fresh)
	}
	if reason != "rules_changed" {
		t.Fatalf("affected-set reason after a config edit = %q, want \"rules_changed\"", reason)
	}
}

// perfAttrIn returns attribute attr of the first perf entry named name.
func perfAttrIn(entries []json.RawMessage, name, attr string) string {
	for _, raw := range entries {
		var e struct {
			Name       string            `json:"name"`
			Attributes map[string]string `json:"attributes"`
			Children   []json.RawMessage `json:"children"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.Name == name {
			return e.Attributes[attr]
		}
		if v := perfAttrIn(e.Children, name, attr); v != "" {
			return v
		}
	}
	return ""
}
