package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// MissingMediaBrowserServiceIntentFilter reads the Android Auto descriptor in res/xml that the manifest names. A
// warm run must follow an edit of that descriptor alone, and of the manifest, exactly as a cold run does.
func TestMissingMediaBrowserServiceIntentFilterWarmRunFollowsDescriptor(t *testing.T) {
	const rule = "MissingMediaBrowserServiceIntentFilter"
	project := filepath.Join(t.TempDir(), "project")
	copyDir(t, filepath.Join("..", "..", "tests", "fixtures", "android-lint", rule, "positive"), project)
	manifest := filepath.Join(project, "src", "main", "AndroidManifest.xml")
	descriptor := filepath.Join(project, "src", "main", "res", "xml", "automotive_app_desc.xml")
	media := readTestFile(t, descriptor)
	reported := readTestFile(t, manifest)
	notification := strings.Replace(media, `name="media"`, `name="notification"`, 1)
	ignored := strings.Replace(reported, `<application android:label="Media">`,
		`<application xmlns:tools="http://schemas.android.com/tools" android:label="Media" tools:ignore="`+rule+`">`, 1)
	if notification == media || ignored == reported {
		t.Fatal("fixture no longer declares media uses or the expected <application> tag")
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
			if f.Rule == rule {
				n++
			}
		}
		return n
	}
	if got := count(); got != 1 {
		t.Fatalf("cold run with the media descriptor: %d findings, want 1", got)
	}
	for _, step := range []struct {
		name, path, content string
		want                int
	}{
		{"dropping media from the descriptor", descriptor, notification, 0},
		{"restoring media", descriptor, media, 1},
		{"tools:ignore on <application>", manifest, ignored, 0},
		{"removing tools:ignore", manifest, reported, 1},
	} {
		if err := os.WriteFile(step.path, []byte(step.content), 0o644); err != nil {
			t.Fatal(err)
		}
		if warm, cold := count(), count("--no-cache"); warm != cold || cold != step.want {
			t.Fatalf("after %s: warm run %d findings, cold run %d, want %d for both", step.name, warm, cold, step.want)
		}
	}
}

// A descriptor in a res* folder that project detection does not list as a res directory is read by the rule too. The
// project and findings-bundle keys must cover it, or a warm run replays the finding after the descriptor changes.
func TestMissingMediaBrowserServiceIntentFilterWarmRunFollowsUnlistedResFolder(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	copyDir(t, filepath.Join("..", "..", "tests", "fixtures", "android-lint", "MissingMediaBrowserServiceIntentFilter", "positive"), project)
	main := filepath.Join(project, "src", "main")
	media := readTestFile(t, filepath.Join(main, "res", "xml", "automotive_app_desc.xml"))
	if err := os.RemoveAll(filepath.Join(main, "res")); err != nil {
		t.Fatal(err)
	}
	descriptor := filepath.Join(main, "res-custom", "xml", "automotive_app_desc.xml")
	if err := os.MkdirAll(filepath.Dir(descriptor), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(descriptor, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(media)
	if got := countMediaBrowserFindings(t, project); got != 1 {
		t.Fatalf("cold run with the res-custom media descriptor: %d findings, want 1", got)
	}
	for _, step := range []struct {
		name, content string
		want          int
	}{
		{"dropping media", strings.Replace(media, `name="media"`, `name="notification"`, 1), 0},
		{"restoring media", media, 1},
	} {
		write(step.content)
		if warm, cold := countMediaBrowserFindings(t, project), countMediaBrowserFindings(t, project, "--no-cache"); warm != cold || cold != step.want {
			t.Fatalf("after %s: warm run %d findings, cold run %d, want %d for both", step.name, warm, cold, step.want)
		}
	}
}

func countMediaBrowserFindings(t *testing.T, project string, args ...string) int {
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
		if f.Rule == "MissingMediaBrowserServiceIntentFilter" {
			n++
		}
	}
	return n
}
