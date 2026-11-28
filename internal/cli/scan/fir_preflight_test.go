package scan

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

func fakeJava21(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "bin", "java"), []byte("#!/bin/sh\necho 'openjdk version \"21.0.1\"' >&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JAVA_HOME", home)
}

func fakeFIRJar(t *testing.T) string {
	t.Helper()
	jar := filepath.Join(t.TempDir(), "krit-fir.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KRIT_FIR_JAR", jar)
	return jar
}

func TestFIRPreflightRequirements(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	t.Run("Java", func(t *testing.T) {
		t.Setenv("JAVA_HOME", filepath.Join(t.TempDir(), "missing"))
		_, err := PreflightFIR(ctx, []string{root}, config.NewConfig(), "", false, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "Java 21") || !strings.Contains(err.Error(), "JAVA_HOME") || !strings.Contains(err.Error(), "--no-fir") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("jar", func(t *testing.T) {
		fakeJava21(t)
		t.Setenv("KRIT_FIR_JAR", filepath.Join(t.TempDir(), "missing.jar"))
		_, err := PreflightFIR(ctx, []string{root}, config.NewConfig(), "", false, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "KRIT_FIR_JAR") || !strings.Contains(err.Error(), "--no-fir") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("classpath", func(t *testing.T) {
		fakeJava21(t)
		fakeFIRJar(t)
		_, err := PreflightFIR(ctx, []string{root}, config.NewConfig(), "", false, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "kritExportModel") || !strings.Contains(err.Error(), "oracle.classpath") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("empty declared classpath", func(t *testing.T) {
		fakeJava21(t)
		fakeFIRJar(t)
		cfg := config.NewConfigFromData(map[string]interface{}{"oracle": map[string]interface{}{"classpath": []interface{}{}}})
		if _, err := PreflightFIR(ctx, []string{root}, cfg, "", false, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("CLASSPATH", func(t *testing.T) {
		fakeJava21(t)
		fakeFIRJar(t)
		t.Setenv("CLASSPATH", string(os.PathListSeparator)+filepath.Join(root, "library.jar"))
		if _, err := PreflightFIR(ctx, []string{root}, config.NewConfig(), "", true, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestFIRPreflightStaleModelIgnoresUndeclaredDirectories(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dir, "root.json")
	if err := os.WriteFile(model, []byte(`{"schema":1,"projects":[{"path":":","dir":"`+root+`","sourceSets":[]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(model, old, old); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(root, "unrelated")
	if err := os.MkdirAll(unrelated, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unrelated, "build.gradle.kts"), []byte("plugins {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	warnStaleGradleModel(dir, []string{root}, &warnings)
	if strings.Contains(warnings.String(), "stale") {
		t.Fatalf("unrelated subtree warned: %s", warnings.String())
	}
}

func TestFIRPreflightStaleModelWarns(t *testing.T) {
	fakeJava21(t)
	fakeFIRJar(t)
	root := t.TempDir()
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dir, "_root.json")
	if err := os.WriteFile(model, []byte(`{"schema":1,"projects":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(model, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build.gradle.kts"), []byte("plugins {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	if _, err := PreflightFIR(context.Background(), []string{root}, config.NewConfig(), "", false, &warnings); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warnings.String(), "stale") {
		t.Fatalf("warnings = %q", warnings.String())
	}
}

func TestFIRPreflightMissingModelJarsWarns(t *testing.T) {
	fakeJava21(t)
	fakeFIRJar(t)
	root := t.TempDir()
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := `{"schema":1,"projects":[{"path":":","dir":` + strconv.Quote(root) + `,"sourceSets":[{"name":"main","classpath":["/nonexistent/krit-missing.jar"]}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "_root.json"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	if _, err := PreflightFIR(context.Background(), []string{root}, config.NewConfig(), "", false, &warnings); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warnings.String(), "1 classpath entries missing on disk") ||
		!strings.Contains(warnings.String(), "rerun kritExportModel") {
		t.Fatalf("warnings = %q", warnings.String())
	}
}

// A per-project scan (kritCheck) loads every project's model; another project's missing R jar is
// not this scan's, so only the source sets the scan compiles are checked (#1993). A project the
// scanned one depends on is compiled with it, so its missing jar still warns.
func TestStaleModelChecksOnlyTheScannedSourceSets(t *testing.T) {
	root := t.TempDir()
	project := func(name, extra string) string {
		projectDir := filepath.Join(root, name)
		src := filepath.Join(projectDir, "src", "main", "kotlin")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, strings.ToUpper(name)+".kt"), []byte("class "+strings.ToUpper(name)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return `{"schema":2,"projects":[{"path":":` + name + `","dir":` + strconv.Quote(projectDir) +
			`,"sourceSets":[{"name":"main","kind":"main","sourceDirs":[` + strconv.Quote(src) + `]` + extra + `}]}]}`
	}
	missingJar := filepath.Join(root, "b", "build", "intermediates", "r", "R.jar")
	writeModel := func(name, aExtra string) string {
		dir := filepath.Join(root, ".krit", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for project, body := range map[string]string{
			"a": project("a", aExtra),
			"b": project("b", `,"generatedClasspath":[`+strconv.Quote(missingJar)+`]`),
		} {
			if err := os.WriteFile(filepath.Join(dir, project+".json"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	scanA := []string{filepath.Join(root, "a", "src", "main", "kotlin", "A.kt")}
	const warning = "1 classpath entries missing on disk"

	independent := writeModel("independent", "")
	var scoped bytes.Buffer
	warnStaleGradleModel(independent, scanA, &scoped)
	if strings.Contains(scoped.String(), "missing on disk") {
		t.Fatalf("scan of :a warned about :b's R jar: %s", scoped.String())
	}
	var whole bytes.Buffer
	warnStaleGradleModel(independent, []string{root}, &whole)
	if !strings.Contains(whole.String(), warning) {
		t.Fatalf("whole-build scan did not warn: %q", whole.String())
	}
	var dependent bytes.Buffer
	warnStaleGradleModel(writeModel("dependent", `,"projectDeps":[":b"]`), scanA, &dependent)
	if !strings.Contains(dependent.String(), warning) {
		t.Fatalf("scan of :a, which depends on :b, did not warn about :b's R jar: %q", dependent.String())
	}
}

func TestFIRPreflightStampedModelIsCheckedByInputsKey(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".krit", "gradle-model")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte(`include(":app")`), 0o644); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dir, "_root.json")
	if err := os.WriteFile(model, []byte(`{"schema":2,"projects":[{"path":":","dir":"`+filepath.ToSlash(root)+`","sourceSets":[]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gradlemodel.WriteInputsStamp(dir, root); err != nil {
		t.Fatal(err)
	}
	// Restored from a CI cache: the model is older than the build script, but the key matches.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(model, old, old); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	warnStaleGradleModel(dir, []string{root}, &warnings)
	if strings.Contains(warnings.String(), "stale") {
		t.Fatalf("matching inputs key warned: %s", warnings.String())
	}
	// A build change the modification times cannot show: the model is newer, the key differs.
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte(`include(":app", ":lib")`), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(model, future, future); err != nil {
		t.Fatal(err)
	}
	warnings.Reset()
	warnStaleGradleModel(dir, []string{root}, &warnings)
	if !strings.Contains(warnings.String(), "is stale: settings.gradle.kts changed since it was exported") {
		t.Fatalf("changed inputs key did not warn: %q", warnings.String())
	}
}
