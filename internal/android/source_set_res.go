package android

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/kaeawc/krit/internal/scanner"
)

// SiblingSourceSetResDirs lists the res directories of the other source sets of the module that owns resDir, such as
// src/debug/res next to src/main/res. Test source sets are left out because their resources are not merged into the
// app. It returns nil when resDir is not a <module>/src/<set>/res directory.
func SiblingSourceSetResDirs(resDir string) []string {
	setDir := filepath.Dir(resDir)
	srcDir := filepath.Dir(setDir)
	if filepath.Base(resDir) != "res" || filepath.Base(srcDir) != "src" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(srcDir, "*", "res"))
	var out []string
	for _, dir := range matches {
		if dir == resDir || scanner.IsTestSourceSetName(filepath.Base(filepath.Dir(dir))) {
			continue
		}
		out = append(out, dir)
	}
	sort.Strings(out)
	return out
}

// SourceSetAssetDirs lists the assets directories UnsafeNativeCodeLocation reads for resDir: for a
// <module>/src/<set>/res directory, the assets directory of every source set of the module (src/main/assets,
// src/debug/assets, src/<flavor>/assets, ...), test source sets excepted; for any other layout, the assets directory
// beside resDir. Directories that do not exist are left out.
func SourceSetAssetDirs(resDir string) []string {
	setDir := filepath.Dir(resDir)
	srcDir := filepath.Dir(setDir)
	if filepath.Base(resDir) != "res" || filepath.Base(srcDir) != "src" {
		own := filepath.Join(setDir, "assets")
		if info, err := os.Stat(own); err == nil && info.IsDir() {
			return []string{own}
		}
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(srcDir, "*", "assets"))
	var out []string
	for _, dir := range matches {
		if scanner.IsTestSourceSetName(filepath.Base(filepath.Dir(dir))) {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// ManifestModuleResDirs lists the res directories merged into the module of an AndroidManifest.xml: the res of every
// non-test source set for <module>/src/<set>/AndroidManifest.xml, or <dir>/res for a manifest outside src/ (a flat
// layout). The directories need not exist, so a caller that fingerprints them notices one being created.
func ManifestModuleResDirs(manifestPath string) []string {
	dir := filepath.Dir(manifestPath)
	src := filepath.Dir(dir)
	if filepath.Base(src) != "src" {
		return []string{filepath.Join(dir, "res")}
	}
	sets, err := os.ReadDir(src)
	if err != nil {
		return []string{filepath.Join(dir, "res")}
	}
	var out []string
	for _, set := range sets {
		if set.IsDir() && !scanner.IsTestSourceSetName(set.Name()) {
			out = append(out, filepath.Join(src, set.Name(), "res"))
		}
	}
	sort.Strings(out)
	return out
}

// ModuleResDirs lists the res directories AGP merges with resDir into one module's resources (#2186): src/main/res,
// the res beside a flat-layout manifest, the directories the module build script declares with res.srcDirs, and the
// res of every other non-test source set (src/debug/res, src/<flavor>/res), in that order, so the source sets that
// override main come after it. Only existing directories are listed, and resDir always. A declared directory that
// another module's folder holds (res.srcDirs("../lib/src/main/res")) is that module's, so each directory has one
// module whichever module declares it. A directory that belongs to no Gradle module (a Bazel resource directory) is
// its own group.
func ModuleResDirs(resDir string) []string {
	moduleDir, ok := ResDirModule(resDir)
	if !ok {
		return []string{resDir}
	}
	var out []string
	seen := map[string]bool{}
	add := func(dir string) {
		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	main := filepath.Join(moduleDir, "src", "main", "res")
	if info, err := os.Stat(main); main == resDir || (err == nil && info.IsDir()) {
		add(main)
	}
	if flat := FlatLayoutResDir(filepath.Join(moduleDir, "AndroidManifest.xml")); flat != "" {
		if _, err := os.Stat(filepath.Join(moduleDir, "AndroidManifest.xml")); err == nil {
			add(flat)
		}
	}
	for _, dir := range moduleDeclaredResDirs(moduleDir) {
		if owner, ok := ResDirModule(dir); !ok || owner == moduleDir {
			add(dir)
		}
	}
	for _, dir := range SiblingSourceSetResDirs(main) {
		add(dir)
	}
	add(resDir)
	return out
}

// ResDirModule returns the module directory resDir belongs to: <module> for <module>/src/<set>/res, or the directory
// of the nearest build script that declares resDir with res.srcDirs, at any depth below it
// (src/main/res-screens/home), or keeps it beside a flat-layout manifest.
func ResDirModule(resDir string) (string, bool) {
	setDir := filepath.Dir(resDir)
	if filepath.Base(resDir) == "res" && filepath.Base(filepath.Dir(setDir)) == "src" {
		return filepath.Dir(filepath.Dir(setDir)), true
	}
	script := ModuleBuildScript(resDir)
	if script == "" {
		return "", false
	}
	moduleDir := filepath.Dir(script)
	if resDir == filepath.Join(moduleDir, "res") {
		return moduleDir, true
	}
	for _, dir := range moduleDeclaredResDirs(moduleDir) {
		if dir == resDir {
			return moduleDir, true
		}
	}
	return "", false
}

// moduleDeclaredResDirs lists the res.srcDirs directories of the build script in moduleDir.
func moduleDeclaredResDirs(moduleDir string) []string {
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		script := filepath.Join(moduleDir, name)
		content, err := os.ReadFile(script)
		if err != nil {
			continue
		}
		return ResSrcDirsFromBuildScript(script, string(content))
	}
	return nil
}

// ResDirGroup is one module's res directories, which the resource rules check together over their merged resources.
type ResDirGroup struct {
	// Dir is the listed directory that represents the group: its findings and cache entries are keyed on it.
	Dir string
	// Dirs are the group's directories in merge order (ModuleResDirs), listed in Project.ResDirs or not.
	Dirs []string
}

// ResDirGroups groups resDirs by module (ModuleResDirs), so a debug-only translation or a debug override of a main
// layout is checked as part of the module's merged resources rather than as a res directory of its own. A group is
// represented by the first of its directories in resDirs order, and every listed directory is in exactly one group:
// its own module's, whatever the order of resDirs.
func ResDirGroups(resDirs []string) []ResDirGroup {
	assigned := map[string]bool{}
	var groups []ResDirGroup
	for _, dir := range resDirs {
		if assigned[dir] {
			continue
		}
		group := ResDirGroup{Dir: dir}
		for _, member := range ModuleResDirs(dir) {
			if !assigned[member] {
				assigned[member] = true
				group.Dirs = append(group.Dirs, member)
			}
		}
		assigned[dir] = true
		groups = append(groups, group)
	}
	return groups
}
