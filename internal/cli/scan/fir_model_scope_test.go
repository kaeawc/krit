package scan

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/config"
)

// scopeFixture is two modules, alpha and beta, each with its own jar, opt-in
// and JVM target (11 and 21), in a Gradle or Bazel model.
type scopeFixture struct {
	root, alphaFile, betaFile, looseFile, alphaJar, betaJar string
}

func writeScopeFixture(t *testing.T, modelName string, alphaDependsOnBeta bool) scopeFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fx := scopeFixture{
		root:      root,
		alphaFile: filepath.Join(root, "alpha", "src", "main", "kotlin", "Alpha.kt"),
		betaFile:  filepath.Join(root, "beta", "src", "main", "kotlin", "Beta.kt"),
		looseFile: filepath.Join(root, "scripts", "Loose.kt"),
		alphaJar:  filepath.Join(root, "jars", "alpha-only.jar"),
		betaJar:   filepath.Join(root, "jars", "beta-only.jar"),
	}
	marker := "settings.gradle.kts"
	if modelName == "bazel-model" {
		marker = "MODULE.bazel"
	}
	for path, body := range map[string]string{
		fx.alphaFile:                "package alpha\nclass Alpha\n",
		fx.betaFile:                 "package beta\nclass Beta\n",
		fx.looseFile:                "fun loose() = 1\n",
		fx.alphaJar:                 "",
		fx.betaJar:                  "",
		filepath.Join(root, marker): "",
	} {
		writeScopeFile(t, path, body)
	}
	set := func(project, file, jar, optIn, jvmTarget string, deps []string) map[string]any {
		name := "main"
		if modelName == "bazel-model" {
			name = project
		}
		s := map[string]any{
			"name": name, "kind": "main", "platform": "jvm",
			"sourceDirs": []string{filepath.Dir(file)}, "classpath": []string{jar},
			"projectDeps": deps, "kotlin": map[string]any{"optIn": []string{optIn}}, "jvmTarget": jvmTarget,
		}
		if modelName == "bazel-model" {
			s["sourceFiles"] = []string{file}
		}
		return s
	}
	alphaPath, betaPath := ":alpha", ":beta"
	if modelName == "bazel-model" {
		alphaPath, betaPath = "//alpha:alpha", "//beta:beta"
	}
	var alphaDeps []string
	if alphaDependsOnBeta {
		alphaDeps = []string{betaPath}
	}
	model, err := json.Marshal(map[string]any{"schema": 2, "projects": []map[string]any{
		{"path": alphaPath, "dir": filepath.Join(root, "alpha"), "sourceSets": []map[string]any{set("alpha", fx.alphaFile, fx.alphaJar, "alpha.Opt", "11", alphaDeps)}},
		{"path": betaPath, "dir": filepath.Join(root, "beta"), "sourceSets": []map[string]any{set("beta", fx.betaFile, fx.betaJar, "beta.Opt", "21", nil)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeScopeFile(t, filepath.Join(root, ".krit", modelName, "model.json"), string(model))
	return fx
}

func writeScopeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLoadFIRModelContextUsesTheFileSourceSet checks that an open file gets
// its own source set's classpath and Kotlin settings, not another module's
// (#2313), under both model shapes.
func TestLoadFIRModelContextUsesTheFileSourceSet(t *testing.T) {
	for _, modelName := range []string{"gradle-model", "bazel-model"} {
		t.Run(modelName, func(t *testing.T) {
			fx := writeScopeFixture(t, modelName, false)
			for _, tc := range []struct {
				file, want, notWant, optIn, notOptIn, jvmTarget string
			}{
				{fx.alphaFile, fx.alphaJar, fx.betaJar, "alpha.Opt", "beta.Opt", "11"},
				{fx.betaFile, fx.betaJar, fx.alphaJar, "beta.Opt", "alpha.Opt", "21"},
				// A file in no source set keeps the whole model's highest target.
				{fx.looseFile, fx.alphaJar, "", "alpha.Opt", "", "21"},
			} {
				m, err := LoadFIRModelContext([]string{tc.file}, config.NewConfig(), false, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				if m.JvmTarget != tc.jvmTarget {
					t.Errorf("%s: JVM target = %q, want its source set's %q", filepath.Base(tc.file), m.JvmTarget, tc.jvmTarget)
				}
				if !slices.Contains(m.Classpath, tc.want) || (tc.notWant != "" && slices.Contains(m.Classpath, tc.notWant)) {
					t.Errorf("%s: classpath = %v, want %s and not %s", filepath.Base(tc.file), m.Classpath, tc.want, tc.notWant)
				}
				if !slices.Contains(m.Kotlin.OptIns, tc.optIn) || (tc.notOptIn != "" && slices.Contains(m.Kotlin.OptIns, tc.notOptIn)) {
					t.Errorf("%s: opt-ins = %v, want %s and not %s", filepath.Base(tc.file), m.Kotlin.OptIns, tc.optIn, tc.notOptIn)
				}
			}
		})
	}
}

// A file outside every source set keeps the whole model's classpath, and a
// module that depends on an unbuilt one compiles with that one's classpath.
func TestLoadFIRModelContextKeepsWorkspaceAndDependencyClasspath(t *testing.T) {
	fx := writeScopeFixture(t, "gradle-model", true)
	loose, err := LoadFIRModelContext([]string{fx.looseFile}, config.NewConfig(), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(loose.Classpath, fx.alphaJar) || !slices.Contains(loose.Classpath, fx.betaJar) {
		t.Errorf("file in no source set: classpath = %v, want both jars", loose.Classpath)
	}
	alpha, err := LoadFIRModelContext([]string{fx.alphaFile}, config.NewConfig(), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(alpha.Classpath, fx.alphaJar) || !slices.Contains(alpha.Classpath, fx.betaJar) {
		t.Errorf("alpha depends on beta: classpath = %v, want both jars", alpha.Classpath)
	}
	if slices.Contains(alpha.Kotlin.OptIns, "beta.Opt") {
		t.Errorf("alpha opt-ins = %v, want only alpha's own", alpha.Kotlin.OptIns)
	}
	beta, err := LoadFIRModelContext([]string{fx.betaFile}, config.NewConfig(), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(beta.Classpath, fx.alphaJar) {
		t.Errorf("beta does not depend on alpha: classpath = %v", beta.Classpath)
	}
}

// A scan with no paths scans the working directory: run from a module, its classpath, Kotlin settings and
// JVM target all come from that module's source sets, as `krit .` there gives (#2313).
func TestScanWithNoPathsTakesOneContext(t *testing.T) {
	fx := writeScopeFixture(t, "gradle-model", false)
	t.Chdir(filepath.Join(fx.root, "alpha"))
	saved := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = saved })
	flag.CommandLine = flag.NewFlagSet("krit", flag.ContinueOnError)
	f := registerScanFlags(flag.CommandLine)
	if err := flag.CommandLine.Parse([]string{"--no-fir"}); err != nil {
		t.Fatal(err)
	}
	if err := loadScanGradleContext(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if f.modelJvmTarget != "11" || !slices.Contains(f.modelClasspath, fx.alphaJar) || slices.Contains(f.modelClasspath, fx.betaJar) ||
		slices.Contains(f.modelKotlin.OptIns, "beta.Opt") {
		t.Fatalf("target %q, classpath %v, opt-ins %v; want alpha's alone", f.modelJvmTarget, f.modelClasspath, f.modelKotlin.OptIns)
	}
}
