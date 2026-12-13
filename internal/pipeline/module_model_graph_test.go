package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/module"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// graphRecorder is a module-aware rule that records the graph it is given.
func graphRecorder(got **module.Graph) *api.Rule {
	return &api.Rule{
		ID:          "FakeGraphRecorder",
		Category:    "test",
		Description: "records the module graph",
		Needs:       api.NeedsModuleIndex,
		Check: func(ctx *api.Context) {
			if ctx.ModuleIndex != nil {
				*got = ctx.ModuleIndex.Graph
			}
		},
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeModel writes a module graph model with //a:a depending on //b:b.
func writeModel(t *testing.T, root string) string {
	t.Helper()
	path := filepath.Join(root, "out", "module-graph.json")
	writeFile(t, path, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "`+filepath.Join(root, "a")+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+filepath.Join(root, "a", "A.kt")+`"], "projectDeps": ["//b:b"]}]},
  {"path": "//b:b", "dir": "`+filepath.Join(root, "b")+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+filepath.Join(root, "b", "B.kt")+`"], "projectDeps": []}]}
]}`)
	return path
}

// Inside a Bazel action the sandbox holds sources but no BUILD files; the
// --module-graph-model file krit_project_report passes gives module-aware
// rules the target graph instead (#1694).
func TestRunProjectAnalysis_ModuleGraphFromModel(t *testing.T) {
	root := t.TempDir()
	aFile := filepath.Join(root, "a", "A.kt")
	writeFile(t, aFile, "package a\n\nfun a() = 1\n")
	writeFile(t, filepath.Join(root, "b", "B.kt"), "package b\n\nfun b() = 2\n")

	var got *module.Graph
	_, err := RunProjectAnalysis(context.Background(), ProjectInput{
		Args: ProjectArgs{
			Config:           config.NewConfig(),
			Paths:            []string{aFile, filepath.Join(root, "b", "B.kt")},
			ActiveRules:      []*api.Rule{graphRecorder(&got)},
			ModuleGraphModel: writeModel(t, root),
		},
	})
	if err != nil {
		t.Fatalf("RunProjectAnalysis: %v", err)
	}
	if got == nil {
		t.Fatal("the module-aware rule got no graph from the model")
	}
	if got.BuildSystem != module.BuildSystemBazel {
		t.Errorf("BuildSystem = %q", got.BuildSystem)
	}
	a := got.Modules["//a:a"]
	if a == nil || len(a.Dependencies) != 1 || a.Dependencies[0].ModulePath != "//b:b" {
		t.Errorf("//a:a = %+v, want one edge to //b:b", a)
	}
	if mod := got.FileToModule(aFile); mod != "//a:a" {
		t.Errorf("A.kt is in %q", mod)
	}
}

// Without --module-graph-model a scan discovers modules as before, even with
// a Bazel model exported where the Gradle model is read from.
func TestRunProjectAnalysis_ModelNeedsTheFlag(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "a", "A.kt")
	writeFile(t, src, "package a\n\nfun a() = 1\n")
	writeFile(t, filepath.Join(root, "b", "B.kt"), "package b\n")
	model := writeModel(t, root)
	writeFile(t, filepath.Join(root, ".krit", "bazel-model", "model.json"), readFile(t, model))

	for name, modelDir := range map[string]string{"discovered": "", "--gradle-model": filepath.Dir(model)} {
		var got *module.Graph
		args := ProjectArgs{
			Config:         config.NewConfig(),
			Paths:          []string{src},
			ActiveRules:    []*api.Rule{graphRecorder(&got)},
			GradleModelDir: modelDir,
		}
		if _, err := RunProjectAnalysis(context.Background(), ProjectInput{Args: args}); err != nil {
			t.Fatalf("%s: RunProjectAnalysis: %v", name, err)
		}
		if got != nil {
			t.Errorf("%s: graph = %+v, want none", name, got.Modules)
		}
		if fp := modelModuleGraphFingerprint(args); fp != "" {
			t.Errorf("%s: the findings bundle is keyed with a module graph: %q", name, fp)
		}
	}
}

// The findings bundle key carries the model, so a changed edge never replays
// findings computed over the old graph.
func TestModelModuleGraphFingerprint(t *testing.T) {
	root := t.TempDir()
	aFile := filepath.Join(root, "a", "A.kt")
	writeFile(t, aFile, "package a\n")
	writeFile(t, filepath.Join(root, "b", "B.kt"), "package b\n")
	model := writeModel(t, root)
	var sink *module.Graph
	args := ProjectArgs{Paths: []string{aFile}, ActiveRules: []*api.Rule{graphRecorder(&sink)}, ModuleGraphModel: model}

	before := modelModuleGraphFingerprint(args)
	if before == "" {
		t.Fatal("no fingerprint for a module graph model")
	}
	noModuleRules := args
	noModuleRules.ActiveRules = nil
	if fp := modelModuleGraphFingerprint(noModuleRules); fp != "" {
		t.Errorf("fingerprint without module-aware rules: %q", fp)
	}
	writeFile(t, model, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "`+filepath.Join(root, "a")+`", "sourceSets": [{"kind": "main", "projectDeps": []}]},
  {"path": "//b:b", "dir": "`+filepath.Join(root, "b")+`", "sourceSets": [{"kind": "main", "projectDeps": ["//a:a"]}]}
]}`)
	if after := modelModuleGraphFingerprint(args); after == before || after == "" {
		t.Errorf("fingerprint %q did not move with the edges (was %q)", after, before)
	}
	missing := args
	missing.ModuleGraphModel = filepath.Join(root, "absent.json")
	if fp := modelModuleGraphFingerprint(missing); fp == "" {
		t.Error("an unreadable model keys like no model")
	}
}

// With --module-graph-model the model's deps are the graph: a Gradle build
// file in a target's package does not replace them or mark it published.
func TestRunProjectAnalysis_ModelGraphIgnoresGradleBuildFiles(t *testing.T) {
	root := t.TempDir()
	aFile := filepath.Join(root, "a", "A.kt")
	writeFile(t, aFile, "package a\n\nfun a() = 1\n")
	writeFile(t, filepath.Join(root, "b", "B.kt"), "package b\n\nfun b() = 2\n")
	writeFile(t, filepath.Join(root, "a", "build.gradle.kts"), "plugins {\n    id(\"maven-publish\")\n}\n\ndependencies {\n    implementation(project(\":c\"))\n}\n")

	var got *module.Graph
	_, err := RunProjectAnalysis(context.Background(), ProjectInput{
		Args: ProjectArgs{
			Config:           config.NewConfig(),
			Paths:            []string{aFile, filepath.Join(root, "b", "B.kt")},
			ActiveRules:      []*api.Rule{graphRecorder(&got)},
			ModuleGraphModel: writeModel(t, root),
		},
	})
	if err != nil {
		t.Fatalf("RunProjectAnalysis: %v", err)
	}
	if got == nil {
		t.Fatal("the module-aware rule got no graph from the model")
	}
	a := got.Modules["//a:a"]
	if a == nil || a.IsPublished || len(a.Dependencies) != 1 || a.Dependencies[0].ModulePath != "//b:b" {
		t.Errorf("//a:a = %+v, want an unpublished module with one edge to //b:b", a)
	}
	if consumers := got.Consumers["//b:b"]; len(consumers) != 1 {
		t.Errorf("Consumers(//b:b) = %v, want only //a:a", consumers)
	}
}

// Relative model paths resolve against the working directory (the Bazel
// execroot), so the same model read from another directory names other
// files, and the findings bundle key moves with it.
func TestModelModuleGraphFingerprintFollowsWorkingDir(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "module-graph.json")
	writeFile(t, model, `{"schema": 2, "projects": [
  {"path": "//a:a", "dir": "a", "sourceSets": [{"kind": "main", "sourceFiles": ["a/A.kt"], "projectDeps": []}]}
]}`)
	var sink *module.Graph
	args := ProjectArgs{Paths: []string{"."}, ActiveRules: []*api.Rule{graphRecorder(&sink)}, ModuleGraphModel: model}

	t.Chdir(root)
	first := modelModuleGraphFingerprint(args)
	other := filepath.Join(root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(other)
	if second := modelModuleGraphFingerprint(args); second == first {
		t.Errorf("fingerprint %q is the same from another working directory", second)
	}
	t.Chdir(root)
	if again := modelModuleGraphFingerprint(args); again != first {
		t.Errorf("fingerprint %q from the first directory again, was %q", again, first)
	}
}

// A broken --module-graph-model warns that module-aware rules are skipped
// only when one is active; without one nothing is skipped (#2217).
func TestDiscoverModuleGraphWarnsOnlyWithModuleAwareRule(t *testing.T) {
	model := filepath.Join(t.TempDir(), "module-graph.json")
	writeFile(t, model, `{"schema": 2, "projects": [`)
	for _, aware := range []bool{false, true} {
		var warn bytes.Buffer
		in := IndexInput{RuleHashInputs: RuleHashInputs{ModuleGraphModel: model}, ModuleHasAwareRule: aware, Reporter: &diag.Reporter{Warning: &warn}}
		if graph := (IndexPhase{}).discoverModuleGraph(context.Background(), in, nil); graph != nil {
			t.Errorf("aware=%v: graph = %+v from a broken model", aware, graph.Modules)
		}
		if got := strings.Contains(warn.String(), "module-aware rules are skipped"); got != aware {
			t.Errorf("aware=%v: warning output = %q", aware, warn.String())
		}
	}
}
