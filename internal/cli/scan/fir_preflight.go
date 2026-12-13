package scan

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
)

// PreflightFIR checks the requirements shared by direct and delegated CLI
// scans. Callers choose whether an error is fatal or a session notice.
func PreflightFIR(ctx context.Context, paths []string, cfg *config.Config, explicitModel string, noModel bool, warnings io.Writer) ([]string, error) {
	java, err := oracle.JavaPath()
	if err != nil {
		return nil, fmt.Errorf("FIR requires Java 21 or newer: %w; install a JDK or set JAVA_HOME, or pass --no-fir to scan with Go only", err)
	}
	if major := oracle.PreflightJavaMajorVersion(java); major < 21 {
		return nil, fmt.Errorf("FIR requires Java 21 or newer (found version %d at %s); install a JDK or set JAVA_HOME, or pass --no-fir to scan with Go only", major, java)
	}
	if _, err := oracle.EnsureBackendJar(ctx, oracle.BackendFIR, paths, false); err != nil {
		return nil, fmt.Errorf("FIR requires krit-fir.jar: %w; set KRIT_FIR_JAR to a local jar or pass --no-fir to scan with Go only", err)
	}
	modelDirs := firModelDirs(paths, explicitModel, noModel)
	if len(modelDirs) == 0 && (cfg == nil || !cfg.HasTopLevelOption("oracle", "classpath")) && len(dedupePreservingOrder(splitEnvClasspath())) == 0 {
		return nil, fmt.Errorf("FIR requires a declared classpath source: run Gradle's kritExportModel task, set oracle.classpath in krit.yml (including [] for stdlib-only projects), or set CLASSPATH; see docs/configuration.md for Maven and Bazel recipes; or pass --no-fir")
	}
	model, err := loadGradleClasspath(paths, explicitModel, noModel, false, warnings)
	if err != nil {
		return nil, fmt.Errorf("FIR Gradle model cannot be read: %w; run kritExportModel again or set oracle.classpath in krit.yml, or pass --no-fir", err)
	}
	for _, dir := range modelDirs {
		warnStaleGradleModel(dir, paths, warnings)
	}
	return model, nil
}

// FIRModelDirs is the Gradle model directories a FIR preflight of paths reads, and warns about, each
// once. A scan whose preflight passed passes them on, so a module-shard run that loads one of them does
// not warn about it again (#2131).
func FIRModelDirs(paths []string, explicitModel string, noModel bool) []string {
	return firModelDirs(paths, explicitModel, noModel)
}

// firModelDirs is the Gradle model directories of a FIR scan of paths, each once: the files of one
// module share theirs.
func firModelDirs(paths []string, explicitModel string, noModel bool) []string {
	modelDirs := make([]string, 0)
	if explicitModel != "" {
		return append(modelDirs, explicitModel)
	}
	if noModel {
		return modelDirs
	}
	for _, path := range paths {
		if dir := gradlemodel.Discover(path); dir != "" && !slices.Contains(modelDirs, dir) {
			modelDirs = append(modelDirs, dir)
		}
	}
	return modelDirs
}

func warnStaleGradleModel(dir string, paths []string, out io.Writer) {
	model, _, err := gradlemodel.Load(dir)
	if err != nil {
		return
	}
	notes := model.AddRStubs(dir, paths)
	for _, warning := range notes.Warnings {
		fmt.Fprintf(out, "warning: gradle model: %s\n", warning)
	}
	// Only the entries of the source sets this scan compiles: a per-project scan (kritCheck) loads
	// every project's model, and another project's not-yet-built R jar is not this scan's (#1993).
	present, missing := model.CompileContext(paths).ClasspathWithMissing()
	// A missing R jar a synthesized R class stands in for leaves no type unresolved (#2131).
	missing = withoutStubbedRJars(missing, model.RStubs)
	if msg := missingClasspathWarning(dir, missing, len(present)+len(missing)); msg != "" {
		fmt.Fprintln(out, msg)
	}
	if line := rStubLine(model.RStubs); line != "" {
		fmt.Fprintln(out, line)
	}
	// A stamped model (`krit gradle-model key --write`) is checked by content: a
	// model restored from a CI cache has fresh modification times either way. Only
	// the inputs the stamp lists are re-hashed, so the check walks no tree.
	stamped, changed, err := gradlemodel.CheckInputsStamp(dir, gradlemodel.ModelRoot(dir, paths))
	if err != nil {
		fmt.Fprintf(out, "warning: gradle model %s: cannot check its inputs stamp: %v\n", dir, err)
		return
	}
	if stamped {
		if changed != "" {
			fmt.Fprintf(out, "warning: gradle model %s is stale: %s changed since it was exported; rerun kritExportModel, then krit gradle-model key --write\n", dir, changed)
		}
		return
	}
	newest := newestModelTime(dir)
	root := filepath.Dir(filepath.Dir(dir))
	if len(paths) > 0 && explicitRoot(paths[0]) != "" && newest.IsZero() {
		root = explicitRoot(paths[0])
	}
	dirs := []string{root}
	for _, project := range model.Projects {
		dirs = append(dirs, project.Dir)
	}
	seen := map[string]bool{}
	for _, projectDir := range dirs {
		projectDir = filepath.Clean(projectDir)
		if seen[projectDir] {
			continue
		}
		seen[projectDir] = true
		for _, name := range []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"} {
			path := filepath.Join(projectDir, name)
			if info, err := os.Stat(path); err == nil && info.ModTime().After(newest) {
				fmt.Fprintf(out, "warning: gradle model %s is stale: %s is newer; rerun kritExportModel\n", dir, path)
				return
			}
		}
	}
}

// withoutStubbedRJars is missing without the R jars an R stub replaces.
func withoutStubbedRJars(missing []string, stubs []gradlemodel.RStub) []string {
	stubbed := map[string]bool{}
	for _, stub := range stubs {
		for _, jar := range stub.RJars {
			stubbed[jar] = true
		}
	}
	return slices.DeleteFunc(missing, func(entry string) bool { return stubbed[entry] })
}

// rStubLine is the notice a FIR scan prints when it resolves some projects' R
// from synthesized stubs instead of AGP's R jars (#2131); "" when none.
func rStubLine(stubs []gradlemodel.RStub) string {
	// A project's androidTest stubs come with its own, or alone when only they are missing.
	seen := map[string]bool{}
	libraries := 0
	for _, stub := range stubs {
		if stub.Library != "" {
			libraries++
			continue
		}
		seen[stub.Project] = true
	}
	if len(seen) == 0 && libraries == 0 {
		return ""
	}
	var from []string
	missing := "R jar missing"
	if len(seen) > 0 {
		missing += " for " + plural(len(seen), "project", "projects")
		from = append(from, "res/")
	}
	if libraries > 0 {
		from = append(from, "the R.txt of "+plural(libraries, "library", "libraries"))
	}
	return fmt.Sprintf("krit: %s; using R classes synthesized from %s (build the project for exact R)", missing, strings.Join(from, " and "))
}

func newestModelTime(dir string) time.Time {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}
	}
	var newest time.Time
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

func explicitRoot(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return path
	}
	return filepath.Dir(path)
}

// mostlyMissingShare is the share of missing model classpath entries from
// which the stale-model warning predicts mostly gated FIR results.
const mostlyMissingShare = 0.25

// missingClasspathWarning splits missing entries into module build outputs
// (fixed by building) and other files (fixed by re-exporting the model), so
// the warning says which action applies.
// When at least mostlyMissingShare of the entries are missing, FIR will gate
// most files on unresolved references, and the warning says so.
func missingClasspathWarning(dir string, missing []string, total int) string {
	if len(missing) == 0 {
		return ""
	}
	if msg := bazelModelMissingWarning(dir, missing); msg != "" {
		return msg
	}
	built := 0
	for _, p := range missing {
		if strings.Contains(filepath.ToSlash(p), "/build/") {
			built++
		}
	}
	other := len(missing) - built
	var parts []string
	if built > 0 {
		parts = append(parts, fmt.Sprintf("%d module build outputs (build those modules)", built))
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d other files (rerun kritExportModel)", other))
	}
	msg := fmt.Sprintf("warning: gradle model %s lists %d classpath entries missing on disk: %s; types from them resolve as unknown", dir, len(missing), strings.Join(parts, " and "))
	if total > 0 && float64(len(missing)) >= mostlyMissingShare*float64(total) {
		msg += fmt.Sprintf(". That is %d of %d entries (%.0f%%): FIR results will be mostly gated; build the project and rerun kritExportModel", len(missing), total, 100*float64(len(missing))/float64(total))
	}
	return msg
}
