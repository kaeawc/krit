package modshard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/testutil"
)

func TestShardsBalanceWorkAndKeepEveryUnit(t *testing.T) {
	var units []Unit
	for i, files := range []int{100, 90, 50, 40, 40, 30, 20, 10, 5, 5, 5, 1} {
		units = append(units, Unit{Spec: firchecks.ModuleSpec{ID: string(rune('a' + i))}, Files: files})
	}
	groups := Shards(units, 3)
	seen := 0
	loads := make([]int, len(groups))
	for i, g := range groups {
		for _, u := range g {
			seen++
			loads[i] += u.Files
		}
	}
	if seen != len(units) {
		t.Fatalf("sharding kept %d of %d units", seen, len(units))
	}
	lo, hi := loads[0], loads[0]
	for _, l := range loads {
		lo, hi = min(lo, l), max(hi, l)
	}
	if hi-lo > 20 {
		t.Fatalf("unbalanced loads %v", loads)
	}
	if got := Shards(units, 0); len(got) != 1 || len(got[0]) != len(units) {
		t.Fatalf("zero workers should mean one group, got %d groups", len(got))
	}
}

// A unit's dependency context costs compile time like its own sources: two units with a few own
// files and a large unbuilt dependency must not share a worker while another idles (#1661).
func TestShardsWeighDependencyContext(t *testing.T) {
	unit := func(id string, files, context int) Unit {
		return Unit{Spec: firchecks.ModuleSpec{ID: id}, Files: files, ContextFiles: context}
	}
	// By own files alone, a goes to one worker and b, d, c and e all to the other.
	units := []Unit{unit("a", 40, 0), unit("b", 10, 900), unit("d", 10, 900), unit("c", 5, 0), unit("e", 5, 0)}
	for _, g := range Shards(units, 2) {
		heavy := 0
		for _, u := range g {
			if u.ContextFiles > 0 {
				heavy++
			}
		}
		if heavy != 1 {
			t.Fatalf("each worker should get one unit with a large context, got %+v", g)
		}
	}
}

// Plan counts the sources of an unbuilt dependency that a module compiles as context.
func TestPlanCountsDependencyContextFiles(t *testing.T) {
	model, root := fixtureModel(t)
	if err := os.Remove(filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")); err != nil {
		t.Fatal(err)
	}
	units, _ := Plan(model, root, []string{root}, nil)
	for _, u := range units {
		want := 0
		if u.Spec.ID == ":app:release" || u.Spec.ID == ":lib:releaseUnitTest" {
			want = 1 // lib's main sources, compiled from source without its jar
		}
		if u.ContextFiles != want {
			t.Fatalf("%s: ContextFiles = %d, want %d", u.Spec.ID, u.ContextFiles, want)
		}
	}
}

// A dependency's R stub sits among the module's own generated roots (#2131); when the
// dependency compiles as context, the module still gets that root once.
func TestPlanAddsADependencyRStubRootOnce(t *testing.T) {
	model, root := fixtureModel(t)
	if err := os.Remove(filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(t.TempDir(), "rstubs", "lib")
	if err := os.MkdirAll(filepath.Join(stub, "com", "example", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stub, "com", "example", "lib", "R.java"), []byte("package com.example.lib; public final class R {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range model.Projects {
		for j := range model.Projects[i].SourceSets {
			if model.Projects[i].SourceSets[j].Kind == "main" {
				model.Projects[i].SourceSets[j].GeneratedSourceDirs = []string{stub}
			}
		}
	}
	units, _ := Plan(model, root, []string{root}, nil)
	for _, u := range units {
		if u.Spec.ID != ":app:release" {
			continue
		}
		roots := slices.Concat(u.Spec.SourceRoots, u.Spec.GeneratedSourceRoots, u.Spec.ContextSourceRoots)
		if n := len(slices.DeleteFunc(roots, func(r string) bool { return r != stub })); n != 1 {
			t.Fatalf(":app:release has the stub root %d times, want 1: %+v", n, u.Spec)
		}
		if !slices.Contains(u.Spec.ContextSourceRoots, filepath.Join(root, "lib", "src", "main", "kotlin")) {
			t.Fatalf(":lib's sources must still compile as context: %v", u.Spec.ContextSourceRoots)
		}
		return
	}
	t.Fatal("no :app:release unit")
}

// stubbedFixtureModel is fixtureModel with :lib unbuilt and R stubs attached as AddRStubs attaches
// them: each project's main set gets its own stub, and :app's also gets :lib's.
func stubbedFixtureModel(t *testing.T) (model *gradlemodel.Model, root, appStub, libStub string) {
	t.Helper()
	model, root = fixtureModel(t)
	if err := os.Remove(filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")); err != nil {
		t.Fatal(err)
	}
	stubs := t.TempDir()
	stub := func(name string) string {
		dir := filepath.Join(stubs, name)
		if err := os.MkdirAll(filepath.Join(dir, "com", "example", name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "com", "example", name, "R.java"), []byte("package com.example."+name+"; public final class R {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	appStub, libStub = stub("app"), stub("lib")
	model.RStubs = []gradlemodel.RStub{{Project: ":app", Dir: appStub}, {Project: ":lib", Dir: libStub}}
	for i := range model.Projects {
		p := &model.Projects[i]
		for j := range p.SourceSets {
			switch {
			case p.Path == ":lib":
				p.SourceSets[j].GeneratedSourceDirs = []string{libStub}
			case p.SourceSets[j].Kind == "main":
				p.SourceSets[j].GeneratedSourceDirs = []string{appStub, libStub}
			}
		}
	}
	return model, root, appStub, libStub
}

// An R stub every dependent of an unbuilt module compiles is not a source two projects own: :app
// stays eligible for isolation, and the stub stays among its compiled roots (#2131).
func TestRStubsAreNotSharedSources(t *testing.T) {
	model, root, _, libStub := stubbedFixtureModel(t)
	units, _ := Plan(model, root, []string{root}, nil)
	for _, u := range units {
		for _, f := range u.Sources {
			if strings.HasPrefix(f, libStub+string(filepath.Separator)) {
				t.Fatalf("%s lists the R stub %s among its own sources", u.Spec.ID, f)
			}
		}
		if u.Spec.ID == ":app:release" && !slices.Contains(u.Spec.GeneratedSourceRoots, libStub) {
			t.Fatalf(":app:release must still compile :lib's stub: %+v", u.Spec)
		}
	}
	kept, skipped, _ := isolationUnits(units, []string{filepath.Join(root, "app", "src", "main", "kotlin", "A.kt")})
	if len(kept) != 1 || kept[0].Spec.ID != ":app:release" || len(skipped) != 0 {
		t.Fatalf(":app depending on unbuilt :lib must stay eligible for isolation: kept %+v, skipped %v", kept, skipped)
	}
}

// A residual unit of an uncovered app source compiles the stubs its template compiled, so lib.R
// still resolves (#2131).
func TestResidualUnitsKeepRStubRoots(t *testing.T) {
	model, root, appStub, libStub := stubbedFixtureModel(t)
	units, _ := Plan(model, root, []string{root}, nil)
	stray := filepath.Join(root, "app", "src", "extra", "kotlin", "Stray.kt")
	residual := ResidualUnits(model, units, []string{stray})
	if len(residual) != 1 {
		t.Fatalf("ResidualUnits = %+v, want one unit", residual)
	}
	spec := residual[0].Spec
	for _, stub := range []string{appStub, libStub} {
		if !slices.Contains(spec.ContextSourceRoots, stub) {
			t.Errorf("residual unit lacks the R stub %s in its context: %v", stub, spec.ContextSourceRoots)
		}
	}
}

func TestSourceRootOf(t *testing.T) {
	cases := map[string]string{
		"/r/app/src/debug/kotlin/a/b/C.kt":  "/r/app/src/debug/kotlin",
		"/r/app/src/main/java/a/C.kt":       "/r/app/src/main/java",
		"/r/tools/scripts/build.gradle.kts": "/r/tools/scripts",
		"/r/lib/src/test/kotlin/x/y/z/Z.kt": "/r/lib/src/test/kotlin",
	}
	for in, want := range cases {
		if got := sourceRootOf(filepath.FromSlash(in)); got != filepath.FromSlash(want) {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

// fixtureModel builds a two-project model on disk: :lib (built) and :app depending on it.
func fixtureModel(t *testing.T) (*gradlemodel.Model, string) {
	t.Helper()
	root := t.TempDir()
	write := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("class X"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("lib/src/main/kotlin/L.kt")
	write("lib/src/test/kotlin/LTest.kt")
	write("app/src/main/kotlin/A.kt")
	libJar := write("lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")
	_ = libJar
	set := func(project, name, kind string, deps ...string) gradlemodel.SourceSet {
		return gradlemodel.SourceSet{
			Name: name, Kind: kind, Platform: "android",
			SourceDirs:  []string{filepath.Join(root, project, "src", map[string]string{"main": "main", "test": "test"}[kind], "kotlin")},
			ProjectDeps: deps,
		}
	}
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{
		{Path: ":lib", Dir: filepath.Join(root, "lib"), SourceSets: []gradlemodel.SourceSet{set("lib", "release", "main"), set("lib", "releaseUnitTest", "test")}},
		{Path: ":app", Dir: filepath.Join(root, "app"), SourceSets: []gradlemodel.SourceSet{set("app", "release", "main", ":lib")}},
	}}
	return model, root
}

func TestPlanTurnsProjectDependenciesIntoBuiltJarsAndDropsEdges(t *testing.T) {
	model, root := fixtureModel(t)
	units, missing := Plan(model, root, []string{root}, nil)
	if len(units) != 3 || missing != 0 {
		t.Fatalf("got %d units, %d missing jars", len(units), missing)
	}
	byID := map[string]Unit{}
	for _, u := range units {
		byID[u.Spec.ID] = u
	}
	jar := filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")
	app := byID[":app:release"].Spec
	if len(app.DependsOn) != 0 || !slices.Contains(app.Classpath, jar) {
		t.Errorf("app should see :lib as a jar and have no module edges: %+v", app)
	}
	test := byID[":lib:releaseUnitTest"].Spec
	if !slices.Contains(test.Classpath, jar) || !slices.Contains(test.Friends, jar) {
		t.Errorf("a test module should see its main jar on the classpath and as a friend: %+v", test)
	}
	if len(Shards(units, 2)) != 2 {
		t.Error("expected two shards")
	}
}

func TestPlanLimitsUnitsToTheScanPaths(t *testing.T) {
	model, root := fixtureModel(t)
	units, _ := Plan(model, root, []string{filepath.Join(root, "app")}, nil)
	if len(units) != 1 || units[0].Spec.ID != ":app:release" {
		t.Fatalf("got %+v", units)
	}
}

func TestPlanCountsMissingDependencyJars(t *testing.T) {
	model, root := fixtureModel(t)
	if err := os.RemoveAll(filepath.Join(root, "lib", "build")); err != nil {
		t.Fatal(err)
	}
	_, missing := Plan(model, root, []string{root}, nil)
	if missing != 1 {
		t.Fatalf("expected 1 missing dependency jar, got %d", missing)
	}
}

// #1681: the outputs the Gradle plugin passes (--gradle-project-outputs) go on the classpath
// before, and instead of, a jar at a conventional path, which may be left from an older build.
func TestPlanPrefersGradleProjectOutputs(t *testing.T) {
	model, root := fixtureModel(t)
	stale := filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/classes.jar")
	fresh := filepath.Join(root, "lib/build/intermediates/compile_library_classes_jar/release/bundleLibCompileToJarRelease/fresh-classes.jar")
	if err := os.WriteFile(fresh, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	outputs := map[string][]string{":lib": {fresh, filepath.Join(root, "missing.jar")}}
	units, missing := Plan(model, root, []string{root}, outputs)
	if missing != 0 {
		t.Fatalf("missing = %d", missing)
	}
	byID := map[string]Unit{}
	for _, u := range units {
		byID[u.Spec.ID] = u
	}
	app := byID[":app:release"].Spec
	if !slices.Contains(app.Classpath, fresh) || slices.Contains(app.Classpath, stale) {
		t.Errorf("app classpath should hold the passed output, not the conventional jar: %v", app.Classpath)
	}
	if slices.Contains(app.Classpath, filepath.Join(root, "missing.jar")) {
		t.Errorf("a passed output that does not exist must not be on the classpath: %v", app.Classpath)
	}
	if len(app.ContextSourceRoots) != 0 {
		t.Errorf("a built dependency is not compiled from source: %v", app.ContextSourceRoots)
	}
	test := byID[":lib:releaseUnitTest"].Spec
	if !slices.Equal(test.Friends, []string{fresh}) {
		t.Errorf("a test module's friend is its project's passed output: %v", test.Friends)
	}

	// With only the passed output on disk, the dependency is still built: no context sources to
	// compile or count (#1661's ContextFiles).
	if err := os.Remove(stale); err != nil {
		t.Fatal(err)
	}
	units, _ = Plan(model, root, []string{root}, outputs)
	for _, u := range units {
		if u.Spec.ID == ":app:release" && (u.ContextFiles != 0 || len(u.Spec.ContextSourceRoots) != 0) {
			t.Errorf("a dependency built to a passed output is compiled as context: %d files, %v", u.ContextFiles, u.Spec.ContextSourceRoots)
		}
	}
	if err := os.WriteFile(stale, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A passed project without built jars on disk falls back to the conventional path.
	units, _ = Plan(model, root, []string{root}, map[string][]string{":lib": {filepath.Join(root, "missing.jar")}})
	for _, u := range units {
		if u.Spec.ID == ":app:release" && !slices.Contains(u.Spec.Classpath, stale) {
			t.Errorf("fallback to the conventional jar: %v", u.Spec.Classpath)
		}
	}
}

func TestMergeKeepsFirstUnitsFileAndUnionsDependencies(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, files, deps map[string]any) {
		data, _ := json.Marshal(map[string]any{"version": 1, "kotlinVersion": "2.4", "files": files, "dependencies": deps})
		if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("k1", map[string]any{"/a/A.kt": map[string]any{"package": "first"}, "/a/B.kt": map[string]any{"package": "b"}}, map[string]any{"x.X": map[string]any{}})
	write("k2", map[string]any{"/a/A.kt": map[string]any{"package": "second"}}, map[string]any{"y.Y": map[string]any{}})
	out := filepath.Join(dir, "oracle.json")
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: "one"}}, {Spec: firchecks.ModuleSpec{ID: "two"}}, {Spec: firchecks.ModuleSpec{ID: "failed"}}}
	covered, err := merge(Input{CacheDir: dir, OutputPath: out}, units, []string{"k1", "k2", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(covered) != 2 || !covered["/a/A.kt"] || !covered["/a/B.kt"] {
		t.Fatalf("covered %v", covered)
	}
	var merged struct {
		Files        map[string]struct{ Package string } `json:"files"`
		Dependencies map[string]json.RawMessage          `json:"dependencies"`
	}
	data, _ := os.ReadFile(out)
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatalf("merged file is not valid JSON: %v\n%s", err, data)
	}
	if merged.Files["/a/A.kt"].Package != "first" || len(merged.Dependencies) != 2 {
		t.Fatalf("unexpected merge: %+v", merged)
	}
}

func TestUnitKeyChangesWithSourceContentAndClasspath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	_ = os.MkdirAll(src, 0o755)
	file := filepath.Join(src, "A.kt")
	_ = os.WriteFile(file, []byte("class A"), 0o644)
	jar := filepath.Join(root, "dep.jar")
	_ = os.WriteFile(jar, []byte("1"), 0o644)
	unit := Unit{Spec: firchecks.ModuleSpec{ID: "m", SourceRoots: []string{src}, Classpath: []string{jar}}}
	key := func() string { k, _ := unitKey(unit, jar, newIdentities(), nil); return k }
	k1 := key()
	if k1 != key() {
		t.Fatal("key is not stable")
	}
	// Same size and mtime, as a rewrite inside one coarse timestamp tick
	// looks to stat (#2006): only the content proves the edit.
	testutil.RewriteKeepingStat(t, file, "class B")
	k2 := key()
	if k2 == k1 {
		t.Error("a source edit must change the key")
	}
	_ = os.WriteFile(jar, []byte("22"), 0o644)
	if key() == k2 {
		t.Error("a changed dependency jar must change the key")
	}
}

func TestPruneRemovesOldUnreferencedFactsOnly(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-30 * 24 * time.Hour)
	write := func(name string, mtime time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write("live.json", old)
	write("live.check.json", old)
	write("stale-old.json", old)
	write("stale-old.check.json", old)
	write("stale-new.json", time.Now())
	write("worker-0.log", old)
	prune(dir, []string{"live"})
	for name, want := range map[string]bool{"live.json": true, "live.check.json": true, "stale-old.json": false,
		"stale-old.check.json": false, "stale-new.json": true, "worker-0.log": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("%s: exists=%v, want %v", name, err == nil, want)
		}
	}
}

func TestWorkerHeapStaysWithinBounds(t *testing.T) {
	for _, workers := range []int{1, 4, 8, 14, 64} {
		if h := workerHeapMB(workers, 1); h < 1536 || h > 5120 {
			t.Errorf("workers=%d: heap %dMB outside [1536, 5120]", workers, h)
		}
	}
	if workerHeapMB(0, 1) != 5120 {
		t.Error("no workers should fall back to the default cap")
	}
}

func TestPlanCompilesUnbuiltDependenciesFromSourceAsContext(t *testing.T) {
	model, root := fixtureModel(t)
	if err := os.RemoveAll(filepath.Join(root, "lib", "build")); err != nil {
		t.Fatal(err)
	}
	units, _ := Plan(model, root, []string{root}, nil)
	for _, u := range units {
		if u.Spec.ID != ":app:release" {
			continue
		}
		libSources := filepath.Join(root, "lib", "src", "main", "kotlin")
		if !slices.Contains(u.Spec.ContextSourceRoots, libSources) {
			t.Fatalf("app should compile :lib's sources as context, got %v", u.Spec.ContextSourceRoots)
		}
		if slices.Contains(u.Spec.SourceRoots, libSources) {
			t.Fatal("context roots must not become the module's own roots")
		}
		return
	}
	t.Fatal("no app unit")
}

func TestMergeCachedReusesTheOutputUntilUnitsOrOutputChange(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(map[string]any{"version": 1, "kotlinVersion": "2.4", "files": map[string]any{"/a/A.kt": map[string]any{}}, "dependencies": map[string]any{}})
	if err := os.WriteFile(filepath.Join(dir, "k1.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	in := Input{CacheDir: dir, OutputPath: filepath.Join(dir, "oracle.json")}
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: "one"}}}
	if _, err := mergeCached(in, units, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	first, _ := os.Stat(in.OutputPath)
	covered, err := mergeCached(in, units, []string{"k1"})
	if err != nil || !covered["/a/A.kt"] {
		t.Fatalf("cached merge: %v %v", covered, err)
	}
	if again, _ := os.Stat(in.OutputPath); !again.ModTime().Equal(first.ModTime()) {
		t.Error("an unchanged merge must not rewrite the output")
	}
	// A different key set, or an output replaced by something else, merges again.
	if err := os.WriteFile(in.OutputPath, []byte(`{"files":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	covered, err = mergeCached(in, units, []string{"k1"})
	if err != nil || !covered["/a/A.kt"] {
		t.Fatalf("replaced output should be rebuilt: %v %v", covered, err)
	}
	if body, _ := os.ReadFile(in.OutputPath); !json.Valid(body) || len(body) < 40 {
		t.Errorf("output not rebuilt: %s", body)
	}
}

func TestWorkerJVMGivesARecordingToOneWorkerAndACacheToAll(t *testing.T) {
	cache := workerJVM{aot: []string{"-XX:AOTCache=/c"}}
	for shard := 0; shard < 3; shard++ {
		if got := cache.argsFor(shard); len(got) != 1 {
			t.Errorf("a ready cache should apply to worker %d, got %v", shard, got)
		}
	}
	recording := workerJVM{aot: []string{"-XX:AOTMode=record"}, recording: true}
	if got := recording.argsFor(0); len(got) != 1 {
		t.Errorf("the first worker should record, got %v", got)
	}
	if got := recording.argsFor(1); len(got) != 0 {
		t.Errorf("only one worker may record, got %v", got)
	}
	if got := (workerJVM{}).argsFor(0); len(got) != 0 {
		t.Errorf("no AOT arguments expected, got %v", got)
	}
}

func TestPreferAOTJavaFallsBackWhenNoNewerJDKIsNamed(t *testing.T) {
	t.Setenv("KRIT_WORKER_JAVA", "")
	t.Setenv("JAVA_HOME", t.TempDir())
	got := preferAOTJava("/fallback/java")
	if got == "" {
		t.Fatal("expected some java path")
	}
}

func TestCopyFileLeavesNoPartialFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	dst := filepath.Join(dir, "dst.json")
	if err := os.WriteFile(src, []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != `{"ok":true}` {
		t.Fatalf("dst = %q", got)
	}
	missing := filepath.Join(dir, "never.json")
	if err := copyFile(filepath.Join(dir, "absent.json"), missing); err == nil {
		t.Fatal("copy of a missing source should fail")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("failed copy left a destination file")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp.*")); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestUnitKeyChangesWithClasspathDirectoryContents(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "A.kt"), []byte("class A"), 0o644)
	classes := filepath.Join(root, "classes", "pkg")
	_ = os.MkdirAll(classes, 0o755)
	class := filepath.Join(classes, "Dep.class")
	_ = os.WriteFile(class, []byte("v1"), 0o644)
	unit := Unit{Spec: firchecks.ModuleSpec{ID: "m", SourceRoots: []string{src}, Classpath: []string{filepath.Join(root, "classes")}}}
	key := func() string { k, _ := unitKey(unit, "", newIdentities(), nil); return k }
	k1 := key()
	if k1 != key() {
		t.Fatal("key is not stable for an unchanged directory")
	}
	_ = os.WriteFile(class, []byte("version2"), 0o644)
	k2 := key()
	if k2 == k1 {
		t.Error("editing a class inside a classpath directory must change the key")
	}
	_ = os.WriteFile(filepath.Join(classes, "New.class"), []byte("x"), 0o644)
	if key() == k2 {
		t.Error("adding a class inside a classpath directory must change the key")
	}
}

func TestPlanGivesAnUnbuiltMainToItsTestSetAsContext(t *testing.T) {
	model, root := fixtureModel(t)
	if err := os.RemoveAll(filepath.Join(root, "lib", "build")); err != nil {
		t.Fatal(err)
	}
	units, _ := Plan(model, root, []string{filepath.Join(root, "lib")}, nil)
	for _, u := range units {
		if u.Spec.Kind == "test" {
			want := filepath.Join(root, "lib", "src", "main", "kotlin")
			if !slices.Contains(u.Spec.ContextSourceRoots, want) || u.ContextDropped {
				t.Fatalf("test set should compile main as context: %+v", u)
			}
			return
		}
	}
	t.Fatal("no test unit planned")
}

func TestNeedsIsolationRequiresSeveralSourceSetsOfOneProject(t *testing.T) {
	model, root := fixtureModel(t)
	all, _ := Plan(model, root, []string{root}, nil)
	if !NeedsIsolation(all) {
		t.Error(":lib has main and test, so isolation applies")
	}
	app, _ := Plan(model, root, []string{filepath.Join(root, "app")}, nil)
	if NeedsIsolation(app) {
		t.Error("a single source set has nothing to isolate from")
	}
}

func TestIsolationDeclinedWhenContextWasDropped(t *testing.T) {
	model, root := fixtureModel(t)
	units, _ := Plan(model, root, []string{root}, nil)
	if got := isolationDeclined(Input{Isolate: true}, units); got != "" {
		t.Fatalf("complete context should apply, got %q", got)
	}
	units[0].ContextDropped = true
	if got := isolationDeclined(Input{Isolate: true}, units); got == "" {
		t.Error("dropped context should decline")
	}
	if got := isolationDeclined(Input{}, units); got != "" {
		t.Errorf("without Isolate nothing is declined, got %q", got)
	}
	if got := isolationDeclined(Input{Isolate: true}, units[:1]); got == "" {
		t.Error("a single unit should decline")
	}
}

func TestMergeCachedTreatsATornCoveredListAsAMiss(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(map[string]any{"version": 1, "kotlinVersion": "2.4", "files": map[string]any{"/a/A.kt": map[string]any{}, "/b/B.kt": map[string]any{}}, "dependencies": map[string]any{}})
	if err := os.WriteFile(filepath.Join(dir, "k1.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	in := Input{CacheDir: dir, OutputPath: filepath.Join(dir, "oracle.json")}
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: "one"}}}
	if _, err := mergeCached(in, units, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in.OutputPath+".covered", []byte("/a/A.kt"), 0o644); err != nil {
		t.Fatal(err)
	}
	covered, err := mergeCached(in, units, []string{"k1"})
	if err != nil || !covered["/a/A.kt"] || !covered["/b/B.kt"] {
		t.Fatalf("torn covered list must trigger a re-merge: %v %v", covered, err)
	}
}

func TestWorkerHeapMBUsesAvailableMemory(t *testing.T) {
	prev := totalMemoryMB
	t.Cleanup(func() { totalMemoryMB = prev })
	// A 16 GB sandbox with two workers gets 40% split between them.
	totalMemoryMB = func() int { return 16384 }
	if got := workerHeapMB(2, 1); got != 16384*40/100/2 {
		t.Errorf("workerHeapMB(2, 1) = %d, want %d", got, 16384*40/100/2)
	}
	// One JVM compiling both modules gets the two workers' share (#1656).
	if got := workerHeapMB(2, 2); got != 16384*40/100/2*2 {
		t.Errorf("workerHeapMB(2, 2) = %d, want %d", got, 16384*40/100/2*2)
	}
	// 16 CPUs and 16 GB: eight compiles on two JVMs of four threads. 40% would give each compile
	// 819 MB, so each keeps the 1.5 GB floor a JVM per compile had.
	if got := workerHeapMB(8, 4); got != 4*1536 {
		t.Errorf("16 GB, 8 compiles: a 4-thread JVM gets %d MB, want %d", got, 4*1536)
	}
	// 8 CPUs and 4 GB: four compiles on one JVM still get the floor each.
	totalMemoryMB = func() int { return 4096 }
	if got := workerHeapMB(4, 4); got != 4*1536 {
		t.Errorf("4 GB, 4 compiles: the JVM gets %d MB, want %d", got, 4*1536)
	}
	// Plenty of memory still caps a JVM at a few GB per thread.
	totalMemoryMB = func() int { return 1 << 20 }
	if got := workerHeapMB(3, 3); got != 3*5120 {
		t.Errorf("workerHeapMB(3, 3) with plenty of memory = %d, want %d", got, 3*5120)
	}
	totalMemoryMB = func() int { return 0 }
	if got := workerHeapMB(2, 1); got != 5120 {
		t.Errorf("workerHeapMB with unknown memory = %d, want 5120", got)
	}
	if got := workerHeapMB(4, 2); got != 2*5120 {
		t.Errorf("workerHeapMB(4, 2) with unknown memory = %d, want %d", got, 2*5120)
	}
}

// Each concurrent compile gets the heap a JVM per compile got before #1656, however the compiles
// are packed onto threads.
func TestWorkerHeapPerCompileMatchesAJVMPerCompile(t *testing.T) {
	prev := totalMemoryMB
	t.Cleanup(func() { totalMemoryMB = prev })
	perJVM := func(total, workers int) int { return max(1536, min(5120, total*40/100/workers)) }
	for _, total := range []int{2048, 4096, 8192, 16384, 32768, 65536, 262144} {
		totalMemoryMB = func() int { return total }
		for parallel := 1; parallel <= 8; parallel++ {
			for _, threads := range workerLayout(parallel) {
				if got, want := workerHeapMB(parallel, threads), threads*perJVM(total, parallel); got != want {
					t.Errorf("%d MB, %d compiles: a %d-thread JVM gets %d MB, want %d", total, parallel, threads, got, want)
				}
			}
		}
	}
}

// Concurrent module compiles go to as few worker JVMs as the per-JVM thread cap allows, and exactly
// as many compiles run as were asked for (#1656).
func TestWorkerLayoutPacksCompilesIntoFewJVMs(t *testing.T) {
	t.Setenv("KRIT_WORKER_THREADS", "")
	for _, c := range []struct {
		parallel int
		want     []int
	}{
		{0, []int{1}}, {1, []int{1}}, {2, []int{2}}, {4, []int{4}}, {5, []int{3, 2}}, {7, []int{4, 3}}, {8, []int{4, 4}}, {9, []int{3, 3, 3}},
	} {
		if got := workerLayout(c.parallel); !slices.Equal(got, c.want) {
			t.Errorf("workerLayout(%d) = %v, want %v", c.parallel, got, c.want)
		}
	}
	t.Setenv("KRIT_WORKER_THREADS", "1")
	if got := workerLayout(3); !slices.Equal(got, []int{1, 1, 1}) {
		t.Errorf("KRIT_WORKER_THREADS=1: %v, want a JVM per compile", got)
	}
}

// A JVM with more threads gets a larger share of the modules.
func TestWeightedShardsFollowThreadCounts(t *testing.T) {
	var units []Unit
	for i := range 20 {
		units = append(units, Unit{Spec: firchecks.ModuleSpec{ID: string(rune('a' + i))}, Files: 7})
	}
	groups := weightedShards(units, []int{3, 2})
	if len(groups[0])+len(groups[1]) != len(units) || len(groups[0]) != 12 || len(groups[1]) != 8 {
		t.Fatalf("3:2 threads split 20 equal modules %d:%d, want 12:8", len(groups[0]), len(groups[1]))
	}
}
