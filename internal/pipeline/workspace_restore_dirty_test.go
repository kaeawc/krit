package pipeline

import (
	"path/filepath"
	"testing"
)

// RestoreDirty returns drained paths to the dirty set and keeps paths touched since the drain (#2162).
func TestWorkspaceRestoreDirtyMergesWithLaterTouches(t *testing.T) {
	root := t.TempDir()
	w := NewWorkspaceState(root)
	a, b := filepath.Join(root, "A.kt"), filepath.Join(root, "B.kt")
	w.Touch(a)
	drained := w.DrainDirty()
	if len(drained) != 1 || w.DirtyCount() != 0 {
		t.Fatalf("drained %v, %d left dirty", drained, w.DirtyCount())
	}
	w.Touch(b)
	w.RestoreDirty(drained)
	w.RestoreDirty(nil)
	got := w.DrainDirty()
	if len(got) != 2 {
		t.Fatalf("dirty after restore = %v, want both paths", got)
	}
	(*WorkspaceState)(nil).RestoreDirty(drained) // a nil workspace is a no-op
}
