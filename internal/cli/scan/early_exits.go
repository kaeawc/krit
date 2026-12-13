package scan

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/experiment"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/jdk"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/schema"
	"github.com/kaeawc/krit/internal/store"
)

//go:embed completions
var completionsFS embed.FS

// completionsFilename maps a shell name to the embedded completion script
// path. Returns ok=false for unsupported shells.
func completionsFilename(shell string) (filename string, ok bool) {
	switch shell {
	case "bash":
		return "completions/krit.bash", true
	case "zsh":
		return "completions/krit.zsh", true
	case "fish":
		return "completions/krit.fish", true
	}
	return "", false
}

func runVersionFlag(versionFlag bool, version string) {
	if !versionFlag {
		return
	}
	fmt.Println("krit", version)
	os.Exit(0)
}

func runClearMatrixCacheFlag(clearMatrixCacheFlag bool) {
	if !clearMatrixCacheFlag {
		return
	}
	if err := ClearMatrixCache(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	fmt.Fprintln(os.Stderr, "info: Matrix baseline cache cleared.")
	os.Exit(0)
}

func runPromoteExperimentFlag(name string) {
	if name == "" {
		return
	}
	os.Exit(PromoteExperiment(name, experiment.StatusPromoted))
}

func runDeprecateExperimentFlag(name string) {
	if name == "" {
		return
	}
	os.Exit(PromoteExperiment(name, experiment.StatusDeprecated))
}

func runListExperimentsFlag(listExperimentsFlag bool, effectiveFormat, version string) {
	if !listExperimentsFlag {
		return
	}
	WriteListExperiments(os.Stdout, effectiveFormat, version)
	os.Exit(0)
}

// WriteListExperiments renders the --list-experiments output to w.
// Pulled out of runListExperimentsFlag so the daemon's
// list-experiments verb can capture stdout without going through
// os.Exit. Format is "plain" or "json"; anything else defaults to
// JSON to match the in-process behavior.
func WriteListExperiments(w io.Writer, effectiveFormat, version string) {
	if effectiveFormat == "plain" {
		fmt.Fprint(w, ListExperimentsLifecyclePlain())
		return
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(struct {
		Version     string                  `json:"version"`
		Experiments []experiment.Definition `json:"experiments"`
	}{
		Version:     version,
		Experiments: experiment.Definitions(),
	})
}

func runCompletionsFlag(shell string) {
	if shell == "" {
		return
	}
	filename, ok := completionsFilename(shell)
	if !ok {
		fmt.Fprintf(os.Stderr, "Unknown shell %q; supported: bash, zsh, fish\n", shell)
		os.Exit(1)
	}
	data, err := completionsFS.ReadFile(filename)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading completion script: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(string(data))
	os.Exit(0)
}

const initStarterConfig = `# Krit configuration — https://kaeawc.github.io/krit/configuration/
style:
  MagicNumber:
    excludes: ['**/test/**', '**/*Test.kt', '**/*Spec.kt']
    ignorePropertyDeclaration: true
    ignoreAnnotation: true
    ignoreEnums: true
    ignoreNumbers: ['-1', '0', '1', '2']
  MaxLineLength:
    maxLineLength: 120
    excludeCommentStatements: true
    excludes: ['**/test/**']
  ReturnCount:
    max: 3
    excludeGuardClauses: true
complexity:
  LongMethod:
    threshold: 60
  CyclomaticComplexMethod:
    allowedComplexity: 15
naming:
  FunctionNaming:
    ignoreAnnotated: ['Composable', 'Test']
potential-bugs:
  UnsafeCast:
    excludes: ['**/test/**']
`

func runInitFlag(initFlag bool) {
	if !initFlag {
		return
	}
	if err := ensureKritIgnored(".gitignore"); err != nil {
		fmt.Fprintf(os.Stderr, "Error updating .gitignore: %v\n", err)
		os.Exit(2)
	}
	for _, name := range config.Filenames {
		if _, err := os.Stat(name); err == nil {
			fmt.Fprintf(os.Stderr, "Config already exists: %s\n", name)
			os.Exit(0)
		}
	}
	if err := os.WriteFile("krit.yml", []byte(initStarterConfig), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing krit.yml: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("Created krit.yml with recommended defaults.")
	fmt.Println("Run 'krit .' to analyze your project.")
	os.Exit(0)
}

func runDoctorFlag(doctorFlag bool, version string) {
	if !doctorFlag {
		return
	}
	printDoctor(os.Stdout, version)
	os.Exit(0)
}

// printDoctor writes the --doctor report. Split from runDoctorFlag so tests
// can drive it without the os.Exit.
func printDoctor(w io.Writer, version string) {
	fmt.Fprintln(w, "krit doctor")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  krit version: %s\n", version)
	fmt.Fprintf(w, "  rules: %d registered (%d active by default)\n", len(api.Registry), countActiveV2(api.Registry))
	configFound := false
	for _, name := range config.Filenames {
		if _, err := os.Stat(name); err == nil {
			fmt.Fprintf(w, "  config: %s (found)\n", name)
			configFound = true
			break
		}
	}
	if !configFound {
		fmt.Fprintln(w, "  config: none (run --init to create)")
	}
	fmt.Fprintf(w, "  default config: %s\n", config.DefaultConfigSource())
	if javaPath, err := jdk.Java(); err == nil {
		fmt.Fprintf(w, "  java: %s\n", javaPath)
	} else {
		fmt.Fprintf(w, "  java: not found (optional — needed for type oracle): %v\n", err)
	}
	if javacPath, err := jdk.Javac(); err == nil {
		fmt.Fprintf(w, "  javac: %s (Java semantic facts available)\n", javacPath)
	} else {
		fmt.Fprintf(w, "  javac: not found (optional — needed for Java semantic facts): %v\n", err)
	}
	if cwebpPath, err := exec.LookPath("cwebp"); err == nil {
		fmt.Fprintf(w, "  cwebp: %s (WebP conversion available)\n", cwebpPath)
	} else {
		fmt.Fprintln(w, "  cwebp: not found (optional — needed for --fix-binary WebP)")
	}
	fmt.Fprintf(w, "  %s\n", oracleJarStatus(oracle.BackendFIR))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Everything looks good!")
}

// oracleJarStatus is the --doctor line for one oracle backend's jar: where it
// was found, or how a missing one gets installed.
func oracleJarStatus(b oracle.Backend) string {
	role := "optional"
	if b == oracle.DefaultBackend {
		role = "default oracle backend"
	}
	name := strings.TrimSuffix(b.JarName(), ".jar")
	if p := oracle.FindBackendJar(b, nil); p != "" {
		return fmt.Sprintf("%s: %s (%s)", name, p, role)
	}
	how := "auto-downloaded to ~/.krit/jars on first use in tagged releases"
	if !oracle.IsReleaseBuild() {
		how = fmt.Sprintf("dev build: cd tools/%s && ./gradlew shadowJar", name)
	}
	return fmt.Sprintf("%s: not found (%s; %s, or set %s)", name, role, how, b.JarEnvVar())
}

func runGenerateSchemaFlag(generateSchemaFlag bool) {
	if !generateSchemaFlag {
		return
	}
	metas := schema.CollectRuleMeta()
	s := schema.GenerateSchema(metas)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	os.Exit(0)
}

func runNewExperimentScaffoldFlag(opts NewExperimentOpts) {
	if opts.Name == "" {
		return
	}
	os.Exit(RunNewExperimentScaffold(opts))
}

func runValidateConfigFlag(validateConfigFlag bool, cfg *config.Config) {
	if !validateConfigFlag {
		return
	}
	os.Exit(ValidateConfigTo(os.Stderr, cfg))
}

// ValidateConfigTo runs --validate-config against cfg, writing every
// error/warning line to stderrW. Returns the process exit code (0 on
// success, 1 on validation errors). Pulled out of runValidateConfigFlag
// so the daemon's validate-config verb can capture stderr without
// going through os.Exit.
func ValidateConfigTo(stderrW io.Writer, cfg *config.Config) int {
	errs := schema.ValidateConfig(cfg)
	hasError := false
	for _, e := range errs {
		fmt.Fprintf(stderrW, "%s\n", e)
		if e.Level == "error" {
			hasError = true
		}
	}
	if hasError {
		fmt.Fprintf(stderrW, "info: Config validation failed with %d issue(s).\n", len(errs))
		return 1
	}
	if len(errs) > 0 {
		fmt.Fprintf(stderrW, "info: Config validation passed with %d warning(s).\n", len(errs))
	} else {
		fmt.Fprintf(stderrW, "info: Config validation passed.\n")
	}
	return 0
}

// listRulesSummary holds the aggregate counts emitted at the bottom of
// --list-rules output. Pulled out so the totals line can be unit-tested
// without driving stdout.
type listRulesSummary struct {
	Total   int
	Active  int
	Fixable int
}

// computeListRulesSummary tallies registered, default-active, and fixable rules.
func computeListRulesSummary(registry []*api.Rule) listRulesSummary {
	s := listRulesSummary{Total: len(registry)}
	for _, r := range registry {
		if rules.IsDefaultActive(r.ID) {
			s.Active++
		}
		if _, isFixable := rules.GetV2FixLevel(r); isFixable {
			s.Fixable++
		}
	}
	return s
}

func runListRulesFlag(listFlag, verboseFlag bool, maturityFilter, taxonomyID, format string, customRuleJars []string, paths []string) {
	if !listFlag {
		return
	}
	printListRules(os.Stdout, verboseFlag, maturityFilter, taxonomyID, format, customRuleJars, paths)
	os.Exit(0)
}

// printListRules writes the --list-rules output. Split from
// runListRulesFlag so tests can drive it without the os.Exit.
func printListRules(w io.Writer, verboseFlag bool, maturityFilter, taxonomyID, format string, customRuleJars []string, paths []string) {
	if code, ok := PrintListRules(w, os.Stderr, verboseFlag, maturityFilter, taxonomyID, format, customRuleJars, paths); !ok {
		os.Exit(code)
	}
}

// listRulesFormat is the --list-rules output format: "json" only when
// -f/--format json was passed explicitly, "" (the text table) otherwise.
// --format defaults to json for scans, so the default alone must not turn
// the human-readable listing into JSON.
func listRulesFormat(f *scanFlags, fs *flag.FlagSet) string {
	explicit := explicitFlagSet(fs)
	if (explicit["f"] || explicit["format"]) && *f.Format == "json" {
		return "json"
	}
	return ""
}

// ListedRule is one entry of `krit --list-rules --format json`. Editor and
// tooling integrations read it, so keep field names stable; add fields rather
// than renaming them.
type ListedRule struct {
	ID            string `json:"id"`
	Category      string `json:"category"`
	Severity      string `json:"severity"`
	DefaultActive bool   `json:"defaultActive"`
	Fixable       bool   `json:"fixable"`
	FixLevel      string `json:"fixLevel,omitempty"`
	Precision     string `json:"precision,omitempty"`
	Maturity      string `json:"maturity,omitempty"`
	Description   string `json:"description,omitempty"`
	// DocsURL is the rule's documentation page on the krit docs site.
	DocsURL string `json:"docsUrl,omitempty"`
	// Scripts is where the rule runs among Kotlin script (.kts) files: all,
	// standalone, gradle or none. See docs/kotlin-scripts.md.
	Scripts string `json:"scripts,omitempty"`
	// Scope is the rule's scope group, "file" or "project", as selected by
	// --only-scope and --exclude-scope.
	Scope  string `json:"scope,omitempty"`
	Plugin bool   `json:"plugin,omitempty"`
}

// ListedRules is the `krit --list-rules --format json` document.
type ListedRules struct {
	Rules []ListedRule `json:"rules"`
}

// PrintListRules is the no-exit form of printListRules: it writes the
// --list-rules output to stdoutW and any errors to stderrW, returning
// (exitCode, ok). ok=true means the listing rendered successfully and
// the caller can ignore exitCode; ok=false means stderrW received an
// error message and the caller should exit with exitCode.
//
// Exposed so the daemon's list-rules verb can capture both streams
// into MetaResult without going through os.Exit.
//
// format "json" writes a ListedRules document instead of the text table;
// the filters apply the same way and verboseFlag is ignored (every field
// is always present).
func PrintListRules(stdoutW, stderrW io.Writer, verboseFlag bool, maturityFilter, taxonomyID, format string, customRuleJars []string, paths []string) (int, bool) {
	maturityPtr, ok := parseListMaturity(stderrW, maturityFilter)
	if !ok {
		return 2, false
	}

	registry := api.Registry
	if maturityPtr != nil {
		registry = api.MaturityFilter(registry, *maturityPtr)
	}
	w := stdoutW

	var matcher api.TaxonomyMatcher
	taxonomyID = strings.TrimSpace(taxonomyID)
	if taxonomyID != "" {
		matcher = api.TaxonomyMatcher{IDs: []string{taxonomyID}}
	}
	if format == "json" {
		plugins := filterPluginRules(listPluginRuleDescriptors(customRuleJars, paths), taxonomyID != "", maturityPtr)
		return writeListRulesJSON(w, stderrW, registry, matcher, plugins)
	}
	if taxonomyID != "" {
		fmt.Fprintf(w, "Available rules (filtered by taxonomy ID %q):\n", taxonomyID)
	} else {
		fmt.Fprintln(w, "Available rules:")
	}
	fixable := 0
	active := 0
	for _, r := range registry {
		if len(matcher.IDs) > 0 && !matcher.Matches(r.Security) {
			continue
		}
		markers := ""
		if rules.IsDefaultActive(r.ID) {
			markers += "A"
			active++
		} else {
			markers += " "
		}
		if fixLvl, isFixable := rules.GetV2FixLevel(r); isFixable {
			markers += "F"
			fixable++
			if verboseFlag {
				fmt.Fprintf(w, "  %s %-40s [%-15s] %s (fix: %s, precision: %s, maturity: %s%s)\n", markers, r.ID, r.Category, string(r.Sev), fixLvl, rules.V2RulePrecision(r), r.Maturity, scriptsSuffix(r))
				if r.Description != "" {
					fmt.Fprintf(w, "    %s\n", r.Description)
				}
			} else {
				fmt.Fprintf(w, "  %s %-40s [%-15s] %s\n", markers, r.ID, r.Category, string(r.Sev))
			}
		} else {
			markers += " "
			if verboseFlag {
				fmt.Fprintf(w, "  %s %-40s [%-15s] %s (precision: %s, maturity: %s%s)\n", markers, r.ID, r.Category, string(r.Sev), rules.V2RulePrecision(r), r.Maturity, scriptsSuffix(r))
				if r.Description != "" {
					fmt.Fprintf(w, "    %s\n", r.Description)
				}
			} else {
				fmt.Fprintf(w, "  %s %-40s [%-15s] %s\n", markers, r.ID, r.Category, string(r.Sev))
			}
		}
	}
	pluginRules := filterPluginRules(listPluginRuleDescriptors(customRuleJars, paths), taxonomyID != "", maturityPtr)
	for _, r := range pluginRules {
		if verboseFlag {
			sdk := r.SDKVersion
			if sdk == "" {
				sdk = "unknown"
			}
			fmt.Fprintf(w, "  P  %-40s [%-15s] %s (plugin sdk: %s, maturity: %s)\n", r.RuleID, r.Category, r.Severity, sdk, r.Maturity)
		} else {
			fmt.Fprintf(w, "  P  %-40s [%-15s] %s\n", r.RuleID, r.Category, r.Severity)
		}
	}
	total := len(registry) + len(pluginRules)
	if len(pluginRules) > 0 {
		fmt.Fprintf(w, "\nTotal: %d rules (%d active by default, %d fixable, %d plugin)\n", total, active, fixable, len(pluginRules))
	} else {
		fmt.Fprintf(w, "\nTotal: %d rules (%d active by default, %d fixable)\n", total, active, fixable)
	}
	fmt.Fprintln(w, "A=active by default, F=fixable. Use -v for fix levels, --all-rules to enable all, --maturity to filter by lifecycle.")
	return 0, true
}

// scriptsSuffix is the verbose listing note for a rule that skips some Kotlin
// script (.kts) files; rules that run on every script add nothing.
func scriptsSuffix(r *api.Rule) string {
	if scope := rules.DescribeScriptScope(r); scope != "all" {
		return ", scripts: " + scope
	}
	return ""
}

// parseListMaturity parses the --maturity filter: nil when unset, and
// ok=false (after writing the error to stderrW) for an unknown value.
func parseListMaturity(stderrW io.Writer, maturityFilter string) (*api.Maturity, bool) {
	if maturityFilter == "" {
		return nil, true
	}
	m, ok := api.ParseMaturity(maturityFilter)
	if !ok {
		fmt.Fprintf(stderrW, "error: unknown --maturity value %q; valid: stable, experimental, deprecated\n", maturityFilter)
		return nil, false
	}
	return &m, true
}

// filterPluginRules applies the --list-rules filters to custom-rule plugin
// descriptors. Plugin descriptors carry no taxonomy data, so a taxonomy
// filter (--cwe) excludes them all; a maturity filter keeps those whose
// declared maturity matches.
func filterPluginRules(in []oracle.PluginRuleDescriptor, taxonomyFilter bool, maturity *api.Maturity) []oracle.PluginRuleDescriptor {
	if taxonomyFilter {
		return nil
	}
	if maturity == nil {
		return in
	}
	var out []oracle.PluginRuleDescriptor
	for _, r := range in {
		declared := r.Maturity
		if declared == "" {
			declared = "stable" // descriptors without a maturity are stable
		}
		if m, ok := api.ParseMaturity(declared); ok && m == *maturity {
			out = append(out, r)
		}
	}
	return out
}

// writeListRulesJSON writes the --list-rules --format json document for
// registry (after the taxonomy filter) and any plugin rules.
func writeListRulesJSON(w, stderrW io.Writer, registry []*api.Rule, matcher api.TaxonomyMatcher, pluginRules []oracle.PluginRuleDescriptor) (int, bool) {
	doc := ListedRules{Rules: make([]ListedRule, 0, len(registry)+len(pluginRules))}
	for _, r := range registry {
		if len(matcher.IDs) > 0 && !matcher.Matches(r.Security) {
			continue
		}
		entry := ListedRule{
			ID:            r.ID,
			Category:      r.Category,
			Severity:      string(r.Sev),
			DefaultActive: rules.DeclaredDefaultActive(r),
			Precision:     rules.V2RulePrecision(r).String(),
			Maturity:      r.Maturity.String(),
			Description:   r.Description,
			DocsURL:       api.RuleDocsURL(r),
			Scripts:       rules.DescribeScriptScope(r),
			Scope:         rules.ScopeGroup(r),
		}
		if lvl, ok := rules.GetV2FixLevel(r); ok {
			entry.Fixable = true
			entry.FixLevel = lvl.String()
		}
		doc.Rules = append(doc.Rules, entry)
	}
	for _, r := range pluginRules {
		doc.Rules = append(doc.Rules, ListedRule{
			ID:            r.RuleID,
			Category:      r.Category,
			Severity:      r.Severity,
			DefaultActive: true,
			Maturity:      r.Maturity,
			Plugin:        true,
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		fmt.Fprintf(stderrW, "error: write rule list: %v\n", err)
		return 2, false
	}
	return 0, true
}

func listPluginRuleDescriptors(customRuleJars []string, paths []string) []oracle.PluginRuleDescriptor {
	if len(customRuleJars) == 0 {
		return nil
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	d, err := oracle.InvokeDaemon(paths, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: custom-rule daemon: %v\n", err)
		os.Exit(2)
	}
	defer d.Close()
	list, err := d.ListPlugins(customRuleJars, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: custom-rule plugins: %v\n", err)
		os.Exit(2)
	}
	for _, diag := range list.Diagnostics {
		fmt.Fprintln(os.Stderr, diag.Format())
	}
	return list.Rules
}

// outputTypesOpts bundles the flag values runOutputTypesFlag needs.
type outputTypesOpts struct {
	OutputPath    string
	NoCacheOracle bool
	Verbose       bool
	StoreDir      *string
	Paths         []string
	Compile       OracleCompileContext
	// NoPersistentDaemon mirrors --no-daemon / --no-fir-daemon.
	NoPersistentDaemon bool
}

// OracleCompileContext is the compile context the type oracle runs under: the
// Gradle model's source roots, the model, config and environment classpath,
// the JVM target, and the Kotlin compiler settings. A scan's oracle and the
// --output-types dump use the same one, so they produce the same facts.
type OracleCompileContext struct {
	SourceDirs []string
	Classpath  []string
	JvmTarget  string
	Kotlin     gradlemodel.KotlinSettings
}

// runOutputTypesFlag handles --output-types: a standalone type-oracle dump
// that bypasses rules entirely. Locates the krit-fir jar, finds Kotlin
// source directories, and writes the oracle JSON to the requested path.
// No-op when opts.OutputPath is empty; otherwise terminates the process.
func runOutputTypesFlag(opts outputTypesOpts) {
	if opts.OutputPath == "" {
		return
	}
	code := RunOutputTypesTo(os.Stderr, RunOutputTypesOpts{
		OutputPath:         opts.OutputPath,
		NoCacheOracle:      opts.NoCacheOracle,
		Verbose:            opts.Verbose,
		Store:              resolvedStore(opts.StoreDir),
		Paths:              opts.Paths,
		Compile:            opts.Compile,
		NoPersistentDaemon: opts.NoPersistentDaemon,
	})
	os.Exit(code)
}

// RunOutputTypesOpts is the IO-free bundle RunOutputTypesTo consumes. It
// mirrors outputTypesOpts but accepts a resolved *store.FileStore so the
// daemon path (which has no scanFlags pointers) can call into the same
// dump logic without touching CLI flag plumbing.
type RunOutputTypesOpts struct {
	OutputPath    string
	NoCacheOracle bool
	Verbose       bool
	// Store, when non-nil, routes oracle cache reads/writes through the
	// unified file store. The CLI threads in resolvedStore(StoreDir) so
	// .krit/store is preferred when it exists; the daemon does the same
	// against its own root.
	Store *store.FileStore
	Paths []string
	// Compile is the oracle compile context. Its source roots are added to the
	// ones found under Paths, and its classpath, JVM target and Kotlin settings
	// are passed to krit-fir.
	Compile OracleCompileContext
	// NoPersistentDaemon runs cache misses one-shot, so no krit-fir daemon
	// outlives the dump.
	NoPersistentDaemon bool
}

// Test seams over the oracle invocations RunOutputTypesTo makes.
var (
	invokeOutputTypesCached = oracle.InvokeCachedWithOptions
	invokeOutputTypesFull   = oracle.InvokeWithFilesWithOptions
)

// RunOutputTypesTo performs the --output-types dump: locates the
// krit-fir jar, finds Kotlin source directories under opts.Paths,
// and writes the oracle JSON to opts.OutputPath. Diagnostic / error
// lines are written to errOut. Returns the exit code the CLI should
// use (0 on success, 1 on dump error, 2 on missing jar / no sources).
//
// No os.Exit calls, no rule loading. Safe to call from the daemon's
// dump-types verb where rules must not run and the process must not
// terminate. The on-disk write happens at opts.OutputPath, which the
// caller is responsible for absolutising when crossing CWD boundaries.
func RunOutputTypesTo(errOut io.Writer, opts RunOutputTypesOpts) int {
	jarPath, err := oracle.EnsureJar(context.Background(), opts.Paths, opts.Verbose)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 2
	}
	// The same source roots a scan's oracle compiles (runJvmAnalyze).
	sourceDirs := oracle.FilterFIRSourceDirs(oracle.UnionSourceDirs(oracle.FindSourceDirs(opts.Paths), opts.Compile.SourceDirs))
	if !oracle.CompilesKotlinRoots(sourceDirs) {
		fmt.Fprintf(errOut, "error: no Kotlin source directories found\n")
		return 2
	}
	if opts.Verbose {
		fmt.Fprintf(errOut, "verbose: Found %d source directories\n", len(sourceDirs))
	}
	// --output-types is a standalone oracle dump: no rules are loaded so
	// there's no rule-classification filter to apply. Pass "" for the
	// filter list path; both call paths handle that as "no filter".
	invokeOpts := oracle.InvocationOptions{
		Backend:            oracle.BackendFIR,
		Classpath:          opts.Compile.Classpath,
		JvmTarget:          opts.Compile.JvmTarget,
		Kotlin:             opts.Compile.Kotlin,
		NoPersistentDaemon: opts.NoPersistentDaemon,
	}
	if opts.NoCacheOracle {
		_, err = invokeOutputTypesFull(jarPath, sourceDirs, opts.OutputPath, "", opts.Verbose, invokeOpts)
	} else {
		invocationStore := opts.Store
		if invocationStore != nil {
			invocationStore = invocationStore.Clone()
		}
		repoDir := oracle.FindRepoDir(opts.Paths)
		scope := oracle.NewStoreScopeWithSettingsAt(repoDir, oracle.BackendFIR, jarPath, opts.Compile.Classpath, opts.Compile.JvmTarget, opts.Compile.Kotlin)
		releaseStoreScope := oracle.BindStoreScope(invocationStore, scope)
		_, err = invokeOutputTypesCached(jarPath, sourceDirs, repoDir, opts.OutputPath, "", opts.Verbose, invocationStore, invokeOpts)
		releaseStoreScope()
	}
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	return 0
}

func runClearCacheFlag(clearCacheFlag bool, cacheDirFlag, cacheFilePath string, storeDirFlag *string, paths []string) {
	if !clearCacheFlag {
		return
	}
	ctx := cacheutil.ClearContext{RepoDir: oracle.FindRepoDir(paths)}
	if err := cacheutil.ClearAll(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	if err := clearStoreCacheBackend(storeDirFlag, paths); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	// The registry clears the default directory's settings memo; a --cache-dir one sits beside its cache file.
	if path := settingsMemoPath(cacheFilePath); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(2)
		}
	}
	if cacheDirFlag != "" {
		if err := cache.ClearSharedCache(cacheDirFlag); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(2)
		}
	} else {
		if err := cache.Clear(cacheFilePath); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(2)
		}
	}
	fmt.Fprintln(os.Stderr, "info: Cache cleared.")
	os.Exit(0)
}

// ensureKritIgnored appends an ignore rule only to an existing .gitignore.
func ensureKritIgnored(path string) error {
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(body), "\n") {
		rule := strings.TrimSpace(line)
		if rule == ".krit" || rule == ".krit/" || rule == "/.krit" || rule == "/.krit/" {
			return nil
		}
	}
	prefix := ""
	newline := "\n"
	if strings.Contains(string(body), "\r\n") {
		newline = "\r\n"
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		prefix = newline
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString(prefix + ".krit/" + newline)
	return err
}
