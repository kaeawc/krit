package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// RemoteViewLayout reads the layout the calling module sees: its own resource overrides a library's layout of the
// same name, and a layout only a library declares still comes from that library.
func TestRemoteViewLayoutReadsTheCallingModulesLayout(t *testing.T) {
	const editText = `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent" android:layout_height="match_parent">
    <EditText android:layout_width="wrap_content" android:layout_height="wrap_content" />
</LinearLayout>
`
	const textView = `<TextView xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="wrap_content" android:layout_height="wrap_content" />
`
	const widget = `package com.example

import android.content.Context
import android.widget.RemoteViews

fun own(context: Context) = RemoteViews(context.packageName, R.layout.widget)

fun fromLibrary(context: Context) = RemoteViews(context.packageName, R.layout.lib_only)
`
	// The app is either an app/ module next to lib/, or the root project itself.
	for _, layout := range []struct{ name, app, settings string }{
		{"app module", "app/", "include(\":app\", \":lib\")\n"},
		{"root module", "", "include(\":lib\")\n"},
	} {
		t.Run(layout.name, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "project")
			for rel, content := range map[string]string{
				"settings.gradle.kts": layout.settings,
				layout.app + "build.gradle.kts": "plugins { id(\"com.android.application\") }\n" +
					"android { namespace = \"com.example\" }\ndependencies { implementation(project(\":lib\")) }\n",
				layout.app + "src/main/AndroidManifest.xml":        "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n",
				layout.app + "src/main/res/layout/widget.xml":      textView,
				layout.app + "src/main/java/com/example/Widget.kt": widget,
				"lib/build.gradle.kts":                             "plugins { id(\"com.android.library\") }\nandroid { namespace = \"com.example.lib\" }\n",
				"lib/src/main/AndroidManifest.xml":                 "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n",
				"lib/src/main/res/layout/widget.xml":               editText,
				"lib/src/main/res/layout/lib_only.xml":             editText,
			} {
				path := filepath.Join(project, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			stdout, stderr, _ := runKrit(t, "--no-daemon", "--no-fir", "--no-cache", "-f", "json", project)
			var report struct {
				Findings []struct {
					Rule    string `json:"rule"`
					Message string `json:"message"`
				} `json:"findings"`
			}
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
			}
			var got []string
			for _, f := range report.Findings {
				if f.Rule == "RemoteViewLayout" {
					got = append(got, f.Message)
				}
			}
			sort.Strings(got)
			want := []string{"`@layout/lib_only` includes views not allowed in a `RemoteView`: EditText"}
			if len(got) != len(want) || got[0] != want[0] {
				t.Fatalf("RemoteViewLayout findings = %q, want %q", got, want)
			}
		})
	}
}

// remoteViewModuleProject writes the three-module build recorded with Lint 32.4.1 (AGP 9.4.1, checkDependencies on):
// :app depends on :lib and not on :other. appDeps is the app's dependencies block.
func remoteViewModuleProject(t *testing.T, project, appDeps string) {
	t.Helper()
	const good = `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent" android:layout_height="match_parent">
    <TextView android:layout_width="wrap_content" android:layout_height="wrap_content" />
</LinearLayout>
`
	const bad = `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent" android:layout_height="match_parent">
    <EditText android:layout_width="wrap_content" android:layout_height="wrap_content" />
</LinearLayout>
`
	const manifest = "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n"
	for rel, content := range map[string]string{
		"settings.gradle.kts": "include(\":app\", \":lib\", \":other\")\n",
		"app/build.gradle.kts": "plugins { id(\"com.android.application\") }\n" +
			"android { namespace = \"com.example.app\" }\n" + appDeps,
		"app/src/main/AndroidManifest.xml":   manifest,
		"app/src/main/res/layout/both.xml":   good,
		"lib/build.gradle.kts":               "plugins { id(\"com.android.library\") }\nandroid { namespace = \"com.example.lib\" }\n",
		"lib/src/main/AndroidManifest.xml":   manifest,
		"lib/src/main/res/layout/w.xml":      good,
		"lib/src/main/res/layout/libbad.xml": bad,
		"lib/src/main/res/layout/both.xml":   bad,
		"other/build.gradle.kts":             "plugins { id(\"com.android.library\") }\nandroid { namespace = \"com.example.other\" }\n",
		"other/src/main/AndroidManifest.xml": manifest,
		"other/src/main/res/layout/w.xml":    bad,
		"app/src/main/java/com/example/app/Widgets.kt": `package com.example.app

import android.content.Context
import android.widget.RemoteViews

class Widgets(private val context: Context) {
    fun own() = RemoteViews(context.packageName, R.layout.both)
}
`,
		"app/src/main/java/com/example/app/LibWidgets.kt": `package com.example.app

import android.content.Context
import android.widget.RemoteViews
import com.example.lib.R

class LibWidgets(private val context: Context) {
    fun fromLib() = RemoteViews(context.packageName, R.layout.w)
    fun libBad() = RemoteViews(context.packageName, R.layout.libbad)
}
`,
	} {
		path := filepath.Join(project, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func remoteViewFindings(t *testing.T, project string, extra ...string) []string {
	t.Helper()
	args := append([]string{"--no-daemon", "--no-fir", "-f", "json", "-q"}, extra...)
	stdout, stderr, code := runKrit(t, append(args, project)...)
	if code > 1 {
		t.Fatalf("krit exited %d: %s", code, stderr)
	}
	var report struct {
		Findings []struct {
			Rule   string `json:"rule"`
			File   string `json:"file"`
			Line   int    `json:"line"`
			Column int    `json:"column"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
	}
	var got []string
	for _, f := range report.Findings {
		if f.Rule == "RemoteViewLayout" {
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(f.File), f.Line, f.Column))
		}
	}
	sort.Strings(got)
	return got
}

// A layout from another module is read only from a module the caller depends on, as Lint's LOCAL_DEPENDENCIES
// scope does (#1913). Lint 32.4.1 reports libbad, which only :lib declares, and not w, whose EditText copy is in
// :other, a module :app does not depend on; the app's own both overrides :lib's.
func TestRemoteViewLayoutModuleScope(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	remoteViewModuleProject(t, project, "dependencies { implementation(project(\":lib\")) }\n")
	got := remoteViewFindings(t, project, "--no-cache")
	if want := []string{"LibWidgets.kt:9:20"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("RemoteViewLayout findings = %q, want %q (Lint 32.4.1)", got, want)
	}
}

// The module scope is read from the build scripts, so a warm run after only a dependency edge changes reports what
// a run without the cache does.
func TestRemoteViewLayoutWarmRunFollowsDependencyEdges(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	remoteViewModuleProject(t, project, "dependencies { implementation(project(\":lib\")) }\n")
	if cold := remoteViewFindings(t, project); strings.Join(cold, " ") != "LibWidgets.kt:9:20" {
		t.Fatalf("cold run = %q", cold)
	}
	for _, deps := range []string{
		// :other's w joins the scope.
		"dependencies {\n    implementation(project(\":lib\"))\n    implementation(project(\":other\"))\n}\n",
		// A test dependency puts nothing into the app's resources.
		"dependencies {\n    implementation(project(\":lib\"))\n    testImplementation(project(\":other\"))\n}\n",
		// Without :lib, libbad and w come from nowhere but :other.
		"dependencies { implementation(project(\":other\")) }\n",
	} {
		remoteViewModuleProject(t, project, deps)
		warm := remoteViewFindings(t, project)
		uncached := remoteViewFindings(t, project, "--no-cache")
		if strings.Join(warm, " ") != strings.Join(uncached, " ") {
			t.Fatalf("after app dependencies\n%s\nwarm = %q, --no-cache = %q", deps, warm, uncached)
		}
	}
}

// A caller in a custom source directory (`java.srcDirs("java")`) belongs to the module whose directory holds it, so
// its own layout still overrides a library's (#1913). The path alone names no module there, and main read both.
func TestRemoteViewLayoutCustomSourceDir(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	remoteViewModuleProject(t, project, "android { sourceSets { getByName(\"main\") { java.srcDirs(\"java\") } } }\n"+
		"dependencies { implementation(project(\":lib\")) }\n")
	for _, rel := range []string{"Widgets.kt", "LibWidgets.kt"} {
		from := filepath.Join(project, "app", "src", "main", "java", "com", "example", "app", rel)
		to := filepath.Join(project, "app", "java", "com", "example", "app", rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	got := remoteViewFindings(t, project, "--no-cache")
	if want := []string{"LibWidgets.kt:9:20"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("RemoteViewLayout findings = %q, want %q", got, want)
	}
}
