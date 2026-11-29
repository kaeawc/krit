package prepush

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var timeoutFlag = regexp.MustCompile(`-timeout[ =](\S+)`)

// lastTimeout returns the value of a go test command line's last -timeout
// flag (the one go test uses), or "" when it has none.
func lastTimeout(line string) string {
	m := timeoutFlag.FindAllStringSubmatch(line, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// dryRunMakeTest runs `make test` with scripts/go-test.sh in dry-run mode,
// so the recipe's shell runs (its timeout validation included) but go test
// is only printed, and env added to the environment.
func dryRunMakeTest(t *testing.T, root string, env ...string) ([]byte, error) {
	t.Helper()
	return dryRunMake(t, root, nil, env...)
}

// dryRunMake is dryRunMakeTest with extra make arguments, such as variable
// assignments.
func dryRunMake(t *testing.T, root string, args []string, env ...string) ([]byte, error) {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not on PATH")
	}
	cmd := exec.Command("make", append([]string{"-s", "test"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(append(os.Environ(), env...), "KRIT_GO_TEST_DRY_RUN=1")
	return cmd.CombinedOutput()
}

// makeTestTimeout returns the -timeout that `make test` passes to go test,
// with env added to the environment.
func makeTestTimeout(t *testing.T, root string, env ...string) string {
	t.Helper()
	out, err := dryRunMakeTest(t, root, env...)
	if err != nil {
		t.Fatalf("make test (dry run): %v\n%s", err, out)
	}
	var got string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "go test -p ") {
			got = lastTimeout(line)
		}
	}
	if got == "" {
		t.Fatalf("make test passes no -timeout:\n%s", out)
	}
	return got
}

// TestHookGoTestTimeoutMatchesMakeTest runs the hook's test check with
// scripts/go-test.sh in dry-run mode, once per kind of go test call it
// makes, and requires each call to pass make test's -timeout. Without it a
// package that passes make test in 15 minutes hits Go's 10m default in the
// hook (#1988).
func TestHookGoTestTimeoutMatchesMakeTest(t *testing.T) {
	requireBashAndGit(t)
	root := repoRoot(t)
	for _, override := range []string{"", "45m"} {
		var env []string
		if override != "" {
			// KRIT_GO_TEST_TIMEOUT beats the Makefile's value in both, so
			// a slow machine can raise it for one run (#2044 review).
			env = []string{"KRIT_GO_TEST_TIMEOUT=" + override}
		} else {
			env = []string{"KRIT_GO_TEST_TIMEOUT="}
		}
		want := makeTestTimeout(t, root, env...)
		if override != "" && want != override {
			t.Fatalf("make test ignores KRIT_GO_TEST_TIMEOUT=%s: passes -timeout %s", override, want)
		}
		for name, files := range map[string][]string{
			// Changed packages, cmd/krit's Lint replay filter, internal/cache's
			// rule-source gates and the parity -run filter.
			"filtered": {
				"internal/oracle/daemon_jvm.go",
				"internal/rules/accessibility.go",
				"tests/fixtures/android-lint/example.txt",
			},
			// A tests/parity change with no Test functions runs it in full.
			"parity-all": {"tests/parity/deleted_test.go"},
		} {
			t.Run(name+"/override="+override, func(t *testing.T) {
				cmd := exec.Command("bash", "scripts/pre-push.sh")
				cmd.Dir = root
				cmd.Env = append(append(os.Environ(), env...),
					"KRIT_PREPUSH_FILES="+strings.Join(files, "\n"),
					"KRIT_PREPUSH_SKIP="+strings.Join(checksExcept(t, "test"), ","),
					"KRIT_GO_TEST_DRY_RUN=1",
				)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("pre-push.sh: %v\n%s", err, out)
				}
				var calls int
				for _, line := range strings.Split(string(out), "\n") {
					if !strings.Contains(line, "go test -p ") {
						continue
					}
					calls++
					if got := lastTimeout(line); got != want {
						t.Errorf("hook runs go test with -timeout %q, make test with %q:\n%s", got, want, line)
					}
				}
				if wantCalls := map[string]int{"filtered": 4, "parity-all": 1}[name]; calls != wantCalls {
					t.Errorf("got %d go test calls, want %d:\n%s", calls, wantCalls, out)
				}
			})
		}
	}
}

// badTimeouts are KRIT_GO_TEST_TIMEOUT values go test must never get: a
// typo would fall back to Go's 10m default, and 0 or a negative duration
// disables the timeout altogether (#1988's failure class).
var badTimeouts = []string{"30", "fast", "0", "-5m", "0s"}

// TestGoTestTimeoutRejectsABadOverride: a typo in KRIT_GO_TEST_TIMEOUT
// fails loudly instead of running go test with Go's default.
func TestGoTestTimeoutRejectsABadOverride(t *testing.T) {
	requireBashAndGit(t)
	root := repoRoot(t)
	cases := map[string]bool{"45m": true, "1h30m": true, "900s": true}
	for _, value := range badTimeouts {
		cases[value] = false
	}
	for value, ok := range cases {
		cmd := exec.Command("bash", "scripts/go-test-timeout.sh")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "KRIT_GO_TEST_TIMEOUT="+value)
		out, err := cmd.CombinedOutput()
		if ok && (err != nil || strings.TrimSpace(string(out)) != value) {
			t.Errorf("KRIT_GO_TEST_TIMEOUT=%s: got %q, err=%v", value, out, err)
		}
		if !ok && (err == nil || !strings.Contains(string(out), "KRIT_GO_TEST_TIMEOUT")) {
			t.Errorf("KRIT_GO_TEST_TIMEOUT=%s: want a failure naming the variable, got %q, err=%v", value, out, err)
		}
	}
}

// TestMakeTestRejectsABadOverride: make test validates KRIT_GO_TEST_TIMEOUT
// through scripts/go-test-timeout.sh like the hook and make integration, so
// KRIT_GO_TEST_TIMEOUT=0 cannot run the whole suite without a timeout
// (#2081 review).
func TestMakeTestRejectsABadOverride(t *testing.T) {
	requireBashAndGit(t)
	root := repoRoot(t)
	for _, value := range badTimeouts {
		out, err := dryRunMakeTest(t, root, "KRIT_GO_TEST_TIMEOUT="+value)
		if err == nil || strings.Contains(string(out), "go test -p ") || !strings.Contains(string(out), "KRIT_GO_TEST_TIMEOUT") {
			t.Errorf("make test with KRIT_GO_TEST_TIMEOUT=%s: want a failure naming the variable before go test, got err=%v:\n%s", value, err, out)
		}
	}
}

// TestMakeTestValidatesAGoTestTimeoutArgument: `make test
// GO_TEST_TIMEOUT=45m` still raises the timeout for one run, and goes
// through the same validation as KRIT_GO_TEST_TIMEOUT.
func TestMakeTestValidatesAGoTestTimeoutArgument(t *testing.T) {
	requireBashAndGit(t)
	root := repoRoot(t)
	out, err := dryRunMake(t, root, []string{"GO_TEST_TIMEOUT=45m"}, "KRIT_GO_TEST_TIMEOUT=")
	if err != nil || !strings.Contains(string(out), "-count=1 -timeout 45m") {
		t.Errorf("make test GO_TEST_TIMEOUT=45m: want go test -timeout 45m, got err=%v:\n%s", err, out)
	}
	out, err = dryRunMake(t, root, []string{"GO_TEST_TIMEOUT=0"}, "KRIT_GO_TEST_TIMEOUT=")
	if err == nil || strings.Contains(string(out), "go test -p ") {
		t.Errorf("make test GO_TEST_TIMEOUT=0: want a failure before go test, got err=%v:\n%s", err, out)
	}
}

// TestIntegrationGoTestsUseMakeTestTimeout: make integration's cmd/krit and
// all-packages stages ran under a hard-coded 600s while make test passed
// cmd/krit in 882s (#1962), so they read the same timeout as make test.
func TestIntegrationGoTestsUseMakeTestTimeout(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "scripts", "integration-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var checked int
	for _, line := range strings.Split(string(script), "\n") {
		if !strings.Contains(line, "go test ./cmd/krit/ ") && !strings.Contains(line, "scripts/go-test.sh ./... -count=1") {
			continue
		}
		checked++
		if !strings.Contains(line, `-timeout "$go_test_timeout"`) {
			t.Errorf("integration-test.sh stage does not use make test's timeout (-timeout \"$go_test_timeout\"):\n%s", strings.TrimSpace(line))
		}
	}
	if checked != 2 {
		t.Fatalf("found %d cmd/krit / all-packages stages in integration-test.sh, want 2; update this test", checked)
	}
}

// TestEveryHookGoTestCallSetsATimeout keeps a new go-test.sh call in the
// hook from falling back to Go's 10m default: the test check's calls use
// make test's value, the rest name their CI job's -timeout.
func TestEveryHookGoTestCallSetsATimeout(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "scripts", "pre-push.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	for _, line := range strings.Split(string(script), "\n") {
		if !strings.Contains(line, "bash scripts/go-test.sh ") {
			continue
		}
		calls++
		if !strings.Contains(line, "-timeout ") {
			t.Errorf("go-test.sh call without -timeout (use \"$timeout\" from go_test_timeout, or the CI job's value):\n%s", strings.TrimSpace(line))
		}
	}
	if calls < 7 {
		t.Fatalf("found only %d go-test.sh calls in pre-push.sh; update this test's pattern", calls)
	}
}
