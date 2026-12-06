package rules

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/filefacts"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// rootedContext returns a context whose recorded project root is root.
func rootedContext(root string) *api.Context {
	facts := filefacts.NewCache()
	facts.SetProjectRoot(root)
	return &api.Context{Facts: facts}
}

// The helpers that search a path for src/ or main/ read only the folders
// inside the project root: a checkout under a src/ folder, or a root named
// src, gives the same result as one under any other folder (#2242).

func TestEasterEggSourceSetsIgnoreSrcAboveProjectRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "src", "demo")
	ctx := rootedContext(root)
	atRoot := &scanner.File{Path: filepath.Join(root, "Widget.java")}
	if got := easterEggSourceSets(ctx, []*scanner.File{atRoot}); len(got) != 0 {
		t.Errorf("a file at the root of a checkout under src/ found source sets %v, want none", got)
	}
	inSet := &scanner.File{Path: filepath.Join(root, "app", "src", "main", "java", "p", "Widget.java")}
	want := []string{filepath.Join(root, "app", "src", "main")}
	if got := easterEggSourceSets(ctx, []*scanner.File{inSet}); !slices.Equal(got, want) {
		t.Errorf("easterEggSourceSets = %v, want %v", got, want)
	}
}

func TestOnClickModuleDirsIgnoreSrcAboveProjectRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "src")
	ctx := rootedContext(root)
	resDir := filepath.Join(root, "main", "res")
	if got, want := onClickModuleDir(ctx, resDir), filepath.Join(root, "main"); got != want {
		t.Errorf("onClickModuleDir(%q) = %q, want %q: the root's own name src/ made its parent the module", resDir, got, want)
	}
	if got, want := onClickModuleDir(ctx, filepath.Join(root, "app", "src", "main", "res")), filepath.Join(root, "app"); got != want {
		t.Errorf("onClickModuleDir = %q, want %q", got, want)
	}

	// A checkout at <base>/src/tools/kotlin/demo: the src/<set>/kotlin above
	// the root must not make <base> the owner of a file at the root.
	deep := filepath.Join(base, "src", "tools", "kotlin", "demo")
	ctx = rootedContext(deep)
	if got := onClickSourceModuleDir(ctx, filepath.Join(deep, "Screen.kt")); got != "" {
		t.Errorf("onClickSourceModuleDir found module %q above the project root", got)
	}
	file := filepath.Join(deep, "app", "src", "main", "kotlin", "p", "Screen.kt")
	if got, want := onClickSourceModuleDir(ctx, file), filepath.Join(deep, "app"); got != want {
		t.Errorf("onClickSourceModuleDir = %q, want %q", got, want)
	}
	if !onClickSameModule(ctx, file, filepath.Join(deep, "app")) {
		t.Error("onClickSameModule no longer matches the file's own module")
	}
}

func TestAcuiManifestModuleRootIgnoresSrcAboveProjectRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "src")
	ctx := rootedContext(root)
	manifest := filepath.Join(root, "main", "AndroidManifest.xml")
	if got, want := acuiManifestModuleRoot(ctx, manifest), filepath.Join(root, "main"); got != want {
		t.Errorf("acuiManifestModuleRoot(%q) = %q, want %q", manifest, got, want)
	}
	nested := filepath.Join(root, "wear", "src", "main", "AndroidManifest.xml")
	if got, want := acuiManifestModuleRoot(ctx, nested), filepath.Join(root, "wear"); got != want {
		t.Errorf("acuiManifestModuleRoot(%q) = %q, want %q", nested, got, want)
	}
}

func TestNscConfigFilesIgnoreSrcAboveProjectRoot(t *testing.T) {
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("<network-security-config/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A root named src, holding main/ and a debug/ folder beside it: debug/ is
	// not a source set of main/'s manifest.
	root := filepath.Join(t.TempDir(), "src")
	manifest := filepath.Join(root, "main", "AndroidManifest.xml")
	write(manifest)
	write(filepath.Join(root, "main", "res", "xml", "main_config.xml"))
	write(filepath.Join(root, "debug", "res", "xml", "debug_config.xml"))
	want := []string{filepath.Join(root, "main", "res", "xml", "main_config.xml")}
	if got := nscConfigFiles(rootedContext(root), manifest); !slices.Equal(got, want) {
		t.Errorf("nscConfigFiles = %v, want %v", got, want)
	}
	// Inside the project, src/main's manifest still covers src/debug.
	if got := nscConfigFiles(rootedContext(filepath.Dir(root)), manifest); len(got) != 2 {
		t.Errorf("nscConfigFiles under a project src/ = %v, want the main and debug configs", got)
	}
}

func TestExportedWithoutPermissionIgnoresSamplesAboveProjectRoot(t *testing.T) {
	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "ExportedWithoutPermission" {
			rule = r
		}
	}
	if rule == nil {
		t.Fatal("ExportedWithoutPermission not registered")
	}
	findings := func(root, rel string) int {
		exported := true
		activity := ManifestComponent{Tag: "activity", Name: ".Entry", Line: 10, Exported: &exported}
		ctx := rootedContext(root)
		ctx.Rule = rule
		ctx.Collector = scanner.NewFindingCollector(0)
		ctx.Manifest = &Manifest{Path: filepath.Join(root, filepath.FromSlash(rel)),
			Application: &ManifestApplication{Activities: []ManifestComponent{activity}}}
		rule.Check(ctx)
		return len(api.ContextFindings(ctx))
	}
	root := filepath.Join(t.TempDir(), "samples", "shop")
	if n := findings(root, "app/src/main/AndroidManifest.xml"); n != 1 {
		t.Errorf("an app manifest in a checkout under samples/ reported %d findings, want 1", n)
	}
	if n := findings(root, "samples/app/src/main/AndroidManifest.xml"); n != 0 {
		t.Errorf("a manifest under the project's own samples/ reported %d findings, want 0", n)
	}
}
