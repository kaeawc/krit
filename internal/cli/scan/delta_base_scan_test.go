package scan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/trackedfiles"
)

// gitRepo makes a repository at dir with files committed, and returns a git
// runner for it.
func gitRepo(t *testing.T, dir string, files map[string]string) func(...string) string {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.email=k@example.com", "-c", "user.name=k"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "base")
	return git
}

// --diff and --delta compare the working tree with REF, so a new file not yet
// `git add`ed is a change like any other (#1958): it is in PR mode's file
// list and the --diff filters, all its lines count as changed, and a new
// untracked build file is a build change. Ignored files are not.
func TestChangedFilesIncludeUntrackedFiles(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitRepo(t, repo, map[string]string{
		".gitignore":           "app/build/\n",
		"app/src/A.kt":         "package a\n",
		"app/build.gradle.kts": "// app\n",
	})
	newFile := filepath.Join(repo, "app/src/New.kt")
	writeFile(t, newFile, "package a\n\nfun n() = 1\n")
	writeFile(t, filepath.Join(repo, "app/build/generated/Gen.kt"), "package g\n")
	writeFile(t, filepath.Join(repo, "lib/build.gradle.kts"), "// new module\n")
	// From a subdirectory: the scan path and the repository root are spelled
	// from there, as the file walk spells them.
	t.Chdir(filepath.Join(repo, "app"))

	idx := &countingUntrackedIndex{CachedIndex: trackedfiles.NewUncachedGitIndex()}
	r := &runner{f: freshScanFlags(t), paths: []string{repo}, trackedFiles: idx}
	changed, err := getChangedFiles("HEAD", r.paths, r.untrackedUnderScanPaths)
	if err != nil {
		t.Fatal(err)
	}
	if !changed[newFile] {
		t.Errorf("getChangedFiles misses the untracked %s: %v", newFile, changed)
	}
	if changed[filepath.Join(repo, "app/build/generated/Gen.kt")] {
		t.Errorf("getChangedFiles lists an ignored file: %v", changed)
	}
	lines, err := getChangedLineIntervals("HEAD", r.paths, r.untrackedUnderScanPaths)
	if err != nil {
		t.Fatal(err)
	}
	if got := lines[newFile]; len(got) != 1 || got[0].start > 1 || got[0].end < 1<<20 {
		t.Errorf("an untracked file's lines are not all changed: %v", got)
	}
	builds, err := changedBuildInputs("HEAD", repo, r.untrackedInRepo)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(builds, "lib/build.gradle.kts") {
		t.Errorf("changedBuildInputs misses the untracked lib/build.gradle.kts: %q", builds)
	}
	if _, err := getChangedFiles("HEAD", r.paths, r.untrackedUnderScanPaths); err != nil {
		t.Fatal(err)
	}
	// The run asks its index once per listing, both times for the
	// repository root it scans, whose listing the file walk made (CachedIndex
	// lists a root once per run): no git call of its own (#2098 review).
	if want := []string{repo, repo}; !slices.Equal(idx.roots, want) {
		t.Errorf("the run asked its index for untracked files under %q, want %q", idx.roots, want)
	}

	// A scan of lib/ sees lib/'s untracked files only, and a scan path naming
	// a file sees it when it is untracked.
	for _, tc := range []struct {
		path string
		want []string
	}{
		{filepath.Join(repo, "lib"), []string{filepath.Join(repo, "lib/build.gradle.kts")}},
		{newFile, []string{newFile}},
		{filepath.Join(repo, "app/src/A.kt"), nil},
	} {
		scoped := &runner{paths: []string{tc.path}, trackedFiles: trackedfiles.NewUncachedGitIndex()}
		got, err := scoped.untrackedUnderScanPaths()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("untracked files under %s = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// countingUntrackedIndex records the roots Untracked is asked for.
type countingUntrackedIndex struct {
	*trackedfiles.CachedIndex
	roots []string
}

func (c *countingUntrackedIndex) Untracked(root string) ([]string, bool, error) {
	c.roots = append(c.roots, root)
	return c.CachedIndex.Untracked(root)
}

// The base scan gets --fail-on-degraded, and --gradle-project-outputs naming
// this checkout's file: it is a build output the worktree lacks, and the base
// compiles against this checkout's outputs as with the model (#1958). Paths
// outside the repository are passed absolute, since the base scan runs in the
// worktree (a relative --config ../x.yml named a file beside the worktree).
func TestDeltaBaseScanArgsForwardDegradedAndProjectOutputs(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, tmp := filepath.Join(root, "repo"), filepath.Join(root, "base")
	outputs := filepath.Join(repo, "build/krit/project-outputs.json")
	writeFile(t, outputs, "{}")
	writeFile(t, filepath.Join(root, "shared/krit.yml"), "")
	t.Chdir(repo)

	f := freshScanFlags(t)
	*f.FailOnDegraded = true
	*f.GradleProjectOutputs = "build/krit/project-outputs.json"
	*f.Config = "../shared/krit.yml"
	args := deltaSnapshotArgsForFlags(f, []string{repo}, repo, tmp, baseScanInputs{})
	if !slices.Contains(args, "--fail-on-degraded") {
		t.Errorf("--fail-on-degraded is not passed on: %v", args)
	}
	for flag, want := range map[string]string{
		"--gradle-project-outputs": outputs,
		"--config":                 filepath.Join(root, "shared/krit.yml"),
	} {
		at := slices.Index(args, flag)
		if at < 0 || at+1 >= len(args) || args[at+1] != want {
			t.Errorf("args lack %s %s: %v", flag, want, args)
		}
	}
	if args := deltaSnapshotArgsForFlags(freshScanFlags(t), nil, repo, tmp, baseScanInputs{}); slices.Contains(args, "--fail-on-degraded") || slices.Contains(args, "--gradle-project-outputs") {
		t.Errorf("default base scan args = %v", args)
	}
}

// An interrupted --delta removes its base worktree and temporary directories
// (#1958): the base scan runs under a context SIGINT and SIGTERM cancel, so
// the defers run instead of the process dying with the worktree registered.
func TestInterruptedDeltaRemovesItsWorktree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	src := filepath.Join(repo, "app/src/A.kt")
	git := gitRepo(t, repo, map[string]string{"app/src/A.kt": "package a\n"})

	started := filepath.Join(root, "started")
	fake := filepath.Join(root, "krit")
	// exec: the shell becomes sleep, so cancelling kills the process holding
	// the output pipe.
	writeFile(t, fake, "#!/bin/sh\necho \"$PWD\" > "+started+".tmp\necho \"$KRIT_STATE_DIR\" >> "+started+".tmp\nmv "+started+".tmp "+started+"\nexec sleep 60\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe, oldCtx := deltaBaseExecutable, deltaInterruptContext
	t.Cleanup(func() { deltaBaseExecutable, deltaInterruptContext = oldExe, oldCtx })
	deltaBaseExecutable = func() (string, error) { return fake, nil }
	// Stands in for SIGINT: cancelled once the base scan is running.
	deltaInterruptContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for ctx.Err() == nil {
				if _, err := os.Stat(started); err == nil {
					cancel()
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
		return ctx, cancel
	}
	t.Setenv("TMPDIR", filepath.Join(root, "tmp"))
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	r := &runner{f: freshScanFlags(t), paths: []string{repo}, files: []string{src}}
	cols := scanner.CollectFindings(nil)
	r.allColumns = &cols
	begin := time.Now()
	_, err = r.filterColumnsByDelta("HEAD")
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("an interrupted base scan returned %v, want an interrupted error", err)
	}
	if took := time.Since(begin); took > 30*time.Second {
		t.Fatalf("the interrupted base scan took %v to stop", took)
	}
	data, err := os.ReadFile(started)
	if err != nil {
		t.Fatalf("the base scan never started: %v", err)
	}
	recorded := strings.Split(strings.TrimSpace(string(data)), "\n")
	worktree, state := recorded[0], recorded[1]
	if list := git("worktree", "list", "--porcelain"); strings.Contains(list, worktree) {
		t.Errorf("the interrupted --delta left its worktree registered:\n%s", list)
	}
	for _, dir := range []string{worktree, state} {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s outlived the interrupted --delta", dir)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(root, "tmp", "krit-delta-*")); len(left) > 0 {
		t.Errorf("temporary directories left behind: %v", left)
	}
}

// When git cannot list the untracked files, --diff shows every finding, as it
// does when git diff fails, instead of silently dropping the findings in new
// files (#2102 review). Both through the run's index and without one.
func TestDiffFilterFailsOpenWhenUntrackedListingFails(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitRepo(t, repo, map[string]string{"src/A.kt": "package a\n"})
	tracked := filepath.Join(repo, "src/A.kt")
	writeFile(t, tracked, "package a\n\nfun a() = 1\n")
	newFile := filepath.Join(repo, "src/New.kt")
	writeFile(t, newFile, "package a\n")
	fakeDir := t.TempDir()
	writeFile(t, filepath.Join(fakeDir, "git"), "#!/bin/sh\n"+
		"case \" $* \" in *\" ls-files \"*\"--others\"*) echo 'fatal: listing failed' >&2; exit 128;; esac\n"+
		"exec "+realGit+" \"$@\"\n")
	if err := os.Chmod(filepath.Join(fakeDir, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(repo)

	for name, idx := range map[string]trackedfiles.Index{"index": trackedfiles.NewUncachedGitIndex(), "no index": nil} {
		t.Run(name, func(t *testing.T) {
			r := &runner{f: freshScanFlags(t), paths: []string{repo}, trackedFiles: idx}
			if idx != nil {
				// The file walk asks first and keeps working without them.
				if files, ok := idx.Files(repo); !ok || !slices.Contains(files, "src/A.kt") {
					t.Fatalf("the walk's listing = %v, %v", files, ok)
				}
			}
			if _, err := r.untrackedUnderScanPaths(); err == nil {
				t.Error("a failed untracked listing is not reported")
			}
			if _, err := r.untrackedInRepo(); err == nil {
				t.Error("a failed repository untracked listing is not reported")
			}
			cols := scanner.CollectFindings([]scanner.Finding{
				{File: tracked, Line: 3, Col: 1, Rule: "R", RuleSet: "style", Severity: "warning", Message: "tracked"},
				{File: newFile, Line: 1, Col: 1, Rule: "R", RuleSet: "style", Severity: "warning", Message: "new"},
			})
			r.allColumns = &cols
			r.applyDiffFilter("HEAD")
			if got := r.allColumns.Len(); got != 2 {
				t.Errorf("--diff kept %d of 2 findings; a failed untracked listing must show all of them", got)
			}
		})
	}
}

// The base scan gets --module-graph-model too, or it has no module graph and
// every module-aware finding counts as new. Its copy names the worktree's
// files: relative paths resolve against this process's directory, as the
// current scan resolves them, and the base scan runs in the worktree.
func TestDeltaBaseScanGetsTheModuleGraphModel(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, tmp, list := filepath.Join(root, "repo"), filepath.Join(root, "base"), filepath.Join(root, "list")
	src := filepath.Join(repo, "out", "module-graph.json")
	writeFile(t, src, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "a", "buildFile": "a/BUILD.bazel", "sourceSets": [{"kind": "main", "sourceFiles": ["a/A.kt", "`+filepath.Join(repo, "a", "B.kt")+`"], "projectDeps": ["//b:b"]}]},
  {"path": "//b:b", "dir": "", "sourceSets": [{"kind": "main", "sourceFiles": ["/elsewhere/C.kt"]}]}
]}`)
	t.Chdir(repo)

	dest := filepath.Join(list, "module-graph.json")
	if err := os.MkdirAll(list, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := moduleGraphModelForBase("out/module-graph.json", dest, repo, tmp); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		`"dir":"` + filepath.Join(tmp, "a") + `"`,
		`"buildFile":"` + filepath.Join(tmp, "a", "BUILD.bazel") + `"`,
		`"sourceFiles":["` + filepath.Join(tmp, "a", "A.kt") + `","` + filepath.Join(tmp, "a", "B.kt") + `"]`,
		`"dir":"` + tmp + `"`,
		`"/elsewhere/C.kt"`,
		`"projectDeps":["//b:b"]`,
		`"schema":2`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("base model lacks %s: %s", want, got)
		}
	}

	f := freshScanFlags(t)
	*f.ModuleGraphModel = "out/module-graph.json"
	args := deltaSnapshotArgsForFlags(f, []string{repo}, repo, tmp, baseScanInputs{ModuleGraphModel: dest})
	if at := slices.Index(args, "--module-graph-model"); at < 0 || at+1 >= len(args) || args[at+1] != dest {
		t.Errorf("args lack --module-graph-model %s: %v", dest, args)
	}
	if args := deltaSnapshotArgsForFlags(freshScanFlags(t), nil, repo, tmp, baseScanInputs{}); slices.Contains(args, "--module-graph-model") {
		t.Errorf("default base scan args = %v", args)
	}
}

// A --module-graph-model that cannot be rewritten for the worktree fails the
// delta: a base scan without a graph would count every module-aware finding
// as new.
func TestDeltaFailsWhenTheModuleGraphModelCannotBeRewritten(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	gitRepo(t, repo, map[string]string{"a/A.kt": "package a\n"})
	model := filepath.Join(root, "out", "module-graph.json")
	writeFile(t, model, `{"schema": 2, "projects": [`)

	ran := filepath.Join(root, "ran")
	fake := filepath.Join(root, "krit")
	writeFile(t, fake, "#!/bin/sh\ntouch "+ran+"\necho '{\"findings\":[]}'\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := deltaBaseExecutable
	t.Cleanup(func() { deltaBaseExecutable = oldExe })
	deltaBaseExecutable = func() (string, error) { return fake, nil }
	t.Chdir(repo)

	f := freshScanFlags(t)
	*f.ModuleGraphModel = model
	_, err = deltaBaseFindingIDsForFlags("HEAD", f, []string{repo}, nil, nil, true)
	if err == nil || !strings.Contains(err.Error(), "module-graph-model") {
		t.Errorf("err = %v, want the model rewrite error", err)
	}
	if _, statErr := os.Stat(ran); statErr == nil {
		t.Error("the base scan ran without a module graph")
	}
}

// The base scan reads the head's --module-graph-model unless
// --base-module-graph-model names the base revision's. A file the change
// deletes keeps its uses there (it is in no target, and such a file's calls
// count), but a BUILD change can remove a deps edge the head model lacks:
// --delta warns once, and only when it forwards the head model, a module-aware
// rule is active and a build file changed (#2217).
func TestDeltaWarnsThatTheBaseScanUsesTheHeadModuleGraph(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	gitRepo(t, repo, map[string]string{"a/A.kt": "package a\n", "a/BUILD.bazel": "kt_jvm_library(name = \"a\")\n"})
	model := filepath.Join(root, "out", "module-graph.json")
	writeFile(t, model, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "a", "sourceSets": [{"kind": "main", "sourceFiles": ["a/A.kt"]}]}
]}`)
	baseModel := filepath.Join(root, "out", "base-graph.json")
	writeFile(t, baseModel, `{"schema": 2, "projects": [
  {"path": "//a:base", "dir": "a", "sourceSets": [{"kind": "main", "sourceFiles": ["a/A.kt"]}]}
]}`)
	// The fake base scan records the module graph model it was given.
	got := filepath.Join(root, "base-scan-graph.json")
	fake := filepath.Join(root, "krit")
	writeFile(t, fake, "#!/bin/sh\nrm -f "+got+"\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --module-graph-model ]; then cp \"$2\" "+got+"; fi\n  shift\ndone\necho '{\"findings\":[]}'\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := deltaBaseExecutable
	t.Cleanup(func() { deltaBaseExecutable = oldExe })
	deltaBaseExecutable = func() (string, error) { return fake, nil }
	t.Chdir(repo)

	const warning = "base-ref scan reads this checkout's --module-graph-model"
	for _, tc := range []struct {
		withModel, withBaseModel, moduleAware, buildChange bool
		want                                               int
		wantTarget                                         string
	}{
		{withModel: false, moduleAware: true, buildChange: true, want: 0},
		{withModel: true, moduleAware: false, buildChange: true, want: 0, wantTarget: "//a:a"},
		{withModel: true, moduleAware: true, buildChange: false, want: 0, wantTarget: "//a:a"},
		{withModel: true, moduleAware: true, buildChange: true, want: 1, wantTarget: "//a:a"},
		{withModel: true, withBaseModel: true, moduleAware: true, buildChange: true, want: 0, wantTarget: "//a:base"},
	} {
		build := "kt_jvm_library(name = \"a\")\n"
		if tc.buildChange {
			build = "kt_jvm_library(name = \"a\", deps = [])\n"
		}
		writeFile(t, filepath.Join(repo, "a", "BUILD.bazel"), build)
		f := freshScanFlags(t)
		if tc.withModel {
			*f.ModuleGraphModel = model
		}
		if tc.withBaseModel {
			*f.BaseModuleGraphModel = baseModel
		}
		var runErr error
		stderr := captureStderr(t, func() {
			_, runErr = deltaBaseFindingIDsForFlags("HEAD", f, []string{repo}, nil, nil, tc.moduleAware)
		})
		if runErr != nil {
			t.Fatalf("%+v: %v", tc, runErr)
		}
		if got := strings.Count(stderr, warning); got != tc.want {
			t.Errorf("%+v: %d warnings in %q", tc, got, stderr)
		}
		if tc.want == 1 && !strings.Contains(stderr, "a/BUILD.bazel") {
			t.Errorf("%+v: the warning does not name the changed build file: %q", tc, stderr)
		}
		data, err := os.ReadFile(got)
		switch {
		case tc.wantTarget == "" && err == nil:
			t.Errorf("%+v: the base scan got a module graph model: %s", tc, data)
		case tc.wantTarget != "" && err != nil:
			t.Errorf("%+v: the base scan got no module graph model: %v", tc, err)
		case tc.wantTarget != "" && !strings.Contains(string(data), `"path":"`+tc.wantTarget+`"`):
			t.Errorf("%+v: the base scan's model is not the one with %s: %s", tc, tc.wantTarget, data)
		}
	}
}

// --base-module-graph-model replaces the head model in the base scan, so it
// means nothing without --module-graph-model: the head scan would discover
// modules from build files while the base scan reads targets.
func TestDeltaBaseModuleGraphModelNeedsModuleGraphModel(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	gitRepo(t, repo, map[string]string{"a/A.kt": "package a\n"})
	baseModel := filepath.Join(root, "out", "base-graph.json")
	writeFile(t, baseModel, `{"schema": 2, "projects": []}`)
	ran := filepath.Join(root, "ran")
	fake := filepath.Join(root, "krit")
	writeFile(t, fake, "#!/bin/sh\ntouch "+ran+"\necho '{\"findings\":[]}'\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := deltaBaseExecutable
	t.Cleanup(func() { deltaBaseExecutable = oldExe })
	deltaBaseExecutable = func() (string, error) { return fake, nil }
	t.Chdir(repo)

	f := freshScanFlags(t)
	*f.BaseModuleGraphModel = baseModel
	_, err = deltaBaseFindingIDsForFlags("HEAD", f, []string{repo}, nil, nil, true)
	if err == nil || !strings.Contains(err.Error(), "--base-module-graph-model needs --module-graph-model") {
		t.Errorf("err = %v, want the missing --module-graph-model error", err)
	}
	if _, statErr := os.Stat(ran); statErr == nil {
		t.Error("the base scan ran")
	}
}
