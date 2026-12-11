package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// #1618: SecretInSource reads a key from a constant declared in another file through the type index. A warm run
// follows an edit to only that constant's value, or to its suppression, exactly as --no-cache does.
func TestRunProject_SecretInSourceCrossFileConstantWarm(t *testing.T) {
	var active []*api.Rule
	for _, r := range api.Registry {
		if r.ID == "SecretInSource" {
			active = append(active, r)
		}
	}
	if len(active) != 1 {
		t.Fatal("SecretInSource not registered")
	}
	const (
		keysKey        = "package com.ex;\n\npublic class Keys {\n  public static final String KEY = \"AIzaSyA1234567890123456789012345678901\";\n}\n"
		keysPlain      = "package com.ex;\n\npublic class Keys {\n  public static final String KEY = \"not-a-key\";\n}\n"
		keysSuppressed = "package com.ex;\n\npublic class Keys {\n  @SuppressWarnings(\"SecretInSource\")\n  public static final String KEY = \"AIzaSyA1234567890123456789012345678901\";\n}\n"
		use            = "package com.ex\n\nimport com.google.ai.client.generativeai.GenerativeModel\n\nfun model() = GenerativeModel(\"gemini\", Keys.KEY)\n"
	)
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Keys.java", keysKey)
	write("Use.kt", use)
	cachePath := filepath.Join(dir, ".krit-test", "krit.cache")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(useCache bool) string {
		t.Helper()
		host := ProjectHostState{}
		if useCache {
			host.AnalysisCache = cache.Load(cachePath)
			host.AnalysisCacheFilePath = cachePath
			host.AnalysisCacheLookup = true
		}
		res, err := RunProject(context.Background(), ProjectInput{
			Args: ProjectArgs{Config: config.NewConfig(), Paths: []string{dir}, ActiveRules: active, Format: "json", Version: "test"},
			Host: host,
		})
		if err != nil {
			t.Fatalf("RunProject: %v", err)
		}
		var out []string
		for _, f := range res.FinalFindings.Findings() {
			if f.Rule == "SecretInSource" {
				out = append(out, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(out)
		return strings.Join(out, ", ")
	}
	const want = "Use.kt:5"
	if got := run(false); got != want {
		t.Fatalf("--no-cache findings = %q, want %q", got, want)
	}
	if got := run(true); got != want {
		t.Fatalf("cold findings = %q, want %q", got, want)
	}
	for _, step := range []struct {
		name, keys, want string
	}{
		{"value no longer a key", keysPlain, ""},
		{"value a key again", keysKey, want},
		{"field suppressed", keysSuppressed, ""},
		{"suppression removed", keysKey, want},
	} {
		write("Keys.java", step.keys)
		if cold, warm := run(false), run(true); cold != step.want || warm != cold {
			t.Fatalf("after %s: warm %q, --no-cache %q, want %q", step.name, warm, cold, step.want)
		}
	}
}
