package lsp

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/jsonrpc"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/projectroot"
)

// rootMarkerRegistrationID names the server's watcher registration; the
// client echoes it back as the id of its response.
const rootMarkerRegistrationID = "krit/watchRootMarkers"

// registerRootMarkerWatchers asks a client that supports dynamic registration
// to report changes to project root markers (#2246). Other clients keep the
// memoized roots until a config reload.
func (s *Server) registerRootMarkerWatchers() {
	if !s.watchRootMarkers {
		return
	}
	names := projectroot.MarkerNames()
	watchers := make([]FileSystemWatcher, 0, len(names))
	for _, name := range names {
		watchers = append(watchers, FileSystemWatcher{GlobPattern: "**/" + name})
	}
	for _, name := range bazelWatchedNames {
		watchers = append(watchers, FileSystemWatcher{GlobPattern: "**/" + name})
	}
	watchers = append(watchers, FileSystemWatcher{GlobPattern: bazelModelGlob})
	for _, ext := range oracleSourceExts {
		watchers = append(watchers, FileSystemWatcher{GlobPattern: "**/*" + ext})
	}
	jsonrpc.WriteMessage(s.writer, &s.mu, struct {
		JSONRPC string             `json:"jsonrpc"`
		ID      string             `json:"id"`
		Method  string             `json:"method"`
		Params  RegistrationParams `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      rootMarkerRegistrationID,
		Method:  "client/registerCapability",
		Params: RegistrationParams{Registrations: []Registration{{
			ID:              rootMarkerRegistrationID,
			Method:          "workspace/didChangeWatchedFiles",
			RegisterOptions: DidChangeWatchedFilesRegistrationOptions{Watchers: watchers},
		}}},
	})
}

// handleDidChangeWatchedFiles drops the roots and analyzers a created or
// deleted root marker, or an edited krit.yml, makes stale.
func (s *Server) handleDidChangeWatchedFiles(req *Request) {
	var params DidChangeWatchedFilesParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.log.Warn("didChangeWatchedFiles params error", "err", err)
		return
	}
	markers := projectroot.MarkerNames()
	dirs := map[string]bool{}
	bazelChanged := false
	var sources []string
	for _, change := range params.Changes {
		path := uriToPath(change.URI)
		name := filepath.Base(path)
		if isBazelModelInput(path) {
			bazelChanged = true
		}
		if isOracleSource(path) {
			sources = append(sources, path)
		}
		if !slices.Contains(markers, name) {
			continue
		}
		// An edit changes which directory is a root only for a config file.
		if change.Type == FileChangeChanged && !slices.Contains(config.Filenames, name) {
			continue
		}
		dirs[filepath.Dir(path)] = true
	}
	s.dropChangedSources(sources)
	if len(dirs) > 0 {
		s.logInfo("didChangeWatchedFiles: root markers changed in %d directories", len(dirs))
		s.rootsChanged(dirs)
	}
	if bazelChanged {
		s.refreshBazelModel()
	}
}

// oracleSourceExts are the extensions of files the oracle indexes.
var oracleSourceExts = []string{".kt", ".kts", ".java"}

// isOracleSource reports whether the oracle indexes the file at path.
func isOracleSource(path string) bool {
	return slices.Contains(oracleSourceExts, filepath.Ext(path))
}

// dropChangedSources removes the oracle records of files changed outside the
// server's view, since their recorded positions may name other code now, and
// schedules a re-index of each. It also keeps the paths for the next index
// install, whose build may have read the files before they changed.
func (s *Server) dropChangedSources(paths []string) {
	if len(paths) == 0 {
		return
	}
	s.reindexSources(paths, func() { s.removeChangedSources(paths) })
}

// removeChangedSources is dropChangedSources without the re-index.
func (s *Server) removeChangedSources(paths []string) {
	now := time.Now()
	s.sourceMu.Lock()
	if s.sourceChanges == nil {
		s.sourceChanges = map[string]time.Time{}
	}
	for _, path := range paths {
		s.sourceChanges[path] = now
	}
	idx := s.oracleIndex()
	s.sourceMu.Unlock()
	if idx == nil {
		return
	}
	s.removeIndexedFiles(idx, paths)
	s.logInfo("didChangeWatchedFiles: dropped oracle records of %d changed sources", len(paths))
}

// removeIndexedFiles removes the records of each path from idx under the key
// the index uses for it, which may spell the path differently.
func (s *Server) removeIndexedFiles(idx *oracle.Index, paths []string) {
	for _, key := range s.fileKeys.match(idx, paths) {
		idx.RemoveFile(key)
	}
}

// indexedFileKeys returns the keys idx records paths under.
func indexedFileKeys(idx *oracle.Index, paths []string) []string {
	return matchingFileKeys(idx.Files(), paths)
}

// fileKeyCache holds the canonical forms of an index's file keys, rebuilt only
// when the index adds a key, so each file event need not scan every key.
type fileKeyCache struct {
	mu      sync.Mutex
	idx     *oracle.Index
	keyGen  uint64
	byCanon map[bool]map[string][]string
}

// match returns the keys idx records paths under, or recorded and dropped.
func (c *fileKeyCache) match(idx *oracle.Index, paths []string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Read the generation first, so a key added during the rebuild rebuilds again.
	if gen := idx.KeyGeneration(); c.idx != idx || c.keyGen != gen || c.byCanon == nil {
		c.idx, c.keyGen = idx, gen
		c.byCanon = canonicalKeys(append(idx.Files(), idx.DroppedPaths()...))
	}
	return lookupCanonicalKeys(c.byCanon, paths)
}

// matchingFileKeys returns the keys among candidates that name one of paths.
// Paths match as openDocument matches URIs: a Windows-form key matches any
// spelling of its drive path, and any other key matches only its exact
// decoded path.
func matchingFileKeys(candidates, paths []string) []string {
	return lookupCanonicalKeys(canonicalKeys(candidates), paths)
}

// canonicalKeys groups keys by path semantics and canonical path.
func canonicalKeys(keys []string) map[bool]map[string][]string {
	byCanon := map[bool]map[string][]string{false: {}, true: {}}
	for _, key := range keys {
		win := windowsPathSemantics(key)
		canon := canonicalDocPath(key, win)
		byCanon[win][canon] = append(byCanon[win][canon], key)
	}
	return byCanon
}

// lookupCanonicalKeys returns the keys in byCanon that name one of paths.
func lookupCanonicalKeys(byCanon map[bool]map[string][]string, paths []string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, path := range paths {
		for _, win := range []bool{false, true} {
			for _, key := range byCanon[win][canonicalDocPath(path, win)] {
				if !seen[key] {
					seen[key] = true
					keys = append(keys, key)
				}
			}
		}
	}
	return keys
}

// noticeSavedConfig rebuilds the analyzer of a root whose krit.yml was saved,
// for clients that do not watch files.
func (s *Server) noticeSavedConfig(uri string) {
	path := uriToPath(uri)
	if slices.Contains(config.Filenames, filepath.Base(path)) {
		s.rootsChanged(map[string]bool{filepath.Dir(path): true})
	}
}

type openDoc struct {
	uri, path string
	content   []byte
}

// rootsChanged forgets the memoized document roots and the analyzers of the
// roots in dirs, then re-publishes the open documents whose analyzer changed.
// A change in the workspace folder's own root re-records that root and drops
// every per-root analyzer, which were chosen against it.
func (s *Server) rootsChanged(dirs map[string]bool) {
	if s.analyzer == nil {
		return
	}
	var docs []openDoc
	s.docsMu.Lock()
	for uri, doc := range s.docs {
		path := uriToPath(uri)
		if strings.HasSuffix(path, ".kt") || strings.HasSuffix(path, ".kts") {
			docs = append(docs, openDoc{uri: uri, path: path, content: doc.Content})
		}
	}
	s.docsMu.Unlock()

	// The workspace folder's own krit.yml or marker changed: reload its config before the analyzers are rebuilt.
	if s.rootURI != "" && dirs[filepath.Clean(uriToPath(s.rootURI))] {
		s.loadConfigAndBuildDispatcher()
	}

	s.analyzeMu.Lock()
	before := make(map[string]*pipeline.SingleFileAnalyzer, len(docs))
	for _, d := range docs {
		a, _ := s.rootAnalyzerLocked(d.path)
		before[d.uri] = a
	}
	s.dirRoots = nil
	wsPath := ""
	if s.rootURI != "" {
		wsPath = filepath.Clean(uriToPath(s.rootURI))
	}
	workspaceChanged := dirs[s.analyzer.Dispatcher.ProjectRoot()] || (wsPath != "" && dirs[wsPath])
	if workspaceChanged {
		if wsPath != "" {
			s.analyzer.SetProjectRootFor([]string{wsPath})
		}
		s.rootAnalyzers, s.rootCfgs = nil, nil
	} else {
		for dir := range dirs {
			if s.rootAnalyzers[dir] != s.analyzer {
				delete(s.rootAnalyzers, dir)
				delete(s.rootCfgs, dir)
			}
		}
	}
	var changed []openDoc
	for _, d := range docs {
		if a, _ := s.rootAnalyzerLocked(d.path); workspaceChanged || before[d.uri] != a {
			changed = append(changed, d)
		}
	}
	s.analyzeMu.Unlock()

	for _, d := range changed {
		s.analyzeAndPublish(d.uri, d.content)
		s.scheduleFIR(d.uri)
	}
}
