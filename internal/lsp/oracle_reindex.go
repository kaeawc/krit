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
	key     string
	path    string
	gen     uint64
	timer   *time.Timer
	running bool
	// armed counts debounce timers that have neither fired nor been stopped.
	armed int
	// again is set when the debounce fires while a run is in flight, so the
	// run repeats for the newer content instead of overlapping it.
	again bool
}

// reindexKey is the canonical form of path that re-index state is keyed by.
func reindexKey(path string) string {
	return canonicalDocPath(path, windowsPathSemantics(path))
}

// setReindexAnalyzer binds re-indexes to a and the index idx it built, so a
// run installs records only while idx is the current index. A source index
// has no call records, and adding one file's would make a workspace rename
// edit only that file's calls. nil stops re-indexes and cancels the pending ones.
func (s *Server) setReindexAnalyzer(a oracleFileAnalyzer, idx *oracle.Index) {
	s.reindexMu.Lock()
	defer s.reindexMu.Unlock()
	if a == nil || idx == nil {
		a, idx = nil, nil
	}
	s.reindexAnalyzer, s.reindexIndex = a, idx
	if a != nil {
		return
	}
	for _, st := range s.reindexFiles {
		if st.timer != nil && st.timer.Stop() {
			st.armed--
		}
		// A run in flight finds its generation changed and installs nothing.
		st.gen++
		s.forgetIdleReindexLocked(st)
	}
}

// unbindReindexUnless stops re-indexes unless idx is the index they are bound to.
func (s *Server) unbindReindexUnless(idx *oracle.Index) {
	s.reindexMu.Lock()
	bound := s.reindexIndex
	s.reindexMu.Unlock()
	if bound != nil && bound != idx {
		s.setReindexAnalyzer(nil, nil)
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
				st = &fileReindex{key: key}
				s.reindexFiles[key] = st
			}
			st.path = path
			st.gen++
			if st.timer != nil && st.timer.Stop() {
				st.armed--
			}
			st.armed++
			st.timer = time.AfterFunc(reindexDebounceDelay, func() { s.runReindex(st) })
		}
	}
	if drop != nil {
		drop()
	}
}

// forgetIdleReindexLocked removes st from reindexFiles when no run of it is in
// flight or armed. reindexMu must be held.
func (s *Server) forgetIdleReindexLocked(st *fileReindex) {
	if !st.running && st.armed == 0 && s.reindexFiles[st.key] == st {
		delete(s.reindexFiles, st.key)
	}
}

// runReindex re-indexes st's file, one run at a time, repeating while newer
// changes arrive during a run.
func (s *Server) runReindex(st *fileReindex) {
	s.reindexMu.Lock()
	st.armed--
	if st.running {
		st.again = true
		s.reindexMu.Unlock()
		return
	}
	st.running = true
	for {
		st.again = false
		path, gen, analyzer, idx := st.path, st.gen, s.reindexAnalyzer, s.reindexIndex
		s.reindexMu.Unlock()
		applied := s.reindexFile(analyzer, idx, st, path, gen)
		s.reindexMu.Lock()
		if st.again {
			continue
		}
		st.running = false
		s.forgetIdleReindexLocked(st)
		done := s.reindexDone
		s.reindexMu.Unlock()
		if done != nil {
			done(path, applied)
		}
		return
	}
}

// reindexFile analyzes path from disk and installs its records in idx,
// clearing its dropped mark, unless a newer change to the file arrived
// meanwhile or idx is not the current index. A save that finds idx not yet
// installed is replayed when it is (see setOracleIndexReadAt). It reports
// whether it installed the records.
func (s *Server) reindexFile(analyzer oracleFileAnalyzer, idx *oracle.Index, st *fileReindex, path string, gen uint64) bool {
	if analyzer == nil || idx == nil {
		return false
	}
	readAt := time.Now()
	var file *oracle.File
	// disk is the text the analysis reads, nil for a deleted file.
	disk, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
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
	// An open buffer edited away from the analyzed text uses what the records
	// do not show, and didChange starts no re-index; its edit hook drops them.
	if doc := s.openDocument(path); doc != nil {
		s.docsMu.Lock()
		differs := !bytes.Equal(doc.Content, disk)
		s.docsMu.Unlock()
		if differs {
			s.logInfo("oracle re-index: %s has unsaved edits, records not installed", path)
			return false
		}
	}
	// sourceMu orders this against an index install, which clears fileIndexedAt.
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	if s.oracleIdx.Load() != idx {
		return false
	}
	keys := s.fileKeys.match(idx, []string{path})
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

// reindexDroppedClosedFile re-indexes a closed file whose records are dropped.
// A re-index skips a file while its open buffer differs from disk, as for a
// file deleted on disk, and closing the buffer makes the disk text current.
func (s *Server) reindexDroppedClosedFile(path string) {
	idx := s.oracleIndex()
	if idx == nil || !isOracleSource(path) {
		return
	}
	if len(matchingFileKeys(idx.DroppedPaths(), []string{path})) > 0 {
		s.reindexSources([]string{path}, nil)
	}
}

// dropUnsavedRecords is the daemon's refresh hook. The daemon analyzes files
// on disk, not buffers, so an edited buffer's records are removed until a save
// re-indexes the file. A buffer whose text is the file the records were read
// from keeps them.
func (s *Server) dropUnsavedRecords(uri string, content []byte) bool {
	// reindexMu orders the disk comparison and removal against a re-index
	// install, so an older hook cannot remove the records of a newer save.
	s.reindexMu.Lock()
	defer s.reindexMu.Unlock()
	idx := s.oracleIndex()
	if idx == nil {
		return false
	}
	path := uriToPath(uri)
	// The buffer was edited after the hook read it; the hook for the newer text decides.
	if doc := s.openDocument(path); doc != nil {
		s.docsMu.Lock()
		replaced := !bytes.Equal(doc.Content, content)
		s.docsMu.Unlock()
		if replaced {
			return false
		}
	}
	if disk, err := os.ReadFile(path); err == nil && bytes.Equal(disk, content) && !s.changedSinceIndexed(path) {
		return false
	}
	if s.dropDecided != nil {
		s.dropDecided(path)
	}
	s.removeIndexedFiles(idx, []string{path})
	return false
}
