package scan

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/experiment"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
	"github.com/kaeawc/krit/internal/trackedfiles"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// runner threads the long-lived state of scan.Run through a set of phase
// methods. Every variable that crossed two or more phases as a closed-over
// local now lives on the runner, so the closeCaches / exit closure pattern
// becomes a real defer on a single struct method (close).
//
// The phase methods are intentionally small and preserve the surrounding
// tracker tree shape (parent/child Serial labels and End ordering) because
// the perfTiming JSON tree is part of the stable output schema. Re-arrange
// with care.
type runner struct {
	// baselineSuppressed is the count of findings --baseline removed; nil without a baseline.
	baselineSuppressed *int
	f                  *scanFlags
	cfg                *config.Config
	paths              []string
	effectiveFormat    string
	maxFixLevel        rules.FixLevel
	depthPreset        DepthPreset
	start              time.Time
	tracker            perf.Tracker
	cpuProfileFile     *os.File
	trackedFiles       trackedfiles.Index
	untracked          runUntracked

	// sess owns the long-lived caches, parse caches, project model, and
	// oracle daemon. One-shot CLI builds a fresh sess in scan.Run; the
	// daemon will reuse the same sess across requests.
	sess *Session

	// Project detection
	androidProviders   *pipeline.AndroidProjectProviders
	projectModelLoaded bool
	cacheFilePath      string

	// analysisCacheLoadFuture memoizes the background cache.Load kicked
	// off as soon as cacheFilePath is known, in parallel with
	// collectFiles / projectModel / filterRules. nil when no preload
	// was scheduled (--no-cache, --oracle-filter-fingerprint).
	analysisCacheLoadFuture *pipeline.AnalysisCacheLoadFuture

	// File collection
	files                []string
	allJavaPaths         []string
	javaPathsForDispatch []string
	cacheFilePaths       []string

	// Rule filtering
	activeRules []*api.Rule

	// Resolver / oracle / cache
	resolver          typeinfer.TypeResolver
	reporter          *diag.Reporter
	typeOracle        *oracle.Oracle
	oracleBlobHash    func(string) string
	oracleStore       *store.FileStore
	oracleCacheWriter *oracle.CacheWriter
	cacheResult       *cache.Result
	ruleHash          string
	cacheStats        *cache.Stats
	useCache          bool

	// Parse caches
	androidCacheWriter *scanner.AndroidCacheWriter
	androidCacheDir    string
	cachesClosed       bool

	// Parse phase
	parseResult pipeline.ParseResult
	pendingFIR  pipeline.PendingFindingsPass
	// firDegraded is set when the FIR checker fails mid-scan.
	firDegraded *output.FirDegraded
	// firCoverage is the FIR pass's coverage, set once its verdict is applied.
	firCoverage *output.FirCoverage
	// preparse is the background parse started while the oracle runs, or nil.
	preparse *pipeline.PreparseFuture
	// parseCachesReady is set once setupParseCaches has run.
	parseCachesReady bool
	// firChecker is the --fir pass's checker, built once so the oracle's
	// krit-fir compilation can run the pass's check (firchecks.Prefetch).
	firChecker *firchecks.ProductionFirChecker
	// prFiles are the changed Kotlin files PR mode analyzes with FIR and the
	// type oracle (#1660); nil when PR mode is off.
	prFiles           []string
	parsedFiles       []*scanner.File
	sourceFiles       []*scanner.File
	javaSemanticFacts *javafacts.Facts

	// Dispatch phase
	ruleStart      time.Time
	dispatchResult pipeline.DispatchResult
	perfRuleStats  []rules.RuleExecutionStat
	allFindings    []scanner.Finding

	// Cross-file / module
	outputJavaFiles []*scanner.File
	moduleGraph     *module.Graph
	pmi             *module.PerModuleIndex

	// Output
	allColumns *scanner.FindingColumns
	basePath   string
	w          *os.File
	outAtomic  *atomicOutput
	// reports are the open --report FORMAT=PATH files.
	reports []openReport
}

// openReport is one --report FORMAT=PATH file staged for the output phase.
type openReport struct {
	format string
	file   *os.File
	atomic *atomicOutput
}

// newRunner builds the runner that drives scan.Run's phases. It performs
// every step that historically sat between the pre-config helper-call
// cluster (runVersionFlag etc.) and the file-collection walk: config load
// + rules.ApplyConfig + the validate-config / list-rules / experiment
// short-circuit pumps + paths resolution + experiment-flag application +
// experiment-matrix + Android project detection + cache directory
// resolution + clear-cache + tracker creation + hashutil reset + CPU
// profile start.
//
// Callers must invoke r.close() (typically via defer) to drain caches
// and stop the CPU profile.
//
// Returns ok=false (with an exit code) when CPU profile creation fails;
// other early-exit guards inside the function call os.Exit directly.
func newRunner(f *scanFlags, sess *Session) (*runner, int, bool) {
	effectiveFormat := resolveEffectiveFormat(f)

	runVersionFlag(*f.Version, Version)
	runClearMatrixCacheFlag(*f.ClearMatrixCache)
	runPromoteExperimentFlag(*f.PromoteExperiment)
	runDeprecateExperimentFlag(*f.DeprecateExperiment)
	runListExperimentsFlag(*f.ListExperiments, effectiveFormat, Version)
	runCompletionsFlag(*f.Completions)
	runInitFlag(*f.Init)
	runDoctorFlag(*f.Doctor, Version)
	runGenerateSchemaFlag(*f.GenerateSchema)

	cfg := loadScanConfig(f)
	applyDetektBaseline(f, cfg)
	reportDetektImport(*f.Verbose, cfg, os.Stderr)
	scanner.InitTestPaths(cfg.TestSourcePaths(), cfg.TestSourcePathsOverride())
	rules.ApplyConfig(cfg)

	// Resolve the analysis depth dial: --depth wins, then krit.yml
	// analysis.depth, then balanced. The preset only overrides
	// individual flags the user did not pass explicitly, so existing
	// scripts that set --no-type-oracle directly continue to win.
	depthPreset := resolveDepthPreset(*f.Depth, cfg, os.Stderr)
	applyDepthPreset(depthPreset, f, flag.CommandLine)
	applyNoCache(f)

	runValidateConfigFlag(*f.ValidateConfig, cfg)

	applyEditorConfigOverrides(cfg, *f.EditorConfig, flag.Args())

	runListRulesFlag(*f.List, *f.Verbose, *f.Maturity, *f.ListRulesCWE, listRulesFormat(f, flag.CommandLine), parseCustomRuleJars(*f.CustomRuleJars), flag.Args())

	maxFixLevel, ok := resolveMaxFixLevel(f)
	if !ok {
		return nil, 2, false
	}

	paths := flag.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	paths = absoluteScanPaths(paths)

	applyExperimentFlags(*f.Experiment, *f.ExperimentOff, os.Stderr)

	runExperimentMatrixFlag(experimentMatrixOpts{
		Spec:       *f.ExperimentMatrix,
		Candidates: *f.ExperimentCandidates,
		Intent:     *f.ExperimentIntent,
		Runs:       *f.ExperimentRuns,
		Targets:    *f.ExperimentTargets,
		Format:     effectiveFormat,
		OutputPath: *f.Output,
		NoCache:    *f.NoMatrixCache,
		StoreDir:   f.StoreDir,
		Paths:      paths,
	})

	_, cacheFilePath := cache.ResolveCacheDir(*f.CacheDir, paths)

	runClearCacheFlag(*f.ClearCache, *f.CacheDir, cacheFilePath, f.StoreDir, paths)

	start := time.Now()
	tracker := perf.New(*f.Perf)

	// Per-run content-hash memo: every cache subsystem that hashes files
	// routes through hashutil.Default(), so clearing it here guarantees
	// the memo lifetime is scoped to a single invocation and never
	// returns stale hashes across runs with the same working directory.
	hashutil.ResetDefault()
	if cacheFilePath != "" {
		hashutil.CalibrateClock(filepath.Dir(cacheFilePath))
	}
	loadPersistedHashes(cacheFilePath, *f.NoCache)

	cpuProfileFile, cpuErr := startCPUProfile(*f.CPUProfile, os.Stderr)
	if cpuErr != nil {
		return nil, 2, false
	}

	r := &runner{
		f:               f,
		cfg:             cfg,
		paths:           paths,
		effectiveFormat: effectiveFormat,
		maxFixLevel:     maxFixLevel,
		depthPreset:     depthPreset,
		start:           start,
		tracker:         tracker,
		cpuProfileFile:  cpuProfileFile,
		trackedFiles:    newTrackedFilesIndex(*f.NoCache),
		sess:            sess,
		cacheFilePath:   cacheFilePath,
	}
	r.preloadOracleTypes()
	r.startAnalysisCachePreload()
	return r, 0, true
}

// newTrackedFilesIndex returns the run's git file index. Under --no-cache it
// neither reads nor writes the persisted listing.
func newTrackedFilesIndex(noCache bool) *trackedfiles.CachedIndex {
	if noCache {
		return trackedfiles.NewUncachedGitIndex()
	}
	return trackedfiles.NewGitIndex()
}

func resolveEffectiveFormat(f *scanFlags) string {
	// Resolve output format: --report takes precedence over -f. If no
	// format is explicitly set and stdout is a TTY, auto-promote to
	// "plain" (respecting NO_COLOR and the -o file redirect).
	effectiveFormat := *f.Format
	if *f.Report != "" {
		return *f.Report
	}
	if *f.Format == "json" && *f.Output == "" {
		if _, noColor := os.LookupEnv("NO_COLOR"); !noColor {
			if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
				effectiveFormat = "plain"
			}
		}
	}
	return effectiveFormat
}

func loadScanConfig(f *scanFlags) *config.Config {
	userCfgPath := *f.Config
	if userCfgPath == "" {
		userCfgPath = detectConfigForScanArgs(flag.Args())
	}
	// Pass the analyzed-path roots so config auto-detection works when
	// invoked from a different CWD (e.g. `krit /some/path` from $HOME).
	// detectConfigForScanArgs probes only the immediate dir of arg[0];
	// threading the full arg list into LoadAndMerge keeps detection
	// working when other arg shapes (multiple roots, file paths) are
	// passed without --config.
	cfg, cfgErr := config.LoadAndMergeDefaultsWith(detektLoadOptions(f), userCfgPath, flag.Args()...)
	if cfgErr != nil {
		if fatalConfigError(*f.Config, os.Stderr, cfgErr) {
			os.Exit(2)
		}
	}
	if cfg == nil {
		cfg = config.NewConfig()
	}
	return cfg
}

// fatalConfigError reports a config load failure on w and returns true when
// the run must stop. A config the user named with --config must load; an
// auto-detected one falls back to defaults with a warning.
func fatalConfigError(explicitPath string, w io.Writer, err error) bool {
	if explicitPath != "" {
		fmt.Fprintf(w, "error: config: %v\n", err)
		return true
	}
	fmt.Fprintf(w, "warning: config: %v\n", err)
	return false
}

// detektLoadOptions maps the --detekt-config / --no-detekt-config flags to
// config load options.
func detektLoadOptions(f *scanFlags) config.LoadOptions {
	var opts config.LoadOptions
	if f.DetektConfig != nil {
		opts.DetektConfigFile = *f.DetektConfig
	}
	if f.NoDetektConfig != nil {
		opts.NoDetekt = *f.NoDetektConfig
	}
	return opts
}

// applyDetektBaseline uses the detekt baseline found next to the imported
// detekt config when the run names no baseline of its own.
func applyDetektBaseline(f *scanFlags, cfg *config.Config) {
	info := cfg.Detekt()
	if info == nil || info.Baseline == "" || f.Baseline == nil || *f.Baseline != "" {
		return
	}
	if *f.CreateBaseline != "" || *f.BaselineAudit || *f.Delta != "" {
		return
	}
	*f.Baseline = info.Baseline
}

// reportDetektImport warns about a skipped detekt config and prints the
// detekt import summary under --verbose.
func reportDetektImport(verbose bool, cfg *config.Config, w io.Writer) {
	if d := cfg.Detekt(); d != nil && d.Warning != "" {
		fmt.Fprintf(w, "warning: config: %s\n", d.Warning)
	}
	if !verbose {
		return
	}
	for _, line := range cfg.Detekt().Summary() {
		fmt.Fprintf(w, "verbose: detekt: %s\n", line)
	}
	if k := cfg.Ktlint(); k != nil {
		fmt.Fprintf(w, "verbose: .editorconfig %s: turned off %s; star imports allowed for %s; max_line_length %d\n",
			k.Source, strings.Join(k.Disabled, ", "), strings.Join(k.StarImportPackages, ", "), k.MaxLineLength)
	}
	if lint := cfg.AndroidLint(); lint != nil {
		fmt.Fprintf(w, "verbose: android lint config: %s ignore %s; krit's ports stay off unless krit.yml sets active\n",
			strings.Join(lint.Sources, ", "), strings.Join(lint.IDs(), ", "))
	}
}

// quietScanConfig loads the scan's config like loadScanConfig without
// printing its warnings, for reads made before the scan session (which loads
// and reports it) exists.
func quietScanConfig(f *scanFlags) *config.Config {
	userCfgPath := *f.Config
	if userCfgPath == "" {
		userCfgPath = detectConfigForScanArgs(flag.Args())
	}
	cfg, _ := config.LoadAndMergeDefaultsWith(detektLoadOptions(f), userCfgPath, flag.Args()...)
	return cfg
}

// resolveMaxCost resolves the effective --max-cost / maxCost: filter.
// CLI value wins; falls back to the top-level config key. Returns
// (cost, true) when a filter should be applied. Unknown tokens log a
// warning and disable the filter (ok=false).
func resolveMaxCost(flagVal string, cfg *config.Config) (api.Cost, bool) {
	raw := strings.TrimSpace(flagVal)
	if raw == "" && cfg != nil {
		raw = strings.TrimSpace(cfg.GetTopLevelKeyString("maxCost", ""))
	}
	if raw == "" {
		return api.CostUnset, false
	}
	cost, ok := api.ParseCost(raw)
	if !ok {
		fmt.Fprintf(os.Stderr, "warning: unknown --max-cost value %q; ignoring (valid: trivial, line, ast, crossfile, oracle, fir, fast, balanced, thorough)\n", raw)
		return api.CostUnset, false
	}
	return cost, true
}

func resolveMaxFixLevel(f *scanFlags) (rules.FixLevel, bool) {
	if !*f.Fix && !*f.DryRun {
		return rules.FixIdiomatic, true
	}
	parsed, ok := rules.ParseFixLevel(*f.FixLevel)
	if !ok {
		fmt.Fprintf(os.Stderr, "error: invalid fix level '%s'. Use: cosmetic, idiomatic, semantic\n", *f.FixLevel)
		return rules.FixIdiomatic, false
	}
	return parsed, true
}

func (r *runner) preloadOracleTypes() {
	if *r.f.NoTypeOracle || *r.f.NoCacheOracle {
		return
	}
	oraclePath := *r.f.InputTypes
	if oraclePath == "" {
		oraclePath = oracle.CachePath(r.paths)
	}
	if oraclePath == "" {
		return
	}
	if _, err := os.Stat(oraclePath); err == nil {
		oracle.PreloadPath(oraclePath)
	}
}

func (r *runner) startAnalysisCachePreload() {
	// Skip the preload on early-exit paths that never reach runOracleIndex.
	// --oracle-filter-fingerprint is the only one detectable here without
	// doing the file walk first; the empty-repo short-circuit needs file
	// collection to fire and isn't worth a pre-walk just to save the wasted
	// load.
	if *r.f.NoCache || r.cacheFilePath == "" || *r.f.OracleFilterFingerprint {
		return
	}
	r.analysisCacheLoadFuture = pipeline.NewAnalysisCacheLoadFuture(func() *cache.Cache {
		return cache.Load(r.cacheFilePath)
	})
	r.analysisCacheLoadFuture.Start()
}

// collectFiles walks the scan paths once for both Kotlin and Java files,
// recording the wall-clock under the "collectFiles" tracker label.
// On warm runs the per-directory mtime cache eliminates most ReadDir calls.
func (r *runner) collectFiles() (int, error) {
	var walkErr error
	r.tracker.TrackVoid("collectFiles", func() {
		repoDir := oracle.FindRepoDir(r.paths)
		cacheDir := ""
		if repoDir != "" && (r.f == nil || r.f.NoCache == nil || !*r.f.NoCache) {
			cacheDir = filepath.Join(fsutil.ProjectStateDir(repoDir), filewalkCacheDirName)
		}
		filters := FilewalkFilters{
			Extensions: []string{".kt", ".kts", ".java"},
		}
		var all []string
		all, walkErr = CollectFilesCachedWithIndex(r.paths, filters, cacheDir, r.trackedFiles)
		if walkErr != nil {
			return
		}
		// Non-nil even when the project has no Java: downstream phases treat a
		// nil JavaPaths as "not collected" and would walk the tree again.
		r.allJavaPaths = []string{}
		for _, f := range all {
			if strings.HasSuffix(f, ".kt") || strings.HasSuffix(f, ".kts") {
				r.files = append(r.files, f)
			} else {
				r.allJavaPaths = append(r.allJavaPaths, f)
			}
		}
	})
	if walkErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", walkErr)
		return 2, walkErr
	}
	return 0, nil
}

func (r *runner) ensureProjectModel() {
	if r == nil || r.projectModelLoaded {
		return
	}
	r.tracker.TrackVoid("projectModel", func() {
		r.sess.AndroidProject = android.DetectProjectWithIndex(r.paths, r.trackedFiles)
		r.sess.LibraryFacts = librarymodel.DefaultFacts()
		if r.sess.AndroidProject != nil {
			cacheDir := ""
			if r.f != nil && r.f.NoCache != nil && !*r.f.NoCache {
				cacheDir = librarymodel.ProjectProfileCacheDir(oracle.FindRepoDir(r.paths))
			}
			profile, ok := librarymodel.LoadProjectProfileCache(cacheDir, r.sess.AndroidProject.LibraryInputPaths())
			if !ok {
				profile = librarymodel.ProfileFromProject(r.sess.AndroidProject)
				if err := librarymodel.SaveProjectProfileCache(cacheDir, r.sess.AndroidProject.LibraryInputPaths(), profile); err != nil &&
					r.f != nil && r.f.Verbose != nil && *r.f.Verbose {
					fmt.Fprintf(os.Stderr, "verbose: library model cache save failed: %v\n", err)
				}
			}
			r.sess.LibraryFacts = librarymodel.FactsForProfile(profile)
		}
		r.projectModelLoaded = true
	})
}

// selectScanRules applies --disable-rules, --enable-rules, --all-rules,
// --experimental, --strict, --max-cost, --only-scope and --exclude-scope to
// the registry. It also returns the rule count before the --max-cost filter
// and the resolved cost cap. Run rejects invalid scope flags before the scan
// starts, so a parse error here cannot happen.
func selectScanRules(f *scanFlags, cfg *config.Config) (selected []*api.Rule, beforeMaxCost int, maxCost api.Cost) {
	disabledSet := scanDisabledRuleSet(f)
	enabledSet := clishared.ParseRuleNameSetCSV(*f.EnableRules)
	experimental := *f.Experimental || cfg.GetTopLevelBool("experimental", false)
	strict := *f.Strict || cfg.GetTopLevelBool("strict", false)
	selected = rules.ActiveRulesV2(disabledSet, enabledSet, *f.AllRules, experimental, strict)
	beforeMaxCost = len(selected)
	if c, ok := resolveMaxCost(*f.MaxCost, cfg); ok {
		maxCost = c
		selected = rules.FilterByMaxCost(selected, c)
	}
	only, exclude, _ := parseScopeFlags(f)
	selected = rules.FilterByScope(selected, only, exclude)
	return selected, beforeMaxCost, maxCost
}

// scanDisabledRuleSet is the --disable-rules set, with the related rules of
// each entry added under --disable-related.
func scanDisabledRuleSet(f *scanFlags) map[string]bool {
	disabledSet := clishared.ParseRuleNameSetCSV(*f.DisableRules)
	if *f.DisableRelated {
		rules.ExpandWithRelated(disabledSet, api.Registry)
	}
	return disabledSet
}

// parseScopeFlags parses --only-scope and --exclude-scope.
func parseScopeFlags(f *scanFlags) (only, exclude rules.ScopeSet, err error) {
	if f.OnlyScope != nil {
		if only, err = rules.ParseScopeSet(*f.OnlyScope); err != nil {
			return nil, nil, fmt.Errorf("--only-scope: %w", err)
		}
	}
	if f.ExcludeScope != nil {
		if exclude, err = rules.ParseScopeSet(*f.ExcludeScope); err != nil {
			return nil, nil, fmt.Errorf("--exclude-scope: %w", err)
		}
	}
	return only, exclude, nil
}

// scopeFlagsSet reports whether --only-scope or --exclude-scope is set.
func scopeFlagsSet(f *scanFlags) bool {
	return (f.OnlyScope != nil && strings.TrimSpace(*f.OnlyScope) != "") ||
		(f.ExcludeScope != nil && strings.TrimSpace(*f.ExcludeScope) != "")
}

// filterRules computes the active rule set from --disable-rules /
// --enable-rules / --all-rules, derives the Java path subset Dispatch
// will consume, and short-circuits when there's nothing to scan or
// when the oracle-filter-fingerprint flag is set.
//
// Returns (handled=true, code) when the run should terminate early.
func (r *runner) filterRules() (handled bool, code int) {
	r.tracker.TrackVoid("filterRules", func() {
		var before int
		var maxCost api.Cost
		r.activeRules, before, maxCost = selectScanRules(r.f, r.cfg)
		if *r.f.Verbose && len(r.activeRules) != before {
			fmt.Fprintf(os.Stderr, "verbose: --max-cost=%s and rule scope filters %d → %d rules\n",
				maxCost, before, len(r.activeRules))
		}
		if pipeline.RulesNeedProjectModel(r.activeRules) {
			r.ensureProjectModel()
		}

		if pipeline.NeedsJavaBeforeDispatch(r.activeRules) {
			r.javaPathsForDispatch = r.allJavaPaths
			if !*r.f.IncludeGenerated {
				r.javaPathsForDispatch = filterGeneratedPathStrings(r.javaPathsForDispatch, pipeline.GeneratedPathRoots(r.paths), r.f.modelGeneratedSourceDirs...)
			}
		}
		androidProjectEmpty := r.sess.AndroidProject == nil || r.sess.AndroidProject.IsEmpty()
		if len(r.files) == 0 && len(r.javaPathsForDispatch) == 0 && androidProjectEmpty {
			if !*r.f.Quiet {
				fmt.Fprintln(os.Stderr, "info: No Kotlin, Java, or Android project files found.")
			}
			handled, code = true, 0
			return
		}
		r.cacheFilePaths = append([]string{}, r.files...)
		r.cacheFilePaths = append(r.cacheFilePaths, r.javaPathsForDispatch...)

		if *r.f.OracleFilterFingerprint {
			handled, code = true, RunOracleFilterFingerprint(r.paths, r.files, r.activeRules, *r.f.AllRules)
			return
		}
		handled, code = false, 0
	})
	return handled, code
}

// bootstrapResolver wires up the type resolver, the diagnostic reporter,
// and runs --output-types if requested. Mirrors the pre-refactor block at
// scan.go:431-445 line-for-line.
func (r *runner) bootstrapResolver() {
	r.tracker.TrackVoid("bootstrapResolver", func() {
		r.resolver = typeinfer.NewResolver()
		r.reporter = installDiagnosticReporter(*r.f.Verbose)

		runOutputTypesFlag(outputTypesOpts{
			OutputPath:         *r.f.OutputTypes,
			NoCacheOracle:      *r.f.NoCacheOracle,
			Verbose:            *r.f.Verbose,
			StoreDir:           r.f.StoreDir,
			Paths:              flag.Args(),
			Compile:            r.oracleCompileContext(),
			NoPersistentDaemon: outputTypesWithoutPersistentDaemon(r.f),
		})
		if *r.f.DumpOracleDiagnostics {
			os.Exit(RunDumpOracleDiagnosticsTo(os.Stdout, os.Stderr, RunDumpOracleDiagnosticsOpts{
				Backend: *r.f.OracleBackend,
				Verbose: *r.f.Verbose,
				Paths:   flag.Args(),
			}))
		}
	})
}

// outputTypesWithoutPersistentDaemon reports whether --output-types must not
// leave a krit-fir daemon running: under --no-daemon the dump runs in-process
// and, like --no-fir-daemon, starts no JVM that outlives it.
func outputTypesWithoutPersistentDaemon(f *scanFlags) bool {
	return *f.NoDaemon || *f.NoFirDaemon
}

// oracleCompileContext is the compile context runOracleIndex gives the oracle.
func (r *runner) oracleCompileContext() OracleCompileContext {
	return OracleCompileContext{
		SourceDirs: r.f.modelSourceDirs,
		Classpath:  effectiveOracleClasspath(r.f.modelClasspath, r.cfg),
		JvmTarget:  r.f.modelJvmTarget,
		Kotlin:     r.f.modelKotlin,
	}
}

// oracleExpansionScope is the compile scope the freshness gate must read the
// oracle cache under: the same Kotlin settings, classpath and JVM target the
// oracle run itself is keyed on.
func (r *runner) oracleExpansionScope() oracle.ExpansionScope {
	return oracle.ExpansionScope{
		Kotlin:    r.f.modelKotlin,
		Classpath: effectiveOracleClasspath(r.f.modelClasspath, r.cfg),
		JvmTarget: r.f.modelJvmTarget,
	}
}

// runOracleIndex executes the standalone IndexPhase invocation that
// loads the type oracle and the incremental analysis cache. The phase
// runs in oracle-only mode (SkipModules + SkipAndroid +
// SkipResolverIndex) so it doesn't need parsed Kotlin files yet.
func (r *runner) runOracleIndex() (int, error) {
	r.useCache = !*r.f.NoCache
	r.oracleStore = resolvedStore(r.f.StoreDir)
	if r.resolver != nil && !*r.f.NoTypeOracle && !*r.f.NoCacheOracle {
		r.oracleCacheWriter = oracle.NewCacheWriter(*r.f.Jobs)
	}
	var res pipeline.IndexResult
	var err error
	var preloadedCache *cache.Cache
	r.tracker.TrackVoid("oracleIndex", func() {
		oracleClasspath := effectiveOracleClasspath(r.f.modelClasspath, r.cfg)
		staleOraclePaths := computeStaleOraclePathsWithStore(r.paths, r.files, *r.f.IncludeGenerated, r.tracker, *r.f.Verbose, r.oracleStore,
			r.oracleExpansionScope())
		oracleBackend, oracleBackendErr := resolveOracleBackend(*r.f.OracleBackend, r.cfg)
		if oracleBackendErr != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", oracleBackendErr)
			err = oracleBackendErr
			return
		}
		in := pipeline.IndexInput{
			WarnedModelDirs: r.warnedModelDirs(),
			ParseResult:     pipeline.ParseResult{ActiveRules: r.activeRules},
			Reporter:        r.reporter,
			Tracker:         r.tracker,
			OracleEnabled:   r.resolver != nil && !*r.f.NoTypeOracle,
			BaseResolver:    r.resolver,
			OracleScanPaths: flag.Args(),
			KotlinFilePaths: r.files,
			PRFiles:         r.prFiles,
			InputTypesPath:  *r.f.InputTypes,
			NoCacheOracle:   *r.f.NoCacheOracle,
			NoOracleFilter:  *r.f.NoOracleFilter,
			Thorough:        r.depthPreset == DepthThorough,
			UseDaemon:       *r.f.Daemon,
			// --no-fir-daemon leaves an in-process scan no persistent
			// krit-fir JVM, including the oracle's small-miss daemon.
			NoPersistentOracleDaemon: *r.f.NoFirDaemon,
			OracleBackend:            oracleBackend,
			OracleClasspath:          oracleClasspath,
			OracleSourceDirs:         r.f.modelSourceDirs,
			OracleJvmTarget:          r.f.modelJvmTarget,
			OracleKotlin:             r.f.modelKotlin,
			FIRCheckRider:            r.firCheckRider(),
			SettingsGroups: pipeline.SettingsGroupsInput{
				ModelDir:       *r.f.GradleModel,
				NoModel:        *r.f.NoGradleModel,
				ProjectOutputs: r.f.projectOutputs,
				NoCache:        *r.f.NoCache,
			},
			GeneratedSourceDirs: r.f.modelGeneratedSourceDirs,
			IncludeGenerated:    *r.f.IncludeGenerated,
			Store:               r.oracleStore,
			OracleCacheWriter:   r.oracleCacheWriter,
			StaleOraclePaths:    staleOraclePaths,
			Verbose:             *r.f.Verbose,

			PreloadedAnalysisCache: nil,
		}
		res, err = (pipeline.IndexPhase{
			SkipModules:       true,
			SkipAndroid:       true,
			SkipResolverIndex: true,
		}).Run(context.Background(), in)
	})
	if r.useCache && r.analysisCacheLoadFuture != nil {
		preloadedCache = r.analysisCacheLoadFuture.Await()
		// Surface the actual load wall-time as a perf entry so warm
		// runs don't read 0ms cacheLoad — the pipeline's trackSerial
		// wraps the receive, which is near-instant on the preloaded
		// path (see #67/#84).
		perf.AddEntry(r.tracker, "cacheLoadAsync", r.analysisCacheLoadFuture.Duration())
		r.analysisCacheLoadFuture = nil
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2, err
	}
	if res.Resolver != nil {
		r.resolver = res.Resolver
	}
	if res.Daemon != nil {
		r.sess.OracleDaemon = res.Daemon
	}
	r.typeOracle = res.Oracle
	r.oracleBlobHash = res.OracleBlobHash
	if r.useCache {
		r.sess.AnalysisCache = preloadedCache
		if r.sess.AnalysisCache == nil {
			r.sess.AnalysisCache = cache.Load(r.cacheFilePath)
		}
	}
	return 0, nil
}

// invokeCustomRuleDaemon starts the krit-fir daemon custom rules run in. Tests replace it.
var invokeCustomRuleDaemon = oracle.InvokeDaemonWithClasspath

// invokePooledCustomRuleDaemon connects to or starts the custom-rule pool slot's daemon
// (oracle.CustomRuleDaemonPoolEnv). Tests replace it.
var invokePooledCustomRuleDaemon = oracle.InvokePooledDaemonWithClasspath

// ensureCustomRuleJar installs the krit-fir jar custom rules run in, without starting a JVM. Tests replace it.
var ensureCustomRuleJar = oracle.EnsureJar

// customRuleDaemonStarter is the pipeline's StartCustomRuleDaemon: nil when the scan needs no custom-rule daemon or
// already has one. The pipeline calls it only when the custom rules run, so a findings bundle hit starts no JVM.
// The session keeps the daemon it starts and closes it.
func (r *runner) customRuleDaemonStarter() func() (*oracle.Daemon, error) {
	if r.sess.OracleDaemon != nil || !customRuleDaemonNeeded(parseCustomRuleJars(*r.f.CustomRuleJars), r.files) {
		return nil
	}
	// Install the krit-fir jar now (no JVM): the run fingerprint pins its identity before the custom rules start, so
	// a lazy download would key the findings bundle on a missing jar. A failure is reported when the daemon starts.
	_, _ = ensureCustomRuleJar(context.Background(), r.paths, *r.f.Verbose)
	return func() (*oracle.Daemon, error) {
		if r.sess.OracleDaemon != nil {
			return r.sess.OracleDaemon, nil
		}
		var err error
		classpath := effectiveOracleClasspath(r.f.modelClasspath, r.cfg)
		opts := []oracle.DaemonOption{oracle.WithKotlinSettings(r.f.modelKotlin), oracle.WithExtraSourceDirs(customRuleSourceDirs(r.f.modelSourceDirs, r.paths))}
		r.tracker.TrackVoid("customRuleDaemonStart", func() {
			if pool := oracle.CustomRuleDaemonPool(); pool != "" {
				// A persistent Bazel worker: the slot's JVM, and the rule jars it loaded, serve every action.
				r.sess.OracleDaemon, err = invokePooledCustomRuleDaemon(pool, r.paths, classpath, *r.f.Verbose, opts...)
				return
			}
			r.sess.OracleDaemon, err = invokeCustomRuleDaemon(r.paths, classpath, *r.f.Verbose, opts...)
		})
		return r.sess.OracleDaemon, err
	}
}

// customRuleDaemonNeeded reports whether custom rule jars are set and the
// scan has a `.kt` file. A scan without one (Java only, resources only, or
// only `.kts`) skips custom rules, since the daemon has no source root.
func customRuleDaemonNeeded(jars, files []string) bool {
	if len(jars) == 0 {
		return false
	}
	for _, f := range files {
		if filepath.Ext(f) == ".kt" {
			return true
		}
	}
	return false
}

// customRuleSourceDirs is the project model's source roots plus each `.kt`
// file named as a scan path. A scan of files only (a Bazel action names
// every source) has no conventional source root, and the custom-rule daemon
// needs at least one. krit-fir walks a file root as that file alone, so the
// compile sees only declared inputs, never their undeclared siblings.
func customRuleSourceDirs(modelDirs, paths []string) []string {
	dirs := append([]string(nil), modelDirs...)
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		seen[oracle.SourceDirKey(d)] = true
	}
	for _, p := range paths {
		if filepath.Ext(p) != ".kt" {
			continue
		}
		if info, err := os.Stat(p); err != nil || info.IsDir() {
			continue
		}
		if key := oracle.SourceDirKey(p); !seen[key] {
			seen[key] = true
			dirs = append(dirs, p)
		}
	}
	return dirs
}

// printVerboseBanner emits the "verbose: Found N Kotlin files…" / "Type
// resolver active" / "Running N rules with M workers…" lines that
// historically sat between the oracle index block and the Android
// providers setup. No-op when --verbose is off.
// setupAndroidProviders builds the project providers used by AndroidPhase.
func (r *runner) setupAndroidProviders() {
	r.tracker.TrackVoid("setupAndroidProviders", func() {
		if !pipeline.RulesNeedAndroidProject(r.activeRules) {
			return
		}
		deps := pipeline.CollectAndroidDependenciesV2(r.activeRules)
		r.androidProviders = pipeline.NewAndroidProjectProviders(r.sess.AndroidProject, deps, *r.f.Jobs, r.tracker.IsEnabled())
	})
}

// setupParseCachesOnce runs setupParseCaches at most once, so a background
// parse started before the oracle and the later setup share one set of caches.
func (r *runner) setupParseCachesOnce() {
	if r.parseCachesReady {
		return
	}
	r.parseCachesReady = true
	r.setupParseCaches()
}

// setupParseCaches creates parseCache, xmlParseCache, and resourceCache
// when their respective --no-* flags allow. All three are owned by the
// runner so close() can drain them under "cacheBackgroundFlush".
func (r *runner) setupParseCaches() {
	r.tracker.TrackVoid("setupParseCaches", func() {
		parseWorkers := phaseWorkerCount("parse", *r.f.Jobs, len(r.files))
		repoDir := oracle.FindRepoDir(r.paths)

		// Android findings cache is needed even when the source parse is skipped:
		// AndroidPhase uses the writer as the cacheability gate for cache loads.
		if pipeline.RulesNeedAndroidProject(r.activeRules) && !*r.f.NoCache && repoDir != "" {
			r.androidCacheDir = scanner.AndroidFindingsCacheDir(repoDir)
			r.androidCacheWriter = scanner.NewAndroidCacheWriter(*r.f.Jobs)
		}

		if !*r.f.NoParseCache {
			capBytes := resolveParseCacheCap(*r.f.ParseCacheCapMB, r.cfg)
			if pc, pcErr := scanner.NewParseCacheWithCap(repoDir, capBytes); pcErr == nil {
				r.sess.ParseCache = pc
				r.sess.ParseCache.SetAsyncWriter(newParseCacheAsyncWriter(parseWorkers))
			} else if *r.f.Verbose {
				fmt.Fprintf(os.Stderr, "verbose: parse cache disabled: %v\n", pcErr)
			}
			if pipeline.RulesNeedAndroidProject(r.activeRules) {
				if xmlPC, xmlErr := android.NewXMLParseCacheWithCap(repoDir, capBytes); xmlErr == nil {
					r.sess.XMLParseCache = xmlPC
				} else if *r.f.Verbose {
					fmt.Fprintf(os.Stderr, "verbose: xml parse cache disabled: %v\n", xmlErr)
				}
			}
		}
		if shouldOpenResourceIndexCache(r.activeRules, *r.f.NoResourceCache) {
			if rc, rcErr := android.NewResourceIndexCache(oracle.FindRepoDir(r.paths)); rcErr == nil {
				r.sess.ResourceCache = rc
				android.SetActiveResourceIndexCache(rc)
			} else if *r.f.Verbose {
				fmt.Fprintf(os.Stderr, "verbose: resource cache disabled: %v\n", rcErr)
			}
		} else {
			android.SetActiveResourceIndexCache(nil)
		}
	})
}

// firCheckAndCollect runs the FIR checker pass (gated by --fir / --no-fir)
// and finalizes findings into the columnar form used by output.
func (r *runner) firCheckAndCollect() {
	r.tracker.TrackVoid("firCheckAndCollect", func() {
		if r.pendingFIR != nil {
			defer r.pendingFIR.Cancel()
			var err error
			r.allFindings, err = r.pendingFIR.Finish(r.allFindings)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: FIR pass: %v\n", err)
			}
			r.pendingFIR = nil
		} else {
			r.allFindings = runFIRCheckerPass(r.firPassOptions(r.parseResult), r.allFindings)
		}

		r.applySLOs()

		cols := scanner.CollectFindings(r.allFindings)
		r.allColumns = &cols

		r.basePath = *r.f.BasePath
		if r.basePath == "" && len(r.paths) > 0 {
			r.basePath = r.paths[0]
		}
		// File paths are absolute (absoluteScanPaths), so a relative
		// --base-path must be too, or baseline IDs and report paths
		// would fall back to bare file names.
		if abs, err := filepath.Abs(r.basePath); err == nil && r.basePath != "" {
			r.basePath = abs
		}
	})
}

// absoluteScanPaths makes scan paths absolute so every file path a rule
// sees is absolute. Rules test path segments such as "/test-utils/" or
// "/src/test/"; with `krit .` a top-level directory had no leading slash,
// so `krit .` and `krit $PWD` (and the daemon, which always resolves
// paths) reported different findings.
func absoluteScanPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		out[i] = p
	}
	return out
}

func (r *runner) firPassOptions(parsed pipeline.ParseResult) firCheckerOpts {
	enabled := *r.f.Fir && !*r.f.NoFir
	var checker *firchecks.ProductionFirChecker
	if enabled {
		checker = r.productionFIRChecker()
	}
	return FIRPassOptions(FIRPassInputs{
		Enabled:          enabled,
		Paths:            r.paths,
		Model:            r.f.firModelContext(),
		NoCache:          *r.f.NoCache,
		Verbose:          *r.f.Verbose,
		VerboseOut:       os.Stderr,
		Checker:          checker,
		ActiveRules:      r.activeRules,
		Config:           r.cfg,
		Parsed:           parsed,
		IncludeGenerated: *r.f.IncludeGenerated,
		Tracker:          r.tracker,
		Thorough:         r.depthPreset == DepthThorough,
		OnDegraded:       r.markFirDegraded,
		OnCoverage:       func(c output.FirCoverage) { r.firCoverage = &c },
		Only:             r.prFiles,
		ConcurrentSplit:  true,
		KeepUnverified:   *r.f.KeepUnverified,
	})
}

// verboseWriter is stderr in verbose mode, else nil.
func verboseWriter(verbose bool) io.Writer {
	if verbose {
		return os.Stderr
	}
	return nil
}

func (r *runner) productionFIRChecker() *firchecks.ProductionFirChecker {
	if r.firChecker == nil {
		r.firChecker = NewModelFIRChecker(r.paths, r.cfg, r.f.firModelContext(), !*r.f.NoFirDaemon, *r.f.Verbose, *r.f.NoCache)
	}
	return r.firChecker
}

// firCheckRider plans the --fir pass from the collected Kotlin paths before
// parsing, so the krit-fir oracle compilation can run its check too and the
// pass reuses that response (#739). Nil without --fir.
// warnedModelDirs are the model directories whose warnings this scan's FIR preflight printed: none
// unless it passed (scan.FIRModelDirs).
func (r *runner) warnedModelDirs() []string {
	if !r.f.firPreflightPassed {
		return nil
	}
	return FIRModelDirs(r.paths, *r.f.GradleModel, *r.f.NoGradleModel)
}

func (r *runner) firCheckRider() func(jarPath string, sourceDirs, classpath []string, target firchecks.CompileTarget) *oracle.CheckRider {
	prefetch := firchecks.NewPrefetch(r.firPassOptions(pipeline.ParseResult{KotlinPaths: r.files}))
	if prefetch == nil {
		return nil
	}
	r.productionFIRChecker().Prefetch = prefetch
	return func(jarPath string, sourceDirs, classpath []string, target firchecks.CompileTarget) *oracle.CheckRider {
		rider := prefetch.Rider(jarPath, sourceDirs, classpath, target)
		if rider == nil && *r.f.Verbose {
			fmt.Fprintf(os.Stderr, "verbose: fir check: the oracle compiles in another context; the pass compiles on its own\n")
		}
		return rider
	}
}

// applyBaselinesAndDiff handles --create-baseline, --baseline-audit,
// --baseline filtering, --diff/--delta filtering, and --remove-dead-code in the
// same order as the main scan flow.
//
// Returns (handled=true, code) when the run should terminate early.
func (r *runner) applyBaselinesAndDiff() (handled bool, code int) {
	r.tracker.TrackVoid("applyBaselinesAndDiff", func() {
		if *r.f.CreateBaseline != "" {
			if err := scanner.WriteBaselineColumns(*r.f.CreateBaseline, r.allColumns, r.basePath); err != nil {
				fmt.Fprintf(os.Stderr, "error: failed to write baseline: %v\n", err)
				handled, code = true, 2
				return
			}
			if !*r.f.Quiet {
				fmt.Fprintf(os.Stderr, "info: Created baseline with %d issue(s) at %s\n", r.allColumns.Len(), *r.f.CreateBaseline)
			}
			handled, code = true, 0
			return
		}

		if *r.f.BaselineAudit {
			baselinePath, err := ResolveBaselineAuditPath(*r.f.Baseline, r.paths)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				handled, code = true, 2
				return
			}
			baseline, err := scanner.LoadBaseline(baselinePath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: failed to load baseline: %v\n", err)
				handled, code = true, 2
				return
			}
			handled, code = true, RunBaselineAuditColumns(r.allColumns, baseline, baselinePath, r.basePath, r.paths, r.effectiveFormat)
			return
		}

		if *r.f.Baseline != "" {
			baseline, err := scanner.LoadBaseline(*r.f.Baseline)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: failed to load baseline: %v\n", err)
				handled, code = true, 2
				return
			}
			beforeCount := r.allColumns.Len()
			filtered := scanner.FilterColumnsByBaseline(r.allColumns, baseline, r.basePath)
			r.allColumns = &filtered
			suppressed := beforeCount - r.allColumns.Len()
			r.baselineSuppressed = &suppressed
			if *r.f.Verbose {
				fmt.Fprintf(os.Stderr, "verbose: Baseline suppressed %d of %d findings\n",
					suppressed, beforeCount)
			}
		}

		if *r.f.Diff != "" {
			r.applyDiffFilter(*r.f.Diff)
		}

		if *r.f.Delta != "" {
			if h, c := r.applyDeltaFilter(*r.f.Delta); h {
				handled, code = true, c
				return
			}
		}

		if *r.f.RemoveDeadCode {
			handled, code = true, RunDeadCodeRemovalColumns(r.allColumns, r.effectiveFormat, *r.f.DryRun, *r.f.FixSuffix)
			return
		}
		handled, code = false, 0
	})
	return handled, code
}

func (r *runner) applyDiffFilter(diff string) {
	changedFiles, err := getChangedFiles(diff, r.paths, r.untrackedUnderScanPaths)
	if err != nil {
		if *r.f.Verbose {
			fmt.Fprintf(os.Stderr, "verbose: git diff failed: %v (showing all findings)\n", err)
		}
		return
	}
	beforeCount := r.allColumns.Len()
	filtered := scanner.FilterColumnsByFilePaths(r.allColumns, changedFiles)
	r.allColumns = &filtered
	if *r.f.Verbose {
		fmt.Fprintf(os.Stderr, "verbose: --diff %s filtered %d → %d findings (file-level)\n",
			diff, beforeCount, r.allColumns.Len())
	}
	changedLines, err := getChangedLineIntervals(diff, r.paths, r.untrackedUnderScanPaths)
	if err != nil {
		if *r.f.Verbose {
			fmt.Fprintf(os.Stderr, "verbose: git diff hunk parse failed: %v (using file-level filter)\n", err)
		}
		return
	}
	fileLevelCount := r.allColumns.Len()
	filtered2 := filterColumnsByChangedLines(r.allColumns, changedLines)
	r.allColumns = &filtered2
	if *r.f.Verbose {
		fmt.Fprintf(os.Stderr, "verbose: --diff %s filtered %d → %d findings (line-level)\n",
			diff, fileLevelCount, r.allColumns.Len())
	}
}

func (r *runner) applyDeltaFilter(delta string) (handled bool, code int) {
	if *r.f.Baseline != "" {
		fmt.Fprintln(os.Stderr, "error: --delta and --baseline are mutually exclusive")
		return true, 2
	}
	beforeCount := r.allColumns.Len()
	filtered, err := r.filterColumnsByDelta(delta)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: --delta %s: %v\n", delta, err)
		return true, 2
	}
	r.allColumns = &filtered
	if *r.f.Verbose {
		fmt.Fprintf(os.Stderr, "verbose: --delta %s filtered %d → %d new findings\n",
			delta, beforeCount, r.allColumns.Len())
	}
	return false, 0
}

// runFixup runs FixupPhase when --fix or --dry-run is set, prints the
// human-readable result lines, and short-circuits when --fix was used
// alone with no explicit output format.
//
// Returns (handled=true, code) when the run should terminate early.
func (r *runner) runFixup() (handled bool, code int) {
	if !*r.f.Fix && !*r.f.DryRun {
		return false, 0
	}
	r.tracker.TrackVoid("fixup", func() {
		fixRes, _ := (pipeline.FixupPhase{}).Run(context.Background(), pipeline.FixupInput{
			CrossFileResult: pipeline.CrossFileResult{
				DispatchResult: pipeline.DispatchResult{
					Findings: *r.allColumns,
				},
			},
			Apply:         *r.f.Fix && !*r.f.DryRun,
			ApplyBinary:   *r.f.FixBinary,
			Suffix:        *r.f.FixSuffix,
			MaxFixLevel:   r.maxFixLevel,
			DryRunBinary:  *r.f.DryRun,
			CountOnly:     *r.f.DryRun,
			OnlyFindingID: *r.f.FixFindingID,
		})
		postColumns := fixRes.Findings
		r.allColumns = &postColumns

		r.printFixupResult(fixRes)
		r.printBinaryFixResult(fixRes)

		if *r.f.Output == "" && r.effectiveFormat == "json" && *r.f.Report == "" && len(r.f.Reports) == 0 && *r.f.Fix {
			if r.allColumns.Len()-fixRes.FixableCount > 0 {
				if !*r.f.Quiet {
					fmt.Fprintf(os.Stderr, "info: %d unfixable issue(s) remain.\n", r.allColumns.Len()-fixRes.FixableCount)
				}
				handled, code = true, 1
				return
			}
			handled, code = true, 0
			return
		}
		handled, code = false, 0
	})
	return handled, code
}

// openOutputWriter opens the -o output file (or returns os.Stdout) and
// stashes it on the runner. The scan flow flushes caches once before opening
// output and once after.
func (r *runner) openOutputWriter() (int, error) {
	var openErr error
	r.tracker.TrackVoid("openOutputWriter", func() {
		for _, target := range r.f.Reports {
			report := openReport{format: target.Format}
			if report.atomic = openAtomicOutput(target.Path); report.atomic != nil {
				report.file = report.atomic.file
			} else if report.file, openErr = os.Create(target.Path); openErr != nil {
				return
			}
			r.reports = append(r.reports, report)
		}
		if r.f.skipPrimary {
			return
		}
		if *r.f.Output != "" {
			var w *os.File
			if r.outAtomic = openAtomicOutput(*r.f.Output); r.outAtomic != nil {
				r.w = r.outAtomic.file
				return
			}
			w, openErr = os.Create(*r.f.Output)
			if openErr != nil {
				return
			}
			r.w = w
			return
		}
		r.w = os.Stdout
	})
	if openErr != nil {
		// Discard the report files staged before the failing one.
		r.closeReports(2)
		fmt.Fprintf(os.Stderr, "error: %v\n", openErr)
		return 2, openErr
	}
	return 0, nil
}

// primaryWriter is the stdout or -o writer, nil when only --report
// FORMAT=PATH files are written.
func (r *runner) primaryWriter() io.Writer {
	if r.w == nil {
		return nil
	}
	return r.w
}

func (r *runner) reportWriters() []pipeline.ReportWriter {
	var out []pipeline.ReportWriter
	for _, report := range r.reports {
		out = append(out, pipeline.ReportWriter{Format: report.format, Writer: report.file})
	}
	return out
}

// closeReports publishes (or, for exit code 2, discards) every staged
// --report file, like the -o report, and folds close errors into the exit
// code.
func (r *runner) closeReports(exitCode int) int {
	final := exitCode
	for _, report := range r.reports {
		if report.atomic != nil {
			final = finalizeOutputClose(finishCloser{report.atomic, exitCode}, os.Stderr, final)
		} else {
			final = finalizeOutputClose(report.file, os.Stderr, final)
		}
	}
	r.reports = nil
	return final
}

// recordTotalTimingAndStopProfiles records the "total" wall-clock entry,
// stops the CPU profile, writes the heap profile (if --memprofile), and
// emits the diagnostic perf-reporting lines that surface oracle and
// content-hash memo hit-rates when --perf is on.
func (r *runner) recordTotalTimingAndStopProfiles() {
	perf.AddEntry(r.tracker, "total", time.Since(r.start))
	stopCPUProfile(r.cpuProfileFile)
	r.cpuProfileFile = nil // close() must not stop again

	writeMemProfile(*r.f.MemProfile, os.Stderr)

	if *r.f.Perf {
		reportOracleLookupStats(os.Stderr, r.resolver)
		reportContentHashMemoStats(os.Stderr)
	}
}

// outputPhase wires the Findings columns through OutputPhase, after first
// short-circuiting --sample-rule and --rule-audit.
func (r *runner) outputPhase() int {
	perfSnap := capturePerfSnapshot(*r.f.Perf, r.tracker, resolveParseCacheCap(*r.f.ParseCacheCapMB, r.cfg))

	if handled, code := runSampleRuleShortCircuit(r.allColumns, sampleRuleOpts{
		Rule:         *r.f.SampleRule,
		Count:        *r.f.SampleCount,
		ContextLines: *r.f.SampleContext,
		BasePath:     r.basePath,
	}); handled {
		return code
	}
	if handled, code := runRuleAuditShortCircuit(r.allColumns, *r.f.RuleAudit, RuleAuditOpts{
		MinFindings:    *r.f.RuleAuditMin,
		DetailRules:    *r.f.RuleAuditDetails,
		SamplesPerRule: *r.f.RuleAuditSamples,
		SampleContext:  *r.f.RuleAuditContext,
		ClusterFilter:  *r.f.RuleAuditCluster,
		Targets:        r.paths,
		Format:         r.effectiveFormat,
	}); handled {
		return code
	}

	warningsAsErrors := *r.f.WarningsAsErrors || r.cfg.GetTopLevelBool("warningsAsErrors", false)
	outRes, outErr := (pipeline.OutputPhase{}).Run(context.Background(), pipeline.OutputInput{
		FixupResult: pipeline.FixupResult{
			CrossFileResult: pipeline.CrossFileResult{
				DispatchResult: pipeline.DispatchResult{
					IndexResult: pipeline.IndexResult{
						ParseResult: pipeline.ParseResult{
							KotlinFiles: r.parsedFiles,
							JavaFiles:   r.outputJavaFiles,
							Paths:       r.paths,
							ActiveRules: r.activeRules,
						},
					},
					Findings: *r.allColumns,
				},
			},
		},
		Writer:             r.primaryWriter(),
		Reports:            r.reportWriters(),
		BaselineSuppressed: r.baselineSuppressed,
		FirDegraded:        r.currentFirDegraded(),
		FirCoverage:        r.firCoverage,
		GradleProjects:     pipeline.GradleProjectIndex(*r.f.GradleModel, *r.f.NoGradleModel, firstScanPath(r.paths), nil),
		Format:             r.effectiveFormat,
		BasePath:           r.basePath,
		AbsolutePaths:      *r.f.AbsolutePaths,
		StartTime:          r.start,
		Version:            Version,
		ExperimentNames:    experiment.Current().Names(),
		JSONCompact:        *r.f.Output != "",
		Reproducible:       *r.f.Reproducible,
		PerfTimings:        perfSnap.Timings,
		PerfRuleStats:      r.perfRuleStats,
		CacheStats:         r.cacheStats,
		Caches:             perfSnap.Caches,
		CacheBudget:        perfSnap.Budget,
		WarningsAsErrors:   warningsAsErrors,
		MinConfidence:      *r.f.MinConfidence,
	})
	if outErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", outErr)
		return 2
	}
	finalColumns := outRes.FinalFindings
	r.allColumns = &finalColumns

	if d := r.currentFirDegraded(); d != nil && *r.f.FailOnDegraded {
		fmt.Fprintf(os.Stderr, "error: %s\n", degradedMessage(d))
		return 2
	}
	if code := reportFirCoverage(os.Stderr, r.f, r.firCoverage, r.currentFirDegraded() != nil); code != 0 {
		return code
	}
	return finalScanExit(os.Stderr, r.allColumns.Len(), time.Since(r.start), *r.f.Quiet)
}

// firstScanPath is the path a scan discovers its Gradle model from, as the
// pipeline's index phase does.
func firstScanPath(paths []string) string {
	if len(paths) == 0 {
		return "."
	}
	return paths[0]
}

// prModeFiles returns the changed Kotlin files a --diff or --delta scan
// analyzes with FIR and the type oracle, compiling only their modules (PR
// mode, #1660), or nil when PR mode is off: no --diff, --delta or --pr-files,
// --no-pr-mode, or a failed git diff (which the findings filter reports).
// Every other file keeps Go's verdict: --diff drops its findings anyway, and
// --delta's base scan gets the same list (--pr-files), so both sides judge an
// unchanged file alike. A non-nil empty list analyzes none.
func (r *runner) prModeFiles() []string {
	if *r.f.NoPRMode {
		return nil
	}
	var changed map[string]bool
	var err error
	switch {
	case *r.f.Diff != "":
		changed, err = getChangedFiles(*r.f.Diff, r.paths, r.untrackedUnderScanPaths)
	case *r.f.Delta != "":
		changed, err = getChangedFiles(*r.f.Delta, r.paths, r.untrackedUnderScanPaths)
	case *r.f.PRFiles != "":
		changed, err = readPRFileList(*r.f.PRFiles)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	files := []string{}
	for _, path := range r.files {
		// getChangedFiles spells paths absolutely; compare in that spelling and
		// keep the scan's own (absoluteScanPaths already makes it absolute).
		abs, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		if changed[filepath.Clean(abs)] {
			files = append(files, path)
		}
	}
	return files
}
