package modshard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// writeSymlinkedModel writes a two-project model under a resolved directory,
// spelling its paths through a symlink to it when viaLink is set, and returns
// the resolved root, the symlink and the model directory.
func writeSymlinkedModel(t *testing.T, viaLink bool) (resolvedRoot, link, modelDir string) {
	t.Helper()
	resolvedRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(resolvedRoot, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	spelled := resolvedRoot
	if viaLink {
		spelled = link
	}
	var projects []string
	for _, name := range []string{"app", "lib"} {
		src := filepath.Join(resolvedRoot, name, "src", "main", "kotlin")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, strings.ToUpper(name)+".kt"), []byte("package "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		projects = append(projects, fmt.Sprintf(`{"path":":%s","dir":%q,"sourceSets":[{"name":"main","kind":"main","platform":"jvm","sourceDirs":[%q],"sourceFiles":[%q],"generatedSourceDirs":[%q]}]}`,
			name, filepath.Join(spelled, name), filepath.Join(spelled, name, "src", "main", "kotlin"),
			filepath.Join(spelled, name, "src", "main", "kotlin", strings.ToUpper(name)+".kt"), filepath.Join(spelled, name, "build", "generated")))
	}
	modelDir = filepath.Join(resolvedRoot, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "m.json"), []byte(`{"schema":2,"projects":[`+strings.Join(projects, ",")+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return resolvedRoot, link, modelDir
}

func loadForTest(t *testing.T, modelDir string) *gradlemodel.Model {
	t.Helper()
	model, _, err := gradlemodel.Load(modelDir)
	if err != nil {
		t.Fatal(err)
	}
	return model
}

// A scan through a symlink of the model's resolved root (macOS /tmp and
// /private/tmp) plans the scanned source sets, with files spelled like the
// scan, so the check request's files match them (#1674).
func TestPlanMatchesAScanPathThatIsASymlinkOfTheModelRoot(t *testing.T) {
	resolvedRoot, link, modelDir := writeSymlinkedModel(t, false)
	model := loadForTest(t, modelDir)
	if units, _ := Plan(model, resolvedRoot, []string{link}, nil); len(units) != 0 {
		t.Fatalf("an unaligned model matched the symlinked scan path (%d units); the test no longer covers #1674", len(units))
	}
	alignModelPaths(model, []string{link})
	units, _ := Plan(model, link, []string{link}, nil)
	if len(units) != 2 {
		t.Fatalf("got %d units, want :app:main and :lib:main", len(units))
	}
	want := filepath.Join(link, "app", "src", "main", "kotlin", "APP.kt")
	check := &checkContext{files: map[string]bool{want: true}}
	if got := check.requestedAmong(units[0].Sources); len(got) != 1 || got[0] != want {
		t.Fatalf("requested files of %s = %v, want [%s]; sources %v", units[0].Spec.ID, got, want, units[0].Sources)
	}
	// The exported source files are respelled with the roots, or they would match no file the scan lists.
	if got := units[0].Spec.SourceFiles; len(got) != 1 || got[0] != want || len(units[0].Sources) != 1 || units[0].Sources[0] != want {
		t.Fatalf("source files %v, sources %v not respelled to %s", got, units[0].Sources, want)
	}
	if got := units[0].Spec.GeneratedSourceRoots; len(got) != 1 || got[0] != filepath.Join(link, "app", "build", "generated") {
		t.Fatalf("generated roots %v not respelled", got)
	}
}

// The reverse: the model spells its paths through the symlink and the scan
// path is the resolved directory.
func TestAlignModelPathsRespellsASymlinkedModelForAResolvedScan(t *testing.T) {
	resolvedRoot, _, modelDir := writeSymlinkedModel(t, true)
	model := loadForTest(t, modelDir)
	alignModelPaths(model, []string{resolvedRoot})
	if units, _ := Plan(model, resolvedRoot, []string{resolvedRoot}, nil); len(units) != 2 {
		t.Fatalf("got %d units, want 2", len(units))
	}
	if got := model.Projects[0].Dir; got != filepath.Join(resolvedRoot, "app") {
		t.Fatalf("project dir %s, want %s", got, filepath.Join(resolvedRoot, "app"))
	}
}

// A scan of one project through the symlink plans only that project; a
// sibling project outside the scan path keeps the model's spelling.
func TestAlignModelPathsForAScanBelowTheRoot(t *testing.T) {
	resolvedRoot, link, modelDir := writeSymlinkedModel(t, false)
	model := loadForTest(t, modelDir)
	scan := filepath.Join(link, "lib")
	alignModelPaths(model, []string{scan})
	units, _ := Plan(model, link, []string{scan}, nil)
	if len(units) != 1 || units[0].Spec.ID != ":lib:main" || !strings.HasPrefix(units[0].Sources[0], scan) {
		t.Fatalf("units %+v, want only :lib:main spelled under %s", units, scan)
	}
	if got := model.Projects[0].Dir; got != filepath.Join(resolvedRoot, "app") {
		t.Fatalf("sibling project dir %s, want it unchanged", got)
	}
}

// A project above the scan path is respelled with it: a scan of
// <link>/app/src finds :app's source set under the link.
func TestAlignModelPathsRespellsAProjectAboveTheScanPath(t *testing.T) {
	_, link, modelDir := writeSymlinkedModel(t, false)
	model := loadForTest(t, modelDir)
	scan := filepath.Join(link, "app", "src")
	alignModelPaths(model, []string{scan})
	if got := model.Projects[0].Dir; got != filepath.Join(link, "app") {
		t.Fatalf("project dir %s, want %s", got, filepath.Join(link, "app"))
	}
	if units, _ := Plan(model, link, []string{scan}, nil); len(units) != 1 || units[0].Spec.ID != ":app:main" {
		t.Fatalf("units %+v, want only :app:main", units)
	}
}

// A model already spelled like the scan is left untouched.
func TestAlignModelPathsKeepsAMatchingSpelling(t *testing.T) {
	resolvedRoot, _, modelDir := writeSymlinkedModel(t, false)
	model := loadForTest(t, modelDir)
	before := model.Projects[1].SourceSets[0].SourceDirs[0]
	alignModelPaths(model, []string{resolvedRoot})
	if got := model.Projects[1].SourceSets[0].SourceDirs[0]; got != before {
		t.Fatalf("source dir %s changed to %s", before, got)
	}
}

// The settings split logs why it does not run instead of returning silently.
func TestCheckSettingsGroupsLogsWhyItDoesNotSplit(t *testing.T) {
	var log strings.Builder
	logf := func(format string, args ...any) { fmt.Fprintf(&log, format, args...) }
	request := []byte(`{"id":1,"rules":["R"],"files":[{"path":"/x/A.kt"}]}`)
	_, _, _, err := CheckSettingsGroups(t.Context(), Input{ScanPaths: []string{t.TempDir()}, JarPath: "j", JavaPath: "java", CacheDir: t.TempDir(), CheckRequest: request, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "verbose: FIR settings: not split: no Gradle model") {
		t.Fatalf("log %q has no reason", log.String())
	}
}

// A link that is the scan path's last component and is named like its target
// (~/app -> /r/proj/app) does not respell the projects above the target: the
// candidate "~" matches the tail by name only and resolves elsewhere.
func TestAlignModelPathsKeepsProjectsAboveASameNamedLink(t *testing.T) {
	resolvedRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var projects []string
	for _, p := range []struct{ path, dir string }{{":", resolvedRoot}, {":app", filepath.Join(resolvedRoot, "app")}, {":lib", filepath.Join(resolvedRoot, "lib")}} {
		src := filepath.Join(p.dir, "src", "main", "kotlin")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		projects = append(projects, fmt.Sprintf(`{"path":%q,"dir":%q,"sourceSets":[{"name":"main","kind":"main","platform":"jvm","sourceDirs":[%q]}]}`, p.path, p.dir, src))
	}
	modelDir := filepath.Join(resolvedRoot, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "m.json"), []byte(`{"schema":2,"projects":[`+strings.Join(projects, ",")+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "app")
	if err := os.Symlink(filepath.Join(resolvedRoot, "app"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	model := loadForTest(t, modelDir)
	alignModelPaths(model, []string{link})
	want := map[string]string{":": resolvedRoot, ":app": link, ":lib": filepath.Join(resolvedRoot, "lib")}
	for _, p := range model.Projects {
		if p.Dir != want[p.Path] {
			t.Errorf("project %s dir %s, want %s", p.Path, p.Dir, want[p.Path])
		}
	}
}

// A scan path that is a symlink to a source directory respells that root to
// the symlink itself; its files are still listed, under the scan's spelling.
func TestPlanListsTheSourcesOfASymlinkedSourceRoot(t *testing.T) {
	resolvedRoot, _, modelDir := writeSymlinkedModel(t, false)
	link := filepath.Join(t.TempDir(), "kotlin")
	if err := os.Symlink(filepath.Join(resolvedRoot, "app", "src", "main", "kotlin"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	model := loadForTest(t, modelDir)
	alignModelPaths(model, []string{link})
	units, _ := Plan(model, resolvedRoot, []string{link}, nil)
	if len(units) != 1 || len(units[0].Sources) != 1 || units[0].Sources[0] != filepath.Join(link, "APP.kt") {
		t.Fatalf("units %+v, want :app:main with %s", units, filepath.Join(link, "APP.kt"))
	}
}

// The merge respells keys through the scan paths, so a merged output is reused only for the same
// scan spellings (#2285).
func TestMergeCachedKeysTheOutputByScanSpelling(t *testing.T) {
	resolvedRoot, link, _ := writeSymlinkedModel(t, false)
	other := filepath.Join(t.TempDir(), "link2")
	if err := os.Symlink(resolvedRoot, other); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dir := t.TempDir()
	file := filepath.Join(resolvedRoot, "app", "A.kt")
	data, _ := json.Marshal(map[string]any{"version": 1, "kotlinVersion": "2.4", "files": map[string]any{file: map[string]any{}}, "dependencies": map[string]any{}})
	if err := os.WriteFile(filepath.Join(dir, "k1.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: "one"}}}
	scan := func(path string) (covered map[string]bool, rewritten bool) {
		in := Input{CacheDir: dir, OutputPath: filepath.Join(dir, "oracle.json"), ScanPaths: []string{path}}
		before, _ := os.Stat(in.OutputPath)
		covered, err := mergeCached(in, units, []string{"k1"})
		if err != nil {
			t.Fatal(err)
		}
		after, _ := os.Stat(in.OutputPath)
		return covered, before == nil || !after.ModTime().Equal(before.ModTime())
	}
	if covered, _ := scan(link); !covered[filepath.Join(link, "app", "A.kt")] {
		t.Fatalf("scan through the link did not respell: %v", covered)
	}
	if _, rewritten := scan(link); rewritten {
		t.Error("the same scan spelling must hit")
	}
	// A rewrite within one mtime tick keeps the time, so only the respelled coverage shows the miss.
	if covered, _ := scan(other); !covered[filepath.Join(other, "app", "A.kt")] {
		t.Errorf("another scan spelling must miss and respell: covered=%v", covered)
	}
}

// Two keys of one unit that spell one path merge deterministically: the key already in the scan's
// spelling wins (#2285).
func TestMergePrefersTheKeyInTheScanSpelling(t *testing.T) {
	resolvedRoot, link, _ := writeSymlinkedModel(t, false)
	dir := t.TempDir()
	canonical, spelled := filepath.Join(resolvedRoot, "app", "A.kt"), filepath.Join(link, "app", "A.kt")
	files := map[string]any{canonical: map[string]any{"package": "canonical"}, spelled: map[string]any{"package": "spelled"}}
	data, _ := json.Marshal(map[string]any{"version": 1, "kotlinVersion": "2.4", "files": files, "dependencies": map[string]any{}})
	if err := os.WriteFile(filepath.Join(dir, "k1.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	units := []Unit{{Spec: firchecks.ModuleSpec{ID: "one"}}}
	for i := 0; i < 20; i++ {
		in := Input{CacheDir: dir, OutputPath: filepath.Join(dir, "oracle.json"), ScanPaths: []string{link}}
		if _, err := merge(in, units, []string{"k1"}); err != nil {
			t.Fatal(err)
		}
		body, _ := os.ReadFile(in.OutputPath)
		if !strings.Contains(string(body), `"package":"spelled"`) || strings.Contains(string(body), `"package":"canonical"`) {
			t.Fatalf("run %d kept the wrong key: %s", i, body)
		}
	}
}
