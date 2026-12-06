package serve

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/pipeline"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// The daemon keeps its Android findings cache, findings bundle and
// cross-file findings cache under its fixed repo. A scan whose marked root
// moves between nested markers must miss all of them, through the host
// state buildProjectInput wires (#1855, #2238). Each run uses a fresh daemon
// state, as after a restart, so only the disk caches can serve a hit.
func TestBuildProjectInput_DiskCachesFollowMovedMarkedRoot(t *testing.T) {
	repo := t.TempDir()
	module := filepath.Join(repo, "module")
	for _, dir := range []string{filepath.Join(repo, ".hg"), module} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(module, "A.kt")
	if err := os.WriteFile(source, []byte("package p\n\nclass A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gradle := filepath.Join(module, "build.gradle.kts")
	if err := os.WriteFile(gradle, []byte("plugins {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	crossCalls, gradleCalls := 0, 0
	crossRule := api.FakeRule("CrossMovedRoot", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(ctx *api.Context) {
		crossCalls++
		ctx.Emit(scanner.Finding{File: source, Line: 1, Col: 1, Message: "cross"})
	}))
	gradleRule := &api.Rule{
		ID: "GradleMovedRoot", Category: "test", Description: "test",
		Scope: api.ScopeGradle, Needs: api.NeedsGradle,
		Check: func(ctx *api.Context) {
			gradleCalls++
			ctx.EmitAt(1, 1, "gradle")
		},
	}
	run := func() {
		t.Helper()
		state := newDaemonState(repo)
		state.repoDir = repo
		state.cachedConfig = config.NewConfig()
		t.Cleanup(state.closeParseCache)
		in, err := state.buildProjectInput(daemon.AnalyzeProjectArgs{Paths: []string{module}, NoFir: true, NoTypeOracle: true}, oracle.BackendFIR)
		if err != nil {
			t.Fatal(err)
		}
		in.Args.ActiveRules = []*api.Rule{crossRule, gradleRule}
		if _, err := pipeline.RunProject(context.Background(), in); err != nil {
			t.Fatalf("RunProject: %v", err)
		}
		state.closeAndroidCacheWriter()
	}
	run()
	if crossCalls != 1 || gradleCalls != 1 {
		t.Fatalf("cold run: cross calls = %d, gradle calls = %d, want 1 each", crossCalls, gradleCalls)
	}
	run()
	if crossCalls != 1 || gradleCalls != 1 {
		t.Fatalf("same root: cross calls = %d, gradle calls = %d, want 1 each (disk caches should hit)", crossCalls, gradleCalls)
	}
	if err := os.Mkdir(filepath.Join(module, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	run()
	if crossCalls != 2 || gradleCalls != 2 {
		t.Fatalf("root moved: cross calls = %d, gradle calls = %d, want 2 each (disk caches must miss)", crossCalls, gradleCalls)
	}
}
