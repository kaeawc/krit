package scan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/selfexec"
)

func (r *runner) filterColumnsByDelta(ref string) (scanner.FindingColumns, error) {
	_, _, moduleAware := classifyCrossFileNeeds(r.activeRules)
	baseIDs, err := deltaBaseFindingIDsForFlags(ref, r.f, r.paths, r.prFiles, r.untrackedInRepo, moduleAware)
	if err != nil {
		return scanner.FindingColumns{}, err
	}
	return filterColumnsNewSince(r.allColumns, baseIDs, r.basePath), nil
}

// deltaBaseModuleGraphModel writes the base scan's module graph model into
// listDir and returns its path, or "" without one: --base-module-graph-model
// when given, else this checkout's --module-graph-model. Without one the base
// scan has no module graph, and every module-aware finding would count as new.
//
// A file the change deletes is in no target of this checkout's model, and a
// call from a file no target lists still counts as a use, so the base scan
// keeps what the deleted file used alive. A BUILD change can remove a deps
// edge or move srcs to another target, which only the base revision's model
// shows: --delta warns when build files changed and no base model was given
// (#2217). untracked nil lists the untracked files with git.
func deltaBaseModuleGraphModel(f *scanFlags, ref, repoRoot, tmp, listDir string, untracked untrackedRepoFiles, moduleAware bool) (string, error) {
	baseModel := ""
	if f.BaseModuleGraphModel != nil {
		baseModel = *f.BaseModuleGraphModel
	}
	if *f.ModuleGraphModel == "" {
		if baseModel != "" {
			return "", errors.New("--delta: --base-module-graph-model needs --module-graph-model")
		}
		return "", nil
	}
	src, flag := *f.ModuleGraphModel, "--module-graph-model"
	if baseModel != "" {
		src, flag = baseModel, "--base-module-graph-model"
	}
	path := filepath.Join(listDir, "module-graph.json")
	if err := moduleGraphModelForBase(src, path, repoRoot, tmp); err != nil {
		return "", fmt.Errorf("--delta: %s for the base scan: %w", flag, err)
	}
	if baseModel == "" && moduleAware {
		warnBuildChangesUnderHeadModuleGraph(ref, repoRoot, untracked)
	}
	return path, nil
}

// warnBuildChangesUnderHeadModuleGraph warns when build inputs changed since
// ref while the base scan reads this checkout's module graph model.
func warnBuildChangesUnderHeadModuleGraph(ref, repoRoot string, untracked untrackedRepoFiles) {
	if untracked == nil {
		untracked = gitUntrackedRepo(repoRoot)
	}
	changed, err := changedBuildInputs(ref, repoRoot, untracked)
	if err == nil && len(changed) == 0 {
		return
	}
	what := "build files may have changed since " + ref
	if err == nil {
		what = fmt.Sprintf("build files changed since %s (%s)", ref, strings.Join(firstN(changed, 3), ", "))
	}
	fmt.Fprintf(os.Stderr, "warning: --delta: %s; the base-ref scan reads this checkout's --module-graph-model, so module findings the change causes by removing a deps edge or moving files to another target are in the base scan too and are not reported as new; pass the base revision's model with --base-module-graph-model\n", what)
}

// deltaBaseFindingIDsForFlags spawns a base-ref worktree and re-execs
// krit against it to collect the baseline finding IDs the current run
// will subtract. Factored out of runner.deltaBaseFindingIDs so the
// daemon-routed --delta path can call it without owning a runner.
//
// prFiles, when non-nil, are the files the current run analyzed in PR mode
// (#1660). The base scan analyzes the same files, mapped into the worktree,
// so an unchanged file keeps Go's verdict on both sides and its findings
// compare like for like. The current run's build model goes to the base scan
// too (forwardModelToBase: it is untracked, so the checkout has none), so the
// base compiles the same modules against this checkout's build outputs.
// untracked lists the repository's untracked files for the build-change
// warnings; nil lists them with git. moduleAware says a module-aware rule is
// active, so the base scan's head module graph can hide findings.
func deltaBaseFindingIDsForFlags(ref string, f *scanFlags, paths []string, prFiles []string, untracked untrackedRepoFiles, moduleAware bool) (map[string]bool, error) {
	repoRoot, err := gitRepoRoot()
	if err != nil {
		return nil, err
	}
	if err := checkDeltaScanPaths(repoRoot, paths); err != nil {
		return nil, err
	}
	// Deferred first, so signals stay caught until the cleanup below is done.
	ctx, stop := deltaInterruptContext()
	defer stop()
	tmp, err := os.MkdirTemp("", "krit-delta-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	// The file list lives outside the worktree, which the base scan walks.
	listDir, err := os.MkdirTemp("", "krit-delta-list-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(listDir)
	// Spell both by their physical paths. The base scan runs in tmp, and the
	// working directory the kernel gives it is the physical path: on macOS
	// TMPDIR is under /var, a symlink to /private/var, so the worktree paths
	// handed to it (scan paths, --pr-files, the forwarded model) would name
	// another spelling of its own checkout (#2001).
	tmp, listDir = physicalPath(tmp), physicalPath(listDir)
	// Deferred before the add, which an interrupt can stop halfway.
	defer func() {
		_ = exec.CommandContext(context.Background(), "git", "-C", repoRoot, "worktree", "remove", "--force", tmp).Run()
	}()
	if out, err := exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "add", "--detach", "--quiet", tmp, ref).CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, errDeltaInterrupted
		}
		return nil, fmt.Errorf("create base worktree: %w: %s", err, strings.TrimSpace(string(out)))
	}

	base := baseScanInputs{}
	model, err := forwardModelToBase(f, paths, repoRoot, tmp, listDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: --delta: the base-ref scan runs without this checkout's build model (%v), so FIR and oracle verdicts can differ between the two sides; findings may be reported as new that are not\n", err)
	}
	base.GradleModel = model.GradleModelArg
	if model.Forwarded {
		warnBuildChangesUnderForwardedModel(ref, repoRoot, untracked)
	}
	if base.ModuleGraphModel, err = deltaBaseModuleGraphModel(f, ref, repoRoot, tmp, listDir, untracked, moduleAware); err != nil {
		return nil, err
	}
	if prFiles != nil {
		base.PRFileList = filepath.Join(listDir, "pr-files.txt")
		if err := writePRFileList(base.PRFileList, prFiles, repoRoot, tmp); err != nil {
			return nil, err
		}
	}

	exe, err := deltaBaseExecutable()
	if err != nil {
		return nil, err
	}
	args := deltaSnapshotArgsForFlags(f, paths, repoRoot, tmp, base)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = deltaBaseWaitDelay
	cmd.Dir = tmp
	// The base scan's project state (module compiles, PR-mode facts) is keyed
	// by the worktree's path, so under KRIT_STATE_DIR it would outlive the
	// worktree; it gets a directory of its own that goes with listDir.
	cmd.Env = append(os.Environ(), fsutil.StateDirEnv+"="+filepath.Join(listDir, "state"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if *f.Verbose {
		forwardBaseScanLog(os.Stderr, stderr.String())
	}
	if ctx.Err() != nil {
		return nil, errDeltaInterrupted
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() > 1 {
			return nil, fmt.Errorf("run base snapshot: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
	}
	var report output.JSONReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("parse base snapshot JSON: %w", err)
	}
	ids := make(map[string]bool, len(report.Findings))
	for _, finding := range report.Findings {
		file := normalizeDeltaFile(finding.File, tmp)
		ids[deltaFindingID(file, finding.Rule, finding.Message)] = true
	}
	return ids, nil
}

// warnBuildChangesUnderForwardedModel warns when build inputs changed since
// ref: the base scan compiles with this checkout's model, so what the change
// causes is not reported as new. untracked nil lists the untracked files with
// git.
func warnBuildChangesUnderForwardedModel(ref, repoRoot string, untracked untrackedRepoFiles) {
	if untracked == nil {
		untracked = gitUntrackedRepo(repoRoot)
	}
	if changed, err := changedBuildInputs(ref, repoRoot, untracked); err == nil && len(changed) > 0 {
		fmt.Fprintf(os.Stderr, "warning: --delta: build files changed since %s (%s); the base-ref scan compiles with this checkout's build model, so findings the build change causes (dependencies, compiler options, plugins) are not reported as new\n",
			ref, strings.Join(firstN(changed, 3), ", "))
	}
}

// deltaBaseExecutable is the krit the base scan runs; tests replace it.
var deltaBaseExecutable = selfexec.Executable

// deltaInterruptContext is the base scan's context. SIGINT or SIGTERM cancel
// it, which stops the base scan and lets the defers remove the worktree and
// temporary directories; uncaught, the signal killed the process and left the
// worktree registered (#1958). The base scan runs only in the CLI process
// (runDaemonDelta runs it client-side too), so no long-lived process loses its
// own signal handling. Tests replace it.
var deltaInterruptContext = func() (context.Context, context.CancelFunc) {
	sigs := deltaInterruptSignals()
	if len(sigs) == 0 {
		// NotifyContext with no signals would catch every signal.
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), sigs...)
}

// deltaInterruptSignals are SIGINT and SIGTERM, less any this process was
// started ignoring: catching one would stop ignoring it, and a --delta run in
// the background of a script (which starts with SIGINT ignored) would then
// stop on a Ctrl-C meant for the script. Go keeps only SIGHUP and SIGINT
// ignored this way, so signal.Ignored cannot see an inherited SIGTERM ignore.
func deltaInterruptSignals() []os.Signal {
	var sigs []os.Signal
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(sig) {
			sigs = append(sigs, sig)
		}
	}
	return sigs
}

// errDeltaInterrupted is the base scan's error after SIGINT or SIGTERM; the
// worktree is removed by the time the caller reports it.
var errDeltaInterrupted = errors.New("interrupted; the base-ref worktree was removed")

// deltaBaseWaitDelay bounds the wait for the base scan's output pipes once it
// is stopped, in case a process it started still holds them.
const deltaBaseWaitDelay = 5 * time.Second

// baseScanInputs are what the base scan gets beyond the current run's flags:
// the PR-mode file list (writePRFileList) and the --gradle-model directory
// (forwardModelToBase), each "" when there is none.
type baseScanInputs struct {
	PRFileList  string
	GradleModel string
	// ModuleGraphModel is the --base-module-graph-model or
	// --module-graph-model file rewritten for the worktree
	// (moduleGraphModelForBase).
	ModuleGraphModel string
}

// firstN is at most n of items, with a count of the rest.
func firstN(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(slices.Clone(items[:n]), fmt.Sprintf("%d more", len(items)-n))
}

// deltaSnapshotArgsForFlags is the base scan's command line.
func deltaSnapshotArgsForFlags(f *scanFlags, paths []string, repoRoot, tmp string, base baseScanInputs) []string {
	args := []string{
		"--format", "json",
		"-q",
		"--no-cache",
		"--base-path", tmp,
	}
	if *f.Verbose {
		args = append(args, "-v")
	}
	if base.PRFileList != "" {
		args = append(args, "--pr-files", base.PRFileList)
	}
	switch {
	case base.GradleModel != "":
		args = append(args, "--gradle-model", base.GradleModel)
	case *f.NoGradleModel:
		args = append(args, "--no-gradle-model")
	}
	if base.ModuleGraphModel != "" {
		args = append(args, "--module-graph-model", base.ModuleGraphModel)
	}
	if *f.NoTypeOracle {
		args = append(args, "--no-type-oracle")
	}
	if *f.NoFir {
		args = append(args, "--no-fir")
	}
	if *f.Fir {
		args = append(args, "--fir")
	}
	if *f.IncludeGenerated {
		args = append(args, "--include-generated")
	}
	if *f.AllRules {
		args = append(args, "--all-rules")
	}
	if *f.DisableRules != "" {
		args = append(args, "--disable-rules", *f.DisableRules)
	}
	if *f.EnableRules != "" {
		args = append(args, "--enable-rules", *f.EnableRules)
	}
	if f.FailOnDegraded != nil && *f.FailOnDegraded {
		args = append(args, "--fail-on-degraded")
	}
	if f.GradleProjectOutputs != nil && *f.GradleProjectOutputs != "" {
		// The Gradle plugin writes it under a build directory, so the fresh
		// worktree has none, and the outputs it lists are this checkout's:
		// the base compiles against them, as it does the model's outputs
		// (forwardModelToBase), so both sides resolve the same classpath.
		outputs := *f.GradleProjectOutputs
		if abs, err := filepath.Abs(outputs); err == nil {
			outputs = abs
		}
		args = append(args, "--gradle-project-outputs", outputs)
	}
	if *f.Config != "" {
		args = append(args, "--config", mapPathToWorktree(repoRoot, tmp, *f.Config))
	}
	for _, path := range paths {
		args = append(args, mapPathToWorktree(repoRoot, tmp, path))
	}
	return args
}

func filterColumnsNewSince(columns *scanner.FindingColumns, baseIDs map[string]bool, basePath string) scanner.FindingColumns {
	if columns == nil {
		return scanner.FindingColumns{}
	}
	return columns.FilterRows(func(row int) bool {
		id := deltaFindingID(normalizeCurrentDeltaFile(columns.FileAt(row), basePath), columns.RuleAt(row), columns.MessageAt(row))
		return !baseIDs[id]
	})
}

func deltaFindingID(file, rule, message string) string {
	return scanner.BaselineID(scanner.Finding{File: file, Rule: rule, Message: message}, "", "")
}

func gitRepoRoot() (string, error) {
	out, err := exec.CommandContext(context.Background(), "git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("resolve git root: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// mapPathToWorktree maps a path under repoRoot into the worktree tmp. Any
// other path is returned absolute: the base scan runs in tmp, where a relative
// one would name a file beside the worktree.
func mapPathToWorktree(repoRoot, tmp, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Join(tmp, path)
	}
	rel, err := repoRelativePath(repoRoot, abs)
	if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.Join(tmp, rel)
	}
	if err == nil && rel == "." {
		return tmp
	}
	return abs
}

func normalizeDeltaFile(file, tmp string) string {
	if filepath.IsAbs(file) {
		if rel, err := filepath.Rel(tmp, file); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(file)
}

func normalizeCurrentDeltaFile(file, basePath string) string {
	if filepath.IsAbs(file) && basePath != "" {
		if rel, err := filepath.Rel(basePath, file); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(file)
}

// writePRFileList writes files, mapped from the repository into the base
// worktree, one absolute path per line: the --pr-files list the base scan
// reads (readPRFileList). A file the base ref lacks is simply not scanned
// there.
func writePRFileList(path string, files []string, repoRoot, tmp string) error {
	var b strings.Builder
	for _, file := range files {
		mapped, err := filepath.Abs(mapPathToWorktree(repoRoot, tmp, file))
		if err != nil {
			return err
		}
		b.WriteString(mapped)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// readPRFileList reads a --pr-files list into the set prModeFiles matches
// scanned files against: clean absolute paths. An empty list is PR mode over
// no file, not PR mode off.
func readPRFileList(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files[filepath.Clean(line)] = true
		}
	}
	return files, nil
}

// forwardBaseScanLog writes the base scan's -v output to w, each line marked
// as the base ref's, so a verbose --delta run shows what both sides did.
func forwardBaseScanLog(w io.Writer, log string) {
	for _, line := range strings.Split(strings.TrimRight(log, "\n"), "\n") {
		if line != "" {
			fmt.Fprintf(w, "--delta base: %s\n", line)
		}
	}
}

// physicalPath resolves symlinks in path, or returns it unchanged when it
// can't.
func physicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}
