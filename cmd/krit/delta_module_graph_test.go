package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// deltaModuleGraphRepo commits a/A.kt, which declares aApi, b/B.kt, which
// calls it, and b/C.kt into a fresh repository, and returns its physical
// path: the base scan runs in a worktree spelled physically.
func deltaModuleGraphRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(neutralTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, "a/A.kt", "package a\n\nfun aApi(): Int = 1\n")
	writeRepoFile(t, repo, "a/BUILD.bazel", "kt_jvm_library(name = \"a\")\n")
	writeRepoFile(t, repo, "b/B.kt", "package b\n\nimport a.aApi\n\nfun b(): Int = aApi()\n")
	writeRepoFile(t, repo, "b/C.kt", "package b\n\nfun c(): Int = b()\n")
	writeRepoFile(t, repo, "b/BUILD.bazel", "kt_jvm_library(name = \"b\", deps = [\"//a\"])\n")
	writeRepoFile(t, repo, ".gitignore", "out/\n")
	deltaGit(t, repo, "init", "-q")
	deltaGit(t, repo, "add", "-A")
	deltaGit(t, repo, "commit", "-qm", "base")
	return repo
}

func deltaGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=k@example.com", "-c", "user.name=k"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// writeDeltaModuleGraph writes a model of //a:a and //b:b, b listing bFiles
// and depending on //a:a when bDepsA is set, at out/<name>.
func writeDeltaModuleGraph(t *testing.T, repo, name string, bFiles []string, bDepsA bool) string {
	t.Helper()
	files, err := json.Marshal(bFiles)
	if err != nil {
		t.Fatal(err)
	}
	deps := ``
	if bDepsA {
		deps = `"//a:a"`
	}
	return writeRepoFile(t, repo, "out/"+name, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "a", "sourceSets": [{"kind": "main", "sourceFiles": ["a/A.kt"]}]},
  {"path": "//b:b", "dir": "b", "sourceSets": [{"kind": "main", "sourceFiles": `+string(files)+`, "projectDeps": [`+deps+`]}]}
]}`)
}

// deltaModuleDeadCode runs ModuleDeadCode with --delta HEAD from repo and
// returns the new findings' messages and the stderr.
func deltaModuleDeadCode(t *testing.T, repo string, extra ...string) ([]string, string) {
	t.Helper()
	args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "--no-cache", "--enable-rules", "ModuleDeadCode",
		"--module-graph-model", "out/head-graph.json", "--delta", "HEAD", "-f", "json"}, extra...)
	stdout, stderr, code := runKritInDir(t, repo, append(args, ".")...)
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
	return messages, stderr
}

func reportsAApi(messages []string) bool {
	return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, "'aApi'") })
}

const headModuleGraphWarning = "base-ref scan reads this checkout's --module-graph-model"

// Deleting b/B.kt, aApi's only caller, makes aApi dead. The head model lists
// no B.kt, so in the base scan B.kt is in no target, and its call still keeps
// aApi alive there: the finding is new without the base revision's model, and
// no build file changed, so --delta does not warn (#2217).
func TestDeltaModuleGraphDeletedFileFindingIsNew(t *testing.T) {
	repo := deltaModuleGraphRepo(t)
	deltaGit(t, repo, "rm", "-q", "b/B.kt")
	writeRepoFile(t, repo, "b/C.kt", "package b\n\nfun c(): Int = 2\n")
	writeDeltaModuleGraph(t, repo, "head-graph.json", []string{"b/C.kt"}, true)

	messages, stderr := deltaModuleDeadCode(t, repo)
	if !reportsAApi(messages) {
		t.Errorf("--delta does not report aApi, dead since its only caller was deleted, as new: %q\nstderr=%q", messages, stderr)
	}
	if strings.Contains(stderr, headModuleGraphWarning) {
		t.Errorf("--delta warns about the head module graph with no build change: %q", stderr)
	}
}

// Removing //b:b's deps edge to //a:a makes aApi dead: B.kt's call no longer
// reaches it through a dep. The head model lacks the edge, so a base scan
// reading it reports aApi too and --delta subtracts it; with the base
// revision's model passed as --base-module-graph-model, it is new (#2217).
func TestDeltaBaseModuleGraphModelReportsARemovedDepsEdge(t *testing.T) {
	repo := deltaModuleGraphRepo(t)
	writeRepoFile(t, repo, "b/BUILD.bazel", "kt_jvm_library(name = \"b\")\n")
	writeDeltaModuleGraph(t, repo, "head-graph.json", []string{"b/B.kt", "b/C.kt"}, false)
	writeDeltaModuleGraph(t, repo, "base-graph.json", []string{"b/B.kt", "b/C.kt"}, true)

	messages, stderr := deltaModuleDeadCode(t, repo)
	if reportsAApi(messages) {
		t.Fatalf("without the base model --delta reports aApi as new: %q; the test no longer exercises the head graph", messages)
	}
	if !strings.Contains(stderr, headModuleGraphWarning) || !strings.Contains(stderr, "b/BUILD.bazel") {
		t.Errorf("--delta does not warn that b/BUILD.bazel changed under the head module graph: %q", stderr)
	}

	messages, stderr = deltaModuleDeadCode(t, repo, "--base-module-graph-model", "out/base-graph.json")
	if !reportsAApi(messages) {
		t.Errorf("with --base-module-graph-model --delta does not report aApi as new: %q\nstderr=%q", messages, stderr)
	}
	if strings.Contains(stderr, headModuleGraphWarning) {
		t.Errorf("--delta warns about the head module graph although the base model was given: %q", stderr)
	}
}
