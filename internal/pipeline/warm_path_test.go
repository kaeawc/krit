package pipeline

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// TestRulesNeedParsedSource_ModuleIndexForcesParsedSource is the
// regression guard for the warm-rerun module-aware finding drop. Before
// the fix, a rule that only declared NeedsModuleIndex took the
// cache-miss-only parse path on warm reruns; with zero misses
// parseResult.SourceFiles() was empty, the per-module ModuleFiles map
// was empty, and module-aware findings (ModuleDeadCode,
// PackageDependencyCycle, VersionCatalogUnused, ...) silently dropped
// to zero. The fix treats module-aware rules as needing parsed source
// so the warm path re-parses on rerun.
func TestRulesNeedParsedSource_ModuleIndexForcesParsedSource(t *testing.T) {
	moduleRule := api.FakeRule("ModuleAware", api.WithNeeds(api.NeedsModuleIndex))
	if !RulesNeedParsedSource([]*api.Rule{moduleRule}, true, true) {
		t.Fatal("NeedsModuleIndex rule must force parsed source on warm rerun; otherwise the per-module index sees an empty file set and emits zero findings")
	}
	cacheResult := &cache.Result{
		TotalCached: 1,
		TotalFiles:  1,
		CachedPaths: map[string]bool{"a.kt": true},
	}
	if CanParseOnlyCacheMisses([]*api.Rule{moduleRule}, cacheResult, true, true, true) {
		t.Fatal("CanParseOnlyCacheMisses must return false for NeedsModuleIndex rules")
	}
}

// TestParsedSourceBlockReasonNamesEveryGate requires a real reason, not
// "unknown", for every rule shape that makes RulesNeedParsedSource force a
// full parse: each capability bit, the optional resolver, Java facts and
// resource-backed source rules, under every allow-flag combination. The
// verbose log said "unknown" for resolver and module-index rules (#1957).
func TestParsedSourceBlockReasonNamesEveryGate(t *testing.T) {
	type shape struct {
		name string
		rule *api.Rule
	}
	var shapes []shape
	for bit := 0; bit < 32; bit++ {
		c := api.Capabilities(1) << bit
		shapes = append(shapes, shape{fmt.Sprintf("needs-bit-%d", bit), api.FakeRule("Bit", api.WithNeeds(c))})
	}
	optional := api.FakeRule("OptionalResolver")
	optional.OptionalResolver = true
	javaFacts := api.FakeRule("JavaFacts")
	javaFacts.JavaFacts = &api.JavaFactProfile{}
	javaFacts.Languages = []scanner.Language{scanner.LangJava}
	shapes = append(shapes,
		shape{"optional-resolver", optional},
		shape{"java-facts", javaFacts},
		shape{"resource-backed-source", api.FakeRule("ResourceSource",
			api.WithNeeds(api.NeedsResources), api.WithNodeTypes("call_expression"))},
	)
	for _, s := range shapes {
		for _, allowCross := range []bool{false, true} {
			for _, allowResource := range []bool{false, true} {
				rules := []*api.Rule{s.rule}
				if !RulesNeedParsedSource(rules, allowCross, allowResource) {
					continue
				}
				if got := ParsedSourceBlockReason(rules, allowCross, allowResource); got == "unknown" || !strings.Contains(got, s.rule.ID) {
					t.Errorf("%s (cross=%t resource=%t): RulesNeedParsedSource is true but the reason is %q; it should name rule %s",
						s.name, allowCross, allowResource, got, s.rule.ID)
				}
			}
		}
	}
}

func TestParsedSourceBlockReasonResolverAndModuleIndex(t *testing.T) {
	resolver := api.FakeRule("VisibleForTestingCallerInNonTest", api.WithNeeds(api.NeedsResolver))
	if got, want := ParsedSourceBlockReason([]*api.Rule{resolver}, true, true), "VisibleForTestingCallerInNonTest needs the type resolver"; got != want {
		t.Errorf("resolver rule: got %q, want %q", got, want)
	}
	module := api.FakeRule("ModuleDeadCode", api.WithNeeds(api.NeedsModuleIndex))
	if got, want := ParsedSourceBlockReason([]*api.Rule{module}, true, true), "ModuleDeadCode needs the module index"; got != want {
		t.Errorf("module-index rule: got %q, want %q", got, want)
	}
}
