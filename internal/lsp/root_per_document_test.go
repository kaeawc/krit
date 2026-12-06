package lsp

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
)

// writeRootedProject makes dir a marked project (settings.gradle.kts) holding
// sub/Foo.kt declaring package <name>.sub, which a rooted analysis reports as
// misplaced and an unrooted one, reading the absolute path, does not.
func writeRootedProject(t *testing.T, dir string) (path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.gradle.kts"), []byte("rootProject.name = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "sub", "Foo.kt")
	content = []byte("package " + filepath.Base(dir) + ".sub\n\nclass Foo\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, content
}

func newRootTestServer(t *testing.T, workspace string) *Server {
	t.Helper()
	s := &Server{rootURI: pathToURI(workspace), docs: map[string]*Document{}, workspace: pipeline.NewWorkspaceState(workspace), fir: newFIRDiagnostics(), initialized: true}
	s.fir.configure(firModeOff, 0)
	s.loadConfigAndBuildDispatcher()
	return s
}

func findingKeys(cols scanner.FindingColumns) []string {
	var keys []string
	for _, f := range cols.Findings() {
		keys = append(keys, f.Rule+"|"+f.Message)
	}
	slices.Sort(keys)
	return keys
}

func hasRule(cols scanner.FindingColumns, rule string) bool {
	for _, f := range cols.Findings() {
		if f.Rule == rule {
			return true
		}
	}
	return false
}

// A workspace opened at an unmarked parent of a marked project reports, for a
// document of that project, what the CLI reports on the project (#2242): the
// root comes from the document, not from the workspace folder.
func TestAnalyzeResolvesRootPerDocumentLikeCLI(t *testing.T) {
	workspace := t.TempDir()
	project := filepath.Join(workspace, "app")
	path, content := writeRootedProject(t, project)

	s := newRootTestServer(t, workspace)
	_, got, ok := s.analyzeGo(pathToURI(path), content)
	if !ok {
		t.Fatal("analyzeGo failed")
	}

	cli := pipeline.NewSingleFileAnalyzer(nil, nil)
	pipeline.SetDispatcherProjectRoot(cli.Dispatcher, []string{project})
	want, _, err := cli.AnalyzeBufferColumns(t.Context(), path, content)
	if err != nil {
		t.Fatal(err)
	}

	if !hasRule(want, "InvalidPackageDeclaration") {
		t.Fatal("fixture: the CLI run on the project should report InvalidPackageDeclaration")
	}
	if g, w := findingKeys(got), findingKeys(want); !slices.Equal(g, w) {
		t.Fatalf("LSP findings differ from the CLI's on the project\n got: %v\nwant: %v", g, w)
	}
}

// Documents under different roots, analysed in parallel, each get their own
// root's results, and no analysis changes another root's dispatcher.
func TestAnalyzeConcurrentDocumentsKeepTheirOwnRoot(t *testing.T) {
	workspace := t.TempDir()
	alphaDir := filepath.Join(workspace, "alpha")
	betaDir := filepath.Join(workspace, "beta")
	alphaPath, alphaContent := writeRootedProject(t, alphaDir)
	betaPath, betaContent := writeRootedProject(t, betaDir)

	s := newRootTestServer(t, workspace)
	docs := []struct {
		path, root string
		content    []byte
	}{
		{alphaPath, alphaDir, alphaContent},
		{betaPath, betaDir, betaContent},
	}

	const rounds = 8
	var wg sync.WaitGroup
	errs := make(chan string, rounds*len(docs))
	for range rounds {
		for _, d := range docs {
			wg.Go(func() {
				_, cols, ok := s.analyzeGo(pathToURI(d.path), d.content)
				if !ok {
					errs <- d.path + ": analyzeGo failed"
					return
				}
				if !hasRule(cols, "InvalidPackageDeclaration") {
					errs <- d.path + ": InvalidPackageDeclaration missing; analysed under another root"
				}
			})
		}
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}

	s.analyzeMu.Lock()
	defer s.analyzeMu.Unlock()
	for _, d := range docs {
		if got := s.analyzerForLocked(d.path).Dispatcher.ProjectRoot(); got != d.root {
			t.Errorf("root for %s = %q, want %q", d.path, got, d.root)
		}
	}
	if got := s.analyzer.Dispatcher.ProjectRoot(); got != "" {
		t.Errorf("the workspace analyzer's root changed to %q; it is unmarked", got)
	}
}

// A document under a marked workspace folder still uses the workspace
// analyzer, so the common case builds no second dispatcher.
func TestAnalyzeReusesWorkspaceAnalyzerForItsOwnRoot(t *testing.T) {
	project := filepath.Join(t.TempDir(), "app")
	path, content := writeRootedProject(t, project)

	s := newRootTestServer(t, project)
	_, cols, ok := s.analyzeGo(pathToURI(path), content)
	if !ok || !hasRule(cols, "InvalidPackageDeclaration") {
		t.Fatal("expected InvalidPackageDeclaration under the marked workspace root")
	}
	s.analyzeMu.Lock()
	defer s.analyzeMu.Unlock()
	if s.analyzerForLocked(path) != s.analyzer {
		t.Fatal("a document under the workspace root should use the workspace analyzer")
	}
}

// A marked workspace keeps serving a document under a nested marker (an
// included build-logic build), as `krit .` uses one root for every file, so a
// root-relative exclude such as `**/build-logic/**` still matches (#2242).
func TestMarkedWorkspaceServesDocumentsUnderNestedMarkers(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "settings.gradle.kts"), []byte("rootProject.name = \"w\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path, _ := writeRootedProject(t, filepath.Join(workspace, "build-logic"))

	s := newRootTestServer(t, workspace)
	s.analyzeMu.Lock()
	got := s.analyzerForLocked(path)
	s.analyzeMu.Unlock()
	if got != s.analyzer {
		t.Fatalf("document under a nested marker got its own analyzer (root %q), want the workspace analyzer (root %q)",
			got.Dispatcher.ProjectRoot(), s.analyzer.Dispatcher.ProjectRoot())
	}
}
