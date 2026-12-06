package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// Scans of different paths under one marked root share the rule hash, so
// the Android caches and the store keyed on it keep hitting across scan sets.
func TestProjectRootIdentitySharedAcrossScanSets(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	module, lib := filepath.Join(repo, "module"), filepath.Join(repo, "lib")
	mkdirs(t, filepath.Join(repo, ".hg"), module, lib)

	one := withProjectRootIdentity("rules", []string{repo})
	two := withProjectRootIdentity("rules", []string{repo, module})
	three := withProjectRootIdentity("rules", []string{repo, lib, module})
	if one != two || two != three {
		t.Fatalf("scan sets under one root changed the rule hash: %s, %s, %s", one, two, three)
	}
}

// A checkout moved whole keeps its rule hash, so its relocated cache still
// hits (#1814).
func TestProjectRootIdentityIgnoresCheckoutLocation(t *testing.T) {
	hashAt := func(base string) string {
		repo := filepath.Join(base, "repo")
		module := filepath.Join(repo, "module")
		mkdirs(t, filepath.Join(repo, ".hg"), module)
		return withProjectRootIdentity("rules", []string{module, filepath.Join(repo, "lib")})
	}
	a := hashAt(filepath.Join(t.TempDir(), "ci1"))
	b := hashAt(filepath.Join(t.TempDir(), "ci2", "nested"))
	if a != b {
		t.Fatalf("moving the checkout changed the rule hash: %s vs %s", a, b)
	}
}

// Without a marker the rule hash is unchanged, as before #1834.
func TestProjectRootIdentityUnmarkedKeepsHash(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "src")
	mkdirs(t, dir)
	if got := withProjectRootIdentity("rules", []string{dir}); got != "rules" {
		t.Fatalf("unmarked scan changed the rule hash to %s", got)
	}
}

// The daemon's resident Gradle findings cache does not follow the root's
// state directory, so a root that moves between nested markers re-runs the
// Gradle rules instead of replaying the earlier root's findings (#1855).
func TestResidentGradleCacheKeysOnMarkedRoot(t *testing.T) {
	gradlePath := writeGradle(t, t.TempDir(), "build.gradle.kts", "plugins {}\n")
	calls := 0
	rule := &api.Rule{
		ID: "GradleRootKey", Category: "test", Description: "test",
		Scope: api.ScopeGradle, Needs: api.NeedsGradle,
		Check: func(ctx *api.Context) {
			calls++
			ctx.EmitAt(1, 1, "finding")
		},
	}
	workspace := &WorkspaceState{}
	run := func(root string) {
		t.Helper()
		_, err := (AndroidPhase{}).Run(context.Background(), AndroidInput{
			Project:             &android.Project{GradlePaths: []string{gradlePath}},
			ActiveRules:         []*api.Rule{rule},
			Dispatcher:          rules.NewDispatcher([]*api.Rule{rule}, nil),
			RuleHash:            "root-key-test",
			GradleFindingsCache: workspace.GradleFindings,
			MarkedRoot:          root,
		})
		if err != nil {
			t.Fatalf("AndroidPhase.Run: %v", err)
		}
	}
	run("/proj")
	run("/proj")
	if calls != 1 {
		t.Fatalf("rule calls = %d under one root, want 1 (resident cache should hit)", calls)
	}
	run("/proj/module")
	if calls != 2 {
		t.Fatalf("rule calls = %d after the root moved, want 2 (resident cache must miss)", calls)
	}
}

// The daemon keeps its Android findings disk cache under its fixed repo, and
// the project and Gradle bundles there are read before the resident cache. A
// root that moves between nested markers must miss them too (#1855).
func TestDaemonAndroidDiskCacheKeysOnMarkedRoot(t *testing.T) {
	repo := t.TempDir()
	module := filepath.Join(repo, "module")
	mkdirs(t, filepath.Join(repo, ".hg"), module)
	gradlePath := writeGradle(t, module, "build.gradle.kts", "plugins {}\n")
	cacheDir := filepath.Join(repo, ".krit", "android-findings-cache")
	calls := 0
	rule := &api.Rule{
		ID: "GradleDiskRootKey", Category: "test", Description: "test",
		Scope: api.ScopeGradle, Needs: api.NeedsGradle,
		Check: func(ctx *api.Context) {
			calls++
			ctx.EmitAt(1, 1, "finding")
		},
	}
	args := ProjectArgs{Paths: []string{module}}
	host := ProjectHostState{AndroidCacheRepoDir: repo}
	run := func() {
		t.Helper()
		// A fresh resident cache each run, as after a daemon restart, so
		// only the disk cache can serve a hit.
		workspace := &WorkspaceState{}
		writer := scanner.NewAndroidCacheWriter(2)
		_, err := (AndroidPhase{}).Run(context.Background(), AndroidInput{
			Project:             &android.Project{GradlePaths: []string{gradlePath}},
			ActiveRules:         []*api.Rule{rule},
			Dispatcher:          rules.NewDispatcher([]*api.Rule{rule}, nil),
			RuleHash:            androidDiskRuleHash("disk-root-key-test", args, host),
			CacheDir:            cacheDir,
			CacheWriter:         writer,
			GradleFindingsCache: workspace.GradleFindings,
			MarkedRoot:          markedRoot(args.Paths),
		})
		if err != nil {
			t.Fatalf("AndroidPhase.Run: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("flush: %v", err)
		}
	}
	run()
	run()
	if calls != 1 {
		t.Fatalf("rule calls = %d under one root, want 1 (disk cache should hit)", calls)
	}
	mkdirs(t, filepath.Join(module, ".hg"))
	run()
	if calls != 2 {
		t.Fatalf("rule calls = %d after the root moved, want 2 (disk cache must miss)", calls)
	}
}

// Without a separate cache repo (the CLI, whose Android cache follows the
// root) the Android rule hash is unchanged.
func TestAndroidDiskRuleHashFollowsRootByDefault(t *testing.T) {
	repo := t.TempDir()
	module := filepath.Join(repo, "module")
	mkdirs(t, filepath.Join(repo, ".hg"), filepath.Join(module, ".hg"))
	args := ProjectArgs{Paths: []string{module}}
	for _, host := range []ProjectHostState{{}, {AndroidCacheRepoDir: module}} {
		if got := androidDiskRuleHash("rules", args, host); got != "rules" {
			t.Fatalf("cache repo %q changed the Android rule hash to %s", host.AndroidCacheRepoDir, got)
		}
	}
}

// The findings bundle lives under the daemon's fixed repo. Its rule hash
// keys on the marked root relative to that repo: unchanged when the root is
// the repo (the CLI case), changed by a nested-marker move, and kept when
// the checkout moves whole (#1855, #1814).
func TestBundleRulesHashFollowsMarkedRoot(t *testing.T) {
	hashes := func(base string) (atRepo, nested string) {
		repo := filepath.Join(base, "repo")
		module := filepath.Join(repo, "module")
		mkdirs(t, filepath.Join(repo, ".hg"), module)
		args := ProjectArgs{Paths: []string{module}}
		atRepo = bundleRulesHash(args, ProjectHostState{FindingsBundleCacheRoot: repo})
		if plain := projectRuleHashForArgs(args, false); atRepo != plain {
			t.Fatalf("bundle under the scan's own root changed its rule hash: %s vs %s", atRepo, plain)
		}
		mkdirs(t, filepath.Join(module, ".hg"))
		nested = bundleRulesHash(args, ProjectHostState{FindingsBundleCacheRoot: repo})
		if nested == atRepo {
			t.Fatalf("root moved from %s to %s but the bundle rule hash stayed %s", repo, module, nested)
		}
		return atRepo, nested
	}
	_, a := hashes(filepath.Join(t.TempDir(), "ci1"))
	_, b := hashes(filepath.Join(t.TempDir(), "ci2", "nested"))
	if a != b {
		t.Fatalf("moving the checkout changed the nested bundle rule hash: %s vs %s", a, b)
	}
}

// runCrossRootKeyScan runs one cross-file rule over module with the
// cross-file caches under repo, and reports how often the rule ran.
func runCrossRootKeyScan(t *testing.T, repo, module string, host ProjectHostState, calls *int) {
	t.Helper()
	source := filepath.Join(module, "A.kt")
	rule := api.FakeRule("CrossRootKey", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(ctx *api.Context) {
		*calls++
		ctx.Emit(scanner.Finding{File: source, Line: 1, Col: 1, Message: "cross"})
	}))
	host.CrossFileCacheDir = scanner.CrossFileCacheDir(repo)
	host.CrossFindingsCacheDir = scanner.CrossFindingsCacheDir(repo)
	if _, err := RunProject(context.Background(), ProjectInput{
		Args: ProjectArgs{Config: config.NewConfig(), Paths: []string{module}, ActiveRules: []*api.Rule{rule}, Format: "json", Version: "test"},
		Host: host,
	}); err != nil {
		t.Fatalf("RunProject: %v", err)
	}
}

func writeCrossRootKeySource(t *testing.T, module string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(module, "A.kt"), []byte("package p\n\nclass A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The daemon keeps its cross-file findings cache under its fixed repo, and
// a nested-marker move changes neither the index fingerprint nor the rule
// hash, so that cache must key on the marked root too (#2238). Both the
// cross-file phase's lookup and the warm pre-parse lookup are covered.
func TestDaemonCrossFindingsCacheKeysOnMarkedRoot(t *testing.T) {
	for _, warm := range []bool{false, true} {
		repo := t.TempDir()
		module := filepath.Join(repo, "module")
		mkdirs(t, filepath.Join(repo, ".hg"), module)
		writeCrossRootKeySource(t, module)
		cachePath := filepath.Join(t.TempDir(), "krit.cache")
		calls := 0
		run := func() {
			t.Helper()
			host := ProjectHostState{CrossFindingsCacheRepoDir: repo}
			if warm {
				host.AnalysisCache = cache.Load(cachePath)
				host.AnalysisCacheFilePath = cachePath
				host.AnalysisCacheLookup = true
			}
			runCrossRootKeyScan(t, repo, module, host, &calls)
		}
		run()
		run()
		if calls != 1 {
			t.Fatalf("warm=%v: rule calls = %d under one root, want 1 (cross findings cache should hit)", warm, calls)
		}
		mkdirs(t, filepath.Join(module, ".hg"))
		run()
		if calls != 2 {
			t.Fatalf("warm=%v: rule calls = %d after the root moved, want 2 (cross findings cache must miss)", warm, calls)
		}
	}
}

// When the marked root is the daemon's repo, the cross findings key is the
// one the CLI (no cache repo) writes and reads.
func TestCrossFindingsCacheKeyUnchangedAtRepoRoot(t *testing.T) {
	repo := t.TempDir()
	mkdirs(t, filepath.Join(repo, ".hg"))
	writeCrossRootKeySource(t, repo)
	calls := 0
	runCrossRootKeyScan(t, repo, repo, ProjectHostState{CrossFindingsCacheRepoDir: repo}, &calls)
	runCrossRootKeyScan(t, repo, repo, ProjectHostState{}, &calls)
	if calls != 1 {
		t.Fatalf("rule calls = %d, want 1: a root at the cache repo must keep the CLI's cross findings key", calls)
	}
}
