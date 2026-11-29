package rules

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// mergedConfig loads default-krit.yml merged with the given user config, as
// the CLI and the daemon do. A nil user config loads the defaults alone.
func mergedConfig(t *testing.T, user map[string]any) *config.Config {
	t.Helper()
	dir := t.TempDir()
	path := ""
	if user != nil {
		raw, err := yaml.Marshal(user)
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(dir, "krit.yml")
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadAndMergeDefaults(path, dir)
	if cfg == nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// restoreDefaultConfig leaves the package's rules as other tests expect
// them, never configured: an empty config puts every rule struct, exclude
// and active flag back, where default-krit.yml would set its own excludes
// and options.
func restoreDefaultConfig(t *testing.T) {
	t.Cleanup(func() { ApplyConfig(config.NewConfigFromData(map[string]interface{}{})) })
}

// An option default-krit.yml does not list goes back to the rule's own
// default once the config stops setting it. The daemon applies each
// reloaded krit.yml to the same process, and the deleted file's value
// stayed in force (#2055).
func TestApplyConfigRestoresAnOptionTheConfigNoLongerSets(t *testing.T) {
	restoreDefaultConfig(t)
	var rule *GradleOldTargetAPIRule
	for _, r := range api.Registry {
		if impl, ok := r.Implementation.(*GradleOldTargetAPIRule); ok {
			rule = impl
		}
	}
	if rule == nil {
		t.Fatal("OldTargetApi is not registered")
	}
	ApplyConfig(mergedConfig(t, nil))
	initial := rule.Threshold
	ApplyConfig(mergedConfig(t, map[string]any{
		"android-lint": map[string]any{"OldTargetApi": map[string]any{"threshold": initial + 7}},
	}))
	if rule.Threshold != initial+7 {
		t.Fatalf("threshold with the config = %d, want %d", rule.Threshold, initial+7)
	}
	ApplyConfig(mergedConfig(t, nil))
	if rule.Threshold != initial {
		t.Fatalf("threshold after the config dropped it = %d, want the default %d", rule.Threshold, initial)
	}
}

// Every rule's state after a config that sets all of its options, followed
// by the defaults alone, is the state the defaults alone give. Pins #2055
// for options added later, and for rules that derive state from config once.
func TestApplyConfigTwiceMatchesApplyingTheSecondConfigOnly(t *testing.T) {
	restoreDefaultConfig(t)
	ApplyConfig(mergedConfig(t, nil))
	baseline := ruleStates()

	user := map[string]any{}
	changed := 0
	for _, r := range api.Registry {
		meta, ok := MetaForRule(r)
		if !ok || meta.ID != r.ID {
			continue
		}
		opts := map[string]any{}
		for _, opt := range meta.Options {
			if v, ok := changedOptionValue(opt); ok && opt.Apply != nil {
				opts[opt.Name] = v
			}
		}
		if len(opts) == 0 {
			continue
		}
		set, _ := user[meta.RuleSet].(map[string]any)
		if set == nil {
			set = map[string]any{}
			user[meta.RuleSet] = set
		}
		set[meta.ID] = opts
		changed++
	}
	if changed == 0 {
		t.Fatal("no rule has a configurable option")
	}
	ApplyConfig(mergedConfig(t, user))
	differs := 0
	for impl, state := range ruleStates() {
		if state != baseline[impl] {
			differs++
		}
	}
	if differs == 0 {
		t.Fatal("setting every option changed no rule's state; the comparison cannot see options")
	}

	ApplyConfig(mergedConfig(t, nil))
	var stale []string
	for impl, state := range ruleStates() {
		if state != baseline[impl] {
			stale = append(stale, fmt.Sprintf("%T", impl))
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("%d rules kept the earlier config's state after the defaults were re-applied: %s",
			len(stale), strings.Join(stale, ", "))
	}
}

// changedOptionValue returns a valid value for opt that differs from its
// default.
func changedOptionValue(opt api.ConfigOption) (any, bool) {
	switch opt.Type {
	case api.OptInt:
		d, _ := opt.Default.(int)
		return d + 7, true
	case api.OptBool:
		d, _ := opt.Default.(bool)
		return !d, true
	case api.OptString:
		if len(opt.Enum) == 0 {
			return "zz-krit-reapply", true
		}
		for _, e := range opt.Enum {
			if e != opt.Default {
				return e, true
			}
		}
		return nil, false
	case api.OptStringList:
		return []string{"zz-krit-reapply"}, true
	case api.OptRegex:
		return "zz-krit-reapply", true
	}
	return nil, false
}

// ruleStates fingerprints every registered rule struct, keyed by its
// Implementation pointer. Custom pattern rules are rebuilt on every apply.
func ruleStates() map[any]string {
	out := map[any]string{}
	for _, r := range api.Registry {
		if r.Implementation == nil {
			continue
		}
		if _, ok := r.Implementation.(*customPatternRule); ok {
			continue
		}
		var b strings.Builder
		fingerprintValue(&b, reflect.ValueOf(r.Implementation), map[uintptr]bool{})
		out[r.Implementation] = b.String()
	}
	return out
}

// fingerprintValue writes a deterministic description of v's contents,
// following pointers (each address once, so cycles end) and sorting map
// entries. Function, channel and unsafe pointer values contribute only
// whether they are nil.
func fingerprintValue(b *strings.Builder, v reflect.Value, seen map[uintptr]bool) {
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("<invalid>")
	case reflect.Bool:
		fmt.Fprintf(b, "%t", v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fmt.Fprintf(b, "%d", v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		fmt.Fprintf(b, "%d", v.Uint())
	case reflect.Float32, reflect.Float64:
		fmt.Fprintf(b, "%g", v.Float())
	case reflect.Complex64, reflect.Complex128:
		fmt.Fprintf(b, "%g", v.Complex())
	case reflect.String:
		fmt.Fprintf(b, "%q", v.String())
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		fmt.Fprintf(b, "%s(nil=%t)", v.Kind(), v.IsNil())
	case reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		if seen[v.Pointer()] {
			b.WriteString("<seen>")
			return
		}
		seen[v.Pointer()] = true
		b.WriteString("&")
		fingerprintValue(b, v.Elem(), seen)
	case reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		fmt.Fprintf(b, "(%s)", v.Elem().Type())
		fingerprintValue(b, v.Elem(), seen)
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			b.WriteString("nil")
			return
		}
		b.WriteString("[")
		for i := 0; i < v.Len(); i++ {
			fingerprintValue(b, v.Index(i), seen)
			b.WriteString(",")
		}
		b.WriteString("]")
	case reflect.Map:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		entries := make([]string, 0, v.Len())
		for it := v.MapRange(); it.Next(); {
			// Each entry gets its own copy of seen: entries are visited in
			// random order, so a pointer two entries share must not print
			// differently depending on which came first.
			entrySeen := make(map[uintptr]bool, len(seen))
			for p := range seen {
				entrySeen[p] = true
			}
			var e strings.Builder
			fingerprintValue(&e, it.Key(), entrySeen)
			e.WriteString(":")
			fingerprintValue(&e, it.Value(), entrySeen)
			entries = append(entries, e.String())
		}
		sort.Strings(entries)
		fmt.Fprintf(b, "map[%s]", strings.Join(entries, ","))
	case reflect.Struct:
		b.WriteString("{")
		for i := 0; i < v.NumField(); i++ {
			b.WriteString(v.Type().Field(i).Name)
			b.WriteString(":")
			fingerprintValue(b, v.Field(i), seen)
			b.WriteString(",")
		}
		b.WriteString("}")
	}
}
