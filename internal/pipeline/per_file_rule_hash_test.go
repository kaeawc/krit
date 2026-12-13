package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// The hosted run and IndexPhase key the same per-file analysis cache, so
// they must compose the same rule hash from the same inputs. Both now go
// through perFileRuleHash (#2198); this pins that a new input folded in
// there reaches both paths, across every input the composition reads.
func TestPerFileRuleHashMatchesAcrossHostedAndIndexPaths(t *testing.T) {
	dir := t.TempDir()
	cfg := config.NewConfig()
	cfg.Set("style", "MagicNumber", "active", false)
	active := registeredRules(t, "MagicNumber")

	cases := []struct {
		name string
		args ProjectArgs
		ec   bool
	}{
		{"empty", ProjectArgs{}, false},
		{"rules and paths", ProjectArgs{Paths: []string{dir}, ActiveRules: active}, false},
		{"editorconfig", ProjectArgs{Paths: []string{dir}, ActiveRules: active}, true},
		{"config", ProjectArgs{Paths: []string{dir}, ActiveRules: active, Config: cfg}, false},
		{"no type oracle", ProjectArgs{Paths: []string{dir}, ActiveRules: active, NoTypeOracle: true}, false},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		hashIn := tc.args.RuleHashInputs
		hashIn.EditorConfigEnabled = tc.ec
		in := IndexInput{
			ParseResult:    ParseResult{Paths: tc.args.Paths, ActiveRules: tc.args.ActiveRules},
			CacheRuleNames: cacheRuleNames(tc.args.ActiveRules, tc.args.NoTypeOracle),
			RuleHashInputs: hashIn,
		}
		hosted := projectRuleHashForArgs(tc.args, tc.ec)
		if got := in.analysisRuleHash(&IndexResult{}); got != hosted {
			t.Errorf("%s: IndexPhase rule hash %s != hosted %s", tc.name, got, hosted)
		}
		var res IndexResult
		IndexPhase{}.computeRuleHash(in, &res)
		if res.RuleHash != hosted {
			t.Errorf("%s: computeRuleHash %s != hosted %s", tc.name, res.RuleHash, hosted)
		}
		if prev, dup := seen[hosted]; dup {
			t.Errorf("%s shares rule hash %s with %s", tc.name, hosted, prev)
		}
		seen[hosted] = tc.name
	}
}

// RunProject hands ProjectArgs.RuleHashInputs to IndexPhase whole, so a new
// cache input added to RuleHashInputs reaches the IndexPhase rule hash with no
// field of its own on ProjectArgs or IndexInput (#2198).
func TestRunProjectPassesRuleHashInputsWhole(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "A.kt"), []byte("package p\n\nclass A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := RuleHashInputs{
		Config:              config.NewConfig(),
		EditorConfigEnabled: true,
		NoTypeOracle:        true,
		ModuleGraphModel:    filepath.Join(dir, "missing-model.json"),
	}
	v := reflect.ValueOf(want)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("set RuleHashInputs.%s in this test so it is checked", v.Type().Field(i).Name)
		}
	}
	var seen []IndexInput
	testHookIndexInput = func(in IndexInput) { seen = append(seen, in) }
	t.Cleanup(func() { testHookIndexInput = nil })
	rule := api.FakeRule("HashInputsRule", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(*api.Context) {}))
	_, err := RunProject(context.Background(), ProjectInput{
		Args: ProjectArgs{RuleHashInputs: want, Paths: []string{dir}, ActiveRules: []*api.Rule{rule}, Format: "json", Version: "test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("saw %d IndexInputs, want 1", len(seen))
	}
	if got := seen[0].RuleHashInputs; !reflect.DeepEqual(got, want) {
		t.Fatalf("IndexInput.RuleHashInputs = %+v, want %+v", got, want)
	}
}
