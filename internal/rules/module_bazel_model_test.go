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

// Under a target graph a file no target lists, such as one only the report
// rule's srcs names, is in no module: ModuleDeadCode does not report its
// declarations, and its calls still count as uses (#2217).
func TestModuleDeadCodeSkipsUnlistedFilesUnderTargetGraph(t *testing.T) {
	root := t.TempDir()
	libDir, appDir, extraDir := filepath.Join(root, "lib"), filepath.Join(root, "app"), filepath.Join(root, "extra")
	lib := writeAndParse(t, libDir, "Lib.kt", "package lib\n\nfun libApi(): Int = 1\n\nfun extraOnly(): Int = 2\n\nfun libUnused(): Int = 3\n")
	app := writeAndParse(t, appDir, "App.kt", "package app\n\nimport lib.libApi\nimport extra.extraApi\n\nprivate fun app(): Int = libApi() + extraApi()\n")
	extra := writeAndParse(t, extraDir, "Extra.kt", "package extra\n\nimport lib.extraOnly\n\nfun extraApi(): Int = extraOnly()\n\nfun extraUnused(): Int = 4\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//app:app", "dir": "`+appDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+app.Path+`"], "projectDeps": ["//lib:lib"]}]},
  {"path": "//lib:lib", "dir": "`+libDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+lib.Path+`"], "projectDeps": []}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{lib, app, extra}, 1)

	messages := moduleDeadCodeMessages(pmi, "libApi", "extraOnly", "libUnused", "extraApi", "extraUnused")
	for _, name := range []string{"extraApi", "extraUnused"} {
		if msg, ok := messages[name]; ok {
			t.Errorf("%s is in a file no target lists, got %q", name, msg)
		}
	}
	if msg, ok := messages["extraOnly"]; ok {
		t.Errorf("extraOnly is called from a file no target lists, got %q", msg)
	}
	if _, ok := messages["libUnused"]; !ok {
		t.Error("libUnused is used nowhere and is not reported")
	}
}

// A directory graph keeps checking the root bucket: a file outside every
// module is still reported there.
func TestModuleDeadCodeChecksRootBucketUnderDirectoryGraph(t *testing.T) {
	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	lib := writeAndParse(t, filepath.Join(libDir, "src", "main", "kotlin"), "Lib.kt", "package lib\n\nfun libApi(): Int = 1\n")
	loose := writeAndParse(t, filepath.Join(root, "scripts"), "Loose.kt", "package scripts\n\nfun looseUnused(): Int = 2\n")

	graph := buildGraph(root, map[string]*module.Module{":lib": {Path: ":lib", Dir: libDir}})
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{lib, loose}, 1)

	if msg := moduleDeadCodeMessages(pmi, "looseUnused")["looseUnused"]; !strings.Contains(msg, "in module root") {
		t.Errorf("looseUnused: %q, want a finding in the root bucket", msg)
	}
}

// //p:a and //p:b both compile Shared.kt and SharedUse.kt. The call between
// them resolves to each target's own copy, so it is no use by another
// module: helper() is still reported as could-be-internal. Without
// SharedUse.kt, or for sharedUnused(), which nothing calls, the only
// reference is the declaration itself, so it is truly dead (#2217).
func TestModuleDeadCodeCallBetweenSharedFilesKeepsCouldBeInternal(t *testing.T) {
	for _, withUse := range []bool{true, false} {
		root := t.TempDir()
		pDir := filepath.Join(root, "p")
		shared := writeAndParse(t, pDir, "Shared.kt", "package p\n\nfun helper(): Int = 1\n\nfun sharedUnused(): Int = 2\n")
		files := []*scanner.File{shared}
		if withUse {
			files = append(files, writeAndParse(t, pDir, "SharedUse.kt", "package p\n\nprivate fun useIt(): Int = helper()\n"))
		}
		var srcs []string
		for _, f := range files {
			srcs = append(srcs, `"`+f.Path+`"`)
		}
		list := strings.Join(srcs, ", ")

		graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//p:a", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": [`+list+`]}]},
  {"path": "//p:b", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": [`+list+`]}]}
]}`)
		pmi := module.BuildPerModuleIndex(graph, files, 1)

		messages := moduleDeadCodeMessages(pmi, "helper", "sharedUnused")
		wantHelper := "is not used by any module"
		if withUse {
			wantHelper = "in module //p:a is used only within the module"
		}
		if msg := messages["helper"]; !strings.Contains(msg, wantHelper) {
			t.Errorf("withUse=%v: helper: %q, want %q", withUse, msg, wantHelper)
		}
		if msg := messages["sharedUnused"]; !strings.Contains(msg, "is not used by any module") {
			t.Errorf("withUse=%v: sharedUnused: %q, want a truly-dead finding", withUse, msg)
		}
	}
}

// //p:b compiles Shared.kt with //p:a but not Api.kt, and depends on //p:a:
// Shared.kt's call to api() in //p:b crosses into //p:a, so api() must stay
// public. sharedApi(), declared in Shared.kt, is called from //p:b's own
// BOnly.kt, which resolves to //p:b's copy, so it is used but not across
// modules.
func TestModuleDeadCodeSharedFileUseOfOwnerOnlyFile(t *testing.T) {
	root := t.TempDir()
	pDir := filepath.Join(root, "p")
	apiFile := writeAndParse(t, pDir, "Api.kt", "package p\n\nfun api(): Int = 1\n")
	shared := writeAndParse(t, pDir, "Shared.kt", "package p\n\nprivate fun shared(): Int = api()\n\nfun sharedApi(): Int = 2\n")
	bOnly := writeAndParse(t, pDir, "BOnly.kt", "package p\n\nprivate fun b(): Int = sharedApi()\n")

	graph := loadModelGraph(t, root, `{"schema": 2, "projects": [
  {"path": "//p:a", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+apiFile.Path+`", "`+shared.Path+`"]}]},
  {"path": "//p:b", "dir": "`+pDir+`", "sourceSets": [{"kind": "main", "sourceFiles": ["`+shared.Path+`", "`+bOnly.Path+`"], "projectDeps": ["//p:a"]}]}
]}`)
	pmi := module.BuildPerModuleIndex(graph, []*scanner.File{apiFile, shared, bOnly}, 1)

	messages := moduleDeadCodeMessages(pmi, "api", "sharedApi")
	if msg, ok := messages["api"]; ok {
		t.Errorf("api is used by //p:b through Shared.kt, got %q", msg)
	}
	if msg := messages["sharedApi"]; !strings.Contains(msg, "is used only within the module") {
		t.Errorf("sharedApi: %q, want could-be-internal, never not used", msg)
	}
}
