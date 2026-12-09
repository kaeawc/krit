package lsp

// fir_model_cache.go — the FIR compile context of each source set an open
// file falls in (#2313), so a save does not reload the build model. An entry
// lives until the model files change (gradlemodel.Identity), and a context
// reloads when a classpath jar, a source root or a srcjar appears or changes.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// maxFIRModelContexts caps the contexts one model directory keeps.
const maxFIRModelContexts = 32

// firModelCache holds one entry per model directory. Loads run outside mu;
// concurrent loads of the same model or context share one (flights).
type firModelCache struct {
	mu      sync.Mutex
	entries map[string]*firModelEntry
	flights map[string]*firFlight
	// testLoads, when set, sees the path of each compile context loaded.
	testLoads func(path string)
	// warned holds the model warnings already written: an unbuilt Android checkout reloads its context
	// on every check (a missing R jar), and its R stub warning would repeat each time (#2131).
	warned sync.Map
}

// onceWarnings writes each "warning:" line to out once per cache, every other line as it comes.
type onceWarnings struct {
	out    io.Writer
	warned *sync.Map
}

func (w onceWarnings) Write(p []byte) (int, error) {
	for _, line := range strings.SplitAfter(string(p), "\n") {
		if strings.HasPrefix(line, "warning:") {
			if _, seen := w.warned.LoadOrStore(strings.TrimSpace(line), true); seen {
				continue
			}
		}
		if _, err := io.WriteString(w.out, line); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

type firModelEntry struct {
	identity string
	model    *gradlemodel.Model
	// contexts keeps one context per source-set list; a newer key replaces it.
	contexts map[string]*firModelSlot
	tick     uint64
}

type firModelSlot struct {
	key  firModelKey
	ctx  scan.FIRModelContext
	used uint64
}

// firModelKey names the source sets a file falls in, the krit.yml that adds
// its compiler plugins, the classpath entries missing on disk, the source
// roots present on disk and a size and mtime stamp of each srcjar, so a jar,
// generated root or srcjar a build writes later reloads the context.
type firModelKey struct {
	sourceSets string
	missing    string
	roots      string
	srcjars    string
	cfg        *config.Config
}

// firFlight is one load other callers of the same key wait on.
type firFlight struct {
	done  chan struct{}
	model *gradlemodel.Model
	ctx   scan.FIRModelContext
	err   error
}

func newFIRModelCache() *firModelCache {
	return &firModelCache{entries: map[string]*firModelEntry{}, flights: map[string]*firFlight{}}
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
	entry, err := c.entry(dir, identity)
	if err != nil {
		return c.loadContext(path, cfg, verbose, out)
	}
	own := entry.model.SourceSetsAt([]string{path})
	if own == nil {
		return c.loadContext(path, cfg, verbose, out)
	}
	compile := entry.model.CompileContext([]string{path})
	_, missing := compile.ClasspathWithMissing()
	if slices.ContainsFunc(missing, func(entry string) bool { return filepath.Base(entry) == "R.jar" }) {
		return c.loadContext(path, cfg, verbose, out)
	}
	sets := strings.Join(own.SourceSetIDs(), "\n")
	key := firModelKey{
		sourceSets: sets,
		missing:    strings.Join(missing, "\n"),
		roots:      strings.Join(compile.SourceDirs(), "\n"),
		srcjars:    srcjarStamps(compile),
		cfg:        cfg,
	}
	flightKey := fmt.Sprintf("ctx\x00%s\x00%s\x00%v", dir, identity, key)

	c.mu.Lock()
	if slot := entry.contexts[sets]; slot != nil && slot.key == key {
		entry.tick++
		slot.used = entry.tick
		ctx := slot.ctx
		c.mu.Unlock()
		return ctx, nil
	}
	flight, leader := c.startFlightLocked(flightKey)
	c.mu.Unlock()
	if !leader {
		<-flight.done
		return flight.ctx, flight.err
	}

	flight.ctx, flight.err = c.loadContext(path, cfg, verbose, out)
	c.mu.Lock()
	if flight.err == nil && c.entries[dir] == entry {
		entry.tick++
		entry.contexts[sets] = &firModelSlot{key: key, ctx: flight.ctx, used: entry.tick}
		evictOldestLocked(entry)
	}
	c.finishFlightLocked(flightKey, flight)
	c.mu.Unlock()
	return flight.ctx, flight.err
}

// modelAt returns the cached build model of the file at path, or nil when the
// file has none or it cannot be read.
func (c *firModelCache) modelAt(path string) *gradlemodel.Model {
	dir := gradlemodel.Discover(path)
	if dir == "" {
		return nil
	}
	identity := gradlemodel.Identity(dir)
	if identity == "" || identity == "unreadable" {
		return nil
	}
	entry, err := c.entry(dir, identity)
	if err != nil {
		return nil
	}
	return entry.model
}

// entry returns the cached model of dir at identity, loading it once when it
// is absent or stale.
func (c *firModelCache) entry(dir, identity string) (*firModelEntry, error) {
	flightKey := "model\x00" + dir + "\x00" + identity
	c.mu.Lock()
	if entry := c.entries[dir]; entry != nil && entry.identity == identity {
		c.mu.Unlock()
		return entry, nil
	}
	flight, leader := c.startFlightLocked(flightKey)
	c.mu.Unlock()
	if !leader {
		<-flight.done
		if flight.err != nil {
			return nil, flight.err
		}
		return c.installedEntry(dir, identity, flight.model), nil
	}

	flight.model, _, flight.err = gradlemodel.Load(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	var entry *firModelEntry
	if flight.err == nil {
		entry = &firModelEntry{identity: identity, model: flight.model, contexts: map[string]*firModelSlot{}}
		c.entries[dir] = entry
	} else {
		delete(c.entries, dir)
	}
	c.finishFlightLocked(flightKey, flight)
	return entry, flight.err
}

// installedEntry returns the entry a finished model flight installed, or an
// uncached one when a newer identity replaced it meanwhile.
func (c *firModelCache) installedEntry(dir, identity string, model *gradlemodel.Model) *firModelEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[dir]; entry != nil && entry.identity == identity {
		return entry
	}
	return &firModelEntry{identity: identity, model: model, contexts: map[string]*firModelSlot{}}
}

func (c *firModelCache) startFlightLocked(key string) (*firFlight, bool) {
	if flight := c.flights[key]; flight != nil {
		return flight, false
	}
	flight := &firFlight{done: make(chan struct{})}
	c.flights[key] = flight
	return flight, true
}

func (c *firModelCache) finishFlightLocked(key string, flight *firFlight) {
	delete(c.flights, key)
	close(flight.done)
}

// evictOldestLocked drops the least recently used contexts above the cap.
func evictOldestLocked(entry *firModelEntry) {
	for len(entry.contexts) > maxFIRModelContexts {
		oldest := ""
		var oldestUsed uint64
		for sets, slot := range entry.contexts {
			if oldest == "" || slot.used < oldestUsed {
				oldest, oldestUsed = sets, slot.used
			}
		}
		delete(entry.contexts, oldest)
	}
}

// srcjarStamps lists the size and mtime of each srcjar the model lists, so a
// rebuilt srcjar reloads the context, which unpacks it again.
func srcjarStamps(m *gradlemodel.Model) string {
	var b strings.Builder
	for _, project := range m.Projects {
		for _, set := range project.SourceSets {
			for _, jar := range set.GeneratedSourceJars {
				if info, err := os.Stat(jar); err == nil {
					fmt.Fprintf(&b, "%s\x00%d\x00%d\n", jar, info.Size(), info.ModTime().UnixNano())
				} else {
					fmt.Fprintf(&b, "%s\x00missing\n", jar)
				}
			}
		}
	}
	return b.String()
}

func (c *firModelCache) loadContext(path string, cfg *config.Config, verbose bool, out io.Writer) (scan.FIRModelContext, error) {
	if c.testLoads != nil {
		c.testLoads(path)
	}
	if out != nil {
		out = onceWarnings{out: out, warned: &c.warned}
	}
	return scan.LoadFIRModelContext([]string{path}, cfg, verbose, out)
}
