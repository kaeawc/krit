package scan

import (
	"flag"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// ruleSelectionFlags are the scan flags that choose which rules run: opt-in
// and experimental rules, the strict preset, explicit enable/disable lists,
// the cost cap and the scope filters. A new rule-selection flag adds its
// field and registration here; when a delegated scan must honour it, it also
// adds the field to daemon.RuleSelectionOptions and daemonOptions copies it
// (#2198).
type ruleSelectionFlags struct {
	AllRules       *bool
	Experimental   *bool
	Strict         *bool
	EnableRules    *string
	DisableRules   *string
	DisableRelated *bool
	MaxCost        *string
	OnlyScope      *string
	ExcludeScope   *string
}

func (g *ruleSelectionFlags) register(fs *flag.FlagSet) {
	g.AllRules = fs.Bool("all-rules", false, "Enable all rules including opt-in")
	g.Experimental = fs.Bool("experimental", false, "Enable rules whose Maturity is experimental (does not enable deprecated rules)")
	fs.BoolVar(g.Experimental, "enable-experimental", false, "Alias for --experimental")
	g.Strict = fs.Bool("strict", false, "Strict preset: exclude rules declared NoisinessNoisy. Combine with config strict: true.")
	g.DisableRules = fs.String("disable-rules", "", "Comma-separated rules to disable (e.g., MagicNumber,MaxLineLength)")
	g.DisableRelated = fs.Bool("disable-related", false, "Also disable every rule listed in the RelatedRules metadata of each --disable-rules entry (non-transitive: only one hop is followed).")
	g.EnableRules = fs.String("enable-rules", "", "Comma-separated rules to enable (overrides config)")
	g.MaxCost = fs.String("max-cost", "", "Maximum rule weight class to run: trivial, line, ast (fast), crossfile (balanced), oracle, fir (thorough). Filters the active rule set so higher-cost rules are skipped.")
	g.OnlyScope = fs.String("only-scope", "", "Run only rules in these comma-separated scopes: file (per-file rules), project (cross-file, module, Android and Gradle rules), or a dispatcher scope such as cross-file or line-pass")
	g.ExcludeScope = fs.String("exclude-scope", "", "Skip rules in these comma-separated scopes (same values as --only-scope)")
}

// daemonOptions is the rule-selection part of a delegated scan's
// analyze-project request. With --disable-related the CLI expands the
// related rules itself, so the daemon disables the same rules as an
// in-process scan without knowing the flag.
func (g *ruleSelectionFlags) daemonOptions() daemon.RuleSelectionOptions {
	return daemon.RuleSelectionOptions{
		AllRules:     *g.AllRules,
		Experimental: *g.Experimental,
		Strict:       *g.Strict,
		EnableRules:  *g.EnableRules,
		DisableRules: g.daemonDisableRules(),
	}
}

// daemonDisableRules is the --disable-rules list a delegated scan sends.
func (g *ruleSelectionFlags) daemonDisableRules() string {
	if !*g.DisableRelated {
		return *g.DisableRules
	}
	names := make([]string, 0, 8)
	for name := range g.disabledRuleSet() {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// disabledRuleSet is the --disable-rules set, with the related rules of each
// entry added under --disable-related.
func (g *ruleSelectionFlags) disabledRuleSet() map[string]bool {
	disabledSet := clishared.ParseRuleNameSetCSV(*g.DisableRules)
	if *g.DisableRelated {
		rules.ExpandWithRelated(disabledSet, api.Registry)
	}
	return disabledSet
}
