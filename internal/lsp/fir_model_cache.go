package lsp

// fir_model_cache.go — the FIR compile context of each source set an open
// file falls in (#2313), so a save does not reload the build model. An entry
// lives until the model files change (gradlemodel.Identity).

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// firModelCache holds one entry per model directory.
type firModelCache struct {
	mu      sync.Mutex
	entries map[string]*firModelEntry
	// testLoads, when set, counts the compile contexts loaded.
	testLoads func()
}

type firModelEntry struct {
	identity string
	model    *gradlemodel.Model
	contexts map[firModelKey]scan.FIRModelContext
}

// firModelKey names the source sets a file falls in, the krit.yml that adds
// its compiler plugins, and the classpath entries missing on disk, so a jar a
// build writes later reloads the context.
type firModelKey struct {
	sourceSets string
	missing    string
	cfg        *config.Config
}

func newFIRModelCache() *firModelCache {
	return &firModelCache{entries: map[string]*firModelEntry{}}
}

// load returns the FIR compile context of the file at path. A file in no
// source set of its model, or one whose context synthesizes R stubs from
// res/ (an R jar is missing), is loaded each time.
func (c *firModelCache) load(path string, cfg *config.Config, verbose bool, out io.Writer) (scan.FIRModelContext, error) {
	dir := gradlemodel.Discover(path)
	if dir == "" {
		return c.loadContext(path, cfg, verbose, out)
	}
	identity := gradlemodel.Identity(dir)
	if identity == "" || identity == "unreadable" {
		return c.loadContext(path, cfg, verbose, out)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[dir]
	if entry == nil || entry.identity != identity {
		delete(c.entries, dir)
		model, _, err := gradlemodel.Load(dir)
		if err != nil {
			return c.loadContext(path, cfg, verbose, out)
		}
		entry = &firModelEntry{identity: identity, model: model, contexts: map[firModelKey]scan.FIRModelContext{}}
		c.entries[dir] = entry
	}
	own := entry.model.SourceSetsAt([]string{path})
	if own == nil {
		return c.loadContext(path, cfg, verbose, out)
	}
	_, missing := entry.model.CompileContext([]string{path}).ClasspathWithMissing()
	if slices.ContainsFunc(missing, func(entry string) bool { return filepath.Base(entry) == "R.jar" }) {
		return c.loadContext(path, cfg, verbose, out)
	}
	key := firModelKey{sourceSets: strings.Join(own.SourceSetIDs(), "\n"), missing: strings.Join(missing, "\n"), cfg: cfg}
	if m, ok := entry.contexts[key]; ok {
		return m, nil
	}
	m, err := c.loadContext(path, cfg, verbose, out)
	if err == nil {
		entry.contexts[key] = m
	}
	return m, err
}

func (c *firModelCache) loadContext(path string, cfg *config.Config, verbose bool, out io.Writer) (scan.FIRModelContext, error) {
	if c.testLoads != nil {
		c.testLoads()
	}
	return scan.LoadFIRModelContext([]string{path}, cfg, verbose, out)
}
