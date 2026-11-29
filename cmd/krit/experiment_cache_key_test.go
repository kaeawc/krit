package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// --experiment changes what rules report, so every findings cache is keyed
// on the active experiment set. A warm run under a new set replayed the
// findings computed without it (#1972): with return-count-skip-when-
// initializer-guards, the `return`s in the `when` initializer don't count,
// so ReturnCount reports nothing, yet a warm run after a plain one still
// reported it.
func TestFindingsCachesFollowTheExperimentSet(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	writeRepoFile(t, root, "src/main/kotlin/demo/Classify.kt", `package demo

fun classify(x: Int?, limit: Int): Int {
    val y = when {
        x == null -> return 0
        x < 0 -> return -1
        else -> x
    }
    if (y > limit) {
        return limit
    }
    return y
}
`)
	const exp = "--experiment=return-count-skip-when-initializer-guards"
	returnCount := func(extra ...string) int {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "--enable-rules", "ReturnCount", "-f", "json"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		return strings.Count(stdout, `"rule": "ReturnCount"`) + strings.Count(stdout, `"rule":"ReturnCount"`)
	}

	if got := returnCount(); got != 1 {
		t.Fatalf("plain run: %d ReturnCount findings, want 1", got)
	}
	want := returnCount("--no-cache", exp)
	if want != 0 {
		t.Fatalf("--no-cache %s: %d ReturnCount findings, want 0; the test project no longer exercises the experiment", exp, want)
	}
	for run := 1; run <= 2; run++ {
		if got := returnCount(exp); got != want {
			t.Fatalf("warm run %d with %s: %d ReturnCount findings, --no-cache reports %d (findings of another experiment set replayed)", run, exp, got, want)
		}
	}
	if got := returnCount(); got != 1 {
		t.Fatalf("plain run after the experiment runs: %d ReturnCount findings, want 1", got)
	}
}
