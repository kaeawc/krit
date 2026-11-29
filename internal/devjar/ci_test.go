package devjar

import (
	"os"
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
