package firchecks

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// ModuleFragment describes one HMPP fragment and its refinement edges.
type ModuleFragment struct {
	Name        string   `json:"name"`
	SourceRoots []string `json:"sourceRoots"`
	Refines     []string `json:"refines"`
}

// ModuleSpec is one JVM/Android compilation. Classpath order is significant.
// Platform, Kind and JVMTarget are omitted when unset so krit-fir applies its
// defaults (jvm, main, and the session's JVM target).
type ModuleSpec struct {
	ID          string   `json:"id"`
	Platform    string   `json:"platform,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	SourceRoots []string `json:"sourceRoots"`
	// SourceFiles, when set, narrows SourceRoots to these files: the module's own sources, for a
	// directory several modules share (a Bazel package, #1775).
	SourceFiles          []string `json:"sourceFiles,omitempty"`
	GeneratedSourceRoots []string `json:"generatedSourceRoots"`
	Classpath            []string `json:"classpath"`
	DependsOn            []string `json:"dependsOn"`
	Friends              []string `json:"friends"`
	// FriendPaths are the model's jar friends (gradlemodel.SourceSet.FriendPaths, a Bazel target's
	// associates). Friends holds module IDs here, so they travel apart: modshard.Plan, which turns
	// module friends into built jars, adds them to Friends.
	FriendPaths  []string         `json:"-"`
	CompilerArgs []string         `json:"compilerArgs"`
	JVMTarget    string           `json:"jvmTarget,omitempty"`
	Fragments    []ModuleFragment `json:"fragments,omitempty"`
	// CompilerPluginClasspath and CompilerPluginOptions are this module's own
	// Kotlin compiler plugins (gradlemodel.CompilerPlugins).
	CompilerPluginClasspath []string `json:"compilerPluginClasspath,omitempty"`
	CompilerPluginOptions   []string `json:"compilerPluginOptions,omitempty"`
	// CompilerPluginClasspathPlain are the plain twins of the module's
	// embeddable plugin jars (gradlemodel.CompilerPlugins.PlainTwins).
	CompilerPluginClasspathPlain []string `json:"compilerPluginClasspathPlain,omitempty"`
	// ContextSourceRoots are compiled with the module but belong to other modules: dependencies that
	// have no built output. Their files are not checked as this module's.
	ContextSourceRoots []string `json:"contextSourceRoots,omitempty"`
}

// AnalyzeModulesRequest is the protocol-only module check request. Consumers
// opt into it explicitly; the legacy check producer remains unchanged.
type AnalyzeModulesRequest struct {
	ID          int64             `json:"id"`
	Command     string            `json:"command"`
	Modules     []ModuleSpec      `json:"modules"`
	CheckFiles  []string          `json:"checkFiles"`
	Rules       []string          `json:"rules,omitempty"`
	RuleConfigs map[string]any    `json:"ruleConfigs,omitempty"`
	TestFiles   []string          `json:"testFiles,omitempty"`
	ScanPaths   map[string]string `json:"scanPaths,omitempty"`
	// SDKLevels is firDaemonRequest.SDKLevels for the module request.
	SDKLevels map[string]android.SDKLevels `json:"sdkLevels,omitempty"`
}

// ModuleStatus records the compilation mode, and first diagnostic if gated.
type ModuleStatus struct {
	ID         string `json:"id"`
	Mode       string `json:"mode"`
	FirstError string `json:"firstError,omitempty"`
}

// AnalyzeModulesResponse extends the existing file-keyed verdict envelope.
// DecidingModules maps each checked file to the module that decided its verdict.
type AnalyzeModulesResponse struct {
	CheckResponse
	Modules         []ModuleStatus    `json:"modules"`
	DecidingModules map[string]string `json:"decidingModules"`
}

// ModuleID is the stable module identifier of one Gradle source set.
func ModuleID(project, sourceSet string) string { return project + ":" + sourceSet }

// ModuleSpecsFromModel builds one ModuleSpec per Gradle source set. Each spec
// carries only its own source set's compiler arguments: the settings of one
// module are never applied to another, and a source set the model said nothing
// about gets no compiler arguments (the embedded compiler's defaults), exactly
// like the whole-repo path; the same holds for its compiler plugins.
// Krit-owned arguments cannot reach CompilerArgs:
// they are rendered from KotlinSettings, which only holds allowlisted
// settings. Test and androidTest source sets see their project's main source
// set as a friend, and project dependencies map to the dependency's main
// source set when the model exported one.
func ModuleSpecsFromModel(m *gradlemodel.Model) []ModuleSpec {
	if m == nil {
		return nil
	}
	mainOf := map[string]string{}
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			if s.Kind == "main" {
				mainOf[p.Path] = ModuleID(p.Path, s.Name)
				break
			}
		}
	}
	var specs []ModuleSpec
	generatedOf := map[string][]string{}
	embeddableCompiler := ""
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			generatedOf[ModuleID(p.Path, s.Name)] = s.GeneratedClasspath
			if embeddableCompiler == "" {
				embeddableCompiler = embeddableCompilerJar(gradlemodel.ResolveKotlinSettings(s.Kotlin).Plugins.Classpath)
			}
		}
	}
	for _, p := range m.Projects {
		for _, s := range p.SourceSets {
			kotlin := gradlemodel.ResolveKotlinSettings(s.Kotlin)
			spec := ModuleSpec{
				ID:                   ModuleID(p.Path, s.Name),
				Platform:             s.Platform,
				Kind:                 s.Kind,
				SourceRoots:          nonNil(s.SourceDirs),
				SourceFiles:          slices.Clone(s.SourceFiles),
				GeneratedSourceRoots: nonNil(s.GeneratedSourceDirs),
				Classpath:            moduleClasspath(s),
				DependsOn:            []string{},
				Friends:              []string{},
				FriendPaths:          slices.Clone(s.FriendPaths),
				CompilerArgs:         nonNil(kotlin.CompilerArgs()),
				JVMTarget:            s.JvmTarget,
				// Like the compiler arguments, a module's plugins are its own.
				CompilerPluginClasspath:      withEmbeddableCompiler(kotlin.Plugins.Classpath, embeddableCompiler),
				CompilerPluginOptions:        kotlin.Plugins.Options,
				CompilerPluginClasspathPlain: kotlin.Plugins.PlainTwins,
			}
			for _, dep := range s.ProjectDeps {
				if id, ok := mainOf[dep]; ok && id != spec.ID {
					spec.DependsOn = append(spec.DependsOn, id)
				}
			}
			if s.Kind != "main" {
				if id, ok := mainOf[p.Path]; ok {
					spec.DependsOn = append(spec.DependsOn, id)
					spec.Friends = append(spec.Friends, id)
				}
			}
			specs = append(specs, spec)
		}
	}
	addDependencyGeneratedClasspath(specs, generatedOf)
	return specs
}

// embeddableCompilerJar returns the kotlin-compiler-embeddable jar among plugin jars, or "".
func embeddableCompilerJar(pluginJars []string) string {
	for _, jar := range pluginJars {
		if strings.HasPrefix(filepath.Base(jar), "kotlin-compiler-embeddable-") {
			return jar
		}
	}
	return ""
}

// withEmbeddableCompiler adds the embeddable compiler jar to a plugin set that has an embeddable
// plugin but not the jar. Such a plugin refers to relocated compiler classes and cannot load
// without it, and the module would then compile without its plugins.
func withEmbeddableCompiler(pluginJars []string, compilerJar string) []string {
	if compilerJar == "" || embeddableCompilerJar(pluginJars) != "" {
		return pluginJars
	}
	for _, jar := range pluginJars {
		if strings.Contains(filepath.Base(jar), "-embeddable-") {
			return append(append([]string{}, pluginJars...), compilerJar)
		}
	}
	return pluginJars
}

// addDependencyGeneratedClasspath gives each module the generated classes (R, BuildConfig) of every
// module it depends on, directly or transitively. A whole-repo compile sees all of them at once; a
// module compile only sees its own classpath plus its dependencies' compiled output, which does not
// include classes generated from resources.
func addDependencyGeneratedClasspath(specs []ModuleSpec, generatedOf map[string][]string) {
	byID := make(map[string]*ModuleSpec, len(specs))
	for i := range specs {
		byID[specs[i].ID] = &specs[i]
	}
	closure := map[string][]string{}
	var collect func(id string, visiting map[string]bool) []string
	collect = func(id string, visiting map[string]bool) []string {
		if done, ok := closure[id]; ok {
			return done
		}
		if visiting[id] {
			return nil
		}
		visiting[id] = true
		var out []string
		seen := map[string]bool{}
		add := func(list []string) {
			for _, entry := range list {
				if entry != "" && !seen[entry] {
					seen[entry] = true
					out = append(out, entry)
				}
			}
		}
		if spec := byID[id]; spec != nil {
			for _, dep := range spec.DependsOn {
				add(generatedOf[dep])
				add(collect(dep, visiting))
			}
		}
		delete(visiting, id)
		closure[id] = out
		return out
	}
	for i := range specs {
		have := map[string]bool{}
		for _, entry := range specs[i].Classpath {
			have[entry] = true
		}
		for _, entry := range collect(specs[i].ID, map[string]bool{}) {
			if !have[entry] {
				have[entry] = true
				specs[i].Classpath = append(specs[i].Classpath, entry)
			}
		}
	}
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// moduleClasspath is the source set's boot, ordinary and generated classpath,
// deduplicated, in the order the whole-repo classpath uses.
func moduleClasspath(s gradlemodel.SourceSet) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, list := range [][]string{s.BootClasspath, s.ClasspathEntries, s.GeneratedClasspath} {
		for _, entry := range list {
			if entry != "" && !seen[entry] {
				seen[entry] = true
				out = append(out, entry)
			}
		}
	}
	return out
}
