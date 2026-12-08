package lsp

import (
	"bytes"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

// oracleIndex returns the current oracle FQN index, or nil if none has been
// loaded yet.
func (s *Server) oracleIndex() *oracle.Index {
	if s == nil {
		return nil
	}
	return s.oracleIdx.Load()
}

// SetOracleIndex installs a new index. Tests use this directly; production
// callers will route through the workspace-init path in a later milestone.
func (s *Server) SetOracleIndex(idx *oracle.Index) {
	s.setOracleIndexReadAt(idx, time.Now())
}

// setOracleIndexReadAt installs idx, built from files read no earlier than readAt.
func (s *Server) setOracleIndexReadAt(idx *oracle.Index, readAt time.Time) {
	s.sourceMu.Lock()
	s.oracleIndexedAt.Store(readAt.UnixNano())
	s.oracleIdx.Store(idx)
	// Re-index times describe the records of the index this one replaces.
	s.fileIndexedAt = nil
	var changed []string
	for path, at := range s.sourceChanges {
		if !at.Before(readAt) {
			changed = append(changed, path)
		}
	}
	s.sourceChanges = nil
	// Saved files keep their records: rename refuses them by mtime until a re-index.
	var saved []string
	for path, at := range s.savedSources {
		if !at.Before(readAt) {
			saved = append(saved, path)
		}
	}
	s.savedSources = nil
	s.sourceMu.Unlock()
	s.unbindReindexUnless(idx)
	if idx != nil && len(changed) > 0 {
		// The build may have read these files before the change it was told about.
		s.removeIndexedFiles(idx, changed)
		s.logInfo("oracle index: dropped records of %d sources changed during the build", len(changed))
	}
	// Re-index runs for these files found no index, or an older one, to install into.
	if idx != nil {
		s.reindexSources(append(changed, saved...), nil)
	}
	s.refreshEditedDocuments(idx)
}

// refreshEditedDocuments runs OracleRefresh against idx for every buffer edited
// in the session, since idx was built from disk and a refresh that ran earlier
// updated no index or an older one. Without the hook the buffers stay stale,
// and rename checks them against the file on disk.
func (s *Server) refreshEditedDocuments(idx *oracle.Index) {
	if idx == nil {
		return
	}
	type edited struct {
		doc     *Document
		content []byte
	}
	var docs []edited
	s.docsMu.Lock()
	for _, doc := range s.docs {
		if doc.oracleEdited {
			doc.oracleStale, doc.oracleRefreshed = true, false
			docs = append(docs, edited{doc, doc.Content})
		}
	}
	refresh := s.oracleRefresh()
	s.docsMu.Unlock()
	if refresh == nil {
		return
	}
	for _, e := range docs {
		s.finishOracleRefresh(e.doc, idx, e.content, refresh(e.doc.URI, e.content))
	}
}

// finishOracleRefresh records that OracleRefresh processed content against idx.
// A refresh with no index, against one since replaced, or of content since
// edited changes nothing. Only an applied refresh makes the records follow the
// buffer; one that removed them leaves the buffer to be checked against disk.
func (s *Server) finishOracleRefresh(doc *Document, idx *oracle.Index, content []byte, applied bool) {
	s.docsMu.Lock()
	defer s.docsMu.Unlock()
	if idx != nil && s.oracleIndex() == idx && bytes.Equal(doc.Content, content) {
		doc.oracleStale, doc.oracleRefreshed = false, applied
	}
}

// oracleHoverSection returns the markdown block describing the symbol at pos
// using the oracle index, or "" when the index is unavailable, the document
// is not parsed, or no identifier sits under the cursor.
func (s *Server) oracleHoverSection(uri string, pos Position) string {
	idx := s.waitForOracleIndex(500 * time.Millisecond)
	if idx == nil {
		return ""
	}
	file, ok := s.getDocumentFlatFile(uri)
	if !ok {
		return ""
	}
	res, ok := resolveSymbolAtPosition(idx, file, uri, pos)
	if !ok {
		return ""
	}
	return formatSymbolHover(res)
}

// oracleIndexHolder wraps atomic.Pointer[oracle.Index] so it can live on the
// Server struct without requiring callers to spell out the generic type.
type oracleIndexHolder = atomic.Pointer[oracle.Index]
