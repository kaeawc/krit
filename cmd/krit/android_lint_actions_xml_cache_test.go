package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ValidActionsXml reports a valid actions descriptor that the app manifest does not register, and never in a library
// module. A warm run must follow both inputs, the manifest and the build script, exactly as a cold run does.
func TestValidActionsXmlWarmRunFollowsManifestAndBuildScript(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	copyDir(t, filepath.Join("..", "..", "tests", "fixtures", "android-lint", "ValidActionsXml", "negative"), project)
	manifest := filepath.Join(project, "src", "main", "AndroidManifest.xml")
	build := filepath.Join(project, "build.gradle.kts")
	registered := readTestFile(t, manifest)
	app := readTestFile(t, build)
	unregistered := strings.Replace(registered,
		`<meta-data android:name="com.google.android.actions" android:resource="@xml/actions" />`, "", 1)
	library := strings.Replace(app, `id("com.android.application")`, `id("com.android.library")`, 1)
	if unregistered == registered || library == app {
		t.Fatal("fixture no longer registers the actions resource or applies the application plugin")
	}
	count := func(args ...string) int {
		t.Helper()
		stdout, stderr, _ := runKrit(t, append(append([]string{"--no-daemon", "--all-rules", "-f", "json"}, args...), project)...)
		var report struct {
			Findings []struct {
				Rule string `json:"rule"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
		}
		n := 0
		for _, f := range report.Findings {
			if f.Rule == "ValidActionsXml" {
				n++
			}
		}
		return n
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := count(); got != 0 {
		t.Fatalf("cold run with the registered descriptor: %d findings, want 0", got)
	}
	for _, step := range []struct {
		name, path, content string
		want                int
	}{
		{"unregistering the descriptor", manifest, unregistered, 1},
		{"making the module a library", build, library, 0},
		{"making it an app again", build, app, 1},
		{"registering the descriptor", manifest, registered, 0},
	} {
		write(step.path, step.content)
		if warm, cold := count(), count("--no-cache"); warm != cold || cold != step.want {
			t.Fatalf("after %s: warm run %d findings, cold run %d, want %d for both", step.name, warm, cold, step.want)
		}
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
