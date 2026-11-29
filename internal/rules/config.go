package rules

import (
	"reflect"

	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// ApplyConfig applies YAML configuration to all registered rules.
//
// Semantics are owned by the checked-in rule descriptors:
//   - ruleset-level `active: false` short-circuits and marks every rule in
//     the set inactive regardless of rule-level overrides
//   - rule-level `active: true|false` overrides DefaultInactive
//   - per-rule `excludes` lists a set of config-compatible file globs
//   - every configured option on the rule's Meta() descriptor is applied
//     to the concrete struct via its descriptor Apply closure
//
// The single source of truth for rule metadata is MetaForRule(), which
// reads Meta() from the registered concrete rule when available and falls
// back to the metaByName index for rules without a concrete config target.
func ApplyConfig(cfg *config.Config) {
	registerCustomPatternRulesFromConfig(cfg)
	SetScriptPolicy(ParseScriptPolicy(cfg))

	if cfg == nil {
		return
	}

	// Ensure the baseline DefaultInactive map is populated before we
	// mutate it below — some callers (e.g. short-lived test harnesses)
	// might invoke ApplyConfig before the init() hook that normally
	// warms the map.
	ensureDefaultInactive()

	adapter := NewConfigAdapter(cfg)
	ignoreAnnotated := map[string][]string{}

	for _, r := range api.Registry {
		ruleName := r.ID
		ruleSetName := r.Category
		resetRuleState(r)

		// Per-rule excludes (config-compatible file exclusion globs)
		// apply to every rule regardless of whether the rule publishes
		// Meta() — the exclusion map is consulted at dispatch time.
		// Ruleset-level excludes/includes add to the rule's own. A config
		// that sets none drops what an earlier one set: the daemon applies
		// each reloaded krit.yml to the same process, and a deleted file's
		// globs stayed in force (#2045).
		if globs := ruleFileGlobs(cfg, ruleSetName, ruleName); globs != nil {
			SetRuleExcludes(ruleName, globs)
		} else {
			delete(ruleExcludes, ruleName)
		}
		if anns := cfg.GetStringList(ruleSetName, ruleName, "ignoreAnnotated"); len(anns) > 0 {
			ignoreAnnotated[ruleName] = anns
		}

		meta, ok := MetaForRule(r)
		if !ok {
			// Alias registration — primary ID is handled on its own
			// Registry pass. Only honor ruleset/rule active overrides.
			applyAliasActiveOverride(cfg, ruleSetName, ruleName)
			continue
		}

		if meta.ID != ruleName {
			// Alias registration — skip; primary ID handles full config.
			applyAliasActiveOverride(cfg, ruleSetName, ruleName)
			continue
		}

		// Apply config to the registered concrete rule. ApplyConfig
		// handles both options and CustomApply via the merged
		// descriptor; rules that have neither simply skip the option
		// loop. ApplyConfigActiveOnly is reserved for the no-concrete-
		// pointer case, which does not arise here — every Registry
		// entry carries Implementation.
		active := api.ApplyConfig(r.Implementation, meta, adapter)
		if active && androidLintTurnsOff(cfg, r) {
			active = false
		}
		if active {
			delete(DefaultInactive, ruleName)
		} else {
			DefaultInactive[ruleName] = true
		}
	}
	scanner.SetRuleIgnoreAnnotated(ignoreAnnotated)
}

// ruleInitialState holds each registered rule struct as it was before any
// config was applied to it, keyed by the rule's Implementation pointer.
var ruleInitialState = map[any]reflect.Value{}

// resetRuleState puts a rule struct back to the state it had before the
// first ApplyConfig, so applying a config gives what a fresh process gets.
// Option closures run only for keys the config has, and some rules derive
// state from config once (a sync.Once, a cached compiled list): without the
// reset, a long-lived daemon kept a deleted krit.yml's values for every
// option default-krit.yml does not list (#2055). The first call for a rule
// records its state instead. Callers serialise ApplyConfig with rule
// execution, so no rule's locks are held while its struct is restored.
func resetRuleState(r *api.Rule) {
	impl := r.Implementation
	if impl == nil {
		return
	}
	if _, ok := impl.(*customPatternRule); ok {
		// Rebuilt from the config on every apply.
		return
	}
	v := reflect.ValueOf(impl)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return
	}
	if initial, ok := ruleInitialState[impl]; ok {
		v.Elem().Set(initial)
		return
	}
	initial := reflect.New(v.Elem().Type()).Elem()
	initial.Set(v.Elem())
	ruleInitialState[impl] = initial
}

// androidLintTurnsOff reports whether the project turned the Android Lint
// issue a rule ports off in lint.xml or a Gradle lint { disable } block,
// and krit.yml does not turn the rule back on.
func androidLintTurnsOff(cfg *config.Config, r *api.Rule) bool {
	return androidLintIgnoresRule(cfg.AndroidLint(), r) && !cfg.ExplicitlySetsActive(r.Category, r.ID)
}

// androidLintIgnoresRule reports whether the project's Android Lint config
// turns off the issue the rule ports: the rule ID when it is a known lint
// issue ID, or one of its lint suppression aliases.
func androidLintIgnoresRule(lint *config.AndroidLintImport, r *api.Rule) bool {
	if lint == nil {
		return false
	}
	if lint.Ignores(r.ID) && isKnownLintIssueID(r.ID) {
		return true
	}
	for _, id := range LintSuppressionAliases(r) {
		if lint.Ignores(id) {
			return true
		}
	}
	return false
}

// ruleFileGlobs returns a rule's exclude globs, with `includes` encoded as
// negated entries (see scanner.IncludePatternPrefix) and the ruleset's own
// excludes/includes added. It returns nil when nothing is configured.
func ruleFileGlobs(cfg *config.Config, ruleSet, rule string) []string {
	excludes := cfg.GetStringList(ruleSet, rule, "excludes")
	includes := cfg.GetStringList(ruleSet, rule, "includes")
	excludes = append(excludes[:len(excludes):len(excludes)], cfg.GetTopLevelStringList(ruleSet, "excludes")...)
	includes = append(includes[:len(includes):len(includes)], cfg.GetTopLevelStringList(ruleSet, "includes")...)
	if len(excludes) == 0 && len(includes) == 0 {
		if cfg.Has(ruleSet, rule, "excludes") {
			return []string{}
		}
		return nil
	}
	out := excludes
	for _, inc := range includes {
		out = append(out, scanner.IncludePatternPrefix+inc)
	}
	return out
}

// applyAliasActiveOverride handles the 4 alias-registered rules whose
// Meta().ID does not match Registry Name(). They don't declare config
// options in their primary descriptor — alias users can only toggle
// active/inactive via config.
func applyAliasActiveOverride(cfg *config.Config, ruleSet, ruleName string) {
	if rsActive := cfg.IsRuleSetActive(ruleSet); rsActive != nil && !*rsActive {
		DefaultInactive[ruleName] = true
		return
	}
	if active := cfg.IsRuleActive(ruleSet, ruleName); active != nil {
		if *active {
			delete(DefaultInactive, ruleName)
		} else {
			DefaultInactive[ruleName] = true
		}
	}
}
