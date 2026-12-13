package pipeline

import (
	"testing"

	"github.com/kaeawc/krit/internal/config"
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
		in := IndexInput{
			ParseResult:              ParseResult{Paths: tc.args.Paths, ActiveRules: tc.args.ActiveRules},
			CacheRuleNames:           cacheRuleNames(tc.args.ActiveRules, tc.args.NoTypeOracle),
			CacheConfig:              tc.args.Config,
			CacheEditorConfigEnabled: tc.ec,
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
