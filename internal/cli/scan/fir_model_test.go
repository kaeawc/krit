package scan

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/pipeline"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// TestFIRPassOptionsOfScanMatchModelHelpers pins the pass options a
// `krit --fir <file>` scan builds (loadScanGradleContext, then the runner's
// firPassOptions) to those LoadFIRModelContext, NewModelFIRChecker and
// FIRPassOptions build for the same file, as the LSP does. They match only
// when the file's source sets and their dependencies are the whole model, as
// here; otherwise the LSP scopes the classpath and settings to them. The source set has a compiler
// plugin, which must reach the checker.
func TestFIRPassOptionsOfScanMatchModelHelpers(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	appMain := filepath.Join(root, "app", "src", "main", "kotlin")
	libMain := filepath.Join(root, "lib", "src", "main", "kotlin")
	generated := filepath.Join(root, "lib", "build", "generated", "main")
	libJar := filepath.Join(root, "libs", "widgets.jar")
	plugin := filepath.Join(root, "plugins", "widget-plugin.jar")
	firJar := filepath.Join(root, "krit-fir.jar")
	file := filepath.Join(appMain, "Greeter.kt")
	for path, body := range map[string]string{
		libJar: "",
		plugin: "plugin",
		firJar: "jar",
		filepath.Join(root, "settings.gradle.kts"): "include(\":app\", \":lib\")\n",
		file:                             "fun greet() = 1\n",
		filepath.Join(libMain, "Lib.kt"): "fun lib() = 2\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(generated, 0o755); err != nil {
		t.Fatal(err)
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{
		{"path": ":app", "dir": filepath.Join(root, "app"), "sourceSets": []map[string]any{{
			"name": "main", "kind": "main", "platform": "jvm", "sourceDirs": []string{appMain},
			"projectDeps": []string{":lib"}, "classpath": []string{libJar}, "jvmTarget": "17",
			"kotlin": map[string]any{
				"compilerPluginClasspath": []string{plugin},
				"compilerPluginOptions":   []string{"plugin:widget:mode=strict"},
				"optIn":                   []string{"sample.Experimental"},
			},
		}}},
		{"path": ":lib", "dir": filepath.Join(root, "lib"), "sourceSets": []map[string]any{{
			"name": "main", "kind": "main", "platform": "jvm", "sourceDirs": []string{libMain},
			"generatedSourceDirs": []string{generated}, "jvmTarget": "21",
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	modelDir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.json"), model, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(oracle.BackendFIR.JarEnvVar(), firJar)

	// The CLI path: flags, the model-derived compile context, the runner.
	saved := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = saved })
	flag.CommandLine = flag.NewFlagSet("krit", flag.ContinueOnError)
	f := registerScanFlags(flag.CommandLine)
	// --no-fir skips the Java preflight; it loads the same model classpath.
	if err := flag.CommandLine.Parse([]string{"--no-fir", file}); err != nil {
		t.Fatal(err)
	}
	if err := loadScanGradleContext(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	*f.NoFir = false
	cfg := config.NewConfig()
	r := &runner{f: f, cfg: cfg, paths: absoluteScanPaths(flag.Args()), tracker: perf.New(false)}
	parsed := pipeline.ParseResult{KotlinPaths: []string{file}}
	cli := r.firPassOptions(parsed)

	// The helper path.
	paths := []string{file}
	m, err := LoadFIRModelContext(paths, cfg, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	checker := NewModelFIRChecker(paths, cfg, m, true, false, false)
	helper := FIRPassOptions(FIRPassInputs{Enabled: true, Paths: paths, Model: m, Checker: checker, Config: cfg, Parsed: parsed})

	cliChecker, ok := cli.Checker.(*firchecks.ProductionFirChecker)
	if !ok {
		t.Fatalf("CLI pass checker = %T, want *firchecks.ProductionFirChecker", cli.Checker)
	}
	if !reflect.DeepEqual(cliChecker, checker) {
		t.Fatalf("checker differs:\nCLI    %+v\nhelper %+v", cliChecker, checker)
	}
	if checker.JarPath != firJar || !slices.Contains(checker.Kotlin.Plugins.Classpath, plugin) || !slices.Contains(checker.Classpath, libJar) {
		t.Fatalf("checker = %+v, want the jar, the compiler plugin and the model classpath", checker)
	}
	if cli.ProjectRoot != helper.ProjectRoot || cli.ProjectRoot == "" {
		t.Fatalf("project root: CLI %q, helper %q", cli.ProjectRoot, helper.ProjectRoot)
	}
	for name, pair := range map[string][2][]string{
		"SourceDirs":          {cli.SourceDirs, helper.SourceDirs},
		"Classpath":           {cli.Classpath, helper.Classpath},
		"GeneratedSourceDirs": {cli.GeneratedSourceDirs, helper.GeneratedSourceDirs},
		"KotlinPaths":         {cli.KotlinPaths, helper.KotlinPaths},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%s: CLI %v, helper %v", name, pair[0], pair[1])
		}
	}
	if (cli.Isolator == nil) != (helper.Isolator == nil) || cli.Isolator == nil {
		t.Errorf("source-set isolator: CLI set %v, helper set %v; want both set", cli.Isolator != nil, helper.Isolator != nil)
	}
	if (cli.SettingsSplitter == nil) != (helper.SettingsSplitter == nil) || cli.SettingsSplitter == nil {
		t.Errorf("settings splitter: CLI set %v, helper set %v; want both set", cli.SettingsSplitter != nil, helper.SettingsSplitter != nil)
	}
	// Only the CLI scan runs the settings split alongside the merged check (#2130).
	if cli.SplitGate == nil || helper.SplitGate != nil {
		t.Errorf("split gate: CLI set %v, helper set %v; want only the CLI's", cli.SplitGate != nil, helper.SplitGate != nil)
	}
	if off := FIRPassOptions(FIRPassInputs{Paths: paths, Model: m, Checker: checker}); off.Checker != nil || off.Isolator != nil || off.SettingsSplitter != nil || off.SplitGate != nil {
		t.Fatalf("disabled pass options carry a checker: %+v", off)
	}

	// The prefetch plans the pass from the collected paths before parsing
	// (firCheckRider) and the pass from the parse result. The pass uses the
	// split the prefetch started only for equal request bytes, so the two
	// option builds must give the same request (#2130).
	r.activeRules = []*api.Rule{{ID: "InjectDispatcher"}}
	r.files = []string{file}
	prefetchOpts := r.firPassOptions(pipeline.ParseResult{KotlinPaths: r.files})
	parsedFile, err := scanner.ParseFile(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	passOpts := r.firPassOptions(pipeline.ParseResult{KotlinFiles: []*scanner.File{parsedFile}, KotlinPaths: r.files})
	prefetched, ok := firchecks.SettingsSplitRequest(prefetchOpts)
	if !ok {
		t.Fatal("the prefetch's options plan no check")
	}
	if passed, ok := firchecks.SettingsSplitRequest(passOpts); !ok || !bytes.Equal(prefetched, passed) {
		t.Fatalf("split request: prefetch built\n%s\npass built\n%s", prefetched, passed)
	}
}
