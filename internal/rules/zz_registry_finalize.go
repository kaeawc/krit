package rules

import (
	"sort"

	api "github.com/kaeawc/krit/internal/rules/api"
)

// Rules register themselves: each file that defines a registerXRules()
// function also declares func init() { registerXRules() }, so adding a rule
// edits no shared list (#2193).
//
// The go command presents a package's files to the compiler in lexical
// file-name order, and init() functions run in that order, so this file's
// init runs after every rule file's. TestRegistryIsSortedAndUnique and
// TestSecurityTaxonomyApplied fail if that ever stops holding.
func init() { finalizeRegistry() }

// finalizeRegistry runs the steps that need the complete registry: it
// sorts api.Registry by rule ID, so the order no longer depends on file
// names or init order, then attaches the security taxonomy.
func finalizeRegistry() {
	sort.SliceStable(api.Registry, func(i, j int) bool {
		return api.Registry[i].ID < api.Registry[j].ID
	})
	applySecurityTaxonomy()
}
