package scan

import (
	"fmt"
	"os"
	"strings"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

// computeStaleOraclePaths consults the prior findings-bundle manifest to
// decide which .kt paths are oracle-stale relative to the cached
// types.json. Returns nil when no prior manifest exists (true cold
// scan; the freshness gate's lazy-load fast path is safe) or when no
// types.json exists (cold path is going to recompute everything
// anyway). Returns a non-empty slice when one or more files differ in
// stat (size + mtime), expanded through cached reverse dependencies;
// the oracle layer treats the result as forced misses and routes every
// changed file and dependent through a partial JVM reanalyze.
//
// Only the daemon path persists a bundle manifest today, so one-shot
// CLI runs typically return nil here and continue to rely on the
// lazy-load short-circuit. That preserves the historical CLI warm
// latency at the cost of correctness on stale caches — callers that
// need correctness should pass --no-cache-oracle (forces a full
// reanalyze) or use the daemon (which produces a manifest the
// freshness gate can compare against).
//
// includeGenerated mirrors --include-generated. When false (the
// default), files under /generated/ are filtered out before the
// stat comparison, matching the filter the parse phase applies to
// its own input. Without this symmetry the gate flags /generated/
// .kt files as stale on every warm rerun (they're never in the
// manifest because the parse phase already dropped them), forcing
// pointless krit-fir one-shot JVM launches on files the
// parse phase will discard anyway.
func computeStaleOraclePaths(scanPaths []string, kotlinFilePaths []string, includeGenerated bool, tracker perf.Tracker, verbose bool) []string {
	return computeStaleOraclePathsWithStore(scanPaths, kotlinFilePaths, includeGenerated, tracker, verbose, nil, oracle.ExpansionScope{})
}

// computeStaleOraclePathsWithStore is computeStaleOraclePaths for a run with
// the given compile scope: the reverse-dependency expansion reads the cache
// entries that run's oracle invocation wrote (its settings-scoped legacy
// directory, or its store scope), not another scope's.
func computeStaleOraclePathsWithStore(scanPaths []string, kotlinFilePaths []string, includeGenerated bool, tracker perf.Tracker, verbose bool, oracleStore *store.FileStore, scope oracle.ExpansionScope) []string {
	if !includeGenerated {
		kotlinFilePaths = filterGeneratedPathStrings(kotlinFilePaths, pipeline.GeneratedPathRoots(scanPaths))
	}
	if len(kotlinFilePaths) == 0 {
		return nil
	}
	repoDir := oracle.FindRepoDir(scanPaths)
	if repoDir == "" {
		return nil
	}
	cachedTypes := oracle.CachePath(scanPaths)
	if cachedTypes == "" {
		return nil
	}
	if _, err := os.Stat(cachedTypes); err != nil {
		return nil
	}
	manifestKey := scanner.FindingsBundleManifestKey(repoDir, scanPaths)
	if manifestKey == "" {
		return nil
	}
	prior, ok := scanner.LoadFindingsBundleManifest(repoDir, manifestKey)
	if !ok {
		if verbose {
			fmt.Fprintln(os.Stderr, "verbose: oracle freshness gate: no prior bundle manifest — falling back to lazy load")
		}
		perf.AddEntryDetails(tracker, "freshnessGateNoManifest", 0, nil, nil)
		return nil
	}
	stale := scanner.StaleOracleCandidates(kotlinFilePaths, prior, scanner.StatFile, oracleContentHashProvider)
	if len(stale) == 0 {
		if verbose {
			fmt.Fprintln(os.Stderr, "verbose: oracle freshness gate: manifest is in sync with current file stats")
		}
		return nil
	}
	changedCount := len(stale)
	cacheDir, err := oracle.CacheDir(repoDir)
	if err == nil {
		// The oracle run spells its entries' paths, and keys its scope,
		// under the same repository root.
		scope.Root = repoDir
		stale = oracle.ExpandStaleOraclePaths(oracleStore, cacheDir, kotlinFilePaths, stale, scope)
	}
	if verbose {
		preview := stale
		if len(preview) > 5 {
			preview = preview[:5]
		}
		fmt.Fprintf(os.Stderr, "verbose: oracle freshness gate: %d stale path(s); preview=[%s]\n",
			len(stale), strings.Join(preview, ", "))
	}
	perf.AddEntryDetails(tracker, "freshnessGateStaleCandidates", 0, map[string]int64{
		"changed":   int64(changedCount),
		"stale":     int64(len(stale)),
		"checked":   int64(len(kotlinFilePaths)),
		"priorSize": int64(len(prior.FileStats)),
	}, nil)
	return stale
}

// oracleContentHashProvider adapts oracle.ContentHash to the
// scanner.ContentHashProvider signature so the freshness gate can
// fall back to content-hash comparison when a path's stat differs
// from the prior manifest entry. Routed through hashutil's
// process-scoped memo so the same file hashed elsewhere in the run
// (parse phase, cache classifier) only pays the hash cost once.
func oracleContentHashProvider(path string) (string, bool) {
	hash, err := oracle.ContentHash(path)
	if err != nil || hash == "" {
		return "", false
	}
	return hash, true
}
