package pipeline

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/modshard"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
)

// KRIT_MODULE_SHARDS=groups falls back to the whole-repository compile with a
// one-line reason, and a perf entry says it did not apply, when it cannot run:
// with --no-gradle-model, or with no FIR check to ride on the group compiles
// (#2130).
func TestRunModuleShardsGroupsFallBackWithAReason(t *testing.T) {
	if _, err := oracle.JavaPath(); err != nil {
		t.Skipf("no java: %v", err)
	}
	t.Setenv("KRIT_MODULE_SHARDS", "groups")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("rootProject.name = \"r\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "src", "main", "kotlin")
	for _, tc := range []struct {
		name   string
		in     IndexInput
		reason string
	}{
		{"no Gradle model", IndexInput{SettingsGroups: SettingsGroupsInput{NoModel: true}}, "--no-gradle-model"},
		{"no FIR check", IndexInput{}, "no FIR check rides on the oracle (groups needs --fir)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var verbose bytes.Buffer
			in := tc.in
			in.Reporter = &diag.Reporter{Verbose: &verbose}
			tracker := perf.New(true)
			if got := (IndexPhase{}).runModuleShards(in, []string{root}, []string{src}, "/no/krit-fir.jar", filepath.Join(root, "types.json"), tracker); got != "" {
				t.Fatalf("runModuleShards = %q; want the whole-repository compile", got)
			}
			line := "verbose: module oracle: settings-group shards not used (" + tc.reason + "); using the whole-repository compile\n"
			if verbose.String() != line {
				t.Fatalf("verbose = %q; want %q", verbose.String(), line)
			}
			var found bool
			for _, e := range tracker.GetTimings() {
				if e.Name == "moduleShardsGroups" && e.Attributes["applied"] == "false" && strings.Contains(e.Attributes["reason"], tc.reason) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no moduleShardsGroups perf entry with applied=false in %+v", tracker.GetTimings())
			}
		})
	}
}

// A worker or cache error in KRIT_MODULE_SHARDS=groups falls back like every
// other decline: a one-line reason and a moduleShardsGroups perf entry with
// applied=false (#2130).
func TestModuleShardsAppliedRecordsAGroupsRunError(t *testing.T) {
	var verbose bytes.Buffer
	in := IndexInput{Reporter: &diag.Reporter{Verbose: &verbose}}
	tracker := perf.New(true)
	if moduleShardsApplied(in, tracker, true, modshard.Result{}, errors.New("spawn worker: no such file")) {
		t.Fatal("moduleShardsApplied = true for a run error")
	}
	line := "verbose: module oracle: settings-group shards not used (spawn worker: no such file); using the whole-repository compile\n"
	if verbose.String() != line {
		t.Fatalf("verbose = %q; want %q", verbose.String(), line)
	}
	var found bool
	for _, e := range tracker.GetTimings() {
		if e.Name == "moduleShardsGroups" && e.Attributes["applied"] == "false" && e.Attributes["reason"] == "spawn worker: no such file" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no moduleShardsGroups perf entry with applied=false in %+v", tracker.GetTimings())
	}

	// The other modes keep their own line and record nothing.
	verbose.Reset()
	other := perf.New(true)
	if moduleShardsApplied(in, other, false, modshard.Result{}, errors.New("boom")) {
		t.Fatal("moduleShardsApplied = true for a run error")
	}
	if want := "verbose: module oracle failed (boom); using the whole-repository compile\n"; verbose.String() != want {
		t.Fatalf("verbose = %q; want %q", verbose.String(), want)
	}
	for _, e := range other.GetTimings() {
		if e.Name == "moduleShardsGroups" {
			t.Fatalf("a non-groups run recorded %+v", e)
		}
	}
}

// A groups refresh of a fresh cached types.json leaves no temp files on any path, and its merge
// marker moves with the oracle, so the next run over the same units skips the merge (#2130).
func TestGroupShardsRefreshLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	cached := filepath.Join(dir, "types.json")
	tmp := cached + ".groups.tmp"
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	noTemp := func(when string) {
		t.Helper()
		matches, _ := filepath.Glob(tmp + "*")
		if len(matches) != 0 {
			t.Fatalf("%s: temp files remain: %v", when, matches)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	write(cached, "old")
	write(cached+".merged", "old marker")
	write(cached+".covered", "old covered")
	seedGroupShardsOutput(cached, tmp)
	if read(tmp) != "old" || read(tmp+".merged") != "old marker" || read(tmp+".covered") != "old covered" {
		t.Fatal("seed: want the cached oracle and its marker at the temp path")
	}
	// A run that does not apply: cached stays as it was.
	removeGroupShardsOutput(tmp)
	noTemp("declined run")
	if read(cached) != "old" || read(cached+".merged") != "old marker" {
		t.Fatal("declined run changed the cached oracle")
	}

	// A run that merged anew: the merge replaces the temp files by rename.
	seedGroupShardsOutput(cached, tmp)
	for _, suffix := range []string{"", ".merged", ".covered"} {
		write(tmp+suffix+".new", "new"+suffix)
		if err := os.Rename(tmp+suffix+".new", tmp+suffix); err != nil {
			t.Fatal(err)
		}
	}
	if err := adoptGroupShardsOutput(tmp, cached); err != nil {
		t.Fatal(err)
	}
	removeGroupShardsOutput(tmp)
	noTemp("merged run")
	if read(cached) != "new" || read(cached+".merged") != "new.merged" || read(cached+".covered") != "new.covered" {
		t.Fatal("merged run: want the new oracle and its marker in place of the cached ones")
	}

	// A run whose merge was skipped: the seeded links are the cached files themselves.
	seedGroupShardsOutput(cached, tmp)
	if err := adoptGroupShardsOutput(tmp, cached); err != nil {
		t.Fatal(err)
	}
	removeGroupShardsOutput(tmp)
	noTemp("cached merge")
	if read(cached) != "new" || read(cached+".merged") != "new.merged" {
		t.Fatal("cached merge: want the oracle and its marker kept")
	}

	// A run that wrote no marker removes the cached one, which describes another output.
	write(tmp, "newer")
	if err := adoptGroupShardsOutput(tmp, cached); err != nil {
		t.Fatal(err)
	}
	noTemp("no marker")
	if _, err := os.Stat(cached + ".merged"); !os.IsNotExist(err) {
		t.Fatalf("stale marker kept: %v", err)
	}
}

// With KRIT_MODULE_SHARDS unset, groups is the default (#2130): a --fir scan tries it and logs why it
// did not apply, a scan without --fir keeps the whole-repository compile without a groups line or
// perf entry, and "0" and "merged" opt out before groups is considered.
func TestRunModuleShardsDefaultsToGroups(t *testing.T) {
	if _, err := oracle.JavaPath(); err != nil {
		t.Skipf("no java: %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte("rootProject.name = \"r\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "src", "main", "kotlin")
	fir := IndexInput{
		SettingsGroups: SettingsGroupsInput{NoModel: true},
		FIRCheckRider: func(string, []string, []string, firchecks.CompileTarget) *oracle.CheckRider {
			return &oracle.CheckRider{}
		},
	}
	for _, tc := range []struct {
		name, env string
		in        IndexInput
		groups    bool
	}{
		{"unset with --fir", "", fir, true},
		{"unset without --fir", "", IndexInput{SettingsGroups: SettingsGroupsInput{NoModel: true}}, false},
		{"0 opts out", "0", fir, false},
		{"merged opts out", "merged", fir, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KRIT_MODULE_SHARDS", tc.env)
			var verbose bytes.Buffer
			in := tc.in
			in.Reporter = &diag.Reporter{Verbose: &verbose}
			tracker := perf.New(true)
			if got := (IndexPhase{}).runModuleShards(in, []string{root}, []string{src}, "/no/krit-fir.jar", filepath.Join(root, "types.json"), tracker); got != "" {
				t.Fatalf("runModuleShards = %q; want the whole-repository compile", got)
			}
			var recorded bool
			for _, e := range tracker.GetTimings() {
				recorded = recorded || e.Name == "moduleShardsGroups"
			}
			tried := strings.Contains(verbose.String(), "settings-group shards not used (--no-gradle-model)")
			if tried != tc.groups || recorded != tc.groups {
				t.Fatalf("groups tried = %v, perf entry = %v; want %v (verbose %q)", tried, recorded, tc.groups, verbose.String())
			}
		})
	}
}
