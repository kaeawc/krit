package scan

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/srcjar"

	"github.com/kaeawc/krit/internal/config"
)

// resolveOracleClasspath assembles the user-configured classpath
// the FIR daemon's `analyze` RPC receives. Order of precedence:
//
//  1. `oracle.classpath` from krit.yml (after any model entries)
//  2. The `CLASSPATH` env var, split on the platform path separator
//
// Empty result is fine: the daemon falls back to source-tree
// dependency discovery, so projects without an explicit classpath
// still analyze.
//
// Path validity is not checked here. The Kotlin side opens what we
// hand it; missing entries surface as resolution errors inside the
// daemon's analyze response, which is the right layer for that
// signal.
func resolveOracleClasspath(cfg *config.Config) []string {
	var out []string
	if cfg != nil {
		out = append(out, cfg.Oracle().Classpath...)
	}
	out = append(out, splitEnvClasspath()...)
	return dedupePreservingOrder(out)
}

func splitEnvClasspath() []string {
	v := os.Getenv("CLASSPATH")
	if v == "" {
		return nil
	}
	return filepath.SplitList(v)
}

// dedupePreservingOrder drops empty strings and duplicate entries
// while keeping the first occurrence's position. Stable order makes
// the wire payload deterministic for snapshot tests.
func dedupePreservingOrder(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := in[:0]
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// loadGradleClasspath loads an explicit or discovered model's classpath for a
// scan of paths: that of the source sets paths overlap and their dependency
// context, the whole model's when paths overlap none (compileScope). An
// explicit directory failure is fatal; discovery remains best effort.
func loadGradleClasspath(paths []string, explicit string, disabled, verbose bool, out io.Writer) ([]string, error) {
	return loadGradleClasspathScoped(paths, explicit, disabled, verbose, out, compileScope(paths))
}

// compileScope is the part of a model a compile of paths uses: the source sets
// paths overlap, with their dependency context, or the whole model when paths
// overlap none. A scan of a module, a source root or a file then compiles
// against what that module compiles against, in the CLI and the LSP alike
// (#2313); a scan of the repository root keeps the whole model.
func compileScope(paths []string) modelScope {
	return func(model *gradlemodel.Model) *gradlemodel.Model { return model.CompileContext(paths) }
}

// ownSetsScope is the source sets paths overlap, whose Kotlin settings and JVM
// target a compile of paths uses, or the whole model when paths overlap none.
func ownSetsScope(paths []string) modelScope {
	return func(model *gradlemodel.Model) *gradlemodel.Model {
		if own := model.SourceSetsAt(paths); own != nil {
			return own
		}
		return model
	}
}

// modelScope narrows a loaded model to the part one compile uses; nil keeps
// the whole model.
type modelScope func(*gradlemodel.Model) *gradlemodel.Model

func (scope modelScope) apply(model *gradlemodel.Model) *gradlemodel.Model {
	if scope == nil {
		return model
	}
	return scope(model)
}

// loadGradleClasspathScoped is loadGradleClasspath that takes the classpath
// from the part of each model scope keeps.
func loadGradleClasspathScoped(paths []string, explicit string, disabled, verbose bool, out io.Writer, scope modelScope) ([]string, error) {
	var dirs []string
	if explicit != "" {
		dirs = append(dirs, explicit)
	} else if !disabled {
		if len(paths) == 0 {
			paths = []string{"."}
		}
		seen := map[string]bool{}
		for _, path := range paths {
			if dir := gradlemodel.Discover(path); dir != "" && !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	}
	var bootEntries, compileEntries, generatedEntries []string
	for _, dir := range dirs {
		model, warnings, err := gradlemodel.Load(dir)
		if err != nil {
			if explicit != "" {
				return nil, err
			}
			fmt.Fprintf(out, "warning: gradle model: %v\n", err)
			continue
		}
		scoped := scope.apply(model)
		cp, missing := scoped.Classpath()
		bootEntries = append(bootEntries, scoped.BootClasspath()...)
		compileEntries = append(compileEntries, scoped.CompileClasspath()...)
		generatedEntries = append(generatedEntries, scoped.GeneratedClasspath()...)
		if verbose {
			fmt.Fprintf(out, "gradle model: %s (%d projects, %d classpath entries, %d missing dropped)\n", dir, len(model.Projects), len(cp), missing)
		}
		for _, warning := range warnings {
			fmt.Fprintf(out, "warning: gradle model: %s\n", warning)
		}
	}
	entries := append(append(bootEntries, compileEntries...), generatedEntries...)
	return dedupePreservingOrder(entries), nil
}

// effectiveOracleClasspath puts exported Gradle entries before config and env.
func effectiveOracleClasspath(modelEntries []string, cfg *config.Config) []string {
	return dedupePreservingOrder(append(append([]string(nil), modelEntries...), resolveOracleClasspath(cfg)...))
}

// loadGradleCompileContext supplies optional source roots and JVM target.
// The classpath loader reports malformed model warnings separately.
func loadGradleCompileContext(paths []string, explicit string, disabled bool, verboseOut ...io.Writer) (dirs, generated []string, target string) {
	return loadGradleCompileContextBuilt(paths, explicit, disabled, nil, verboseOut...)
}

// loadGradleCompileContextBuilt is loadGradleCompileContext where the projects in built
// supply compiled outputs (--gradle-project-outputs), so their sources are not context.
func loadGradleCompileContextBuilt(paths []string, explicit string, disabled bool, built map[string]bool, verboseOut ...io.Writer) (dirs, generated []string, target string) {
	return loadGradleCompileContextStubbed(paths, explicit, disabled, built, false, nil, nil, verboseOut...)
}

// loadGradleCompileContextStubbed is loadGradleCompileContextBuilt that, when rStubs is set,
// synthesizes R classes for projects whose R jar is missing (gradlemodel.AddRStubs). Only a FIR
// scan sets it: synthesis stats res/ trees and writes under krit's home. The JVM target is the
// highest of the source sets targetScope keeps (the open file's, in the LSP; #2313), or of the
// whole model when it keeps none with a target.
func loadGradleCompileContextStubbed(paths []string, explicit string, disabled bool, built map[string]bool, rStubs bool, warnOut io.Writer, targetScope modelScope, verboseOut ...io.Writer) (dirs, generated []string, target string) {
	if disabled && explicit == "" {
		return nil, nil, ""
	}
	seenModels := map[string]bool{}
	loaded := false
	if len(paths) == 0 {
		paths = []string{"."}
	}
	modelPaths := paths
	if explicit != "" {
		modelPaths = []string{explicit}
	}
	for _, path := range modelPaths {
		modelDir := explicit
		if modelDir == "" {
			modelDir = gradlemodel.Discover(path)
		}
		if modelDir == "" || seenModels[modelDir] {
			continue
		}
		seenModels[modelDir] = true
		model, _, err := gradlemodel.Load(modelDir)
		if err != nil {
			continue
		}
		if rStubs {
			addRStubs(model, modelDir, paths, warnOut, verboseOut...)
		}
		// A model directory with no project file says nothing about generated roots.
		loaded = loaded || len(model.Projects) > 0
		roots, fallback := model.CompileSourceContextBuilt(paths, built)
		if fallback && len(verboseOut) > 0 && verboseOut[0] != nil {
			fmt.Fprintf(verboseOut[0], "gradle model: no source sets match scan paths; using all model source roots (%s)\n", modelDir)
		}
		dirs = append(dirs, roots...)
		for _, project := range model.Projects {
			for _, set := range project.SourceSets {
				generated = append(generated, set.GeneratedSourceDirs...)
			}
		}
		candidate := targetScope.apply(model).MaxJvmTarget()
		if candidate == "" {
			candidate = model.MaxJvmTarget()
		}
		if candidate != "" {
			target = maxJvmTarget(target, candidate)
		}
	}
	return dedupePreservingOrder(dirs), knownRoots(dedupePreservingOrder(generated), loaded), target
}

// addRStubs synthesizes the model's R stubs and prints AddRStubs' verbose notes. Its warnings go
// to warnOut when set: a CLI scan's FIR preflight already printed them, the LSP has no preflight.
func addRStubs(model *gradlemodel.Model, modelDir string, paths []string, warnOut io.Writer, verboseOut ...io.Writer) {
	notes := model.AddRStubs(modelDir, paths)
	if warnOut != nil {
		for _, warning := range notes.Warnings {
			fmt.Fprintf(warnOut, "warning: gradle model: %s\n", warning)
		}
	}
	if len(verboseOut) == 0 || verboseOut[0] == nil {
		return
	}
	for _, note := range notes.Verbose {
		fmt.Fprintf(verboseOut[0], "gradle model: %s\n", note)
	}
}

// knownRoots is roots, or an empty non-nil list when they are known and there
// are none. krit-fir tells "the model lists no generated roots" (nothing is a
// generated common root) from "unknown" (each root is judged by its path) by
// nil, so a known empty list must not collapse to nil (#1998).
func knownRoots(roots []string, known bool) []string {
	if roots == nil && known {
		return []string{}
	}
	return roots
}

// loadGradleKotlinSettings resolves the effective Kotlin compiler settings
// from the discovered (or explicit) Gradle models, merging every source set of
// every model for the whole-repo compilations the oracle and FIR passes run.
// Disagreeing versions and progressive mode stay at the embedded compiler's
// default; semantic flags are intersected and opt-ins are unioned (see
// gradlemodel.MergeKotlinSettings). No model yields the zero settings, i.e.
// the embedded compiler's own defaults, and verbose output says so. A non-nil
// scope merges only the source sets it keeps of each model.
func loadGradleKotlinSettings(paths []string, explicit string, disabled, verbose bool, out io.Writer, scope modelScope) gradlemodel.KotlinSettings {
	if disabled && explicit == "" {
		if verbose {
			fmt.Fprintf(out, "gradle model: kotlin compiler settings: embedded compiler defaults (Gradle model discovery is disabled)\n")
		}
		return gradlemodel.KotlinSettings{}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var dirs []string
	if explicit != "" {
		dirs = []string{explicit}
	} else {
		seen := map[string]bool{}
		for _, path := range paths {
			if dir := gradlemodel.Discover(path); dir != "" && !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	}
	var entries []gradlemodel.SourceSetKotlinSettings
	loaded := 0
	for _, dir := range dirs {
		model, _, err := gradlemodel.Load(dir)
		if err != nil {
			continue
		}
		loaded++
		entries = append(entries, scope.apply(model).KotlinSettingsBySourceSet()...)
	}
	settings := gradlemodel.MergeSourceSetSettings(entries)
	switch {
	case loaded == 0:
		settings.Notes = append(settings.Notes, "no Gradle model found; the embedded compiler's defaults apply")
	case len(entries) == 0:
		settings.Notes = append(settings.Notes, "the Gradle model has no Kotlin source sets; the embedded compiler's defaults apply")
	}
	if verbose {
		fmt.Fprintf(out, "gradle model: kotlin compiler settings: %s\n", settings.Describe())
		for _, note := range settings.Notes {
			fmt.Fprintf(out, "gradle model: kotlin compiler settings: %s\n", note)
		}
		for _, rejected := range settings.Rejected {
			fmt.Fprintf(out, "gradle model: kotlin compiler settings: not applied: %s\n", rejected)
		}
	}
	return settings
}

// withConfiguredCompilerPlugins adds the compiler plugins krit.yml declares
// (`oracle.compilerPlugins`, `oracle.compilerPluginOptions`) to the model's
// settings, for builds without a Gradle model or plugins it does not export.
func withConfiguredCompilerPlugins(settings gradlemodel.KotlinSettings, cfg *config.Config, verbose bool, out io.Writer) gradlemodel.KotlinSettings {
	if cfg == nil {
		return settings
	}
	oc := cfg.Oracle()
	if len(oc.CompilerPlugins) == 0 && len(oc.CompilerPluginOptions) == 0 {
		return settings
	}
	before := len(settings.Notes)
	rejectedBefore := len(settings.Rejected)
	settings = settings.WithCompilerPlugins(oc.CompilerPlugins, oc.CompilerPluginOptions, "krit.yml oracle.compilerPlugins")
	if verbose {
		fmt.Fprintf(out, "krit.yml: kotlin compiler plugins: %s\n", settings.Plugins.Describe())
		for _, note := range settings.Notes[before:] {
			fmt.Fprintf(out, "krit.yml: kotlin compiler settings: %s\n", note)
		}
		for _, rejected := range settings.Rejected[rejectedBefore:] {
			fmt.Fprintf(out, "krit.yml: kotlin compiler settings: not applied: %s\n", rejected)
		}
	}
	return settings
}

func maxJvmTarget(a, b string) string {
	parse := func(s string) int {
		if len(s) > 2 && s[:2] == "1." {
			s = s[2:]
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	if parse(b) > parse(a) {
		return b
	}
	return a
}

// withGeneratedSrcjars unpacks the --generated-srcjar archives and adds each
// root to the compile context and to the generated roots, so the FIR checker
// and the type oracle compile them while nothing under them is reported. An
// unreadable srcjar is a warning; the scan goes on without it.
func withGeneratedSrcjars(sourceDirs, generated, jars []string, verbose bool, out io.Writer) ([]string, []string) {
	if len(jars) == 0 {
		return sourceDirs, generated
	}
	dirs, warnings := srcjar.ExtractAll(jars)
	for _, warning := range warnings {
		fmt.Fprintf(out, "warning: generated srcjar: %s\n", warning)
	}
	if verbose {
		fmt.Fprintf(out, "generated srcjars: %d of %d unpacked as generated source roots\n", len(dirs), len(jars))
	}
	return dedupePreservingOrder(append(sourceDirs, dirs...)), knownRoots(dedupePreservingOrder(append(generated, dirs...)), generated != nil)
}
