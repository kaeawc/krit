// known_rules.go derives the checker IDs registered by tools/krit-fir from
// the Go rule registry: a rule whose registration sets api.Rule.FIRChecker
// has a krit-fir checker under the same ID. TestKnownFIRRulesMatchJar
// catches drift whenever an executable krit-fir jar is available.
package firchecks

import (
	"sync"

	"github.com/kaeawc/krit/internal/rules/api"
)

// firOnlyRules lists krit-fir checkers with no Go rule to carry the
// FIRChecker bit. New checkers ship with a Go rule, so this should not grow.
var firOnlyRules = []string{
	"UnsafeCastWhenNullable",
}

// knownFIRRules is the krit-fir checker ID set. A zero-rule response is
// suspicious only when the request includes one of these.
var knownFIRRules = sync.OnceValue(func() map[string]bool {
	known := make(map[string]bool, len(firOnlyRules)+160)
	for _, r := range api.Registry {
		if r.FIRChecker {
			known[r.ID] = true
		}
	}
	for _, id := range firOnlyRules {
		known[id] = true
	}
	return known
})

// IsKnownFIRRule reports whether id has a FIR checker twin in krit-fir.
func IsKnownFIRRule(id string) bool { return knownFIRRules()[id] }
