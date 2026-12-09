package modshard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// rStubModel writes two Android modules whose R jars were never built: :app sets a literal namespace,
// :lib sets none (a convention plugin's, say), so it gets no stub.
func rStubModel(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	var projects []gradlemodel.Project
	for _, m := range []struct{ name, script string }{
		{"app", "android {\n    namespace = \"com.example.app\"\n}\n"},
		{"lib", "plugins { id(\"convention.android\") }\n"},
	} {
		dir := filepath.Join(root, m.name)
		for path, content := range map[string]string{
			"build.gradle.kts":                  m.script,
			"src/main/res/values/strings.xml":   `<resources><string name="title">x</string></resources>`,
			"src/main/kotlin/" + m.name + ".kt": "package p\n",
		} {
			p := filepath.Join(dir, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		rJar := filepath.Join(dir, "build", "intermediates", "compile_r_class_jar", "debug", "generateDebugRFile", "R.jar")
		projects = append(projects, gradlemodel.Project{Path: ":" + m.name, Dir: dir, SourceSets: []gradlemodel.SourceSet{{
			Name: "debug", Kind: "main", Platform: "android", Variant: "debug",
			SourceDirs: []string{filepath.Join(dir, "src", "main", "kotlin")}, GeneratedClasspath: []string{rJar},
		}}})
	}
	writeModel(t, root, &gradlemodel.Model{Projects: projects})
	return root
}

// A module-shard run reports what synthesizing the R stubs had to say, as a --fir scan's preflight does:
// warnings, such as a stub that could not be written, to Warnf, and a module with no stub to Logf (#2131).
func TestModelLoadReportsRStubNotes(t *testing.T) {
	root := rStubModel(t)
	home := filepath.Join(t.TempDir(), "home")
	if err := os.WriteFile(home, []byte("a file, not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fsutil.HomeEnv, home)
	var warnings, verbose strings.Builder
	in := Input{
		ScanPaths: []string{root},
		Warnf:     func(format string, args ...any) { fmt.Fprintf(&warnings, format, args...) },
		Logf:      func(format string, args ...any) { fmt.Fprintf(&verbose, format, args...) },
	}
	if model, _, reason := isolationModel(in); model == nil {
		t.Fatalf("no model: %s", reason)
	}
	if !strings.Contains(warnings.String(), "warning: gradle model: ") || !strings.Contains(warnings.String(), "R stub") {
		t.Fatalf("warnings = %q; want the stub that could not be written", warnings.String())
	}
	if !strings.Contains(verbose.String(), "verbose: gradle model: project :lib: no R stub") {
		t.Fatalf("verbose = %q; want :lib's missing namespace", verbose.String())
	}

	// A --fir scan's preflight warned about this model: neither its warnings nor its notes are repeated.
	warnings.Reset()
	verbose.Reset()
	in.WarnedModelDirs = []string{filepath.Join(root, ".krit", "gradle-model")}
	if model, _, _ := isolationModel(in); model == nil {
		t.Fatal("no model")
	}
	if warnings.Len() > 0 || strings.Contains(verbose.String(), "R stub") {
		t.Fatalf("warnings = %q, verbose = %q; the preflight's model was reported again", warnings.String(), verbose.String())
	}

	// The preflight read another model (an explicit --gradle-model), or none: this one still warns.
	in.WarnedModelDirs = []string{filepath.Join(t.TempDir(), "other", ".krit", "gradle-model")}
	if model, _, _ := isolationModel(in); model == nil {
		t.Fatal("no model")
	}
	if !strings.Contains(warnings.String(), "R stub") {
		t.Fatalf("warnings = %q; a model the preflight did not read must warn", warnings.String())
	}
}
