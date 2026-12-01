package pipeline

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
)

// The findings-bundle fingerprint keys the gradle.properties files and the
// version catalogs beside the scanned build scripts, so an edit to one of them
// is a bundle miss, not a replay of the old findings (#1975).
func TestXMLInputsFingerprint_KeysGradlePropertiesAndVersionCatalogs(t *testing.T) {
	dir := t.TempDir()
	tick := 0
	write := func(rel, body string) string {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		tick++
		mtime := time.Unix(1_700_000_000+int64(tick), 0)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return path
	}
	settings := write("settings.gradle.kts", "include(\":app\")\n")
	build := write("app/build.gradle.kts", "plugins { kotlin(\"jvm\") }\n")
	props := write("gradle.properties", "kotlin.experimental.tryK2=true\n")
	catalog := write("gradle/libs.versions.toml", "[versions]\na = \"1.0\"\nb = \"1.0\"\n")
	project := &android.Project{GradlePaths: []string{settings, build}}
	fp := func() string {
		hashutil.ResetDefault() // the start of a scan, as the CLI and the daemon do
		return xmlInputsFingerprint(ProjectHostState{}, project, nil, buildFileReaders{})
	}

	base := fp()
	if again := fp(); again != base {
		t.Fatal("fingerprint changed without an edit")
	}
	for _, tc := range []struct{ name, path, edited, original string }{
		{"gradle.properties", props, "", "kotlin.experimental.tryK2=true\n"},
		{"version catalog", catalog, "[versions]\na = \"1.0\"\nb = \"2.0\"\n", "[versions]\na = \"1.0\"\nb = \"1.0\"\n"},
	} {
		write(relTo(t, dir, tc.path), tc.edited)
		if got := fp(); got == base {
			t.Errorf("%s edit did not change the fingerprint", tc.name)
		}
		write(relTo(t, dir, tc.path), tc.original)
		if got := fp(); got != base {
			t.Errorf("%s: fingerprint did not return to base after restoring content", tc.name)
		}
	}

	// A catalog created or removed changes what the rules read.
	if err := os.Remove(catalog); err != nil {
		t.Fatal(err)
	}
	if got := fp(); got == base {
		t.Error("removing the version catalog did not change the fingerprint")
	}
}

func relTo(t *testing.T, dir, path string) string {
	t.Helper()
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}
