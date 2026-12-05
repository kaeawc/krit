package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Changing only the --module-graph-model edges keeps every source and so the
// cross-file findings cache hit; the warm run must still read the target
// graph from the model, not from build files (#1694). //b:b calls aApi(): it
// is used while //b:b depends on //a:a, and dead once the edge is reversed.
func TestModuleGraphModelEdgeChangeWarmMatchesNoCache(t *testing.T) {
	root := filepath.Join(neutralTempDir(t), "proj")
	aFile := writeRepoFile(t, root, "a/A.kt", "package a\n\nfun aApi(): Int = 1\n")
	bFile := writeRepoFile(t, root, "b/B.kt", "package b\n\nimport a.aApi\n\nprivate fun b(): Int = aApi()\n")
	model := filepath.Join(root, "out", "module-graph.json")
	writeModel := func(aDeps, bDeps string) {
		t.Helper()
		writeRepoFile(t, root, "out/module-graph.json", `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "`+filepath.Dir(aFile)+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+aFile+`"], "projectDeps": [`+aDeps+`]}]},
  {"path": "//b:b", "dir": "`+filepath.Dir(bFile)+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+bFile+`"], "projectDeps": [`+bDeps+`]}]}
]}`)
	}
	moduleDeadCode := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "--enable-rules", "DeadCode,ModuleDeadCode", "--module-graph-model", model, "-f", "json"}, extra...)
		stdout, stderr, code := runKritInDir(t, root, append(args, ".")...)
		if code > 1 {
			t.Fatalf("krit %v: exit=%d stderr=%q", args, code, stderr)
		}
		var report struct {
			Findings []struct {
				Rule    string `json:"rule"`
				Message string `json:"message"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("krit %v: %v\n%s", args, err, stdout)
		}
		var messages []string
		for _, f := range report.Findings {
			if f.Rule == "ModuleDeadCode" {
				messages = append(messages, f.Message)
			}
		}
		slices.Sort(messages)
		return messages
	}
	aApiDead := func(messages []string) bool {
		return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, "'aApi'") })
	}

	writeModel(``, `"//a:a"`)
	cold := moduleDeadCode()
	if aApiDead(cold) {
		t.Fatalf("cold run with //b:b -> //a:a reports aApi: %q", cold)
	}

	writeModel(`"//b:b"`, ``)
	want := moduleDeadCode("--no-cache")
	if !aApiDead(want) {
		t.Fatalf("--no-cache with //a:a -> //b:b does not report aApi: %q; the test no longer exercises the edge", want)
	}
	for run := 1; run <= 2; run++ {
		if got := moduleDeadCode(); !slices.Equal(got, want) {
			t.Fatalf("warm run %d after the model edge changed: %q, --no-cache reports %q", run, got, want)
		}
	}
}
