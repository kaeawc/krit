package scan

import (
	"flag"
	"path/filepath"
	"reflect"
	"testing"
)

// flagGroups returns the feature flag groups (#2198) embedded in f.
func flagGroups(f *scanFlags) []any {
	return []any{
		f.cacheFlags, f.profileFlags, f.fixFlags, f.outputFlags, f.firFlags, f.oracleFlags,
		f.ruleSelectionFlags, f.baselineFlags, f.modelFlags,
		f.experimentFlags, f.auditFlags, f.changeScopeFlags, f.configFlags,
		f.sdkFlags, f.listRulesFlags, f.delegationFlags,
	}
}

// TestFlagGroupFieldsRegistered fails when a flag field added to a feature
// flag group (#2198) is not registered by its group's register method.
// Non-pointer fields (such as outputFlags.Reports) are state filled after
// parsing, not flags.
func TestFlagGroupFieldsRegistered(t *testing.T) {
	f := registerScanFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	for _, group := range flagGroups(f) {
		v := reflect.ValueOf(group)
		for i := range v.NumField() {
			if v.Field(i).Kind() == reflect.Pointer && v.Field(i).IsNil() {
				t.Errorf("%s.%s is not registered", v.Type().Name(), v.Type().Field(i).Name)
			}
		}
	}
}

// TestFlagGroupsReachDaemonArgs checks that a delegated scan's request
// carries every field of the daemon option groups, so a field added to one
// of them that its daemonOptions forgets to copy fails here.
func TestFlagGroupsReachDaemonArgs(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := registerScanFlags(fs)
	if err := fs.Parse([]string{
		"--no-cache", "--no-parse-cache",
		"--perf-rules", "--profile-dispatch",
		"--cpuprofile", "cpu.prof", "--memprofile", "mem.prof",
		"--dry-run", "--fix-level", "semantic",
		"--min-confidence", "0.5", "--warnings-as-errors",
		"--base-path", "base", "--absolute-paths",
		"--no-fir-daemon", "--custom-rule-jars", "a.jar, b.jar",
		"--input-types", "types.json", "--oracle-backend", "fir",
		"--no-type-oracle", "--no-cache-oracle",
		"--all-rules", "--experimental", "--strict",
		"--enable-rules", "A", "--disable-rules", "B",
		"--baseline", "baseline.xml",
		"--gradle-model", "model", "--no-gradle-model",
	}); err != nil {
		t.Fatal(err)
	}
	args := buildDaemonAnalyzeArgs(f, []string{"/tmp"})
	for _, group := range []any{
		args.CacheOptions, args.ProfileOptions, args.FixOptions,
		args.ReportOptions, args.FIROptions, args.OracleOptions,
		args.RuleSelectionOptions, args.BaselineOptions, args.ModelOptions,
	} {
		v := reflect.ValueOf(group)
		for i := range v.NumField() {
			name := v.Type().Field(i).Name
			if name == "NoFir" || name == "CreateBaseline" {
				continue // checked below: --fir and --no-fir, and --baseline and --create-baseline, exclude each other
			}
			if v.Field(i).IsZero() {
				t.Errorf("%s.%s is not sent to the daemon", v.Type().Name(), name)
			}
		}
	}
	if !filepath.IsAbs(args.CPUProfilePath) || !filepath.IsAbs(args.MemProfilePath) {
		t.Errorf("profile paths = %q, %q; want absolute", args.CPUProfilePath, args.MemProfilePath)
	}
	if !filepath.IsAbs(args.InputTypesPath) || !filepath.IsAbs(args.BasePath) {
		t.Errorf("input types, base path = %q, %q; want absolute", args.InputTypesPath, args.BasePath)
	}
	if !args.ShowPerf {
		t.Error("--perf-rules must imply ShowPerf on the wire")
	}
	if got := args.CustomRuleJars; !reflect.DeepEqual(got, []string{"a.jar", "b.jar"}) {
		t.Errorf("CustomRuleJars = %q", got)
	}
	if args.NoFir {
		t.Error("NoFir sent without --no-fir")
	}

	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	f = registerScanFlags(fs)
	if err := fs.Parse([]string{"--no-fir", "--baseline", "b.xml", "--create-baseline", "new.xml"}); err != nil {
		t.Fatal(err)
	}
	args = buildDaemonAnalyzeArgs(f, []string{"/tmp"})
	if !args.NoFir || args.Fir {
		t.Errorf("--no-fir sent as Fir=%v NoFir=%v; want Fir=false NoFir=true", args.Fir, args.NoFir)
	}
	if !args.CreateBaseline || args.BaselinePath != "" {
		t.Errorf("--create-baseline sent as CreateBaseline=%v BaselinePath=%q; want true and no baseline path", args.CreateBaseline, args.BaselinePath)
	}
	if args.BasePath != "/tmp" {
		t.Errorf("BasePath = %q; want the first scan path", args.BasePath)
	}
}

// TestScanFlagsBelongToGroups fails when a new scan flag is registered
// directly on scanFlags instead of in a feature group (#2198). Only the
// general and one-shot verb flags below stay ungrouped.
func TestScanFlagsBelongToGroups(t *testing.T) {
	ungrouped := map[string]bool{
		"include-generated": true, "j": true, "q": true, "v": true,
		"version": true, "generate-schema": true, "completions": true,
		"init": true, "doctor": true, "depth": true,
	}
	grouped := map[string]bool{}
	var f scanFlags
	for _, register := range []func(*flag.FlagSet){
		f.cacheFlags.register, f.profileFlags.register, f.fixFlags.register,
		f.outputFlags.register, f.firFlags.register, f.oracleFlags.register,
		f.ruleSelectionFlags.register, f.baselineFlags.register, f.modelFlags.register,
		f.experimentFlags.register, f.auditFlags.register, f.changeScopeFlags.register,
		f.configFlags.register, f.sdkFlags.register, f.listRulesFlags.register,
		f.delegationFlags.register,
	} {
		fs := flag.NewFlagSet("group", flag.ContinueOnError)
		register(fs)
		fs.VisitAll(func(fl *flag.Flag) { grouped[fl.Name] = true })
	}
	all := flag.NewFlagSet("test", flag.ContinueOnError)
	registerScanFlags(all)
	all.VisitAll(func(fl *flag.Flag) {
		if !grouped[fl.Name] && !ungrouped[fl.Name] {
			t.Errorf("--%s is registered outside a feature flag group", fl.Name)
		}
	})
	for name := range ungrouped {
		if grouped[name] {
			t.Errorf("--%s is in a feature group; drop it from the ungrouped list", name)
		}
		if all.Lookup(name) == nil {
			t.Errorf("--%s is no longer registered; drop it from the ungrouped list", name)
		}
	}
}
