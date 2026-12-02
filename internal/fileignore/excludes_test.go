package fileignore

import (
	"path/filepath"
	"testing"
)

func TestExcludedByPatternUnder(t *testing.T) {
	root := filepath.FromSlash("/home/me/build/app")
	cases := []struct {
		name     string
		root     string
		path     string
		excludes []string
		want     bool
	}{
		{"folder inside the project", root, "/home/me/build/app/gen/build/X.kt", []string{"**/build/**"}, true},
		{"folder above the project root is ignored", root, "/home/me/build/app/src/X.kt", []string{"**/build/**"}, false},
		{"base-name glob still applies", root, "/home/me/build/app/src/X.generated.kt", []string{"*.generated.kt"}, true},
		{"absolute pattern inside the root", root, "/home/me/build/app/gen/X.kt", []string{"/home/me/build/app/gen/"}, true},
		{"absolute pattern for a sibling above the root", root, "/home/me/build/app/src/X.kt", []string{"/home/me/build/"}, false},
		{"path outside the root is matched in full", root, "/other/build/X.kt", []string{"**/build/**"}, true},
		{"empty root matches the whole path", "", "/home/me/build/app/X.kt", []string{"**/build/**"}, true},
		{"no excludes", root, "/home/me/build/app/gen/build/X.kt", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExcludedByPatternUnder(filepath.FromSlash(tc.root), filepath.FromSlash(tc.path), tc.excludes)
			if got != tc.want {
				t.Fatalf("ExcludedByPatternUnder(%q, %q, %v) = %t, want %t", tc.root, tc.path, tc.excludes, got, tc.want)
			}
		})
	}
}
