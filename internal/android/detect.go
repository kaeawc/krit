package android

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/bazel"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/trackedfiles"
)

// Project holds the paths to Android project files discovered during scanning.
type Project struct {
	ManifestPaths []string // paths to AndroidManifest.xml files
	ResDirs       []string // paths to res/ directories
	GradlePaths   []string // paths to build.gradle or build.gradle.kts files
	// BazelPaths are Bazel BUILD files, workspace files (MODULE.bazel,
	// WORKSPACE) and rules_jvm_external lock files.
	BazelPaths []string
	// ModuleScripts are the build scripts of the modules the scan paths lie in, when a scan path lies below its
	// module's root (app/src/main/java), so the scan holds no build script of its own. The library profile reads
	// them, because a dependency-gated rule needs its module's declared dependencies; they are not Gradle paths of
	// the scan, so no Gradle rule reports on them.
	ModuleScripts []string
	// Root is the directory the scan paths share: the anchor cache keys spell module directories against, so a
	// checkout at another absolute path keys the same while a script that moves inside it does not (#1855). Empty
	// when the project was not detected from scan paths.
	Root string
}

// ModuleBuildScript returns the build script of the module a path lies in: the first build.gradle.kts or build.gradle
// at or above it, or "" when there is none within 24 levels. The search ends at the first directory holding a Gradle
// settings file (the build's root, whose own script it still returns), so a path outside every module of its build
// does not read the script of an unrelated build above it.
func ModuleBuildScript(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	dir := abs
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		dir = filepath.Dir(abs)
	}
	for depth := 0; depth < 24; depth++ {
		for _, name := range []string{"build.gradle.kts", "build.gradle"} {
			script := filepath.Join(dir, name)
			if info, err := os.Stat(script); err == nil && !info.IsDir() {
				return script
			}
		}
		for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
				return ""
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// addScanModuleScripts records the module build script of each scan path that the scan itself does not hold.
func addScanModuleScripts(proj *Project, scanPaths []string) {
	held := make(map[string]bool, len(proj.GradlePaths))
	for _, path := range proj.GradlePaths {
		held[path] = true
	}
	for _, scanPath := range scanPaths {
		if script := ModuleBuildScript(scanPath); script != "" && !held[script] {
			held[script] = true
			proj.ModuleScripts = append(proj.ModuleScripts, script)
		}
	}
}

// LibraryInputPaths returns the files the library profile is built from:
// Gradle build and settings files, the build scripts of the modules a scan lies below, plus Bazel workspace and
// lock files.
func (p *Project) LibraryInputPaths() []string {
	if p == nil {
		return nil
	}
	paths := append([]string(nil), p.GradlePaths...)
	paths = append(paths, p.ModuleScripts...)
	for _, path := range p.BazelPaths {
		if base := filepath.Base(path); bazel.IsWorkspaceFile(base) || bazel.IsLockFile(base) {
			paths = append(paths, path)
		}
	}
	return paths
}

// IsEmpty returns true if no Android project files were found.
func (p *Project) IsEmpty() bool {
	return len(p.ManifestPaths) == 0 && len(p.ResDirs) == 0 && len(p.GradlePaths) == 0 && len(p.BazelPaths) == 0
}

// AffectsDetection reports whether a file at path can change what
// DetectProject finds when it arrives or leaves: a manifest, or any file of a
// src/main/res directory (a drawable, font or raw file as much as an XML one),
// or of another non-test source set's res, which stands for a module without
// src/main/res (#2251).
func AffectsDetection(path string) bool {
	return filepath.Base(path) == "AndroidManifest.xml" || srcMainResDir(path) != "" || srcSetResDir(path) != ""
}

// srcSetResDir is the <module>/src/<set>/res directory holding path for a non-test source set, or "".
func srcSetResDir(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == "src" && parts[i+2] == "res" && !scanner.IsTestSourceSetName(parts[i+1]) {
			return filepath.FromSlash(strings.Join(parts[:i+3], "/"))
		}
	}
	return ""
}

// DetectionSkipsDir reports a directory name DetectProject does not descend
// into: hidden directories, node_modules, build outputs and __pycache__.
func DetectionSkipsDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "build" || name == "__pycache__"
}

// ShapeChangedBy reports whether a file created or removed at path changes
// what DetectProject finds: a manifest it does not list, a listed manifest
// that is gone, or a file in a src/main/res directory it does not list. exists
// says whether the file is there now. An editor's atomic save (rename, then
// create) of a file the project already accounts for changes nothing. A nil
// project reports true.
func (p *Project) ShapeChangedBy(path string, exists bool) bool {
	if p == nil {
		return true
	}
	path = filepath.Clean(path)
	if filepath.Base(path) == "AndroidManifest.xml" {
		listed := false
		for _, m := range p.ManifestPaths {
			if filepath.Clean(m) == path {
				listed = true
				break
			}
		}
		return listed != exists
	}
	if !exists {
		return false
	}
	if resDir := srcMainResDir(path); resDir != "" {
		for _, dir := range p.ResDirs {
			if filepath.Clean(dir) == resDir {
				return false
			}
		}
		return true
	}
	// A file of another source set's res changes detection only in a module that lists no res yet: its first
	// one then stands for the module (variantOnlyResDir); a module with one merges it with its siblings.
	resDir := srcSetResDir(path)
	if resDir == "" {
		return false
	}
	module := filepath.Dir(filepath.Dir(filepath.Dir(resDir)))
	for _, dir := range p.ResDirs {
		if dir = filepath.Clean(dir); dir == module || strings.HasPrefix(dir, module+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

// HasPathsUnder reports whether a manifest, res directory or build script the
// project lists lies in dir or below it, so that removing dir changes the
// project. A nil project reports true.
func (p *Project) HasPathsUnder(dir string) bool {
	if p == nil {
		return true
	}
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	for _, list := range [][]string{p.ManifestPaths, p.ResDirs, p.GradlePaths, p.ModuleScripts, p.BazelPaths} {
		for _, path := range list {
			if strings.HasPrefix(filepath.Clean(path)+string(filepath.Separator), prefix) {
				return true
			}
		}
	}
	return false
}

// DetectProject walks the given scan paths looking for Android project
// files: AndroidManifest.xml, src/main/res/, build.gradle, build.gradle.kts.
// It returns an Project with all discovered paths.
func DetectProject(scanPaths []string) *Project {
	return DetectProjectWithIndex(scanPaths, trackedfiles.NewGitIndex())
}

// DetectProjectWithIndex is DetectProject with injectable tracked-file
// discovery for tests and callers that already have a shared listing.
func DetectProjectWithIndex(scanPaths []string, index trackedfiles.Index) *Project {
	proj := &Project{}
	seen := make(map[string]bool)

	for _, root := range scanPaths {
		// Resolve to absolute up front: detectWalkDir SkipDirs any
		// directory whose Name() starts with "." (catches .git,
		// .gradle, etc.). When the caller passes "." as the root —
		// which the CLI does when run from the project's CWD with
		// no explicit path — WalkDir's first callback receives a
		// DirEntry whose Name() is "." and the SkipDir fires on the
		// root itself, leaving GradlePaths / ManifestPaths empty
		// and silently dropping every Gradle/Android rule. abs is
		// always a real basename so the hidden-dir guard targets
		// only the dotfiles we mean to skip.
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			detectSingleFile(root, proj, seen)
			continue
		}
		if detectProjectWithIndex(root, index, proj, seen) {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			return detectWalkEntry(path, d, err, proj, seen)
		})
	}
	addBazelResourceDirs(proj, seen)
	addDeclaredResDirs(proj, seen)
	addScanModuleScripts(proj, scanPaths)
	proj.Root = scanRoot(scanPaths)

	return proj
}

// scanRoot returns the directory the scan paths share, as an absolute path: a path's own directory, or its parent
// for a file. "" when there is none.
func scanRoot(scanPaths []string) string {
	var dirs []string
	for _, p := range scanPaths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			abs = filepath.Dir(abs)
		}
		dirs = append(dirs, filepath.Join(abs, "x"))
	}
	return fsutil.CommonDir(dirs)
}

// addBazelResourceDirs adds the directories that BUILD files name in
// resource_files globs. Bazel Android targets keep res/ wherever their
// BUILD file says (java/com/app/res, module/res), not at src/main/res.
func addBazelResourceDirs(proj *Project, seen map[string]bool) {
	for _, path := range proj.BazelPaths {
		if !bazel.IsBuildFile(filepath.Base(path)) {
			continue
		}
		for _, dir := range bazel.ResourceDirsFromBuildFile(path) {
			if !seen[dir] {
				seen[dir] = true
				proj.ResDirs = append(proj.ResDirs, dir)
			}
		}
	}
}

// addDeclaredResDirs adds the resource directories that no src/main/res walk finds: the res beside a manifest of the
// flat (Eclipse ADT) layout, those a module build script names with res.srcDirs (#2099), and, for a module with no
// src/main/res, the res of its first non-test source set (src/debug/res), which stands for the module (#2251). Other
// src/<set>/res directories stay with the helpers that merge them into their module's (SiblingSourceSetResDirs).
func addDeclaredResDirs(proj *Project, seen map[string]bool) {
	// Another spelling of a directory already listed (a trailing slash, a relative path) is the same directory.
	listed := map[string]bool{}
	for _, dir := range proj.ResDirs {
		if abs, err := filepath.Abs(dir); err == nil {
			listed[abs] = true
		}
	}
	add := func(dir string) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		if !seen[dir] && !listed[dir] {
			seen[dir] = true
			listed[dir] = true
			proj.ResDirs = append(proj.ResDirs, dir)
		}
	}
	for _, manifest := range proj.ManifestPaths {
		if dir := FlatLayoutResDir(manifest); dir != "" {
			add(dir)
		}
	}
	for _, script := range proj.GradlePaths {
		if base := filepath.Base(script); base != "build.gradle" && base != "build.gradle.kts" {
			continue
		}
		content, err := os.ReadFile(script)
		if err != nil {
			continue
		}
		for _, dir := range ResSrcDirsFromBuildScript(script, string(content)) {
			add(dir)
		}
		if dir := variantOnlyResDir(filepath.Dir(script)); dir != "" && !listsResUnder(proj.ResDirs, filepath.Dir(script)) {
			add(dir)
		}
	}
}

// listsResUnder reports whether one of resDirs lies in moduleDir, such as a res.srcDirs directory the module
// declares instead of src/main/res.
func listsResUnder(resDirs []string, moduleDir string) bool {
	abs, err := filepath.Abs(moduleDir)
	if err != nil {
		return false
	}
	for _, dir := range resDirs {
		if d, err := filepath.Abs(dir); err == nil && strings.HasPrefix(d, abs+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// variantOnlyResDir is the res directory of the first non-test source set of a module that has no src/main/res, by
// name: src/debug/res for a module whose resources are debug-only. "" when the module has src/main/res or no such
// directory.
func variantOnlyResDir(moduleDir string) string {
	if info, err := os.Stat(filepath.Join(moduleDir, "src", "main", "res")); err == nil && info.IsDir() {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(moduleDir, "src", "*", "res"))
	sort.Strings(matches)
	for _, dir := range matches {
		if info, err := os.Stat(dir); err == nil && info.IsDir() && !scanner.IsTestSourceSetName(filepath.Base(filepath.Dir(dir))) {
			return dir
		}
	}
	return ""
}

func detectProjectWithIndex(root string, index trackedfiles.Index, proj *Project, seen map[string]bool) bool {
	if index == nil {
		return false
	}
	files, ok := index.Files(root)
	if !ok {
		return false
	}
	for _, rel := range files {
		if rel == "" {
			continue
		}
		if !isAndroidProjectRelPath(rel) {
			continue
		}
		path := filepath.Join(root, rel)
		detectSingleFile(path, proj, seen)
		if resDir := srcMainResDir(path); resDir != "" && !seen[resDir] {
			seen[resDir] = true
			proj.ResDirs = append(proj.ResDirs, resDir)
		}
	}
	return true
}

func isAndroidProjectRelPath(path string) bool {
	base := filepath.Base(path)
	return base == "AndroidManifest.xml" ||
		base == "build.gradle" ||
		base == "build.gradle.kts" ||
		base == "settings.gradle" ||
		base == "settings.gradle.kts" ||
		base == "init.gradle" ||
		base == "init.gradle.kts" ||
		isBazelProjectFile(base) ||
		srcMainResDir(path) != ""
}

func isBazelProjectFile(base string) bool {
	return bazel.IsBuildFile(base) || bazel.IsWorkspaceFile(base) || bazel.IsLockFile(base)
}

func srcMainResDir(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == "src" && parts[i+1] == "main" && parts[i+2] == "res" {
			return filepath.FromSlash(strings.Join(parts[:i+3], "/"))
		}
	}
	return ""
}

func detectSingleFile(path string, proj *Project, seen map[string]bool) {
	base := filepath.Base(path)
	switch base {
	case "AndroidManifest.xml":
		if !seen[path] {
			seen[path] = true
			proj.ManifestPaths = append(proj.ManifestPaths, path)
		}
	case "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "init.gradle", "init.gradle.kts":
		if !seen[path] {
			seen[path] = true
			proj.GradlePaths = append(proj.GradlePaths, path)
		}
	default:
		if isBazelProjectFile(base) && !seen[path] {
			seen[path] = true
			proj.BazelPaths = append(proj.BazelPaths, path)
		}
	}
}

func detectWalkEntry(path string, d os.DirEntry, err error, proj *Project, seen map[string]bool) error {
	if err != nil {
		return nil //nolint:nilerr // Walk callback skip-and-continue: per-entry error means skip this entry
	}
	if d.IsDir() {
		return detectWalkDir(path, d, proj, seen)
	}
	detectWalkFile(path, d, proj, seen)
	return nil
}

func detectWalkDir(path string, d os.DirEntry, proj *Project, seen map[string]bool) error {
	name := d.Name()
	if DetectionSkipsDir(name) {
		return filepath.SkipDir
	}
	if name == "res" && strings.HasSuffix(filepath.Dir(path), filepath.Join("src", "main")) {
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if !seen[abs] {
			seen[abs] = true
			proj.ResDirs = append(proj.ResDirs, abs)
		}
	}
	return nil
}

func detectWalkFile(path string, d os.DirEntry, proj *Project, seen map[string]bool) {
	base := d.Name()
	switch base {
	case "AndroidManifest.xml":
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if !seen[abs] {
			seen[abs] = true
			proj.ManifestPaths = append(proj.ManifestPaths, abs)
		}
	case "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "init.gradle", "init.gradle.kts":
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if !seen[abs] {
			seen[abs] = true
			proj.GradlePaths = append(proj.GradlePaths, abs)
		}
	default:
		if isBazelProjectFile(base) {
			abs, err := filepath.Abs(path)
			if err != nil {
				abs = path
			}
			if !seen[abs] {
				seen[abs] = true
				proj.BazelPaths = append(proj.BazelPaths, abs)
			}
		}
	}
}
