package scan

import (
	"flag"
	"fmt"
	"io"

	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/sysres"
)

// scanFlags bundles every CLI flag the scan default verb declares.
// Pulled out of Run so the 80-line block of flag.Bool/String/Int calls
// has one named owner; downstream readers see the runner's flag dependencies
// as a single typed field instead of 60+ closed-over local variables.
//
// The struct holds pointers (not the post-Parse values) so registerScanFlags
// can be called once on a fresh FlagSet and the same struct can be shared
// with every helper that historically read *flagPointer.
type scanFlags struct {
	Format *string
	Report *string
	// Reports are the --report FORMAT=PATH files, all written from one run.
	Reports []reportTarget
	// skipPrimary is set when only --report FORMAT=PATH files were asked
	// for: stdout (or -o) then gets no report.
	skipPrimary           bool
	Perf                  *bool
	PerfRules             *bool
	CPUProfile            *string
	MemProfile            *string
	ProfileDispatch       *bool
	IncludeGenerated      *bool
	Output                *string
	Jobs                  *int
	Quiet                 *bool
	Verbose               *bool
	Fix                   *bool
	FixSuffix             *string
	FixLevel              *string
	FixFindingID          *string
	DryRun                *bool
	AllRules              *bool
	Experimental          *bool
	Maturity              *string
	Strict                *bool
	Baseline              *string
	CreateBaseline        *string
	DetektConfig          *string
	NoDetektConfig        *bool
	BasePath              *string
	AbsolutePaths         *bool
	EditorConfig          *bool
	Version               *bool
	NoCache               *bool
	NoParseCache          *bool
	ParseCacheCapMB       *int
	NoResourceCache       *bool
	ClearCache            *bool
	NoMatrixCache         *bool
	ClearMatrixCache      *bool
	CacheDir              *string
	StoreDir              *string
	Config                *string
	List                  *bool
	ListRulesCWE          *string
	NoTypeInfer           *bool
	ValidateConfig        *bool
	GenerateSchema        *bool
	InputTypes            *string
	OutputTypes           *string
	DumpOracleDiagnostics *bool
	NoTypeOracle          *bool
	OracleBackend         *string
	NoCacheOracle         *bool
	GradleModel           *string
	NoGradleModel         *bool
	ModuleGraphModel      *string
	// BaseModuleGraphModel is --base-module-graph-model: the base revision's
	// module graph model for --delta's base-ref scan.
	BaseModuleGraphModel *string
	GradleProjectOutputs *string
	// GeneratedSrcjars are --generated-srcjar archives: generated sources
	// compiled as FIR and oracle context and never reported on.
	GeneratedSrcjars         *clishared.MultiString
	modelClasspath           []string
	projectOutputs           map[string][]string
	modelSourceDirs          []string
	modelGeneratedSourceDirs []string
	modelJvmTarget           string
	// modelKotlin is the effective Kotlin compiler settings of the Gradle model
	// (zero when there is no model: the embedded compiler defaults apply).
	modelKotlin              gradlemodel.KotlinSettings
	firPreflightPassed       bool
	firDegraded              *output.FirDegraded
	FailOnDegraded           *bool
	MinFirCoverage           *float64
	KeepUnverified           *bool
	MinSdk                   *int
	TargetSdk                *int
	NoCrossFileCache         *bool
	CustomRuleJars           *string
	Daemon                   *bool
	NoOracleFilter           *bool
	OracleFilterFingerprint  *bool
	Fir                      *bool
	NoFir                    *bool
	NoFirDaemon              *bool
	FixBinary                *bool
	WarningsAsErrors         *bool
	MinConfidence            *float64
	Completions              *string
	Init                     *bool
	Doctor                   *bool
	RemoveDeadCode           *bool
	Diff                     *string
	NoPRMode                 *bool
	Delta                    *string
	PRFiles                  *string
	DisableRules             *string
	DisableRelated           *bool
	EnableRules              *string
	MaxCost                  *string
	OnlyScope                *string
	Reproducible             *bool
	ExcludeScope             *string
	Experiment               *string
	ExperimentOff            *string
	ListExperiments          *bool
	ExperimentCandidates     *string
	ExperimentIntent         *string
	ExperimentMatrix         *string
	ExperimentRuns           *int
	ExperimentTargets        *string
	PromoteExperiment        *string
	DeprecateExperiment      *string
	NewExperiment            *string
	NewExperimentDescription *string
	NewExperimentIntent      *string
	NewExperimentTargetRules *string
	NewExperimentWireFile    *string
	SampleRule               *string
	SampleCount              *int
	SampleContext            *int
	RuleAudit                *bool
	RuleAuditMin             *int
	RuleAuditDetails         *int
	RuleAuditSamples         *int
	RuleAuditContext         *int
	RuleAuditCluster         *string
	BaselineAudit            *bool
	Depth                    *string
	NoDaemon                 *bool
	DaemonSocket             *string
}

// registerScanFlags declares every scan-verb flag against fs and returns a
// scanFlags struct holding pointers into fs's storage. Behavior matches the
// original inline declarations in Run bit-for-bit: same defaults, same
// usage strings, same flag names (including aliases like --format).
//
// fs is typically flag.CommandLine when called from Run, but tests can
// pass a fresh FlagSet to introspect defaults without polluting global state.
func registerScanFlags(fs *flag.FlagSet) *scanFlags {
	f := &scanFlags{}
	f.Format = fs.String("f", "json", "Output format: json, plain, sarif, checkstyle (default json; plain when stdout is a terminal and no -o file is set)")
	fs.StringVar(f.Format, "format", "json", "Alias for -f")
	f.Report = new(string)
	fs.Var(&reportFlag{format: f.Report, targets: &f.Reports}, "report", "Report format: json, plain, sarif, checkstyle (alias for -f, takes precedence); or FORMAT=PATH, repeatable, to write each report file from the same analysis run (stdout then gets no report unless -f, --format or -o is given)")
	f.Perf = fs.Bool("perf", false, "Include performance timing in output")
	f.Reproducible = fs.Bool("reproducible", false, "Omit run-dependent JSON fields (durationMs is 0; no cache statistics or perf timings) so the same inputs give byte-identical output")
	f.PerfRules = fs.Bool("perf-rules", false, "Include per-rule execution ranking in JSON output and stderr table (implies --perf)")
	f.CPUProfile = fs.String("cpuprofile", "", "Write CPU profile to file (in daemon mode profiles the daemon process; pair with --no-daemon to profile the short-lived CLI)")
	f.MemProfile = fs.String("memprofile", "", "Write memory profile to file (in daemon mode profiles the daemon process; pair with --no-daemon to profile the short-lived CLI)")
	f.ProfileDispatch = fs.Bool("profile-dispatch", false, "Debug: emit per-file dispatch timing distribution to stderr (works in both daemon and in-process modes)")
	f.IncludeGenerated = fs.Bool("include-generated", false, "Include files under */generated/* directories (default: skipped, not user-maintained code)")
	f.Output = fs.String("o", "", "Write output to file")
	f.Jobs = fs.Int("j", sysres.CPUs(), "Number of parallel jobs (default GOMAXPROCS, which follows a Linux cgroup CPU quota)")
	f.Quiet = fs.Bool("q", false, "Only print findings")
	f.Verbose = fs.Bool("v", false, "Verbose output")
	f.Fix = fs.Bool("fix", false, "Apply auto-fixes to files")
	f.FixSuffix = fs.String("fix-suffix", "", "Write fixed files with this suffix instead of editing in place (e.g., '.new')")
	f.FixLevel = fs.String("fix-level", "idiomatic", "Maximum fix level: cosmetic, idiomatic, semantic")
	f.FixFindingID = fs.String("finding-id", "", "With --fix: restrict fix application to a single finding id (<rule>:<file>:<line>:<col>)")
	f.DryRun = fs.Bool("dry-run", false, "Show what --fix would change without modifying files")
	f.AllRules = fs.Bool("all-rules", false, "Enable all rules including opt-in")
	f.Experimental = fs.Bool("experimental", false, "Enable rules whose Maturity is experimental (does not enable deprecated rules)")
	fs.BoolVar(f.Experimental, "enable-experimental", false, "Alias for --experimental")
	f.Maturity = fs.String("maturity", "", "With --list-rules: filter to rules whose Maturity matches (stable, experimental, or deprecated)")
	f.Strict = fs.Bool("strict", false, "Strict preset: exclude rules declared NoisinessNoisy. Combine with config strict: true.")
	f.Baseline = fs.String("baseline", "", "Baseline file to suppress known issues (XML or JSON)")
	f.DetektConfig = fs.String("detekt-config", "", "Import this detekt.yml under krit.yml (default: auto-discover config/detekt/detekt.yml, detekt.yml, .detekt.yml)")
	f.NoDetektConfig = fs.Bool("no-detekt-config", false, "Do not import a detekt config, even when one is auto-discoverable")
	f.CreateBaseline = fs.String("create-baseline", "", "Create a baseline file from current findings")
	f.AbsolutePaths = fs.Bool("absolute-paths", false, "Report finding file paths as absolute (default: relative to --base-path, using forward slashes)")
	f.BasePath = fs.String("base-path", "", "Base path that reported file paths and baseline IDs are relative to (default: first scan path)")
	f.EditorConfig = fs.Bool("enable-editorconfig", false, "Read .editorconfig for max_line_length, indent_size, etc. Runs in-process")
	f.Version = fs.Bool("version", false, "Print version")
	f.NoCache = fs.Bool("no-cache", false, "Disable every cache that can change findings: incremental analysis, cross-file index and findings, findings bundle, Android findings, resource index, file walk, tracked files, type index, library profile, oracle and FIR check caches (none is read or written). In process, the content-keyed parse cache and the content-hash memo stay on; when a change affects parsing, the grammar or tree repair, the cold baseline is --no-daemon --no-cache --no-parse-cache")
	f.NoParseCache = fs.Bool("no-parse-cache", false, "Disable the on-disk tree-sitter parse cache: every file not replayed from the findings or analysis cache is parsed (a daemon-delegated scan also skips the daemon's in-memory parsed trees)")
	f.ParseCacheCapMB = fs.Int("parse-cache-cap-mb", 0, "Size cap in MB for .krit/parse-cache/ (0 = use config or default 1024; negative = unlimited). Runs in-process")
	f.NoResourceCache = fs.Bool("no-resource-cache", false, "Disable the on-disk Android values-XML ResourceIndex cache (forces re-parse of every values XML file)")
	f.ClearCache = fs.Bool("clear-cache", false, "Delete all on-disk caches (incremental, parse) and exit")
	f.NoMatrixCache = fs.Bool("no-matrix-cache", false, "Disable the experiment-matrix baseline cache (no read, no write)")
	f.ClearMatrixCache = fs.Bool("clear-matrix-cache", false, "Delete the experiment-matrix baseline cache and exit")
	f.CacheDir = fs.String("cache-dir", "", "Override incremental cache directory (default: <repo>/.krit/cache). Runs in-process")
	f.StoreDir = fs.String("store-dir", "", "Unified store directory (enables store-backed incremental cache; default: .krit/store when present). Runs in-process")
	f.Config = fs.String("config", "", "Path to YAML config file (default: auto-detect krit.yml or .krit.yml)")
	f.List = fs.Bool("list-rules", false, "List all rules (add -v to show fixable)")
	f.ListRulesCWE = fs.String("cwe", "", "Filter --list-rules by taxonomy ID (CWE/OWASP/SEI-CERT/MITRE; case-insensitive)")
	f.NoTypeInfer = fs.Bool("no-type-inference", false, "Deprecated alias of --no-type-oracle: turns off only the type oracle; source-level type inference still runs (#1973)")
	f.ValidateConfig = fs.Bool("validate-config", false, "Validate config file and exit")
	f.GenerateSchema = fs.Bool("generate-schema", false, "Print JSON Schema for krit.yml to stdout")
	f.InputTypes = fs.String("input-types", "", "Load pre-built type oracle JSON (skip JVM invocation)")
	f.OutputTypes = fs.String("output-types", "", "Run the krit-fir type oracle and write oracle JSON to this path, then exit")
	f.DumpOracleDiagnostics = fs.Bool("dump-oracle-diagnostics", false, "Print retained Kotlin compiler diagnostics as JSON, then exit")
	f.NoTypeOracle = fs.Bool("no-type-oracle", false, "Skip the JVM type oracle entirely (faster, less precise); source-level type inference still runs")
	f.OracleBackend = fs.String("oracle-backend", "", "Type oracle backend; only 'fir' (krit-fir) is supported. Overrides the oracle.backend value in krit.yml.")
	f.NoCacheOracle = fs.Bool("no-cache-oracle", false, "Disable the on-disk incremental oracle cache (forces a full JVM run)")
	f.GradleModel = fs.String("gradle-model", "", "Read exported Gradle model from DIR (overrides --no-gradle-model)")
	f.NoGradleModel = fs.Bool("no-gradle-model", false, "Disable automatic Gradle model discovery")
	f.ModuleGraphModel = fs.String("module-graph-model", "", "Read the module graph of module-aware rules from FILE, a krit model of Bazel targets with their source files, deps and exports (krit_project_report writes it), instead of discovering modules from build files. Runs in-process")
	f.BaseModuleGraphModel = fs.String("base-module-graph-model", "", "With --delta and --module-graph-model, the base-ref scan reads its module graph from FILE, the model of the base revision's targets, instead of this checkout's, so a finding the change causes by removing a deps edge or moving files between targets is reported as new")
	f.GeneratedSrcjars = &clishared.MultiString{}
	fs.Var(f.GeneratedSrcjars, "generated-srcjar", "Generated-source jar (.srcjar, e.g. KSP, kapt, Wire, SQLDelight or view-binding output) compiled as FIR and type-oracle context, never reported on; repeatable")
	f.GradleProjectOutputs = fs.String("gradle-project-outputs", "", "Read built outputs of Gradle project dependencies from FILE (JSON, written by the Gradle plugin); those projects resolve from their outputs instead of being compiled from source")
	f.NoCrossFileCache = fs.Bool("no-cross-file-cache", false, "Disable the on-disk cross-file index cache (forces a full crossFileAnalysis rebuild). Runs in-process unless --no-cache is set")
	f.CustomRuleJars = fs.String("custom-rule-jars", "", "Comma-separated Kotlin custom-rule jars to load through the krit-fir daemon (experimental)")
	f.Daemon = fs.Bool("daemon", false, "Use long-lived krit-fir oracle daemon instead of one-shot invocation")
	f.NoOracleFilter = fs.Bool("no-oracle-filter", false, "Disable the rule-classification oracle filter (feeds every file to the type oracle, matching the pre-filter baseline; used to validate findings-equivalence). Runs in-process")
	f.OracleFilterFingerprint = fs.Bool("oracle-filter-fingerprint", false, "Compute the oracle filter input-set fingerprint for the given paths and print JSON to stdout; exits without running rules. Used by the CI drift gate.")
	f.Fir = fs.Bool("fir", true, "Enable FIR checker pass (krit-fir JVM subprocess; default on)")
	f.NoFir = fs.Bool("no-fir", false, "Disable the default-on FIR checker pass")
	f.FailOnDegraded = fs.Bool("fail-on-degraded", false, "Exit 2 when the FIR pass is unavailable or fails instead of falling back to Go rules with a warning")
	f.KeepUnverified = fs.Bool("keep-unverified", false, "With --fir, report the Go findings of FIR-required rules (fir.requireAuthoritativeRules) in files FIR could not compile instead of withholding them, marked unverified (JSON \"verification\", SARIF properties.unverified) with their confidence halved")
	f.MinFirCoverage = fs.Float64("min-fir-coverage", 0, "Exit 2, like --fail-on-degraded, when FIR analyzed less than this share (0-1) of the files it checked, e.g. 0.8; a scan whose FIR pass did not run fails too")
	f.MinSdk = fs.Int("min-sdk", 0, "Android minSdk of files whose own build.gradle(.kts) or AndroidManifest.xml (in their directory or above) declares none, e.g. a Bazel android_binary's manifest_values; 0 = unknown. Runs in-process")
	f.TargetSdk = fs.Int("target-sdk", 0, "Android targetSdk of files whose own build file or manifest declares none, as --min-sdk; 0 = unknown. Runs in-process")
	f.NoFirDaemon = fs.Bool("no-fir-daemon", false, "Run the FIR checker and type-oracle cache misses one-shot; with --no-daemon, no krit-fir daemon outlives the scan (useful for hermetic CI runners)")
	f.FixBinary = fs.Bool("fix-binary", false, "Apply binary file fixes (image conversion, optimization, file operations)")
	f.WarningsAsErrors = fs.Bool("warnings-as-errors", false, "Treat warnings as errors (exit code 1)")
	f.MinConfidence = fs.Float64("min-confidence", 0, "Minimum confidence (0.0-1.0) for findings to be reported; 0 keeps all. Rules that don't set confidence are treated as 0 and dropped when this flag is > 0.")
	f.Completions = fs.String("completions", "", "Print shell completions (bash, zsh, fish)")
	f.Init = fs.Bool("init", false, "Generate a starter krit.yml config file")
	f.Doctor = fs.Bool("doctor", false, "Check environment: Java, config, tools")
	f.RemoveDeadCode = fs.Bool("remove-dead-code", false, "Bulk-remove directly fixable dead code findings; pair with --dry-run to preview")
	f.Diff = fs.String("diff", "", "Only report findings in files changed since git ref (e.g., HEAD~1, main, origin/main)")
	f.NoPRMode = fs.Bool("no-pr-mode", false, "With --diff or --delta, run FIR and the type oracle over the whole repository instead of compiling only the modules of the changed files (PR mode)")
	f.Delta = fs.String("delta", "", "Only fail/report findings newly introduced since git ref (e.g., main, origin/main)")
	f.PRFiles = fs.String("pr-files", "", "Internal (--delta's base-ref scan): run PR mode over the absolute paths listed one per line in FILE")
	f.DisableRules = fs.String("disable-rules", "", "Comma-separated rules to disable (e.g., MagicNumber,MaxLineLength)")
	f.DisableRelated = fs.Bool("disable-related", false, "Also disable every rule listed in the RelatedRules metadata of each --disable-rules entry (non-transitive: only one hop is followed).")
	f.EnableRules = fs.String("enable-rules", "", "Comma-separated rules to enable (overrides config)")
	f.MaxCost = fs.String("max-cost", "", "Maximum rule weight class to run: trivial, line, ast (fast), crossfile (balanced), oracle, fir (thorough). Filters the active rule set so higher-cost rules are skipped.")
	f.OnlyScope = fs.String("only-scope", "", "Run only rules in these comma-separated scopes: file (per-file rules), project (cross-file, module, Android and Gradle rules), or a dispatcher scope such as cross-file or line-pass")
	f.ExcludeScope = fs.String("exclude-scope", "", "Skip rules in these comma-separated scopes (same values as --only-scope)")
	f.Experiment = fs.String("experiment", "", "Comma-separated experiment feature flags to enable. Runs in-process")
	f.ExperimentOff = fs.String("experiment-off", "", "Comma-separated experiment feature flags to disable. Runs in-process")
	f.ListExperiments = fs.Bool("list-experiments", false, "List available experiment feature flags")
	f.ExperimentCandidates = fs.String("experiment-candidates", "", "Comma-separated experiment flags used as matrix candidates")
	f.ExperimentIntent = fs.String("experiment-intent", "", "Filter experiment candidates by intent (e.g. performance, fp-reduction, correctness)")
	f.ExperimentMatrix = fs.String("experiment-matrix", "", "Run an experiment matrix: baseline,singles,pairs,cumulative or explicit cases separated by ';' and '+'")
	f.ExperimentRuns = fs.Int("experiment-runs", 3, "Number of runs per experiment-matrix case; findings are intersected across runs for run-to-run stability filtering (pass 1 to disable)")
	f.ExperimentTargets = fs.String("experiment-targets", "", "Comma-separated repo targets to run matrix cases against separately")
	f.PromoteExperiment = fs.String("promote-experiment", "", "Promote NAME in internal/experiment/experiment.go to Status: \"promoted\" (rewrite + go build; revert on failure)")
	f.DeprecateExperiment = fs.String("deprecate-experiment", "", "Mark NAME in internal/experiment/experiment.go as Status: \"deprecated\" (rewrite + go build; revert on failure)")
	f.NewExperiment = fs.String("new-experiment", "", "Scaffold a new experiment: kebab-case name to register in the catalog")
	f.NewExperimentDescription = fs.String("new-experiment-description", "", "Scaffold: human-readable description for the new experiment")
	f.NewExperimentIntent = fs.String("new-experiment-intent", "fp-reduction", "Scaffold: experiment intent (fp-reduction or performance)")
	f.NewExperimentTargetRules = fs.String("new-experiment-target-rules", "", "Scaffold: comma-separated target rule names the new experiment gates")
	f.NewExperimentWireFile = fs.String("new-experiment-wire-file", "", "Scaffold: rule file (relative to repo root) where the experiment guard will be wired")
	f.SampleRule = fs.String("sample-rule", "", "Sample findings for a rule (suppresses normal output)")
	f.SampleCount = fs.Int("sample-count", 10, "Number of finding samples to print for --sample-rule")
	f.SampleContext = fs.Int("sample-context", 3, "Source context lines shown above/below each --sample-rule sample")
	f.RuleAudit = fs.Bool("rule-audit", false, "Print a prioritized per-rule audit of findings (count, existing experiment, sample) and exit")
	f.RuleAuditMin = fs.Int("rule-audit-min-findings", 1, "Minimum findings for a rule to appear in --rule-audit")
	f.RuleAuditDetails = fs.Int("rule-audit-details", 5, "Number of top unexperimented rules to print samples for in --rule-audit")
	f.RuleAuditSamples = fs.Int("rule-audit-samples", 2, "Samples per rule printed in the --rule-audit details section")
	f.RuleAuditContext = fs.Int("rule-audit-context", 2, "Source context lines above/below each --rule-audit sample")
	f.RuleAuditCluster = fs.String("rule-audit-cluster", "", "Filter --rule-audit to rules whose cluster label contains this substring (e.g. 'res/', 'manifest', 'kt')")
	f.BaselineAudit = fs.Bool("baseline-audit", false, "Audit a baseline file for dead entries and removed rules, then exit")
	f.Depth = fs.String("depth", "", "Analysis depth preset: fast (skip JVM oracle), balanced (default), thorough. Overrides krit.yml analysis.depth; individual --no-* flags still take precedence.")
	f.NoDaemon = fs.Bool("no-daemon", false, "Force in-process execution; do not contact the krit daemon even if a socket is reachable.")
	f.DaemonSocket = fs.String("daemon-socket", "", "Override the krit daemon socket path (default <repoRoot>/.krit/daemon.sock, or a short per-user temp path when that exceeds the unix socket length limit).")
	return f
}

// applyNoCache makes --no-cache imply the bypass flags of every other cache
// whose contents can change findings, so a --no-cache scan is the fresh
// baseline warm runs are checked against (#1818). The parse cache stores
// content-keyed trees and stays on.
func applyNoCache(f *scanFlags) {
	if f == nil || f.NoCache == nil || !*f.NoCache {
		return
	}
	*f.NoCrossFileCache = true
	*f.NoResourceCache = true
	*f.NoCacheOracle = true
}

// applyNoTypeInferenceAlias folds the deprecated --no-type-inference flag into
// --no-type-oracle, so every consumer (the findings-bundle key, the daemon
// request, delta re-launches) sees one spelling, and warns once on w (#1973).
func applyNoTypeInferenceAlias(f *scanFlags, w io.Writer) {
	if f == nil || f.NoTypeInfer == nil || !*f.NoTypeInfer {
		return
	}
	fmt.Fprintln(w, "warning: --no-type-inference is deprecated; use --no-type-oracle (it only turns off the type oracle)")
	*f.NoTypeOracle = true
}
