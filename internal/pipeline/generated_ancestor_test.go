package pipeline

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	api "github.com/kaeawc/krit/internal/rules/api"
)

// A project checked out under a folder named "generated" keeps its files;
// a generated folder inside the project is still skipped (#2242).
func TestGeneratedAncestorAboveProjectDoesNotSkipFiles(t *testing.T) {
	for _, marked := range []bool{true, false} {
		project := filepath.Join(t.TempDir(), "generated", "app")
		if marked {
			writeKt(t, filepath.Join(project, "settings.gradle.kts"), "")
		}
		source := filepath.Join(project, "src", "main", "kotlin", "Foo.kt")
		generated := filepath.Join(project, "build", "generated", "ksp", "Gen.kt")
		writeKt(t, source, "class Foo\n")
		writeKt(t, generated, "class Gen\n")
		parsed, err := (ParsePhase{}).Run(context.Background(), ParseInput{
			Paths:       []string{project},
			KotlinPaths: []string{source, generated},
			ActiveRules: []*api.Rule{},
		})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range parsed.KotlinFiles {
			got = append(got, f.Path)
		}
		sort.Strings(got)
		if len(got) != 1 || got[0] != source {
			t.Errorf("marked=%t: parsed %v, want only %s", marked, got, source)
		}
	}
}

func TestIsGeneratedSourcePathUnderReadsBelowOutermostRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "generated", "repo")
	module := filepath.Join(root, "app")
	cases := []struct {
		path string
		want bool
	}{
		{filepath.Join(module, "src", "Foo.kt"), false},
		{filepath.Join(module, "build", "generated", "Gen.kt"), true},
		{filepath.Join(root, "generated", "Top.kt"), true},
		// Outside every root: the whole path is read, as before.
		{filepath.Join(filepath.Dir(root), "other", "Foo.kt"), true},
	}
	for _, tc := range cases {
		if got := IsGeneratedSourcePathUnder(tc.path, []string{module, root}, nil); got != tc.want {
			t.Errorf("IsGeneratedSourcePathUnder(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
	if !IsGeneratedSourcePath(filepath.Join(module, "src", "Foo.kt"), nil) {
		t.Error("IsGeneratedSourcePath without roots should still read the whole path")
	}
}
