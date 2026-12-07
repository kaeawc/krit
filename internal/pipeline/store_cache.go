package pipeline

import (
	"os"
	"strings"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/hashutil"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/store"
)

// StoreCacheEnv names the opt-in switch that makes the unified store the
// per-file analysis cache backend (#2243). Off by default.
const StoreCacheEnv = "KRIT_STORE_CACHE"

// StoreCacheEnabled reports whether KRIT_STORE_CACHE=1 is set.
func StoreCacheEnabled() bool {
	return strings.TrimSpace(os.Getenv(StoreCacheEnv)) == "1"
}

// attachAnalysisStore makes s the backend of c's per-file entries, keyed on
// ruleHash and on each file's path relative to the marked root of scanPaths.
// Every byte of ruleHash counts: a hash with a suffix such as |libscope= is
// hashed whole, so a change to the suffix misses. When an active rule reads
// the resolver, a hit also needs c to record that the path last held the same
// content (cache.RequireStorePathRecord). A nil cache or store leaves c
// unchanged.
func attachAnalysisStore(c *cache.Cache, s *store.FileStore, ruleHash string, scanPaths []string, active []*api.Rule) {
	if c == nil || s == nil {
		return
	}
	c.AttachStore(s, storeRuleSetHash(ruleHash))
	c.SetStoreRoot(markedRoot(scanPaths))
	c.RequireStorePathRecord(rulesReadResolver(active))
}

// storeRuleSetHash is the store key's rule-set hash for ruleHash.
func storeRuleSetHash(ruleHash string) [16]byte {
	return cache.ParseRuleSetHash(hashutil.HashHex([]byte(ruleHash))[:32])
}
