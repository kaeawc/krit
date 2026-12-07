package gradlemodel

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/hashutil"
)

// InputsKeyFile is the stamp `krit gradle-model key --write` leaves in a model
// directory: the InputsKey of the build the model was exported from, then one
// `<content hash> <path>` line per input it covers, so a later scan can check the
// stamp by re-hashing those files instead of walking the tree. Load reads only
// *.json, so the stamp is not a model file. kritExportModel deletes it whenever it
// rewrites a model.
const InputsKeyFile = "inputs.key"

// inputsKeyVersion changes whenever the file set or the encoding below changes,
// so a key from an older krit never matches.
const inputsKeyVersion = "gm2"

// inputsKeyPruned are directories never searched for model inputs: outputs,
// caches and VCS metadata. They can be large, and nothing in them configures the
// build. "build" and "out" are pruned only outside src/, where they can be source
// packages (com/acme/build).
var inputsKeyPruned = map[string]bool{
	".git": true, ".gradle": true, ".krit": true, ".idea": true, ".kotlin": true,
	"build": true, "out": true, "node_modules": true, "bazel-out": true,
}

// isBuildConfig reports whether a root-relative, slash-separated file path is a
// build configuration file that can change what kritExportModel writes. The
// tests pin this list. A false positive only costs a needless re-export; a false
// negative is a stale model, so the list leans wide.
func isBuildConfig(rel string) bool {
	name := rel[strings.LastIndex(rel, "/")+1:]
	switch {
	// Settings, build and init scripts, and precompiled script plugins.
	case strings.HasSuffix(name, ".gradle"), strings.HasSuffix(name, ".gradle.kts"):
		return true
	// Version catalogs (gradle/libs.versions.toml and any other catalog file), and any TOML file in a gradle
	// directory, which a settings script can import as a catalog under any name.
	case strings.HasSuffix(name, ".versions.toml"),
		strings.HasSuffix(name, ".toml") && strings.Contains("/"+rel, "/gradle/"):
		return true
	// refreshVersions' version pins.
	case name == "versions.properties":
		return true
	// Dependency locking: gradle.lockfile, settings-gradle.lockfile,
	// buildscript-gradle.lockfile and per-configuration lockfiles.
	case strings.HasSuffix(name, ".lockfile"):
		return true
	// gradle.properties (any project's), local.properties (Android sdk.dir).
	case name == "gradle.properties", name == "local.properties":
		return true
	// Dependency verification and the Gradle version.
	case rel == "gradle/verification-metadata.xml", rel == "gradle/wrapper/gradle-wrapper.properties":
		return true
	}
	return false
}

// buildLogicRoots are build-logic directories that need no settings file of their
// own to be found: buildSrc, and the conventional included build-logic build.
var buildLogicRoots = []string{"buildSrc", "build-logic"}

// InputsKey hashes the files under root that can change the Gradle model:
// settings and build scripts, version catalogs (and any catalog file the
// settings import), versions.properties, lockfiles, dependency verification
// metadata, gradle.properties, local.properties, the wrapper's Gradle version,
// the sources of build logic (buildSrc, and every included build under the root:
// a directory with its own settings file), the files a script applies with
// `apply from` from a literal path inside the root, and the Gradle user home's
// gradle.properties and init scripts. A CI job keys a cache of
// `.krit/gradle-model` on it, and skips Gradle on a hit. The key depends only on
// root-relative paths (user home files by their path in the home) and file
// contents, so checkouts at different paths agree.
func InputsKey(root string) (string, error) {
	hashed, err := hashInputs(root, true)
	return hashed.key, err
}

// hashedInputSet is InputsKey, the `<hash> <path>` lines of its inputs, and the facts StampState reports.
type hashedInputSet struct {
	key                       string
	lines                     []string
	unpinned, sharedResources string
}

// hashInputs reads the inputs through inputsMemo when memo is set.
func hashInputs(root string, memo bool) (hashedInputSet, error) {
	listed, err := modelInputs(root, memo)
	if err != nil {
		return hashedInputSet{}, err
	}
	out := hashedInputSet{unpinned: listed.unpinned}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", inputsKeyVersion, hashutil.HasherName())
	out.lines = make([]string, 0, len(listed.inputs))
	for _, rel := range listed.inputs {
		read, err := readInput(inputPath(root, rel), memo)
		if err != nil {
			return hashedInputSet{}, fmt.Errorf("gradle model inputs key: %w", err)
		}
		sum, facts := read.sum, read.facts
		if facts&factUnpinned != 0 && out.unpinned == "" {
			out.unpinned = rel
		}
		if facts&factResDir != 0 && out.sharedResources == "" && isBuildLogicInput(rel, listed.buildRoots) {
			out.sharedResources = rel
		}
		b.WriteString(rel)
		b.WriteByte(0)
		b.WriteString(sum)
		b.WriteByte('\n')
		out.lines = append(out.lines, sum+" "+rel)
	}
	out.key = inputsKeyVersion + "-" + hashutil.HashHex([]byte(b.String()))[:40]
	return out, nil
}

// hashInput hashes one input from its content, through no memo. A scan loads
// hashutil's shared memo from .krit/cache/hash-memo.gob, whose entries for aged
// build files would hide a same-size edit that kept the mtime, so the stale
// check would depend on running before the load.
func hashInput(root, rel string) (string, error) {
	read, err := readInput(inputPath(root, rel), false)
	return read.sum, err
}

// ModelInputs lists the files InputsKey hashes, root-relative with forward
// slashes (a catalog the settings import from outside the root starts with
// ../, and a Gradle user home file with $GRADLE_USER_HOME/), sorted.
func ModelInputs(root string) ([]string, error) {
	listed, err := modelInputs(root, true)
	return listed.inputs, err
}

// listedInputs is ModelInputs with the build-logic roots it found and the first script a stamp cannot pin: a settings
// script whose catalog import names no literal file, or a script that applies one from outside the root, from a URL
// or by an expression.
type listedInputs struct {
	inputs, buildRoots []string
	unpinned           string
}

func modelInputs(root string, memo bool) (listedInputs, error) {
	info, err := os.Stat(root)
	if err != nil {
		return listedInputs{}, fmt.Errorf("gradle model inputs key: %w", err)
	}
	if !info.IsDir() {
		return listedInputs{}, fmt.Errorf("gradle model inputs key: %s is not a directory", root)
	}
	walk := &inputsWalk{root: root, buildRoots: append([]string(nil), buildLogicRoots...)}
	if err := filepath.WalkDir(root, walk.visit); err != nil {
		return listedInputs{}, fmt.Errorf("gradle model inputs key: %w", err)
	}
	out := listedInputs{inputs: walk.inputs, buildRoots: walk.buildRoots}
	for _, rel := range walk.mainSources {
		if slices.ContainsFunc(walk.buildRoots, func(dir string) bool { return strings.HasPrefix(rel, dir+"/") }) {
			out.inputs = append(out.inputs, rel)
		}
	}
	out.addSettingsCatalogs(root)
	out.inputs = append(out.inputs, userHomeInputs()...)
	out.addAppliedScripts(root, memo)
	slices.Sort(out.inputs)
	out.inputs = slices.Compact(out.inputs)
	return out, nil
}

// addSettingsCatalogs adds the catalog files the settings scripts import that the walk did not list.
func (l *listedInputs) addSettingsCatalogs(root string) {
	for _, rel := range slices.Clone(l.inputs) {
		if _, name := splitRel(rel); name != "settings.gradle" && name != "settings.gradle.kts" {
			continue
		}
		script := filepath.Join(root, filepath.FromSlash(rel))
		content, err := os.ReadFile(script)
		if err != nil {
			continue
		}
		files, literal := settingsCatalogFiles(script, string(content))
		if !literal && l.unpinned == "" {
			l.unpinned = rel
		}
		for _, file := range files {
			info, err := os.Stat(file)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if catalog, err := filepath.Rel(root, file); err == nil {
				l.inputs = append(l.inputs, filepath.ToSlash(catalog))
			}
		}
	}
}

// addAppliedScripts adds the files the Gradle scripts apply with `apply from`, and the files those apply, when each is
// a literal path to a file inside root. Any other target (outside root, a URL, an expression, a missing file) marks
// the build unpinned, because a stamp cannot see its edits.
func (l *listedInputs) addAppliedScripts(root string, memo bool) {
	seen := make(map[string]bool, len(l.inputs))
	var queue []string
	for _, rel := range l.inputs {
		seen[rel] = true
		if _, name := splitRel(rel); strings.HasSuffix(name, ".gradle") || strings.HasSuffix(name, ".gradle.kts") {
			queue = append(queue, rel)
		}
	}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		script := inputPath(root, rel)
		read, err := readInput(script, memo)
		if err != nil {
			continue
		}
		for _, applied := range read.applies {
			target, ok := applied.inside(root, script)
			if !ok {
				if l.unpinned == "" {
					l.unpinned = rel
				}
				continue
			}
			if !seen[target] {
				seen[target] = true
				l.inputs = append(l.inputs, target)
				queue = append(queue, target)
			}
		}
	}
}

// inside returns an applied script's root-relative path when it is a literal path to a regular file inside root.
func (a appliedScript) inside(root, script string) (string, bool) {
	if a.path == "" {
		return "", false
	}
	path := filepath.FromSlash(a.path)
	if !filepath.IsAbs(path) {
		base := filepath.Dir(script)
		if a.rootRel {
			var ok bool
			if base, ok = applyingBuildRoot(root, script); !ok {
				return "", false
			}
		}
		path = filepath.Join(base, path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// applyingBuildRoot returns the root of the build that script belongs to: the nearest directory at or above the script
// with a settings script, or a `buildSrc`/`build-logic` directory, which Gradle builds without one. `rootProject` and
// `$rootDir` in the script mean that directory, so an included build's differs from the outer root. It returns false
// when no directory up to root qualifies, so the caller treats the path as unpinned.
func applyingBuildRoot(root, script string) (string, bool) {
	for dir := filepath.Dir(script); ; dir = filepath.Dir(dir) {
		for _, name := range []string{"settings.gradle", "settings.gradle.kts"} {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
				return dir, true
			}
		}
		if dir != root && slices.Contains(buildLogicRoots, filepath.Base(dir)) {
			return dir, true
		}
		if dir == root || !strings.HasPrefix(dir, root) {
			return "", false
		}
	}
}

// inputsWalk collects build configuration files, the directories of nested
// builds (build logic), and the src/main files that may belong to them.
type inputsWalk struct {
	root                string
	inputs, mainSources []string
	buildRoots          []string
}

func (w *inputsWalk) visit(path string, entry fs.DirEntry, err error) error {
	if err != nil {
		if errors.Is(err, fs.ErrPermission) && path != w.root {
			return nil
		}
		return err
	}
	if path == w.root {
		return nil
	}
	rel, err := filepath.Rel(w.root, path)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	if entry.IsDir() {
		name := entry.Name()
		if inputsKeyPruned[name] && ((name != "build" && name != "out") || !underSrc(rel)) {
			return filepath.SkipDir
		}
		return nil
	}
	if !isRegularFile(path, entry) {
		return nil
	}
	switch {
	case isBuildConfig(rel):
		w.inputs = append(w.inputs, rel)
		if dir, name := splitRel(rel); dir != "" && (name == "settings.gradle" || name == "settings.gradle.kts") {
			// A nested build: build logic included with includeBuild, or a build of its own.
			w.buildRoots = append(w.buildRoots, dir)
		}
	case strings.Contains("/"+rel, "/src/main/"):
		w.mainSources = append(w.mainSources, rel)
	}
	return nil
}

// underSrc reports whether a root-relative directory is inside a src/ tree.
func underSrc(rel string) bool {
	return strings.HasPrefix(rel, "src/") || strings.Contains(rel, "/src/")
}

// isRegularFile follows a symlink, so a build file linked into the tree counts.
func isRegularFile(path string, entry fs.DirEntry) bool {
	if entry.Type().IsRegular() {
		return true
	}
	if entry.Type()&fs.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func splitRel(rel string) (dir, name string) {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i], rel[i+1:]
	}
	return "", rel
}

// ReadInputsKey returns the key stamped in modelDir, or "" when there is none.
func ReadInputsKey(modelDir string) string {
	data, err := os.ReadFile(filepath.Join(modelDir, InputsKeyFile))
	if err != nil {
		return ""
	}
	key, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(key)
}

// WriteInputsStamp computes the InputsKey of root and stamps it, with the
// hashes of its inputs, in modelDir.
func WriteInputsStamp(modelDir, root string) (string, error) {
	hashed, err := hashInputs(root, false)
	if err != nil {
		return "", err
	}
	body := hashed.key + "\n" + strings.Join(hashed.lines, "\n") + "\n"
	return hashed.key, os.WriteFile(filepath.Join(modelDir, InputsKeyFile), []byte(body), 0o644)
}

// CheckInputsStamp compares the build under root with the stamp in modelDir by
// re-hashing the inputs the stamp lists, without walking the tree. stamped is
// false when modelDir has no stamp. changed names the first listed input that is
// gone or has other content, or is "" when all match. A build file added since
// the stamp is not seen here, but it changes InputsKey, so a CI cache keyed on it
// misses.
func CheckInputsStamp(modelDir, root string) (stamped bool, changed string, err error) {
	data, err := os.ReadFile(filepath.Join(modelDir, InputsKeyFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if !strings.HasPrefix(lines[0], inputsKeyVersion+"-") {
		return true, InputsKeyFile + " (written by another krit version)", nil
	}
	for _, line := range lines[1:] {
		sum, rel, ok := strings.Cut(line, " ")
		if !ok {
			return true, InputsKeyFile + " (malformed)", nil
		}
		if inputChanged(root, rel, sum) {
			return true, rel, nil
		}
	}
	return true, "", nil
}

// InputsStampCurrent reports whether modelDir carries a stamp whose key is the
// current InputsKey of root, and no PartialExportFile. Unlike CheckInputsStamp
// it also sees an input added since the stamp, such as a new build-logic source,
// because it lists the inputs again. A model without a stamp is never current.
func InputsStampCurrent(modelDir, root string) bool {
	return InputsStampState(modelDir, root).Current
}

// ModelRoot returns the build root a model directory describes: <root> for
// <root>/.krit/gradle-model, otherwise (a model passed with --gradle-model) the
// nearest settings root above the first scan path.
func ModelRoot(modelDir string, scanPaths []string) string {
	if root, ok := ModelDirRoot(modelDir); ok {
		return root
	}
	if len(scanPaths) > 0 {
		if roots := SettingsAncestors(scanPaths[0]); len(roots) > 0 {
			return roots[0]
		}
	}
	return filepath.Dir(filepath.Dir(modelDir))
}

// inputChanged reports whether a stamped input is gone, unreadable, or has
// content other than sum.
func inputChanged(root, rel, sum string) bool {
	current, err := hashInput(root, rel)
	return err != nil || current != sum
}
