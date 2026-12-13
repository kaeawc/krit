// Descriptor metadata index.

package rules

import (
	"sort"

	api "github.com/kaeawc/krit/internal/rules/api"
)

// AllMetaProviders returns the Implementation of every registered rule
// that declares Meta(), one per Meta().ID, sorted by that ID. There is no
// hand-maintained list: a rule publishes its Meta() by registering a rule
// whose Implementation is the rule struct, and
// TestEveryMetaTypeIsRegistered fails when a type declares Meta() but no
// registered rule uses it. Alias registrations share their primary's
// Implementation, so the ID is deduplicated.
func AllMetaProviders() []api.MetaProvider {
	byID := make(map[string]api.MetaProvider, len(api.Registry))
	ids := make([]string, 0, len(api.Registry))
	for _, r := range api.Registry {
		mp, ok := r.Implementation.(api.MetaProvider)
		if !ok {
			continue
		}
		id := mp.Meta().ID
		if _, dup := byID[id]; dup {
			continue
		}
		byID[id] = mp
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]api.MetaProvider, len(ids))
	for i, id := range ids {
		out[i] = byID[id]
	}
	return out
}
