package module

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// settingsProject writes a Gradle build of n modules, each included by a static include() in
// settings.gradle.kts and holding a build script, and returns its root.
func settingsProject(tb testing.TB, n int) string {
	tb.Helper()
	root := tb.TempDir()
	var settings strings.Builder
	settings.WriteString("rootProject.name = \"big\"\n")
	for i := range n {
		name := fmt.Sprintf("m%04d", i)
		fmt.Fprintf(&settings, "include(\":feature:%s\")\n", name)
		dir := filepath.Join(root, "feature", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte("plugins { id(\"x\") }\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte(settings.String()), 0o644); err != nil {
		tb.Fatal(err)
	}
	return root
}

func BenchmarkParseSettingsKts1000(b *testing.B) {
	root := settingsProject(b, 1000)
	src, _ := os.ReadFile(filepath.Join(root, "settings.gradle.kts"))
	b.ResetTimer()
	for b.Loop() {
		parseSettingsKts(context.Background(), root, string(src))
	}
}

// BenchmarkDiscoverModuleLayout1000 discovers an unchanged 1,000-module build, as a warm run's build-graph
// cache key does, with the settings parse memoized (warm) and parsed every time (cold, before #1842).
func BenchmarkDiscoverModuleLayout1000(b *testing.B) {
	root := settingsProject(b, 1000)
	for _, cold := range []bool{true, false} {
		name := "warm"
		if cold {
			name = "cold"
		}
		b.Run(name, func(b *testing.B) {
			resetSettingsMemo()
			for b.Loop() {
				if cold {
					resetSettingsMemo()
				}
				if _, err := DiscoverModuleLayout(context.Background(), root); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
