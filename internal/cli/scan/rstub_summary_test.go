package scan

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// unbuiltAndroidModel writes a one-module Android checkout whose model lists
// an R jar that was never built. It returns the model directory and a Kotlin
// file in the module.
func unbuiltAndroidModel(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "widget")
	src := filepath.Join(dir, "src", "main", "kotlin")
	file := filepath.Join(src, "Widget.kt")
	for path, body := range map[string]string{
		filepath.Join(dir, "build.gradle.kts"):                            "android {\n    namespace = \"com.example.widget\"\n}\n",
		filepath.Join(dir, "src", "main", "res", "values", "strings.xml"): `<resources><string name="widget_title">x</string></resources>`,
		file: "package com.example.widget\n\nfun title() = R.string.widget_title\n",
		filepath.Join(root, "settings.gradle.kts"): "include(\":widget\")\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{{
		"path": ":widget", "dir": dir, "sourceSets": []map[string]any{{
			"name": "debug", "kind": "main", "sourceDirs": []string{src},
			"generatedClasspath": []string{filepath.Join(dir, "build", "intermediates", "compile_r_class_jar", "debug", "generateDebugRFile", "R.jar")},
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.json"), model, 0o644); err != nil {
		t.Fatal(err)
	}
	return modelDir, file
}

// The preflight of a FIR scan says once that R comes from stubs, and does not
// count the R jars the stubs replace as missing classpath entries.
func TestFIRPreflightReportsRStubsInsteadOfMissingRJars(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	modelDir, file := unbuiltAndroidModel(t)
	var out bytes.Buffer
	warnStaleGradleModel(modelDir, []string{file}, &out)
	got := out.String()
	want := "krit: R jar missing for 1 project; using R classes synthesized from res/ (build the project for exact R)\n"
	if !strings.Contains(got, want) {
		t.Fatalf("preflight output lacks the R stub notice:\n%s", got)
	}
	if strings.Contains(got, "missing on disk") {
		t.Fatalf("a stubbed R jar must not count as a missing classpath entry:\n%s", got)
	}
}

// Only a FIR session synthesizes R stubs: a Go-only scan of an unbuilt
// checkout writes none, and the FIR model context of the same file does.
func TestNonFIRScanWritesNoRStub(t *testing.T) {
	home := t.TempDir()
	t.Setenv(fsutil.HomeEnv, home)
	_, file := unbuiltAndroidModel(t)
	stubs := filepath.Join(home, "rstubs")

	saved := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = saved })
	for _, args := range [][]string{{"--no-fir", file}, {"--list-rules", file}} {
		flag.CommandLine = flag.NewFlagSet("krit", flag.ContinueOnError)
		f := registerScanFlags(flag.CommandLine)
		if err := flag.CommandLine.Parse(args); err != nil {
			t.Fatal(err)
		}
		if err := loadScanGradleContext(context.Background(), f); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stubs); !os.IsNotExist(err) {
			t.Fatalf("%v wrote R stubs under %s (%v)", args, stubs, err)
		}
		for _, dir := range f.modelGeneratedSourceDirs {
			if strings.HasPrefix(dir, stubs) {
				t.Fatalf("%v added the stub root %s", args, dir)
			}
		}
	}

	m, err := LoadFIRModelContext([]string{file}, config.NewConfig(), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, dir := range m.GeneratedSourceDirs {
		found = found || strings.HasPrefix(dir, stubs)
	}
	if !found {
		t.Fatalf("the FIR model context lacks the R stub root: %v", m.GeneratedSourceDirs)
	}
}

// Two scanned files in one module share its model directory, so the preflight
// synthesizes its stubs and prints the R stub notice once.
func TestFIRPreflightPrintsTheRStubNoticeOncePerModelDir(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	_, file := unbuiltAndroidModel(t)
	other := filepath.Join(filepath.Dir(file), "Other.kt")
	if err := os.WriteFile(other, []byte("package com.example.widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths := []string{file, other}
	var out bytes.Buffer
	for _, dir := range firModelDirs(paths, "", false) {
		warnStaleGradleModel(dir, paths, &out)
	}
	if n := strings.Count(out.String(), "krit: R jar missing for"); n != 1 {
		t.Fatalf("the R stub notice printed %d times, want 1:\n%s", n, out.String())
	}
}

// The LSP loads a file's FIR model context with no FIR preflight before it, so a stub that could not
// be written is warned about there; the CLI's context leaves that to its preflight (#2131).
func TestFIRModelContextWarnsWhenAnRStubCannotBeWritten(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.WriteFile(home, []byte("a file, not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fsutil.HomeEnv, home)
	_, file := unbuiltAndroidModel(t)
	var out bytes.Buffer
	if _, err := LoadFIRModelContext([]string{file}, nil, false, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "warning: gradle model: ") || !strings.Contains(got, "R stub") {
		t.Fatalf("LSP model context output lacks the R stub warning:\n%s", got)
	}

	out.Reset()
	m := FIRModelContext{RStubs: true}
	m.loadCompileContext([]string{file}, nil, nil, false, &out)
	if strings.Contains(out.String(), "R stub") {
		t.Fatalf("a CLI context repeated its preflight's warning:\n%s", out.String())
	}
}

// A project's androidTest stub comes with its own: the notice counts projects, not stubs (#2131).
func TestRStubLineCountsProjects(t *testing.T) {
	stubs := []gradlemodel.RStub{{Project: ":app"}, {Project: ":app", SourceSet: "debugAndroidTest"}, {Project: ":lib"}}
	if got := rStubLine(stubs); !strings.Contains(got, "for 2 projects;") {
		t.Fatalf("rStubLine = %q", got)
	}
	if got := rStubLine(stubs[:2]); !strings.Contains(got, "for 1 project;") {
		t.Fatalf("rStubLine = %q", got)
	}
}

// Library stubs are counted apart from projects (#2131).
func TestRStubLineCountsLibraries(t *testing.T) {
	stubs := []gradlemodel.RStub{{Project: ":app"}, {Library: "/t/material-1.12.0", Namespace: "com.google.android.material"}, {Library: "/t/appcompat-1.7.0"}}
	if got := rStubLine(stubs); !strings.Contains(got, "for 1 project;") || !strings.Contains(got, "from res/ and the R.txt of 2 libraries") {
		t.Fatalf("rStubLine = %q", got)
	}
	if got := rStubLine(stubs[1:2]); !strings.Contains(got, "krit: R jar missing; using R classes synthesized from the R.txt of 1 library") {
		t.Fatalf("rStubLine = %q", got)
	}
}
