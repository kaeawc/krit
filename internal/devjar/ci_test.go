package devjar

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type workflowStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type workflow struct {
	Jobs map[string]struct {
		Steps []workflowStep `yaml:"steps"`
	} `yaml:"jobs"`
}

// TestPerfGuardFirCacheKeyIsTheJarSourceHash: the perf-guard-fir job caches
// ~/.krit/jars/dev, whose entries SourceHash names. Keyed on hashFiles over
// .kt/.kts, a change to only LICENSE, a gradle.properties or a resource kept
// main's key, so main never saved the new jar and every PR rebuilt it
// (#1980). The key must be the hash a step computes with krit-dev-jar-hash.
func TestPerfGuardFirCacheKeyIsTheJarSourceHash(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	job, ok := wf.Jobs["perf-guard-fir"]
	if !ok {
		t.Fatal("ci.yml has no perf-guard-fir job")
	}
	hashSteps := map[string]bool{}
	var checked bool
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "go run ./cmd/krit-dev-jar-hash krit-fir") && step.ID != "" {
			hashSteps[step.ID] = true
			checkHashStepFailsWithGo(t, step.Run)
		}
		if !strings.HasPrefix(step.Uses, "actions/cache@") || step.With["path"] != "~/.krit/jars/dev" {
			continue
		}
		checked = true
		key := step.With["key"]
		m := regexp.MustCompile(`\$\{\{ steps\.([A-Za-z0-9_-]+)\.outputs\.hash \}\}$`).FindStringSubmatch(key)
		if strings.Contains(key, "hashFiles") || m == nil || !hashSteps[m[1]] {
			t.Errorf("perf-guard-fir's jar cache key %q must end in ${{ steps.<id>.outputs.hash }} from an earlier step that runs `go run ./cmd/krit-dev-jar-hash krit-fir`", key)
		}
	}
	if !checked {
		t.Fatal("perf-guard-fir has no actions/cache step for ~/.krit/jars/dev; update this test")
	}
}

// checkHashStepFailsWithGo runs the hash step's script as GitHub Actions runs
// a bash step (`bash --noprofile --norc -eo pipefail`), with a fake go. When
// `go run` fails, the step must fail and set no hash: `echo "hash=$(...)"`
// succeeded with an empty hash, and the cache key collapsed to its bare
// prefix (#2092 review).
func checkHashStepFailsWithGo(t *testing.T, script string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	for name, fakeGo := range map[string]string{"go fails": "exit 1", "go prints the hash": "echo 0123abcd"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\n"+fakeGo+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, "github-output")
		cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_OUTPUT="+output)
		out, err := cmd.CombinedOutput()
		got, _ := os.ReadFile(output)
		switch name {
		case "go fails":
			if err == nil || strings.Contains(string(got), "hash=") {
				t.Errorf("hash step with a failing go: exit err=%v, GITHUB_OUTPUT %q; want the step to fail and set no hash\n%s", err, got, out)
			}
		default:
			if err != nil || string(got) != "hash=0123abcd\n" {
				t.Errorf("hash step: exit err=%v, GITHUB_OUTPUT %q; want hash=0123abcd\n%s", err, got, out)
			}
		}
	}
}

// TestKritFirJarCachesAreKeyedOnTheJarSourceHash: every workflow step that
// caches the krit-fir shadow jar (tools/krit-fir/build/libs) skips the Gradle
// build on an exact hit, so its key must change with every input of the jar.
// hashFiles over .kt/.kts missed LICENSE, the notices, the Gradle properties
// and resources, so a PR changing only one of those ran its checks against
// the previous jar (#2074). The key must end in the hash an earlier step of
// the same job computes with krit-dev-jar-hash.
func TestKritFirJarCachesAreKeyedOnTheJarSourceHash(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	keyRe := regexp.MustCompile(`\$\{\{ steps\.([A-Za-z0-9_-]+)\.outputs\.hash \}\}$`)
	checked := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var wf workflow
		if err := yaml.Unmarshal(data, &wf); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for name, job := range wf.Jobs {
			hashSteps := map[string]bool{}
			for _, step := range job.Steps {
				if strings.Contains(step.Run, "go run ./cmd/krit-dev-jar-hash krit-fir") && step.ID != "" {
					hashSteps[step.ID] = true
					checkHashStepFailsWithGo(t, step.Run)
				}
				if !strings.HasPrefix(step.Uses, "actions/cache@") || !strings.Contains(step.With["path"], "tools/krit-fir/build/libs") {
					continue
				}
				checked++
				key := step.With["key"]
				m := keyRe.FindStringSubmatch(key)
				if strings.Contains(key, "hashFiles") || m == nil || !hashSteps[m[1]] {
					t.Errorf("%s job %s: krit-fir jar cache key %q must end in ${{ steps.<id>.outputs.hash }} from an earlier step that runs `go run ./cmd/krit-dev-jar-hash krit-fir`", filepath.Base(file), name, key)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no workflow caches tools/krit-fir/build/libs; update this test")
	}
}
