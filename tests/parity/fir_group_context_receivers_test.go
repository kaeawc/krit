package parity_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
)

// writeContextReceiversProject writes a project whose :shapes:main model
// enables context receivers next to a flag the merged session drops, so it is
// a settings group of its own, and whose :basic:main uses the defaults.
func writeContextReceiversProject(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"settings.gradle.kts": "rootProject.name = \"fixture\"\ninclude(\":shapes\", \":basic\")\n",
		"krit.yml":            "oracle:\n  classpath: []\n",
		"shapes/src/main/kotlin/shapes/Square.kt": "package shapes\n\nclass Square(val side: Int)\n\nfun area(s: Square): Int = s.side * s.side\n",
		"basic/src/main/kotlin/basic/Counter.kt":  "package basic\n\nfun next(n: Int): Int = n + 1\n",
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	project := func(name, args string) string {
		return fmt.Sprintf(`{"path":":%[1]s","dir":%[2]q,"sourceSets":[{"name":"main","kind":"main","platform":"jvm","sourceDirs":[%[3]q],"jvmTarget":"17","kotlin":{"languageVersion":"2.3","apiVersion":"2.3","optIn":[],"freeCompilerArgs":[%[4]s]}}]}`,
			name, filepath.Join(dir, name), filepath.Join(dir, name, "src", "main", "kotlin"), args)
	}
	modelDir := filepath.Join(dir, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := `{"schema":2,"projects":[` + project("shapes", `"-Xcontext-receivers","-Xcontext-sensitive-resolution"`) + "," + project("basic", "") + `]}`
	if err := os.WriteFile(filepath.Join(modelDir, "root.json"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Regression for #2286: a settings group whose model enables context receivers
// compiled with the flag, and the embedded compiler's sourceless "superseded by
// context parameters" error gated every file of the group. The flag is now
// reported and left out, so its files are authoritative in both modes.
func TestFirGroupShardsLeaveOutContextReceivers(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	project := writeContextReceiversProject(t)
	for _, shards := range []string{"groups", "0"} {
		_, stderr := runGroupShardsKrit(t, bin, jar, project, shards)
		for _, line := range []string{
			"-Xcontext-receivers (superseded by context parameters; the embedded compiler rejects it)",
			"verbose: FIR verdict: 2 authoritative files, 0 gated",
		} {
			if !strings.Contains(stderr, line) {
				t.Fatalf("KRIT_MODULE_SHARDS=%s: missing %q; stderr:\n%s", shards, line, stderr)
			}
		}
		if strings.Contains(stderr, "verbose: FIR gated: ") {
			t.Fatalf("KRIT_MODULE_SHARDS=%s gated a file; stderr:\n%s", shards, stderr)
		}
		if want := "1 with their own settings"; shards == "groups" && !strings.Contains(stderr, want) {
			t.Fatalf("groups: :shapes:main is not a settings group of its own (missing %q); stderr:\n%s", want, stderr)
		}
	}
}
