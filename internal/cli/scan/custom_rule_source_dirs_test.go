package scan

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeEmptyFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, f := range names {
		path := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Bazel names each source file, never a directory. The custom-rule daemon
// gets exactly those Kotlin files as roots, so it never compiles an
// undeclared sibling and a root-package file does not make "." a root.
func TestCustomRuleSourceDirsAddsOnlyNamedKotlinFiles(t *testing.T) {
	root := t.TempDir()
	writeEmptyFiles(t, root,
		"Root.kt", "Sibling.kt",
		"d/A.kt", "d/Undeclared.kt", "d/sub/B.kt",
		"lib/Lib.kts", "lib/Util.java", "res/values.xml")
	t.Chdir(root)
	model := filepath.Join(root, "src", "main", "kotlin")
	got := customRuleSourceDirs([]string{model}, []string{
		"Root.kt",
		filepath.Join("d", "A.kt"),
		filepath.Join("d", "sub", "B.kt"),
		filepath.Join(root, "d", "A.kt"),
		filepath.Join("lib", "Lib.kts"),
		filepath.Join("lib", "Util.java"),
		filepath.Join("res", "values.xml"),
		"res",
		"missing.kt",
	})
	want := []string{model, "Root.kt", filepath.Join("d", "A.kt"), filepath.Join("d", "sub", "B.kt")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("customRuleSourceDirs = %v, want %v", got, want)
	}
}

// A directory scan keeps the model roots alone; the daemon finds the
// conventional source sets under the scan paths itself.
func TestCustomRuleSourceDirsKeepsModelDirsForDirectoryScans(t *testing.T) {
	root := t.TempDir()
	writeEmptyFiles(t, root, "src/main/kotlin/A.kt")
	model := filepath.Join(root, "src", "main", "kotlin")
	got := customRuleSourceDirs([]string{model}, []string{root})
	if want := []string{model}; !reflect.DeepEqual(got, want) {
		t.Fatalf("customRuleSourceDirs = %v, want %v", got, want)
	}
}

// A scan with no .kt file has nothing for custom rules to check, so it starts
// no custom-rule daemon, which would fail with no Kotlin source root.
func TestCustomRuleDaemonNeededOnlyForKtFiles(t *testing.T) {
	jars := []string{"rules.jar"}
	cases := []struct {
		name  string
		jars  []string
		files []string
		want  bool
	}{
		{"no files", jars, nil, false},
		{"kts only", jars, []string{"build.gradle.kts", "settings.gradle.kts"}, false},
		{"kt file", jars, []string{"build.gradle.kts", filepath.Join("src", "A.kt")}, true},
		{"no jars", nil, []string{"A.kt"}, false},
	}
	for _, tc := range cases {
		if got := customRuleDaemonNeeded(tc.jars, tc.files); got != tc.want {
			t.Errorf("%s: customRuleDaemonNeeded = %v, want %v", tc.name, got, tc.want)
		}
	}
}
