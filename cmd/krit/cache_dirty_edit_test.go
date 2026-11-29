package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// gitIn runs git in dir with a fixed identity and no system or global
// config, and without the caller's GIT_DIR / GIT_WORK_TREE / GIT_INDEX_FILE,
// so the test does not depend on the machine's git setup. It skips the test
// when git is not installed.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	full := append([]string{"-c", "user.name=krit-test", "-c", "user.email=krit-test@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "GIT_DIR="), strings.HasPrefix(kv, "GIT_WORK_TREE="), strings.HasPrefix(kv, "GIT_INDEX_FILE="):
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// An uncommitted edit in a git checkout is stored in the per-file cache. The
// first run after the edit skipped the cache save for a small git-dirty
// delta, expecting the next run to reanalyze the file, but the next runs were
// served from the findings bundle and never saved either. The edited file
// stayed a miss on every later run, and warm cross-file findings stopped
// being reused (#1967).
func TestUncommittedEditIsCachedForLaterRuns(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	files := map[string]string{
		"src/main/kotlin/demo/A.kt": "package demo\n\nclass A {\n    fun a() = B().b()\n}\n",
		"src/main/kotlin/demo/B.kt": "package demo\n\nclass B {\n    fun b() = 1\n}\n",
		"src/main/kotlin/demo/C.kt": "package demo\n\nprivate fun unused() = 2\n",
	}
	for rel, content := range files {
		writeRepoFile(t, root, rel, content)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "seed")

	scan := func(extra ...string) (findings, stderr string) {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "-f", "json", "-v"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		return stdout, stderr
	}
	cached := func(stderr string) string {
		t.Helper()
		m := cachedFilesRE.FindStringSubmatch(stderr)
		if m == nil {
			t.Fatalf("no cache summary in -v output:\n%s", stderr)
		}
		return m[1] + "/" + m[2]
	}

	scan()
	if _, stderr := scan(); cached(stderr) != "3/3" {
		t.Fatalf("no-op run after the prime: cache %s, want 3/3", cached(stderr))
	}
	edited := filepath.Join(root, "src/main/kotlin/demo/B.kt")
	f, err := os.OpenFile(edited, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n// comment edit\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if _, stderr := scan(); cached(stderr) != "2/3" {
		t.Fatalf("first run after the edit: cache %s, want 2/3", cached(stderr))
	}
	var warm string
	for run := 2; run <= 3; run++ {
		findings, stderr := scan()
		if cached(stderr) != "3/3" {
			t.Fatalf("run %d after the edit: cache %s, want 3/3 (the edited file's entry was never stored)", run, cached(stderr))
		}
		warm = findings
	}
	fresh, _ := scan("--no-cache")
	if len(findingKeys(t, fresh)) == 0 {
		t.Fatal("--no-cache reported no findings; the test project no longer exercises the cache")
	}
	if got, want := findingKeys(t, warm), findingKeys(t, fresh); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("warm findings after the edit differ from --no-cache:\nwarm:  %v\nfresh: %v", got, want)
	}
}

// A per-file cache that lost entries after the findings bundle was saved (a
// concurrent writer renaming an older snapshot over it, a failed or dropped
// save) is repaired by the next run. Every later run used to hit the bundle
// and never dispatch, so the missing entries were never written back (#1996).
func TestLostPerFileSaveIsRepairedOnTheNextRun(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	files := map[string]string{
		"src/main/kotlin/demo/A.kt": "package demo\n\nclass A {\n    fun a() = B().b()\n}\n",
		"src/main/kotlin/demo/B.kt": "package demo\n\nclass B {\n    fun b() = 1\n}\n",
		"src/main/kotlin/demo/C.kt": "package demo\n\nprivate fun unused() = 2\n",
	}
	for rel, content := range files {
		writeRepoFile(t, root, rel, content)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "seed")

	scan := func(extra ...string) (findings, stderr string) {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "-f", "json", "-v"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		return stdout, stderr
	}
	cached := func(stderr string) string {
		t.Helper()
		m := cachedFilesRE.FindStringSubmatch(stderr)
		if m == nil {
			t.Fatalf("no cache summary in -v output:\n%s", stderr)
		}
		return m[1] + "/" + m[2]
	}

	scan()
	if _, stderr := scan(); cached(stderr) != "3/3" {
		t.Fatalf("no-op run after the prime: cache %s, want 3/3", cached(stderr))
	}
	cacheFiles, _ := filepath.Glob(filepath.Join(root, ".krit", "cache", "*.cache"))
	if len(cacheFiles) != 1 {
		t.Fatalf("per-file cache files = %v, want one", cacheFiles)
	}
	stale, err := os.ReadFile(cacheFiles[0])
	if err != nil {
		t.Fatal(err)
	}

	writeRepoFile(t, root, "src/main/kotlin/demo/B.kt", "package demo\n\nclass B {\n    fun b() = 1\n}\n// comment edit\n")
	scan() // saves the per-file cache and the findings bundle for the edit
	// The per-file save is lost: an older snapshot without the edited file's
	// entry replaces it.
	if err := os.WriteFile(cacheFiles[0], stale, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, stderr := scan(); cached(stderr) != "2/3" {
		t.Fatalf("run after the lost save: cache %s, want 2/3 (it repairs the missing entry)", cached(stderr))
	}
	var warm string
	for run := 2; run <= 3; run++ {
		findings, stderr := scan()
		if cached(stderr) != "3/3" {
			t.Fatalf("run %d after the lost save: cache %s, want 3/3 (the lost entry was never written back)", run, cached(stderr))
		}
		warm = findings
	}
	fresh, _ := scan("--no-cache")
	if got, want := findingKeys(t, warm), findingKeys(t, fresh); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("warm findings after the repair differ from --no-cache:\nwarm:  %v\nfresh: %v", got, want)
	}
}

// findingKeys returns each finding's rule, file and position, sorted, from a
// JSON report.
func findingKeys(t *testing.T, report string) []string {
	t.Helper()
	var out struct {
		Findings []struct {
			Rule   string `json:"rule"`
			File   string `json:"file"`
			Line   int    `json:"line"`
			Column int    `json:"column"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(report), &out); err != nil {
		t.Fatalf("invalid JSON report: %v\n%s", err, report)
	}
	keys := make([]string, len(out.Findings))
	for i, f := range out.Findings {
		keys[i] = fmt.Sprintf("%s %s:%d:%d", f.Rule, f.File, f.Line, f.Column)
	}
	sort.Strings(keys)
	return keys
}

// The per-file cache file holds one run configuration, while the findings
// bundle keeps one per configuration. After a run with other rules every file
// misses without any entry being lost, so the lost-save repair must not
// decline the bundle then: two alternating configurations would rewrite the
// cache on each switch and never hit their bundles again (#1996).
func TestAlternatingConfigurationsKeepTheirBundles(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	writeRepoFile(t, root, "src/main/kotlin/demo/A.kt", "package demo\n\nclass A {\n    fun a() = 1\n}\n")
	writeRepoFile(t, root, "src/main/kotlin/demo/B.kt", "package demo\n\nprivate fun unused() = 2\n")
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "seed")
	scan := func(extra ...string) string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "--perf", "-f", "json"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		return stdout
	}
	configs := [][]string{nil, {"--all-rules"}}
	for round := 0; round < 2; round++ {
		for _, extra := range configs {
			scan(extra...)
		}
	}
	for _, extra := range configs {
		report := scan(extra...)
		if strings.Contains(report, "perFileCacheRepair") || !bundleServed(t, report) {
			t.Fatalf("krit %v after the other configuration was not served from its bundle:\n%s", extra, report)
		}
	}
}

// bundleServed reports whether a --perf JSON report's run was served from the
// findings bundle: the pre-parse shortcut's bundleOutcome or the post-index
// dispatchPath says so.
func bundleServed(t *testing.T, report string) bool {
	t.Helper()
	var out struct {
		PerfTiming json.RawMessage `json:"perfTiming"`
	}
	if err := json.Unmarshal([]byte(report), &out); err != nil {
		t.Fatalf("invalid JSON report: %v", err)
	}
	var served bool
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			name, _ := v["name"].(string)
			for _, key := range []string{"attributes", "details"} {
				if attrs, ok := v[key].(map[string]any); ok {
					if name == "bundleOutcome" && attrs["outcome"] == "hit" || name == "dispatchPath" && attrs["path"] == "cacheHitFullBundle" {
						served = true
					}
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	var tree any
	if err := json.Unmarshal(out.PerfTiming, &tree); err != nil {
		t.Fatalf("invalid perfTiming: %v", err)
	}
	walk(tree)
	return served
}

// A file deleted and then re-created with the same content rejoins the
// per-file cache. With only a cross-file rule active, the runs after the
// re-creation hit the findings bundle, which skipped the per-file save, so
// every later run kept reporting the file as a miss (#1886, fixed by the
// #1996 repair).
func TestRecreatedFileRejoinsThePerFileCache(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	b := "package demo\n\nfun use() = A().hidden()\n"
	writeRepoFile(t, root, "src/main/kotlin/demo/A.kt",
		"package demo\n\nimport androidx.annotation.VisibleForTesting\n\nclass A {\n    @VisibleForTesting\n    fun hidden() = 1\n}\n")
	bPath := writeRepoFile(t, root, "src/main/kotlin/demo/B.kt", b)

	scan := func(extra ...string) (findings, cache string) {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "-f", "json", "-v",
			"--enable-rules", "VisibleForTestingCallerInNonTest"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		m := cachedFilesRE.FindStringSubmatch(stderr)
		if m == nil {
			return stdout, "" // --no-cache prints no cache summary
		}
		return stdout, m[1] + "/" + m[2]
	}

	scan()
	if err := os.Remove(bPath); err != nil {
		t.Fatal(err)
	}
	scan()
	writeRepoFile(t, root, "src/main/kotlin/demo/B.kt", b)
	scan() // the re-created file is a miss here
	var warm string
	for run := 2; run <= 3; run++ {
		findings, cache := scan()
		if cache != "2/2" {
			t.Fatalf("warm run %d after the re-creation: cache %s, want 2/2 (the re-created file never rejoined the cache)", run, cache)
		}
		warm = findings
	}
	fresh, _ := scan("--no-cache")
	if got, want := findingKeys(t, warm), findingKeys(t, fresh); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("warm findings differ from --no-cache:\nwarm:  %v\nfresh: %v", got, want)
	}
}
