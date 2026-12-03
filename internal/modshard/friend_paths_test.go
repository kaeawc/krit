package modshard

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// A Bazel source set's jar friends (associates, #1731) become the unit's
// friends, which krit-fir reads as jar paths, and stay on its classpath.
func TestPlanKeepsTheModelsJarFriends(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "pkg")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "LibTest.kt"), []byte("class T"), 0o644); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(root, "bazel-out", "lib.jar")
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: "//pkg:lib_test", Dir: src, SourceSets: []gradlemodel.SourceSet{{
		Name: "//pkg:lib_test", Kind: "test", SourceDirs: []string{src},
		ClasspathEntries: []string{jar}, FriendPaths: []string{jar},
	}}}}}
	units, _ := Plan(model, root, []string{root}, nil)
	if len(units) != 1 {
		t.Fatalf("units = %+v", units)
	}
	spec := units[0].Spec
	if !slices.Equal(spec.Friends, []string{jar}) || !slices.Contains(spec.Classpath, jar) {
		t.Fatalf("friends = %v, classpath = %v", spec.Friends, spec.Classpath)
	}
}
