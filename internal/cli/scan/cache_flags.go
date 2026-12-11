package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// cacheFlags are the scan flags that bypass, clear or relocate krit's caches.
// A new cache flag adds its field and registration here; when a delegated
// scan must honour it, it also adds the field to daemon.CacheOptions and
// daemonOptions copies it (#2198).
type cacheFlags struct {
	NoCache          *bool
	NoParseCache     *bool
	ParseCacheCapMB  *int
	NoResourceCache  *bool
	ClearCache       *bool
	CacheDir         *string
	StoreDir         *string
	NoCrossFileCache *bool
}

func (g *cacheFlags) register(fs *flag.FlagSet) {
	g.NoCache = fs.Bool("no-cache", false, "Disable every cache that can change findings: incremental analysis, cross-file index and findings, findings bundle, Android findings, resource index, file walk, tracked files, type index, library profile, oracle and FIR check caches (none is read or written). In process, the content-keyed parse cache and the content-hash memo stay on; when a change affects parsing, the grammar or tree repair, the cold baseline is --no-daemon --no-cache --no-parse-cache")
	g.NoParseCache = fs.Bool("no-parse-cache", false, "Disable the on-disk tree-sitter parse cache: every file not replayed from the findings or analysis cache is parsed (a daemon-delegated scan also skips the daemon's in-memory parsed trees)")
	g.ParseCacheCapMB = fs.Int("parse-cache-cap-mb", 0, "Size cap in MB for .krit/parse-cache/ (0 = use config or default 1024; negative = unlimited). Runs in-process")
	g.NoResourceCache = fs.Bool("no-resource-cache", false, "Disable the on-disk Android values-XML ResourceIndex cache (forces re-parse of every values XML file)")
	g.ClearCache = fs.Bool("clear-cache", false, "Delete all on-disk caches (incremental, parse) and exit")
	g.CacheDir = fs.String("cache-dir", "", "Override incremental cache directory (default: <repo>/.krit/cache). Runs in-process")
	g.StoreDir = fs.String("store-dir", "", "Unified store directory (enables store-backed incremental cache; default: .krit/store when present). Runs in-process")
	g.NoCrossFileCache = fs.Bool("no-cross-file-cache", false, "Disable the on-disk cross-file index cache (forces a full crossFileAnalysis rebuild). Runs in-process unless --no-cache is set")
}

// daemonOptions is the cache part of a delegated scan's analyze-project
// request.
func (g *cacheFlags) daemonOptions() daemon.CacheOptions {
	return daemon.CacheOptions{
		NoCache:      *g.NoCache,
		NoParseCache: *g.NoParseCache,
	}
}
