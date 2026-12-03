package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A resource directory a module build script names with res.srcDirs, or the res beside a flat (Eclipse ADT) manifest,
// is scanned, and a warm run follows the build script adding and dropping the directory exactly as a cache-free run
// does (#2099).
func TestResourceRulesScanDeclaredResDirsAndWarmRunFollowsBuildScript(t *testing.T) {
	const layout = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<TextView xmlns:android=\"http://schemas.android.com/apk/res/android\"\n    android:layout_width=\"wrap_content\"\n    android:layout_height=\"wrap_content\"\n    android:text=\"Hello world\" />\n"
	project := filepath.Join(t.TempDir(), "project")
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(project, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const manifest = "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" package=\"com.example\"/>\n"
	write("app/src/main/AndroidManifest.xml", manifest)
	write("app/src/main/res/layout/main.xml", layout)
	write("app/custom/res/layout/custom.xml", layout)
	write("legacy/AndroidManifest.xml", manifest)
	write("legacy/res/layout/old.xml", layout)
	script := func(srcDirs string) string {
		return "plugins {\n    id 'com.android.application'\n}\n\nandroid {\n    sourceSets {\n        main {\n" + srcDirs + "        }\n    }\n}\n"
	}
	findings := func(args ...string) string {
		t.Helper()
		stdout, stderr, _ := runKrit(t, append(append([]string{"--no-daemon", "--no-fir", "--all-rules", "-q", "-f", "json"}, args...), project)...)
		var report struct {
			Findings []struct {
				Rule string `json:"rule"`
				File string `json:"file"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
		}
		var got []string
		for _, f := range report.Findings {
			if f.Rule == "HardcodedValuesResource" {
				got = append(got, filepath.ToSlash(f.File))
			}
		}
		sort.Strings(got)
		return strings.Join(got, "\n")
	}
	for _, step := range []struct {
		name, script string
		want         []string
	}{
		{"declared", script("            res.srcDirs += 'custom/res'\n"), []string{"app/custom/res/layout/custom.xml", "app/src/main/res/layout/main.xml", "legacy/res/layout/old.xml"}},
		{"dropped", script(""), []string{"app/src/main/res/layout/main.xml", "legacy/res/layout/old.xml"}},
		{"declared again", script("            res.srcDirs += 'custom/res'\n"), []string{"app/custom/res/layout/custom.xml", "app/src/main/res/layout/main.xml", "legacy/res/layout/old.xml"}},
	} {
		write("app/build.gradle", step.script)
		warm, truth := findings(), findings("--no-cache", "--no-cross-file-cache")
		if warm != truth {
			t.Fatalf("%s: warm run differs from --no-cache:\nwarm:\n%s\nno-cache:\n%s", step.name, warm, truth)
		}
		var rel []string
		for _, f := range strings.Split(truth, "\n") {
			if i := strings.Index(f, "app/"); i >= 0 && !strings.Contains(f, "legacy/") {
				f = f[i:]
			} else if i := strings.Index(f, "legacy/"); i >= 0 {
				f = f[i:]
			}
			rel = append(rel, f)
		}
		if strings.Join(rel, "\n") != strings.Join(step.want, "\n") {
			t.Fatalf("%s: findings:\n%s\nwant:\n%s", step.name, strings.Join(rel, "\n"), strings.Join(step.want, "\n"))
		}
	}
}
