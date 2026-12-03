package modshard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
)

// A settings split whose worker JVM exited abnormally, such as one killed short
// of memory, still answers for the sessions that finished but reports itself
// incomplete, so a caller that needs every verdict can rerun it (#2130). A
// session that failed inside a JVM that exited normally (a compiler exception)
// would fail the same way again, so that run is not incomplete.
func TestCheckSettingsGroupsReportsAnIncompleteRun(t *testing.T) {
	t.Setenv("KRIT_WORKER_AOT", "0")
	_, dirs := writeSettingsModel(t, map[string][]string{"a": {"-Xcontext-sensitive-resolution"}, "b": nil}, false)
	root := filepath.Dir(dirs["a"])
	a := filepath.Join(dirs["a"], "src", "main", "kotlin", "A.kt")
	b := filepath.Join(dirs["b"], "src", "main", "kotlin", "B.kt")
	request, _ := json.Marshal(map[string]any{
		"id":    3,
		"files": []map[string]string{{"path": a}, {"path": b}},
		"rules": []string{"R"},
		// Neither project compiles like the merged session, so each gets a session.
		"kotlinArgs": []string{"-Xcontext-parameters"},
	})
	run := func(exitCode int, finished ...string) ([]string, error) {
		java := fakeWorker(t, finished, nil)
		if exitCode != 0 {
			java = exitingWorker(t, java, exitCode)
		}
		_, rechecked, _, err := CheckSettingsGroups(context.Background(), Input{
			ScanPaths:    []string{root},
			ModelDir:     filepath.Join(root, ".krit", "gradle-model"),
			JarPath:      filepath.Join(root, "krit-fir.jar"),
			JavaPath:     java,
			Workers:      1,
			CacheDir:     filepath.Join(t.TempDir(), "cache"),
			CheckRequest: request,
		})
		return rechecked, err
	}

	rechecked, err := run(0, ":krit-settings-1:group", ":krit-settings-2:group")
	if err != nil || !slices.Equal(rechecked, []string{a, b}) {
		t.Fatalf("a complete run: rechecked %v, err %v; want both files and no error", rechecked, err)
	}
	rechecked, err = run(0, ":krit-settings-1:group")
	if err != nil || len(rechecked) != 1 {
		t.Fatalf("a session that failed in a JVM that exited normally: rechecked %v, err %v; want the finished session's file and no error", rechecked, err)
	}
	rechecked, err = run(137, ":krit-settings-1:group")
	if !errors.Is(err, firchecks.ErrIncompleteSplit) {
		t.Fatalf("a worker JVM that exited abnormally: err %v; want ErrIncompleteSplit", err)
	}
	if len(rechecked) != 1 {
		t.Fatalf("a worker JVM that exited abnormally rechecked %v; want the finished session's file", rechecked)
	}
}

// exitingWorker wraps a fake worker so it writes the same facts, then exits
// with code, like a JVM killed after finishing some sessions.
func exitingWorker(t *testing.T, java string, code int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "java")
	script := "#!/bin/sh\n'" + java + "' \"$@\"\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
