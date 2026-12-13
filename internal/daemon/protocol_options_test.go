package daemon

import (
	"encoding/json"
	"testing"
)

// TestAnalyzeProjectArgsOptionGroupsStayTopLevel pins the wire shape: the
// option groups embedded in AnalyzeProjectArgs (#2198) marshal their fields
// at the top level, as before the grouping, so older daemons and clients
// still read them.
func TestAnalyzeProjectArgsOptionGroupsStayTopLevel(t *testing.T) {
	args := AnalyzeProjectArgs{
		CacheOptions: CacheOptions{NoCache: true, NoParseCache: true},
		ProfileOptions: ProfileOptions{
			ShowPerf: true, PerfRules: true, ProfileDispatch: true,
			CPUProfilePath: "/c", MemProfilePath: "/m",
		},
		FixOptions: FixOptions{DryRun: true, FixLevel: "semantic"},
		ReportOptions: ReportOptions{
			MinConfidence: 0.5, WarningsAsErrors: true, BasePath: "/b", AbsolutePaths: true,
		},
		FIROptions: FIROptions{Fir: true, NoFir: true, NoFirDaemon: true, CustomRuleJars: []string{"a.jar"}},
		OracleOptions: OracleOptions{
			InputTypesPath: "/t", OracleBackend: "fir", NoTypeOracle: true, NoCacheOracle: true,
		},
		RuleSelectionOptions: RuleSelectionOptions{
			AllRules: true, Experimental: true, Strict: true, EnableRules: "A", DisableRules: "B",
		},
		BaselineOptions: BaselineOptions{BaselinePath: "/bl", CreateBaseline: true},
		ModelOptions:    ModelOptions{GradleModel: "/g", NoGradleModel: true},
	}
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"no_cache", "no_parse_cache", "show_perf", "perf_rules",
		"profile_dispatch", "cpu_profile_path", "mem_profile_path",
		"dry_run", "fix_level", "min_confidence", "warnings_as_errors",
		"base_path", "absolute_paths", "fir", "no_fir", "no_fir_daemon",
		"custom_rule_jars", "input_types_path", "oracle_backend",
		"no_type_oracle", "no_cache_oracle",
		"all_rules", "experimental", "strict", "enable_rules", "disable_rules",
		"baseline", "create_baseline", "gradle_model", "no_gradle_model",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("key %q missing from %s", key, data)
		}
	}
	for _, nested := range []string{
		"CacheOptions", "ProfileOptions", "FixOptions", "ReportOptions", "FIROptions", "OracleOptions",
		"RuleSelectionOptions", "BaselineOptions", "ModelOptions",
	} {
		if _, ok := got[nested]; ok {
			t.Errorf("option group %s marshalled as a nested object: %s", nested, data)
		}
	}

	var back AnalyzeProjectArgs
	if err := json.Unmarshal([]byte(`{"no_cache":true,"no_parse_cache":true,"show_perf":true,"cpu_profile_path":"/c","dry_run":true,"base_path":"/b","no_fir":true,"no_type_oracle":true,"strict":true,"baseline":"/bl","gradle_model":"/g"}`), &back); err != nil {
		t.Fatal(err)
	}
	if !back.NoCache || !back.NoParseCache || !back.ShowPerf || back.CPUProfilePath != "/c" ||
		!back.DryRun || back.BasePath != "/b" || !back.NoFir || !back.NoTypeOracle ||
		!back.Strict || back.BaselinePath != "/bl" || back.GradleModel != "/g" {
		t.Errorf("flat wire fields not decoded into the option groups: %+v", back)
	}
}
