package scan

import (
	"flag"
	"fmt"
	"io"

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
	// Feature flag groups (#2198): a new flag of one of these features adds a
	// field to its group, not to this struct.
	cacheFlags
	profileFlags
	fixFlags
	outputFlags
	firFlags
	oracleFlags
	ruleSelectionFlags
	baselineFlags
	modelFlags
	experimentFlags
	auditFlags
	changeScopeFlags
	configFlags
	sdkFlags
	listRulesFlags
	delegationFlags

	// General and one-shot verb flags that belong to no feature group.
	IncludeGenerated *bool
	Jobs             *int
	Quiet            *bool
	Verbose          *bool
	Version          *bool
	GenerateSchema   *bool
	Completions      *string
	Init             *bool
	Doctor           *bool
	Depth            *string

	// State filled after parsing, not flags.
	modelClasspath           []string
	projectOutputs           map[string][]string
	modelSourceDirs          []string
	modelGeneratedSourceDirs []string
	modelJvmTarget           string
	// modelKotlin is the effective Kotlin compiler settings of the Gradle model
	// (zero when there is no model: the embedded compiler defaults apply).
	modelKotlin        gradlemodel.KotlinSettings
	firPreflightPassed bool
	firDegraded        *output.FirDegraded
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
	f.cacheFlags.register(fs)
	f.profileFlags.register(fs)
	f.fixFlags.register(fs)
	f.outputFlags.register(fs)
	f.firFlags.register(fs)
	f.oracleFlags.register(fs)
	f.ruleSelectionFlags.register(fs)
	f.baselineFlags.register(fs)
	f.modelFlags.register(fs)
	f.experimentFlags.register(fs)
	f.auditFlags.register(fs)
	f.changeScopeFlags.register(fs)
	f.configFlags.register(fs)
	f.sdkFlags.register(fs)
	f.listRulesFlags.register(fs)
	f.delegationFlags.register(fs)
	f.IncludeGenerated = fs.Bool("include-generated", false, "Include files under */generated/* directories (default: skipped, not user-maintained code)")
	f.Jobs = fs.Int("j", sysres.CPUs(), "Number of parallel jobs (default GOMAXPROCS, which follows a Linux cgroup CPU quota)")
	f.Quiet = fs.Bool("q", false, "Only print findings")
	f.Verbose = fs.Bool("v", false, "Verbose output")
	f.Version = fs.Bool("version", false, "Print version")
	f.GenerateSchema = fs.Bool("generate-schema", false, "Print JSON Schema for krit.yml to stdout")
	f.Completions = fs.String("completions", "", "Print shell completions (bash, zsh, fish)")
	f.Init = fs.Bool("init", false, "Generate a starter krit.yml config file")
	f.Doctor = fs.Bool("doctor", false, "Check environment: Java, config, tools")
	f.Depth = fs.String("depth", "", "Analysis depth preset: fast (skip JVM oracle), balanced (default), thorough. Overrides krit.yml analysis.depth; individual --no-* flags still take precedence.")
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
