package lsp

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

// oracleFileAnalyzer re-analyzes source files as they are on disk.
// *oracle.Daemon implements it with the krit-fir analyzeFiles request.
type oracleFileAnalyzer interface {
	AnalyzeFiles(files []string) (*oracle.Data, error)
}

// reindexDebounceDelay coalesces the didSave and watched-file events one save
// sends into one re-index of the file.
var reindexDebounceDelay = 200 * time.Millisecond

// fileReindex is the re-index state of one source file. gen counts the change
// events for the file; a run installs its result only if no event arrived
// since it started, so the newest content wins.
type fileReindex struct {
	path    string
	gen     uint64
	timer   *time.Timer
	running bool
	// again is set when the debounce fires while a run is in flight, so the
	// run repeats for the newer content instead of overlapping it.
	again bool
}

// reindexKey is the canonical form of path that re-index state is keyed by.
func reindexKey(path string) string {
	return canonicalDocPath(path, windowsPathSemantics(path))
}

// setReindexAnalyzer sets the analyzer re-indexes use; nil stops them and
// cancels the pending ones.
func (s *Server) setReindexAnalyzer(a oracleFileAnalyzer) {
	s.reindexMu.Lock()
	defer s.reindexMu.Unlock()
	s.reindexAnalyzer = a
	if a != nil {
		return
	}
	for _, st := range s.reindexFiles {
		if st.timer != nil {
			st.timer.Stop()
		}
		// A run in flight finds its generation changed and installs nothing.
		st.gen++
	}
}

// reindexSources schedules a debounced re-index of each path. drop, when set,
// runs before any re-index can start, so a run never installs records that
// drop then removes.
func (s *Server) reindexSources(paths []string, drop func()) {
	s.reindexMu.Lock()
	defer s.reindexMu.Unlock()
	if s.reindexAnalyzer != nil {
		if s.reindexFiles == nil {
			s.reindexFiles = map[string]*fileReindex{}
		}
		for _, path := range paths {
			key := reindexKey(path)
			st := s.reindexFiles[key]
			if st == nil {
				st = &fileReindex{}
				s.reindexFiles[key] = st
			}
			st.path = path
			st.gen++
			if st.timer != nil {
				st.timer.Stop()
			}
			st.timer = time.AfterFunc(reindexDebounceDelay, func() { s.runReindex(st) })
		}
	}
	if drop != nil {
		drop()
	}
}

// runReindex re-indexes st's file, one run at a time, repeating while newer
// changes arrive during a run.
func (s *Server) runReindex(st *fileReindex) {
	s.reindexMu.Lock()
	if st.running {
		st.again = true
		s.reindexMu.Unlock()
		return
	}
	st.running = true
	for {
		st.again = false
		path, gen, analyzer := st.path, st.gen, s.reindexAnalyzer
		s.reindexMu.Unlock()
		applied := s.reindexFile(analyzer, st, path, gen)
		s.reindexMu.Lock()
		if st.again {
			continue
		}
		st.running = false
		done := s.reindexDone
		s.reindexMu.Unlock()
		if done != nil {
			done(path, applied)
		}
		return
	}
}

// reindexFile analyzes path from disk and installs its records in the current
// index, clearing its dropped mark, unless a newer change to the file or a new
// index arrived meanwhile. It reports whether it installed them.
func (s *Server) reindexFile(analyzer oracleFileAnalyzer, st *fileReindex, path string, gen uint64) bool {
	idx := s.oracleIndex()
	if analyzer == nil || idx == nil {
		return false
	}
	readAt := time.Now()
	var file *oracle.File
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		// No text of a deleted file uses anything.
		file = &oracle.File{}
	} else {
		data, err := analyzer.AnalyzeFiles([]string{path})
		if err != nil {
			s.log.Warn("oracle re-index failed", "path", path, "err", err)
			return false
		}
		file = analyzedFile(data, path)
		if file == nil {
			s.logInfo("oracle re-index: no records returned for %s", path)
			return false
		}
	}

	s.reindexMu.Lock()
	defer s.reindexMu.Unlock()
	if st.gen != gen {
		return false
	}
	// sourceMu orders this against an index install, which clears fileIndexedAt.
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	if s.oracleIdx.Load() != idx {
		return false
	}
	keys := matchingFileKeys(append(idx.Files(), idx.DroppedPaths()...), []string{path})
	if len(keys) == 0 {
		keys = []string{path}
	}
	for _, key := range keys {
		idx.ApplyFileUpdate(key, file)
	}
	if s.fileIndexedAt == nil {
		s.fileIndexedAt = map[string]time.Time{}
	}
	s.fileIndexedAt[reindexKey(path)] = readAt
	s.logInfo("oracle re-index: installed records of %s", path)
	return true
}

// analyzedFile returns the facts data holds for path, under any spelling.
func analyzedFile(data *oracle.Data, path string) *oracle.File {
	if data == nil {
		return nil
	}
	if f := data.Files[path]; f != nil {
		return f
	}
	keys := make([]string, 0, len(data.Files))
	for key := range data.Files {
		keys = append(keys, key)
	}
	for _, key := range matchingFileKeys(keys, []string{path}) {
		if f := data.Files[key]; f != nil {
			return f
		}
	}
	return nil
}

// dropUnsavedRecords is the daemon's refresh hook. The daemon analyzes files
// on disk, not buffers, so an edited buffer's records are removed until a save
// re-indexes the file. A buffer whose text is the file the records were read
// from keeps them.
func (s *Server) dropUnsavedRecords(uri string, content []byte) bool {
	idx := s.oracleIndex()
	if idx == nil {
		return false
	}
	path := uriToPath(uri)
	if disk, err := os.ReadFile(path); err == nil && bytes.Equal(disk, content) && !s.changedSinceIndexed(path) {
		return false
	}
	removeIndexedFiles(idx, []string{path})
	return false
}
