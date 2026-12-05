package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/module"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// loadModelGraph writes model to root and loads it as the Bazel target graph.
func loadModelGraph(t *testing.T, root, model string) *module.Graph {
	t.Helper()
	path := filepath.Join(root, "module-graph.json")
	if err := os.WriteFile(path, []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	graph, err := module.LoadBazelModuleGraph(path)
	if err != nil || graph == nil {
		t.Fatalf("graph = %v, err = %v", graph, err)
	}
	return graph
}

// moduleDeadCodeMessages runs ModuleDeadCode and returns its message for each
// of names it reports.
func moduleDeadCodeMessages(pmi *module.PerModuleIndex, names ...string) map[string]string {
	rule := &ModuleDeadCodeRule{BaseRule: BaseRule{RuleName: "ModuleDeadCode", RuleSetName: "dead-code", Sev: "warning"}}
	ctx := &api.Context{ModuleIndex: pmi, Collector: scanner.NewFindingCollector(0)}
	rule.check(ctx)
	messages := map[string]string{}
	for _, f := range api.ContextFindings(ctx) {
		for _, name := range names {
			if strings.Contains(f.Message, "'"+name+"'") {
				messages[name] = f.Message
			}
		}
	}
	return messages
}

// The Bazel target graph krit_project_report passes (#1694): //a:base and
// //a:top share package a but are two Kotlin modules. A symbol //a:top uses
// from //a:base cannot be internal; one used only inside //a:base can.
// ModuleDependencyCycle still skips a Bazel graph (#1067).
func TestModuleRulesOnBazelTargetGraph(t *testing.T) {
	root := t.TempDir()
	aDir, bDir := filepath.Join(root, "a"), filepath.Join(root, "b")
	base := writeAndParse(t, aDir, "Base.kt", "package a\n\nfun baseApi(): Int = 1\n\nfun siblingOnly(): Int = 2\n\nfun ownOnly(): Int = 3\n")
	baseUse := writeAndParse(t, aDir, "BaseUse.kt", "package a\n\nfun baseUse(): Int = ownOnly()\n")
	top := writeAndParse(t, aDir, "Top.kt", "package a\n\nimport b.bApi\n\nfun top(): Int = bApi() + siblingOnly()\n")
	b := writeAndParse(t, bDir, "B.kt", "package b\n\nimport a.baseApi\n\nfun bApi(): Int = baseApi()\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//a:base", "dir": "`+aDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+base.Path+`", "`+baseUse.Path+`"], "projectDeps": []}]},
  {"path": "//a:top", "dir": "`+aDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+top.Path+`"], "projectDeps": ["//a:base", "//b:b"]}]},
  {"path": "//b:b", "dir": "`+bDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+b.Path+`"], "projectDeps": ["//a:base"]}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{base, baseUse, top, b}, 1)

	messages := moduleDeadCodeMessages(pmi, "baseApi", "siblingOnly", "ownOnly", "bApi")
	if msg := messages["ownOnly"]; !strings.Contains(msg, "in module //a:base is used only within the module") {
		t.Errorf("ownOnly: %q, want a could-be-internal finding in //a:base", msg)
	}
	for _, used := range []string{"baseApi", "siblingOnly", "bApi"} {
		if msg, ok := messages[used]; ok {
			t.Errorf("%s is used by another target, got %q", used, msg)
		}
	}

	cycleCtx := &api.Context{ModuleIndex: pmi, Collector: scanner.NewFindingCollector(0)}
	cycle := &ModuleDependencyCycleRule{BaseRule: BaseRule{RuleName: "ModuleDependencyCycle", RuleSetName: "architecture", Sev: "warning"}}
	cycle.check(cycleCtx)
	if findings := api.ContextFindings(cycleCtx); len(findings) != 0 {
		t.Errorf("ModuleDependencyCycle findings = %+v, want none on a Bazel graph", findings)
	}
}

// //app uses //lib through //api, a target with no sources that exports
// //lib: the use counts, so libApi is not reported.
func TestModuleDeadCodeThroughExportsOnlyTarget(t *testing.T) {
	root := t.TempDir()
	libDir, appDir := filepath.Join(root, "lib"), filepath.Join(root, "app")
	lib := writeAndParse(t, libDir, "Lib.kt", "package lib\n\nfun libApi(): Int = 1\n\nfun libUnused(): Int = 2\n")
	app := writeAndParse(t, appDir, "App.kt", "package app\n\nimport lib.libApi\n\nfun app(): Int = libApi()\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//api:api", "dir": "`+filepath.Join(root, "api")+`", "sourceSets": [{"kind": "main", "sourceFiles": [], "projectDeps": ["//lib:lib"], "exports": ["//lib:lib"]}]},
  {"path": "//app:app", "dir": "`+appDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+app.Path+`"], "projectDeps": ["//api:api"]}]},
  {"path": "//lib:lib", "dir": "`+libDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+lib.Path+`"], "projectDeps": []}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{lib, app}, 1)

	messages := moduleDeadCodeMessages(pmi, "libApi", "libUnused")
	if msg, ok := messages["libApi"]; ok {
		t.Errorf("libApi is used by //app through //api's exports, got %q", msg)
	}
	if _, ok := messages["libUnused"]; !ok {
		t.Error("libUnused is used nowhere and is not reported")
	}
}

// //p:lib and //p:lib_android compile the same Shared.kt, and //app depends
// only on //p:lib_android. The file is owned by //p:lib, but its uses through
// //p:lib_android count, so nothing is reported.
func TestModuleDeadCodeFileSharedByTwoTargets(t *testing.T) {
	root := t.TempDir()
	pDir, appDir := filepath.Join(root, "p"), filepath.Join(root, "app")
	shared := writeAndParse(t, pDir, "Shared.kt", "package p\n\nfun sharedApi(): Int = 1\n\nfun sharedOther(): Int = 2\n")
	app := writeAndParse(t, appDir, "App.kt", "package app\n\nimport p.sharedApi\nimport p.sharedOther\n\nprivate fun app(): Int = sharedApi() + sharedOther()\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//app:app", "dir": "`+appDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+app.Path+`"], "projectDeps": ["//p:lib_android"]}]},
  {"path": "//p:lib", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared.Path+`"]}]},
  {"path": "//p:lib_android", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared.Path+`"]}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{shared, app}, 1)

	rule := &ModuleDeadCodeRule{BaseRule: BaseRule{RuleName: "ModuleDeadCode", RuleSetName: "dead-code", Sev: "warning"}}
	ctx := &api.Context{ModuleIndex: pmi, Collector: scanner.NewFindingCollector(0)}
	rule.check(ctx)
	if findings := api.ContextFindings(ctx); len(findings) != 0 {
		t.Errorf("findings = %+v, want none", findings)
	}
}

// //p:a and //p:b both compile Shared.kt, which calls backend(), and each
// target's own impl file defines it. The call in Shared.kt counts in both
// targets, so neither backend() is reported.
func TestModuleDeadCodeSharedFileReferenceCountsInEveryTarget(t *testing.T) {
	root := t.TempDir()
	pDir := filepath.Join(root, "p")
	shared := writeAndParse(t, pDir, "Shared.kt", "package p\n\nprivate fun shared(): Int = backend()\n")
	aImpl := writeAndParse(t, pDir, "AImpl.kt", "package p\n\ninternal fun backend(): Int = 1\n")
	bImpl := writeAndParse(t, pDir, "BImpl.kt", "package p\n\ninternal fun backend(): Int = 2\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//p:a", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared.Path+`", "`+aImpl.Path+`"]}]},
  {"path": "//p:b", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared.Path+`", "`+bImpl.Path+`"]}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{shared, aImpl, bImpl}, 1)

	rule := &ModuleDeadCodeRule{BaseRule: BaseRule{RuleName: "ModuleDeadCode", RuleSetName: "dead-code", Sev: "warning"}}
	ctx := &api.Context{ModuleIndex: pmi, Collector: scanner.NewFindingCollector(0)}
	rule.check(ctx)
	for _, f := range api.ContextFindings(ctx) {
		if strings.Contains(f.Message, "'backend'") {
			t.Errorf("backend() is called from Shared.kt in its own target: %s:%d %q", f.File, f.Line, f.Message)
		}
	}
}
