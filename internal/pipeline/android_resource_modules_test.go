package pipeline

import (
	"os"
	"path/filepath"
	"testing"
)

func writeResourceModulesProject(t *testing.T, root, appDeps string) []string {
	t.Helper()
	files := map[string]string{
		"settings.gradle.kts":    "include(\":app\", \":lib\", \":other\")\n",
		"app/build.gradle.kts":   "plugins { id(\"com.android.application\") }\n" + appDeps,
		"lib/build.gradle.kts":   "plugins { id(\"com.android.library\") }\n",
		"other/build.gradle.kts": "plugins { id(\"com.android.library\") }\n",
	}
	var gradle []string
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if rel != "settings.gradle.kts" {
			gradle = append(gradle, path)
		}
	}
	return gradle
}

// The resolver names a file's module and its transitive local, non-test dependencies; the fingerprint is the same for
// a checkout at another path and changes with a dependency edge alone (#1913).
func TestProjectResourceModules(t *testing.T) {
	const deps = "dependencies {\n    implementation(project(\":lib\"))\n    testImplementation(project(\":other\"))\n}\n"
	rootA := filepath.Join(t.TempDir(), "a")
	resolve, fpA := projectResourceModules(writeResourceModulesProject(t, rootA, deps))
	mod, reached, ok := resolve(filepath.Join(rootA, "app", "java", "com", "example", "W.kt"))
	if !ok || mod != ":app" || !reached[":lib"] || reached[":other"] || len(reached) != 1 {
		t.Fatalf("resolve(app file) = %q, %v, %v; want :app reaching only :lib", mod, reached, ok)
	}
	if mod, _, _ := resolve(filepath.Join(rootA, "other", "src", "main", "res", "layout", "w.xml")); mod != ":other" {
		t.Fatalf("resolve(other layout) = %q, want :other", mod)
	}

	_, fpB := projectResourceModules(writeResourceModulesProject(t, filepath.Join(t.TempDir(), "elsewhere", "b"), deps))
	if fpA != fpB {
		t.Fatalf("fingerprint differs for the same project at another path: %s vs %s", fpA, fpB)
	}
	_, fpC := projectResourceModules(writeResourceModulesProject(t, filepath.Join(t.TempDir(), "c"),
		"dependencies { implementation(project(\":other\")) }\n"))
	if fpA == fpC {
		t.Fatalf("fingerprint %s did not change with the dependency edges", fpA)
	}
	if resolve, fp := projectResourceModules(nil); fp != "none" {
		t.Fatalf("no Gradle build: fingerprint %q, want none", fp)
	} else if _, _, ok := resolve("x"); ok {
		t.Fatal("no Gradle build: resolver answered ok")
	}
}
