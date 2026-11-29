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

// makeTestTimeout returns the -timeout that `make test` passes to go test.
func makeTestTimeout(t *testing.T, root string) string {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not on PATH")
	}
	cmd := exec.Command("make", "-s", "-n", "test")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make -n test: %v\n%s", err, out)
	}
	got := lastTimeout(string(out))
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
	want := makeTestTimeout(t, root)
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
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("bash", "scripts/pre-push.sh")
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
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
