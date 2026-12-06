package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestDenyListedApiWarmRunAfterShadowSignatureChanges edits only another file's top-level runCatching: its
// parameters, then whether it is an extension, keeping its return type. Whether it shadows kotlin.runCatching in Use.kt depends on both
// (#1940), so each warm run must match --no-cache.
func TestDenyListedApiWarmRunAfterShadowSignatureChanges(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main/kotlin/p/Fns.kt", "package p\n\nfun runCatching(a: Int, b: Int): Int = a + b\n")
	write("src/main/kotlin/p/Use.kt", "package p\n\nfun f() = runCatching { 1 }\n")
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "--enable-rules", "DenyListedApi", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "DenyListedApi" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return keys
	}
	check := func(step string, want []string) {
		t.Helper()
		warm := scan()
		uncached := scan("--no-cache")
		if strings.Join(warm, "\n") != strings.Join(uncached, "\n") {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %v\nno-cache: %v", step, warm, uncached)
		}
		if strings.Join(uncached, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: want %v, got %v", step, want, uncached)
		}
	}
	check("cold: two Int parameters cannot take the lambda", []string{"Use.kt:3"})
	write("src/main/kotlin/p/Fns.kt", "package p\n\nfun runCatching(block: () -> Int): Int = block()\n")
	check("one lambda parameter shadows", nil)
	write("src/main/kotlin/p/Fns.kt", "package p\n\nfun String.runCatching(block: () -> Int): Int = block()\n")
	check("an extension does not", []string{"Use.kt:3"})
}

// TestDenyListedApiWarmRunAfterConstructorPropertyTypeChanges edits only the file declaring a class whose primary
// constructor holds the receiver's property: its type (Button, then Any), and the val dropped (#2153). Use.kt is
// unchanged, so each warm run must match --no-cache.
func TestDenyListedApiWarmRunAfterConstructorPropertyTypeChanges(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binding := func(params string) string {
		return "package p\n\nimport android.widget.Button\n\nclass Binding(" + params + ") {\n    val extra: Any = 1\n}\n"
	}
	write("src/main/kotlin/p/Binding.kt", binding("val root: Button"))
	write("src/main/kotlin/p/Use.kt", "package p\n\nfun clear(b: Binding) {\n    b.root.setOnClickListener(null)\n}\n")
	scan := func(extra ...string) string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "--enable-rules", "DenyListedApi", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "DenyListedApi" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, "\n")
	}
	for _, step := range []struct{ name, params, want string }{
		{"Button property", "val root: Button", "Use.kt:4"},
		{"property retyped to Any", "val root: Any", ""},
		{"Button property again", "val root: Button", "Use.kt:4"},
		{"val dropped", "root: Button", ""},
	} {
		write("src/main/kotlin/p/Binding.kt", binding(step.params))
		warm, uncached := scan(), scan("--no-cache")
		if warm != uncached {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %q\nno-cache: %q", step.name, warm, uncached)
		}
		if uncached != step.want {
			t.Fatalf("%s: want %q, got %q", step.name, step.want, uncached)
		}
	}
}

// denyModuleProject writes a Gradle build of :app and :lib in which :lib declares a runCatching that would shadow
// kotlin.runCatching in :app's Use.kt. appDeps is the app's dependencies block.
func denyModuleProject(t *testing.T, dir, appDeps string) {
	t.Helper()
	for rel, content := range map[string]string{
		"settings.gradle.kts":                "include(\":app\", \":lib\")\n",
		"app/build.gradle.kts":               "plugins { kotlin(\"jvm\") }\n" + appDeps,
		"lib/build.gradle.kts":               "plugins { kotlin(\"jvm\") }\n",
		"lib/src/main/kotlin/p/Fns.kt":       "package p\n\nfun <T> runCatching(block: () -> T): T = block()\n",
		"app/src/main/kotlin/p/Use.kt":       "package p\n\nfun f() = runCatching { 1 }\n",
		"app/src/main/kotlin/p/Unrelated.kt": "package p\n\nfun g() = 1\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func denyListedFindings(t *testing.T, dir string, extra ...string) []string {
	t.Helper()
	args := append([]string{"--no-daemon", "--no-type-oracle", "--enable-rules", "DenyListedApi", "-f", "json", "-q"}, extra...)
	stdout, stderr, code := runKrit(t, append(args, dir)...)
	if code > 1 {
		t.Fatalf("krit exited %d: %s", code, stderr)
	}
	var report struct {
		Findings []scopeFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	var keys []string
	for _, f := range report.Findings {
		if f.Rule == "DenyListedApi" {
			keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
		}
	}
	sort.Strings(keys)
	return keys
}

// A declaration in a module the caller does not depend on does not shadow a deny-listed call (#2229), and a warm run
// after a build file adds or removes the dependency reports what --no-cache does.
func TestDenyListedApiModuleGraphShadowFollowsBuildFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	const withLib = "dependencies { implementation(project(\":lib\")) }\n"
	for _, step := range []struct {
		name, appDeps string
		want          []string
	}{
		{"cold: :app does not depend on :lib", "", []string{"Use.kt:3"}},
		{"the dependency makes :lib's runCatching shadow", withLib, nil},
		{"a test dependency does not", "dependencies { testImplementation(project(\":lib\")) }\n", []string{"Use.kt:3"}},
		{"the dependency again", withLib, nil},
		{"removed again", "", []string{"Use.kt:3"}},
	} {
		denyModuleProject(t, dir, step.appDeps)
		warm := denyListedFindings(t, dir)
		uncached := denyListedFindings(t, dir, "--no-cache")
		if strings.Join(warm, "\n") != strings.Join(uncached, "\n") {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %v\nno-cache: %v", step.name, warm, uncached)
		}
		if strings.Join(uncached, "\n") != strings.Join(step.want, "\n") {
			t.Fatalf("%s: want %v, got %v", step.name, step.want, uncached)
		}
	}
}

// A scan of files rather than folders reads the module graph of the build above them too.
func TestDenyListedApiModuleGraphFileScan(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	denyModuleProject(t, dir, "")
	use := filepath.Join(dir, "app", "src", "main", "kotlin", "p", "Use.kt")
	fns := filepath.Join(dir, "lib", "src", "main", "kotlin", "p", "Fns.kt")
	if got := denyListedFindings(t, use, "--no-cache", fns); strings.Join(got, " ") != "Use.kt:3" {
		t.Fatalf("file scan = %v, want [Use.kt:3]", got)
	}
}
