// Package gradlemodel reads the classpath model exported by krit-gradle-plugin.
package gradlemodel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/srcjar"
)

// Model contains valid projects from all readable model files.
type Model struct {
	Projects []Project
	// RStubs are the R classes AddRStubs synthesized for projects whose R jar
	// is missing; each one's Dir is among those projects' GeneratedSourceDirs.
	RStubs []RStub
	// rStubsAdded is set once AddRStubs ran on this model.
	rStubsAdded bool
}

// Project is one Gradle project and its exported source sets.
type Project struct {
	Path       string      `json:"path"`
	Dir        string      `json:"dir"`
	SourceSets []SourceSet `json:"sourceSets"`
	// SchemaVersion is the schema of the model file the project was read from:
	// 1 carries no Kotlin compiler settings, 2 does.
	SchemaVersion int `json:"-"`
}

// SourceSet contains compiler paths exported for one source set.
type SourceSet struct {
	Name                string   `json:"name"`
	Kind                string   `json:"kind"`
	Platform            string   `json:"platform"`
	Variant             string   `json:"variant"`
	SourceDirs          []string `json:"sourceDirs"`
	GeneratedSourceDirs []string `json:"generatedSourceDirs"`
	// SourceFiles, when present, are exactly the files the source set compiles
	// under SourceDirs. A Bazel target lists its own srcs, so two targets can
	// share a directory without sharing files (#1775); a Gradle source set owns
	// every file under its directories and leaves this empty.
	SourceFiles []string `json:"sourceFiles,omitempty"`
	// GeneratedSourceJars are .srcjar archives of generated sources (KSP, kapt,
	// Wire, SQLDelight, view binding). Load unpacks each one (internal/srcjar)
	// and appends the resulting root to GeneratedSourceDirs, so every consumer
	// treats them like generated source directories: compiled, never reported.
	GeneratedSourceJars []string `json:"generatedSourceJars,omitempty"`
	ClasspathEntries    []string `json:"classpath"`
	GeneratedClasspath  []string `json:"generatedClasspath"`
	BootClasspath       []string `json:"bootClasspath"`
	ProjectDeps         []string `json:"projectDeps"`
	JvmTarget           string   `json:"jvmTarget"`
	// FriendPaths are jars whose `internal` declarations this source set may
	// use (-Xfriend-paths): a Bazel target's `associates` class jars (#1731).
	// The Gradle model leaves it empty; its test source sets see their main
	// source set as a module friend instead.
	FriendPaths []string `json:"friendPaths,omitempty"`
	// Namespace is an Android component's namespace as AGP resolved it, a
	// convention plugin's included; empty when the model does not say (#2131).
	Namespace string `json:"namespace,omitempty"`
	// ResDirs are an Android component's res directories as AGP's Variant API
	// lists them: exactly its source sets' (main, flavors, build type,
	// variant) and the generated ones, which may not exist yet. Empty when the
	// model does not say; krit then derives them from the variant name.
	ResDirs []string `json:"resDirs,omitempty"`
	// Kotlin holds the compilation's Kotlin compiler settings (schema 2). It is
	// nil for a schema 1 model or a source set without a Kotlin compile task.
	Kotlin *KotlinOptions `json:"kotlin,omitempty"`
}

// Load reads JSON files directly in dir. Invalid files and projects with
// missing directories are skipped with warnings; failure to read dir is fatal.
func Load(dir string) (*Model, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read gradle model %s: %w", dir, err)
	}
	model := &Model{}
	var warnings []string
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		var file struct {
			Schema         int       `json:"schema"`
			RootDir        string    `json:"rootDir"`
			GradleUserHome string    `json:"gradleUserHome"`
			Projects       []Project `json:"projects"`
		}
		if err := json.Unmarshal(data, &file); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: malformed JSON: %v", path, err))
			continue
		}
		if file.Schema != 1 && file.Schema != 2 {
			warnings = append(warnings, fmt.Sprintf("%s: unsupported schema %d", path, file.Schema))
			continue
		}
		rewrites := modelRelocations(dir, file.RootDir, file.GradleUserHome)
		for _, project := range file.Projects {
			relocateProject(&project, rewrites)
			info, err := os.Stat(project.Dir)
			if err != nil || !info.IsDir() {
				warnings = append(warnings, fmt.Sprintf("%s: project %s directory missing: %s", path, project.Path, project.Dir))
				continue
			}
			if staleProject(&project) {
				warnings = append(warnings, fmt.Sprintf("%s: project %s no longer exists in the build: %s has no build script and none of its %d listed source directories or files exist; ignoring it (delete the file, or rerun kritExportModel --rerun-tasks: a plain rerun can be up to date and skip the cleanup)",
					path, project.Path, project.Dir, listedSourceDirs(&project)))
				continue
			}
			project.SchemaVersion = file.Schema
			resolveRClassJars(&project)
			warnings = append(warnings, expandGeneratedSourceJars(&project, path)...)
			model.Projects = append(model.Projects, project)
		}
	}
	sort.SliceStable(model.Projects, func(i, j int) bool { return model.Projects[i].Path < model.Projects[j].Path })
	return model, warnings, nil
}

// buildScriptNames are the files that make a directory a build target of one of the build systems the model
// is exported from.
var buildScriptNames = []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "pom.xml", "BUILD", "BUILD.bazel", "MODULE.bazel"}

// staleProject reports whether a model file's project has left the build: its directory exists as a plain folder
// (no build script) and every source directory the model lists for it is gone. Plugin versions before #2165
// never removed the file of a project that was deleted or renamed, and a model restored from a cache can still
// carry one, with classpath entries nothing refreshes. A project that lists no source directory is kept, as is one with a build
// script.
func staleProject(project *Project) bool {
	if listedSourceDirs(project) == 0 {
		return false
	}
	for _, name := range buildScriptNames {
		if _, err := os.Stat(filepath.Join(project.Dir, name)); err == nil {
			return false
		}
	}
	for _, set := range project.SourceSets {
		for _, dirs := range [][]string{set.SourceDirs, set.GeneratedSourceDirs} {
			for _, dir := range dirs {
				if info, err := os.Stat(dir); err == nil && info.IsDir() {
					return false
				}
			}
		}
		for _, file := range set.SourceFiles {
			if _, err := os.Stat(file); err == nil {
				return false
			}
		}
	}
	return true
}

// listedSourceDirs counts the source and generated source directories the project's source sets list.
func listedSourceDirs(project *Project) int {
	n := 0
	for _, set := range project.SourceSets {
		n += len(set.SourceDirs) + len(set.GeneratedSourceDirs) + len(set.SourceFiles)
	}
	return n
}

// Identity names what Load accepts from the model files directly in dir: each
// file's current content and, since Load skips a project whose directory is
// missing or that has left the build, which of its relocated projects it keeps. Keys of cached
// output that carries the model's project attribution use it. "" when dir
// cannot be read; "unreadable" when one of its files cannot.
func Identity(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		// Read, not a memoized hash: a same-size rewrite within one mtime tick is new content.
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return "unreadable"
		}
		b.WriteString(entry.Name() + "=" + hashutil.HashHex(data) + ";")
		var file struct {
			RootDir        string    `json:"rootDir"`
			GradleUserHome string    `json:"gradleUserHome"`
			Projects       []Project `json:"projects"`
		}
		if json.Unmarshal(data, &file) != nil {
			continue
		}
		rewrites := modelRelocations(dir, file.RootDir, file.GradleUserHome)
		for _, project := range file.Projects {
			relocateProject(&project, rewrites)
			if info, err := os.Stat(project.Dir); err == nil && info.IsDir() && !staleProject(&project) {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		b.WriteByte(';')
	}
	return hashutil.HashHex([]byte(b.String()))[:16]
}

// expandGeneratedSourceJars appends the unpacked root of every srcjar a
// source set lists to its GeneratedSourceDirs. An unreadable srcjar is a
// warning: its types resolve as unknown, as they do without it.
func expandGeneratedSourceJars(project *Project, modelPath string) []string {
	var warnings []string
	for i := range project.SourceSets {
		set := &project.SourceSets[i]
		if len(set.GeneratedSourceJars) == 0 {
			continue
		}
		dirs, problems := srcjar.ExtractAll(set.GeneratedSourceJars)
		for _, dir := range dirs {
			if !slices.Contains(set.GeneratedSourceDirs, dir) {
				set.GeneratedSourceDirs = append(set.GeneratedSourceDirs, dir)
			}
		}
		for _, problem := range problems {
			warnings = append(warnings, fmt.Sprintf("%s: project %s source set %s: %s", modelPath, project.Path, set.Name, problem))
		}
	}
	return warnings
}

// Classpath returns existing boot entries followed by existing ordinary entries,
// deduplicated in project-path and source-set order. The second result counts
// missing entries before deduplication.
func (m *Model) Classpath() ([]string, int) {
	out, missing := m.ClasspathWithMissing()
	return out, len(missing)
}

// ClasspathWithMissing is Classpath that lists the entries absent on disk
// instead of counting them.
func (m *Model) ClasspathWithMissing() (present, missing []string) {
	if m == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, p)
			return
		}
		out = append(out, p)
	}
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.BootClasspath {
				add(entry)
			}
		}
	}
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.ClasspathEntries {
				add(entry)
			}
		}
	}
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.GeneratedClasspath {
				add(entry)
			}
		}
	}
	return out, missing
}

// SourceDirs returns existing source and generated source roots in model order.
func (m *Model) SourceDirs() []string {
	if m == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, dir := range append(append([]string(nil), s.SourceDirs...), s.GeneratedSourceDirs...) {
				if dir == "" || seen[dir] {
					continue
				}
				seen[dir] = true
				if info, err := os.Stat(dir); err == nil && info.IsDir() {
					out = append(out, dir)
				}
			}
		}
	}
	return out
}

// MaxJvmTarget returns the highest numeric JVM target declared by the model.
// Whole-repo FIR compilation uses this one target; per-module targets require
// a separate compilation design.
func (m *Model) MaxJvmTarget() string {
	if m == nil {
		return ""
	}
	best, version := "", -1
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			n, ok := parseJvmTarget(s.JvmTarget)
			if ok && n > version {
				best, version = s.JvmTarget, n
			}
		}
	}
	return best
}

func parseJvmTarget(target string) (int, bool) {
	target = strings.TrimPrefix(target, "1.")
	n, err := strconv.Atoi(target)
	return n, err == nil && n > 0
}

// BootClasspath returns existing boot entries, deduplicated in project-path
// and source-set order. Missing entries are dropped.
func (m *Model) BootClasspath() []string {
	if m == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.BootClasspath {
				if entry == "" || seen[entry] {
					continue
				}
				seen[entry] = true
				if _, err := os.Stat(entry); err == nil {
					out = append(out, entry)
				}
			}
		}
	}
	return out
}

// CompileClasspath returns existing ordinary entries, deduplicated in
// project-path and source-set order. Missing entries are dropped.
func (m *Model) CompileClasspath() []string {
	if m == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.ClasspathEntries {
				if entry == "" || seen[entry] {
					continue
				}
				seen[entry] = true
				if _, err := os.Stat(entry); err == nil {
					out = append(out, entry)
				}
			}
		}
	}
	return out
}

// GeneratedClasspath returns existing generated class jars in model order.
func (m *Model) GeneratedClasspath() []string {
	if m == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			for _, entry := range s.GeneratedClasspath {
				if entry == "" || seen[entry] {
					continue
				}
				seen[entry] = true
				if _, err := os.Stat(entry); err == nil {
					out = append(out, entry)
				}
			}
		}
	}
	return out
}

// SettingsAncestors returns settings roots from nearest to outermost, stopping
// at the nearest .git directory or worktree pointer file (inclusive).
func SettingsAncestors(scanRoot string) []string {
	dir, err := filepath.Abs(scanRoot)
	if err != nil {
		return nil
	}
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	var roots []string
	for {
		for _, settings := range []string{"settings.gradle", "settings.gradle.kts"} {
			if info, err := os.Stat(filepath.Join(dir, settings)); err == nil && !info.IsDir() {
				roots = append(roots, dir)
				break
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return roots
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return roots
		}
		dir = parent
	}
}

// modelDirNames are the model directories under .krit/ that Discover looks
// for, in order of preference.
var modelDirNames = []string{"gradle-model", "bazel-model"}

// Discover returns the nearest .krit/gradle-model directory at or above scanRoot,
// or the nearest .krit/bazel-model directory (the same schema, written by the
// krit Bazel module's `bazel run @krit//:export_model`), searching up to and
// including the nearest settings.gradle(.kts) root and stopping at a .git
// directory or worktree pointer file. A directory with both prefers the
// Gradle model.
func Discover(scanRoot string) string {
	dir, err := filepath.Abs(scanRoot)
	if err != nil {
		return ""
	}
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		for _, name := range modelDirNames {
			model := filepath.Join(dir, ".krit", name)
			if info, err := os.Stat(model); err == nil && info.IsDir() {
				return model
			}
		}
		for _, settings := range []string{"settings.gradle", "settings.gradle.kts"} {
			if info, err := os.Stat(filepath.Join(dir, settings)); err == nil && !info.IsDir() {
				return ""
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Fingerprint hashes resolved classpath paths and jar contents (see
// ClasspathFingerprint). It changes when a referenced jar is replaced at the
// same path.
func (m *Model) Fingerprint() string {
	entries, _ := m.Classpath()
	return ClasspathFingerprint(entries)
}

// ClasspathFingerprint hashes each entry's path and the content of a regular
// file (a directory's size and modification time) in order. A file's stat is
// never part of the key, so it is the same in every process for the same
// bytes, and a same-size rewrite inside one mtime tick still changes it.
// Missing paths retain a marker so removing an existing entry changes the key.
// Directory entries are only stat'd at the top level and relative entries
// resolve against the working directory. For keys that may follow a moved jar
// with the same bytes, use ClasspathContentFingerprint; the oracle's cache scope
// identifies jars by content too (oracle.classpathScopeToken).
func ClasspathFingerprint(entries []string) string {
	return classpathFingerprint(entries, true)
}

// ClasspathContentFingerprint is ClasspathFingerprint without the paths of
// regular files: the same jars under another GRADLE_USER_HOME or checkout
// fingerprint the same. For keys of results that depend only on the jars'
// bytes (FIR verdicts, compiler plugin identities).
func ClasspathContentFingerprint(entries []string) string {
	return classpathFingerprint(entries, false)
}

func classpathFingerprint(entries []string, withFilePaths bool) string {
	var b strings.Builder
	for _, entry := range entries {
		info, err := os.Stat(entry)
		if err != nil || info.IsDir() || withFilePaths {
			b.WriteString(entry)
			b.WriteByte(0)
		}
		if err != nil {
			b.WriteString("missing")
		} else if info.IsDir() {
			// A class-output directory keeps its own size and mtime when a
			// build rewrites the classes inside: key it by its contents.
			if hx, err := hashutil.DirTreeHash(entry); err == nil {
				b.WriteString("dir:")
				b.WriteString(hx)
			} else {
				b.WriteString("unreadable")
			}
		} else if hx, err := hashutil.Default().HashFile(entry, nil); err == nil {
			b.WriteString(hx)
		} else {
			b.WriteString("unreadable")
		}
		b.WriteByte(0)
	}
	return hashutil.HashHex([]byte(b.String()))
}
