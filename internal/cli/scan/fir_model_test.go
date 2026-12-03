package scan

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// TestLoadFIRModelContextMatchesScanLoaders pins the LSP's model context for
// one file to what `krit --fir <file>` loads through the scan's loaders.
func TestLoadFIRModelContextMatchesScanLoaders(t *testing.T) {
	root := t.TempDir()
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	appMain := filepath.Join(root, "app", "src", "main", "kotlin")
	libMain := filepath.Join(root, "lib", "src", "main", "kotlin")
	generated := filepath.Join(root, "lib", "build", "generated", "main")
	jar := filepath.Join(root, "libs", "widgets.jar")
	for _, dir := range []string{modelDir, appMain, libMain, generated, filepath.Dir(jar)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(jar, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(appMain, "Greeter.kt")
	if err := os.WriteFile(file, []byte("fun greet() = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(struct {
		Schema   int                   `json:"schema"`
		Projects []gradlemodel.Project `json:"projects"`
	}{Schema: 2, Projects: []gradlemodel.Project{
		{Path: ":app", Dir: filepath.Join(root, "app"), SourceSets: []gradlemodel.SourceSet{
			{Name: "main", Kind: "main", SourceDirs: []string{appMain}, ProjectDeps: []string{":lib"}, ClasspathEntries: []string{jar}, JvmTarget: "17"},
		}},
		{Path: ":lib", Dir: filepath.Join(root, "lib"), SourceSets: []gradlemodel.SourceSet{
			{Name: "main", Kind: "main", SourceDirs: []string{libMain}, GeneratedSourceDirs: []string{generated}, JvmTarget: "21"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}

	paths := []string{file}
	got, err := LoadFIRModelContext(paths, nil, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	classpath, err := loadGradleClasspath(paths, "", false, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	dirs, gen, target := loadGradleCompileContextBuilt(paths, "", false, map[string]bool{})
	kotlin := loadGradleKotlinSettings(paths, "", false, false, io.Discard)
	want := FIRModelContext{Classpath: classpath, SourceDirs: dirs, GeneratedSourceDirs: gen, JvmTarget: target, Kotlin: kotlin}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadFIRModelContext = %+v\nwant %+v", got, want)
	}
	if len(got.Classpath) != 1 || got.Classpath[0] != jar || len(got.SourceDirs) == 0 {
		t.Fatalf("model context = %+v, want the model's jar and source roots", got)
	}

	checker := &firchecks.ProductionFirChecker{SourceDirs: got.SourceDirs, Classpath: got.Classpath}
	opts := FIRPassOptions(FIRPassInputs{Enabled: true, Paths: paths, Model: got, Checker: checker, Only: paths})
	if opts.Checker != checker || !reflect.DeepEqual(opts.SourceDirs, got.SourceDirs) || !reflect.DeepEqual(opts.Classpath, got.Classpath) {
		t.Fatalf("pass options do not check in the checker's compile context: %+v", opts)
	}
	if !reflect.DeepEqual(opts.GeneratedSourceDirs, got.GeneratedSourceDirs) || !reflect.DeepEqual(opts.Only, paths) {
		t.Fatalf("pass options lost the generated roots or Only: %+v", opts)
	}
	if off := FIRPassOptions(FIRPassInputs{Paths: paths, Model: got, Checker: checker}); off.Checker != nil || off.Isolator != nil || off.SettingsSplitter != nil {
		t.Fatalf("disabled pass options carry a checker: %+v", off)
	}
}
