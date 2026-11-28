package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// clear-cache must drain the resident AndroidCacheWriter before it wipes the
// cache directory: a save still queued from an earlier analyze otherwise
// lands after the wipe and re-creates the Android findings cache (#2013).
func TestClearCacheDrainsQueuedAndroidCacheWrites(t *testing.T) {
	repo := t.TempDir()
	state := newDaemonState(repo)
	state.repoDir = repo
	t.Cleanup(state.closeAndroidCacheWriter)

	writer, dir := state.androidCacheWriterFor(repo)
	if writer == nil || dir == "" {
		t.Fatal("no resident Android cache writer")
	}
	cols := scanner.FindingColumns{Files: []string{"a.xml"}, Rules: []string{"R"}, RuleSets: []string{"s"}, Messages: []string{"m"},
		FileIdx: []uint32{0}, Line: []uint32{1}, Col: []uint16{1}}
	for i := range 120 {
		writer.Save(dir, fmt.Sprintf("%064x", i+1), cols)
	}

	if _, err := handleClearCache(context.Background(), state, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("clear-cache: %v", err)
	}
	// Whatever the old writer still had queued has finished by now.
	state.closeAndroidCacheWriter()

	var left []string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			left = append(left, path)
		}
		return nil
	})
	if len(left) > 0 {
		t.Fatalf("%d Android findings-cache entries landed after clear-cache, e.g. %s", len(left), left[0])
	}
}
