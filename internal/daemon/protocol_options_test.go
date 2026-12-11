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
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("key %q missing from %s", key, data)
		}
	}
	for _, nested := range []string{"CacheOptions", "ProfileOptions"} {
		if _, ok := got[nested]; ok {
			t.Errorf("option group %s marshalled as a nested object: %s", nested, data)
		}
	}

	var back AnalyzeProjectArgs
	if err := json.Unmarshal([]byte(`{"no_cache":true,"no_parse_cache":true,"show_perf":true,"cpu_profile_path":"/c"}`), &back); err != nil {
		t.Fatal(err)
	}
	if !back.NoCache || !back.NoParseCache || !back.ShowPerf || back.CPUProfilePath != "/c" {
		t.Errorf("flat wire fields not decoded into the option groups: %+v", back)
	}
}
