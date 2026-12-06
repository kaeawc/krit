package scan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/pipeline"
)

// --delta's base scan runs in a fresh worktree of the base ref, where the
// exported build model (.krit/gradle-model or .krit/bazel-model) is missing:
// it is untracked. Without it FIR is skipped there and PR mode cannot compile
// the changed files' modules, so the two sides would judge files differently
// (#1660). forwardModelToBase gives the base scan a copy of the model the
// current scan reads, rewritten for the worktree:
//
//   - The project directories and source directories (`dir`, `sourceDirs`)
//     and `rootDir` are the base ref's: they are rebased into the worktree.
//   - Every other path under the repository is a build output (generated
//     sources and jars, R.jar, project jars, compiler-plugin jars). The fresh
//     worktree has none of them, so a path the worktree lacks keeps pointing
//     at this checkout's output, where the base compiles against the outputs
//     this checkout built.
//
// A model the current scan discovered goes where the base scan discovers it,
// unless the base ref commits its own there. A --gradle-model directory is
// copied outside the worktree and passed with --gradle-model, so each side
// finds the model the same way (discovery or the flag).

// baseModel is the model the base scan reads: GradleModelArg is the
// --gradle-model directory to pass, "" when the base discovers it (or there
// is none); Forwarded is false when the current scan has no model.
type baseModel struct {
	GradleModelArg string
	Forwarded      bool
}

// forwardModelToBase copies the current scan's model for the base scan in
// worktree tmp; scratch is a directory outside the worktree.
func forwardModelToBase(f *scanFlags, paths []string, repoRoot, tmp, scratch string) (baseModel, error) {
	if *f.NoGradleModel && *f.GradleModel == "" {
		return baseModel{}, nil
	}
	dir := pipeline.GradleModelDir(*f.GradleModel, false, firstScanPath(paths))
	if dir == "" {
		return baseModel{}, nil
	}
	src, err := filepath.Abs(dir)
	if err != nil {
		return baseModel{}, err
	}
	// The model's paths are rebased from repoRoot, so src is spelled like it (#2261).
	src = repoSpelling(repoRoot, src)
	if *f.GradleModel != "" {
		dest := filepath.Join(scratch, "model", filepath.Base(src))
		if err := copyModelForWorktree(src, dest, repoRoot, tmp); err != nil {
			return baseModel{}, err
		}
		return baseModel{GradleModelArg: dest, Forwarded: true}, nil
	}
	// The model's place in the repository is where the base scan discovers
	// it, so rel uses the path as spelled, not a symlink's target.
	rel, err := filepath.Rel(repoRoot, src)
	if err != nil {
		return baseModel{}, err
	}
	if rel == "." || strings.HasPrefix(rel, "..") {
		return baseModel{}, fmt.Errorf("model %s is outside the repository", src)
	}
	dest := filepath.Join(tmp, rel)
	if _, err := os.Stat(dest); err == nil {
		// The base ref commits its own model: that one describes its build.
		return baseModel{Forwarded: true}, nil
	}
	if err := copyModelForWorktree(src, dest, repoRoot, tmp); err != nil {
		return baseModel{}, err
	}
	return baseModel{Forwarded: true}, nil
}

// copyModelForWorktree copies the model directory src to dest, rewriting the
// paths of its JSON files from the checkout at repoRoot to the worktree tmp.
// Other files are copied as they are. src may be a symlink (a model kept in a
// cache and linked into .krit): its target is copied, while src as spelled
// still decides the checkout the model belongs to. A symlinked file inside is
// copied through; any other entry that is not a file or directory is an
// error, so a model that could not be copied whole is reported, and the
// partial copy is removed so the base scan cannot discover it.
func copyModelForWorktree(src, dest, repoRoot, tmp string) (err error) {
	walkRoot, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dest)
		}
	}()
	copied := 0
	err = filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(walkRoot, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			info, err := os.Stat(p)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s: a symlink to a directory or special file in a model is not copied", p)
			}
		} else if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", p)
		}
		copied++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if filepath.Ext(p) == ".json" {
			// A file gradlemodel.Load skips as malformed is copied as it is:
			// the base scan's Load skips it too and keeps the other files'
			// projects, as the current scan's does (#1966).
			if rewritten, err := rewriteModelJSON(data, src, repoRoot, tmp); err == nil {
				data = rewritten
			}
		}
		return os.WriteFile(out, data, 0o600)
	})
	if err == nil && copied == 0 {
		err = fmt.Errorf("model %s has no files", src)
	}
	return err
}

// sourceModelKeys name the model fields that hold the base ref's own inputs.
var sourceModelKeys = map[string]bool{"rootDir": true, "dir": true, "sourceDirs": true}

// rewriteModelJSON rewrites one model file read from modelDir. Its paths are
// first rebased from the recorded rootDir onto the checkout the model belongs
// to, where gradlemodel.Load does (gradlemodel.ModelDirRoot), then from
// repoRoot into tmp. Unknown fields are kept. Data Load's json.Unmarshal
// rejects, a trailing value included, is an error.
func rewriteModelJSON(data []byte, modelDir, repoRoot, tmp string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the top-level JSON value")
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return data, nil
	}
	recorded, _ := obj["rootDir"].(string)
	actual := recorded
	if root, ok := gradlemodel.ModelDirRoot(modelDir); ok {
		actual = root
	}
	r := modelRewriter{
		recorded: slashPath(recorded), actual: slashPath(actual),
		repoRoot: slashPath(repoRoot), tmp: slashPath(tmp),
	}
	return json.MarshalIndent(r.value(doc, ""), "", "  ")
}

type modelRewriter struct{ recorded, actual, repoRoot, tmp string }

func (r modelRewriter) value(v any, key string) any {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			v[k] = r.value(child, k)
		}
		return v
	case []any:
		for i, child := range v {
			v[i] = r.value(child, key)
		}
		return v
	case string:
		if key == "compilerPluginOptions" {
			// `plugin:<id>:<key>=<path>`: a file option holds a path.
			if name, value, ok := strings.Cut(v, "="); ok {
				return name + "=" + r.path(value, key)
			}
			return v
		}
		return r.path(v, key)
	default:
		return v
	}
}

// path rewrites p when it lies in the checkout: into the worktree for the
// base ref's inputs, and for a build output only when the worktree has it.
func (r modelRewriter) path(p, key string) string {
	p = rebase(slashPath(p), r.recorded, r.actual)
	in := rebase(p, r.repoRoot, r.tmp)
	if in == p {
		return p
	}
	if sourceModelKeys[key] {
		return in
	}
	if _, err := os.Stat(filepath.FromSlash(in)); err == nil {
		return in
	}
	if _, err := os.Stat(filepath.FromSlash(p)); err == nil {
		return p
	}
	return in
}

// rebase rewrites p from under from to the same relative path under to.
func rebase(p, from, to string) string {
	if from == "" || from == to || !path.IsAbs(p) {
		return p
	}
	if p == from {
		return to
	}
	if rest, ok := strings.CutPrefix(p, from+"/"); ok {
		return to + "/" + rest
	}
	return p
}

func slashPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// buildInputNames are the files whose changes alter what the model
// describes (dependencies, compiler options, plugins, modules).
var buildInputNames = map[string]bool{
	"settings.gradle": true, "settings.gradle.kts": true, "gradle.properties": true,
	"BUILD": true, "BUILD.bazel": true, "MODULE.bazel": true, "WORKSPACE": true, "WORKSPACE.bazel": true,
}

// isBuildInput reports whether a repository-relative path is a build input.
func isBuildInput(rel string) bool {
	rel = filepath.ToSlash(rel)
	base := path.Base(rel)
	switch {
	case buildInputNames[base],
		strings.HasSuffix(base, ".gradle"), strings.HasSuffix(base, ".gradle.kts"),
		strings.HasSuffix(base, ".versions.toml"), strings.HasSuffix(base, ".bzl"),
		strings.HasPrefix(rel, "buildSrc/"), strings.HasPrefix(rel, "build-logic/"),
		strings.Contains(rel, "/buildSrc/"), strings.Contains(rel, "/build-logic/"):
		return true
	}
	return false
}

// changedBuildInputs lists the build inputs that changed since ref (git's
// repository-relative names), for the warning that the base scan compiles
// with this checkout's model. --no-renames lists a renamed file under its old
// name too (a build script moved to a non-build name is still a build
// change), and -z keeps git from quoting non-ASCII names, which would hide
// their suffix. A new build file not yet `git add`ed is a change too (#1958).
func changedBuildInputs(ref string, repoRoot string, untracked untrackedRepoFiles) ([]string, error) {
	out, err := exec.CommandContext(context.Background(), "git", "-C", repoRoot, "diff", "--name-only", "--no-renames", "-z", ref, "--").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, fmt.Errorf("git diff %s: %s", ref, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, err
	}
	newFiles, err := untracked()
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, name := range append(strings.Split(string(out), "\x00"), newFiles...) {
		if name != "" && isBuildInput(name) {
			changed = append(changed, name)
		}
	}
	return changed, nil
}

// moduleGraphModelForBase writes the --module-graph-model file the base scan
// reads to dest. Each target's dir and sourceFiles are resolved against this
// process's directory, as the current scan resolves them
// (module.LoadBazelModuleGraph), and mapped into the worktree tmp, where the
// base scan runs. Other fields are kept.
func moduleGraphModelForBase(src, dest, repoRoot, tmp string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	toBase := func(p string) string {
		if p == "" {
			p = "."
		}
		return mapPathToWorktree(repoRoot, tmp, p)
	}
	projects, _ := doc["projects"].([]any)
	for _, p := range projects {
		project, ok := p.(map[string]any)
		if !ok {
			continue
		}
		dir, _ := project["dir"].(string)
		project["dir"] = toBase(dir)
		// Module findings are reported at the build file, so the base scan's must name the base worktree's.
		if buildFile, ok := project["buildFile"].(string); ok && buildFile != "" {
			project["buildFile"] = toBase(buildFile)
		}
		sets, _ := project["sourceSets"].([]any)
		for _, s := range sets {
			set, ok := s.(map[string]any)
			if !ok {
				continue
			}
			files, _ := set["sourceFiles"].([]any)
			for i, file := range files {
				if name, ok := file.(string); ok && name != "" {
					files[i] = toBase(name)
				}
			}
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(dest, out, 0o600)
}

// repoRelativePath is abs relative to repoRoot, or an error when abs is not
// under it. git spells repoRoot by its physical path, while abs keeps the
// user's spelling, which can pass through a symlink (macOS /tmp is one). So
// abs is also compared with its directory resolved, which keeps a symlink it
// names at its place in the repository, and then fully resolved (#2261).
func repoRelativePath(repoRoot, abs string) (string, error) {
	root := physicalPath(repoRoot)
	for _, candidate := range []struct{ root, path string }{
		{repoRoot, abs},
		{root, physicalParent(abs)},
		{root, physicalPath(abs)},
	} {
		if rel, err := filepath.Rel(candidate.root, candidate.path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel, nil
		}
	}
	return "", fmt.Errorf("%s is outside the git repository %s", abs, repoRoot)
}

// repoSpelling is abs spelled under repoRoot when it is in the repository,
// and abs unchanged when it is not.
func repoSpelling(repoRoot, abs string) string {
	if rel, err := repoRelativePath(repoRoot, abs); err == nil {
		return filepath.Join(repoRoot, rel)
	}
	return abs
}

// physicalParent resolves symlinks in path's directory and keeps its last
// element as spelled.
func physicalParent(path string) string {
	return filepath.Join(physicalPath(filepath.Dir(path)), filepath.Base(path))
}

// checkDeltaScanPaths fails when a scan path is outside repoRoot. The base
// scan would scan it in this checkout, so every finding there would be in the
// base too and --delta would report none of them (#2261).
func checkDeltaScanPaths(repoRoot string, paths []string) error {
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("--delta: %w", err)
		}
		if _, err := repoRelativePath(repoRoot, abs); err != nil {
			return fmt.Errorf("--delta: scan path %s is outside the git repository %s, so the base-ref scan cannot map it into the base worktree", path, repoRoot)
		}
	}
	return nil
}
