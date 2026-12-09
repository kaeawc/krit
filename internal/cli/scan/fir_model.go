package scan

import (
	"io"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/modshard"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/projectroot"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// FIRModelContext is the compile context a --fir scan derives from its build
// model (Gradle or Bazel) and krit.yml. The CLI fills it from its flags; the
// LSP loads it for one file with LoadFIRModelContext.
type FIRModelContext struct {
	// ModelDir is an explicit model directory (--gradle-model); "" discovers
	// the model from the scan paths.
	ModelDir string
	// NoModel turns model discovery off (--no-gradle-model).
	NoModel bool
	// ProjectOutputs maps a project to its built jars (--gradle-project-outputs).
	ProjectOutputs map[string][]string
	// Classpath is the model's classpath, before krit.yml and CLASSPATH entries.
	Classpath []string
	// SourceDirs are the compile source roots of the source sets the scan
	// paths fall in, and GeneratedSourceDirs the model's generated roots.
	SourceDirs, GeneratedSourceDirs []string
	JvmTarget                       string
	Kotlin                          gradlemodel.KotlinSettings
	// RStubs synthesizes R classes for projects whose R jar is missing
	// (gradlemodel.AddRStubs). Only a FIR session sets it.
	RStubs bool
	// rStubWarnings, when set, receives the stub synthesis's warnings: a
	// context with no FIR preflight before it (the LSP's) prints them itself.
	rStubWarnings io.Writer
	// settingsScope, when set, picks the source sets whose Kotlin settings
	// merge into Kotlin; nil merges every source set.
	settingsScope modelScope
}

// LoadFIRModelContext loads the compile context of one open file, with the
// model discovered from paths: the classpath of the source sets paths fall in
// and of their project dependencies, whose sources compile with them, and the
// Kotlin settings of those source sets alone (#2313). Paths in no source set
// get the whole model's, as `krit --fir <paths>` does. Model warnings, and in
// verbose mode progress, go to out.
func LoadFIRModelContext(paths []string, cfg *config.Config, verbose bool, out io.Writer) (FIRModelContext, error) {
	// The LSP runs no FIR preflight, so the stub warnings go to out here (#2131).
	m := FIRModelContext{RStubs: true, rStubWarnings: out}
	classpath, err := loadGradleClasspathScoped(paths, "", false, verbose, out, func(model *gradlemodel.Model) *gradlemodel.Model {
		return model.CompileContext(paths)
	})
	if err != nil {
		return m, err
	}
	m.Classpath = classpath
	m.settingsScope = func(model *gradlemodel.Model) *gradlemodel.Model {
		if own := model.SourceSetsAt(paths); own != nil {
			return own
		}
		return model
	}
	m.loadCompileContext(paths, nil, cfg, verbose, out)
	return m, nil
}

// loadCompileContext fills the source roots, generated roots, JVM target and
// Kotlin settings for paths, and adds the built project outputs to the
// classpath. srcjars are the --generated-srcjar archives.
func (m *FIRModelContext) loadCompileContext(paths, srcjars []string, cfg *config.Config, verbose bool, out io.Writer) {
	var verboseOut io.Writer
	if verbose {
		verboseOut = out
	}
	built := make(map[string]bool, len(m.ProjectOutputs))
	for project := range m.ProjectOutputs {
		built[project] = true
	}
	m.SourceDirs, m.GeneratedSourceDirs, m.JvmTarget = loadGradleCompileContextStubbed(paths, m.ModelDir, m.NoModel, built, m.RStubs, m.rStubWarnings, m.settingsScope, verboseOut)
	m.SourceDirs, m.GeneratedSourceDirs = withGeneratedSrcjars(m.SourceDirs, m.GeneratedSourceDirs, srcjars, verbose, out)
	// Built project dependencies resolve from their outputs, not from source context.
	m.Classpath = dedupePreservingOrder(append(m.Classpath, gradlemodel.ProjectOutputEntries(m.ProjectOutputs)...))
	m.Kotlin = loadGradleKotlinSettings(paths, m.ModelDir, m.NoModel, verbose, out, m.settingsScope)
	m.Kotlin = withConfiguredCompilerPlugins(m.Kotlin, cfg, verbose, out)
}

// NewModelFIRChecker is NewFIRChecker with m's compile context applied, the
// checker a --fir scan of paths runs.
func NewModelFIRChecker(paths []string, cfg *config.Config, m FIRModelContext, useDaemon, verbose, noCache bool) *firchecks.ProductionFirChecker {
	checker := NewFIRChecker(paths, cfg, useDaemon, verbose)
	checker.NoCache = noCache
	checker.Classpath = effectiveOracleClasspath(m.Classpath, cfg)
	checker.SourceDirs = oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(checker.SourceDirs, m.SourceDirs))
	checker.JvmTarget = m.JvmTarget
	checker.Kotlin = m.Kotlin
	checker.GeneratedSourceDirs = m.GeneratedSourceDirs
	return checker
}

// FIRPassInputs are the inputs FIRPassOptions turns into a --fir pass.
type FIRPassInputs struct {
	Enabled bool
	// Paths are the scan paths; the project root, the source-set isolation
	// and the settings split are derived from them.
	Paths   []string
	Model   FIRModelContext
	NoCache bool
	Verbose bool
	// VerboseOut receives the pass's verbose report.
	VerboseOut io.Writer
	// Checker is the production checker; FIRPassOptions reads it only when
	// Enabled, and its compile context becomes the pass's.
	Checker          *firchecks.ProductionFirChecker
	ActiveRules      []*api.Rule
	Config           *config.Config
	Parsed           pipeline.ParseResult
	IncludeGenerated bool
	Tracker          perf.Tracker
	Thorough         bool
	OnDegraded       func(error)
	OnCoverage       func(output.FirCoverage)
	// Only is PR mode (firchecks.PassOptions.Only).
	Only []string
	// ConcurrentSplit lets the settings-group sessions run alongside the
	// merged check when memory allows (firchecks.PassOptions.SplitGate).
	ConcurrentSplit bool
}

// FIRPassOptions builds the --fir pass options the CLI scan runs, so every
// caller checks files with the same compile context, settings split,
// source-set isolation and verdict.
func FIRPassOptions(in FIRPassInputs) firchecks.PassOptions {
	projectRoot, _ := projectroot.FindMarked(in.Paths)
	opts := firchecks.PassOptions{
		Enabled:             in.Enabled,
		ProjectRoot:         projectRoot,
		Verbose:             in.Verbose,
		ActiveRules:         in.ActiveRules,
		Config:              in.Config,
		ParsedFiles:         in.Parsed.KotlinFiles,
		KotlinPaths:         in.Parsed.KotlinPaths,
		IncludeGenerated:    in.IncludeGenerated,
		GeneratedSourceDirs: in.Model.GeneratedSourceDirs,
		Tracker:             in.Tracker,
		VerboseOut:          in.VerboseOut,
		Thorough:            in.Thorough,
		OnDegraded:          in.OnDegraded,
		OnCoverage:          in.OnCoverage,
		Only:                in.Only,
	}
	if in.Enabled && in.Checker != nil {
		checker := in.Checker
		opts.Checker, opts.SourceDirs, opts.Classpath = checker, checker.SourceDirs, checker.Classpath
		opts.Isolator = SourceSetIsolator(in.Paths, in.Model.ModelDir, in.Model.NoModel, in.NoCache, in.Model.ProjectOutputs, verboseWriter(in.Verbose))
		opts.SettingsSplitter = SettingsSplitter(in.Paths, in.Model.ModelDir, in.Model.NoModel, in.NoCache, in.Model.ProjectOutputs, verboseWriter(in.Verbose))
		if in.ConcurrentSplit && opts.SettingsSplitter != nil {
			opts.SplitGate = modshard.ConcurrentSplitFits
		}
	}
	return opts
}
