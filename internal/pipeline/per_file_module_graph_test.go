package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/hashutil"
	api "github.com/kaeawc/krit/internal/rules/api"
)

func registeredRules(t *testing.T, ids ...string) []*api.Rule {
	t.Helper()
	var out []*api.Rule
	for _, id := range ids {
		found := false
		for _, r := range api.Registry {
			if r.ID == id {
				out = append(out, r)
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("rule %q not registered", id)
		}
	}
	return out
}

func writeModuleGraphProject(t *testing.T, dir, appBuild string) {
	t.Helper()
	for rel, content := range map[string]string{
		"settings.gradle.kts":  "include(\":app\", \":lib\")\n",
		"app/build.gradle.kts": appBuild,
		"lib/build.gradle.kts": "plugins { kotlin(\"jvm\") }\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// #2229: the rule hashes that key per-file findings follow the module graph's edges when a per-file rule reads it,
// and only then.
func TestRuleHashFollowsPerFileModuleGraph(t *testing.T) {
	dir := t.TempDir()
	const (
		noDeps   = "plugins { kotlin(\"jvm\") }\n"
		withLib  = "plugins { kotlin(\"jvm\") }\ndependencies { implementation(project(\":lib\")) }\n"
		reworded = "plugins {\n    kotlin(\"jvm\")\n}\n\ndependencies {\n    implementation(project(\":lib\"))\n}\n"
	)
	// Each hash is taken as a new run would: the shared memo is cleared at the start of every scan.
	hashes := func(active []*api.Rule, appBuild string) (string, string) {
		t.Helper()
		writeModuleGraphProject(t, dir, appBuild)
		hashutil.ResetDefault()
		args := ProjectArgs{Paths: []string{dir}, ActiveRules: active}
		var res IndexResult
		IndexPhase{}.computeRuleHash(IndexInput{ParseResult: ParseResult{Paths: []string{dir}, ActiveRules: active}}, &res)
		return projectRuleHashForArgs(args, false), res.RuleHash
	}

	off := registeredRules(t, "MagicNumber")
	offBefore, offIndex := hashes(off, noDeps)
	if offAfter, _ := hashes(off, withLib); offAfter != offBefore {
		t.Fatalf("without a per-file module-graph rule a dependency edit moved the rule hash: %s -> %s", offBefore, offAfter)
	}
	plain := withProjectRootIdentity(withOracleIdentity(cache.ComputeCacheKeyHash(cacheRuleNames(off, false), nil, false), []string{dir}), []string{dir})
	if offBefore != plain || offIndex != plain {
		t.Fatalf("without a per-file module-graph rule the hash is not the plain one: args %s, index %s, want %s", offBefore, offIndex, plain)
	}

	on := registeredRules(t, "MagicNumber", "DenyListedApi")
	before, beforeIndex := hashes(on, noDeps)
	if before != beforeIndex {
		t.Fatalf("CLI and index rule hashes differ: %s != %s", before, beforeIndex)
	}
	after, afterIndex := hashes(on, withLib)
	if after == before || afterIndex == beforeIndex {
		t.Fatal("adding a module dependency kept the rule hash")
	}
	if again, _ := hashes(on, reworded); again != after {
		t.Fatalf("a build file edit that keeps the edges moved the rule hash: %s -> %s", after, again)
	}
	if test, _ := hashes(on, "dependencies { testImplementation(project(\":lib\")) }\n"); test != before {
		t.Fatalf("a test dependency, which main code does not see, moved the rule hash: %s -> %s", before, test)
	}
}

// #2229: with a --module-graph-model graph, moving a file between targets whose edges stay the same changes the
// module the file is in, so the rule hash moves too.
func TestRuleHashFollowsModelGraphFileOwnership(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "module-graph.json")
	a := filepath.Join(dir, "a")
	hash := func(baseFiles, topFiles string) string {
		t.Helper()
		content := `{"schema": 2, "projects": [
  {"path": "//a:base", "dir": "` + a + `", "sourceSets": [{"kind": "main", "sourceFiles": [` + baseFiles + `], "projectDeps": []}]},
  {"path": "//a:top", "dir": "` + a + `", "sourceSets": [{"kind": "main", "sourceFiles": [` + topFiles + `], "projectDeps": ["//a:base"]}]}
]}`
		if err := os.WriteFile(model, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		hashutil.ResetDefault()
		return withPerFileModuleGraph("base", registeredRules(t, "DenyListedApi"), []string{dir}, model)
	}
	one, two := `"`+filepath.Join(a, "One.kt")+`"`, `"`+filepath.Join(a, "Two.kt")+`"`
	before := hash(one+", "+two, "")
	if again := hash(one+", "+two, ""); again != before {
		t.Fatalf("the same model gave two hashes: %s, %s", before, again)
	}
	if moved := hash(one, two); moved == before {
		t.Fatal("moving a file to another target with the same edges kept the rule hash")
	}
}
