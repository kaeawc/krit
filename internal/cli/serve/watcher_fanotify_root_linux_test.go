package serve

import (
	"path/filepath"
	"testing"
)

// The kernel names an event's path through real directories, so a watched root that is a symlink matches by its
// resolved form, and the path reaches the watcher under the root as given (#2082).
func TestFanotifyUnderRootMapsASymlinkedRoot(t *testing.T) {
	sep := string(filepath.Separator)
	linked := &fanotifyBackend{
		rootAbs: "/links/repo", rootPrefix: "/links/repo" + sep,
		realRoot: "/data/real", realPrefix: "/data/real" + sep,
	}
	plain := &fanotifyBackend{
		rootAbs: "/data/real", rootPrefix: "/data/real" + sep,
		realRoot: "/data/real", realPrefix: "/data/real" + sep,
	}
	for _, tc := range []struct {
		name   string
		b      *fanotifyBackend
		path   string
		want   string
		wantOK bool
	}{
		{"kernel path through the link's target", linked, "/data/real/app/A.kt", "/links/repo/app/A.kt", true},
		{"the root itself", linked, "/data/real", "/links/repo", true},
		{"a path already in the root's spelling", linked, "/links/repo/app/A.kt", "/links/repo/app/A.kt", true},
		{"a sibling of the real root with the same prefix", linked, "/data/realistic/A.kt", "/data/realistic/A.kt", false},
		{"outside the root", linked, "/elsewhere/A.kt", "/elsewhere/A.kt", false},
		{"no symlink: unchanged", plain, "/data/real/app/A.kt", "/data/real/app/A.kt", true},
		{"no symlink: outside", plain, "/data/other/A.kt", "/data/other/A.kt", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.b.underRoot(tc.path)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("underRoot(%q) = %q, %t; want %q, %t", tc.path, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
