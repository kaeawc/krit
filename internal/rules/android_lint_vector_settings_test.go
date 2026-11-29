package rules

import (
	"os"
	"path/filepath"
	"testing"
)

// readModuleVectorSettings reads vectorDrawables.useSupportLibrary in each form a build script writes it, and skips the
// module when the value is not a literal it can read (#1891).
func TestReadModuleVectorSettingsUseSupportLibrary(t *testing.T) {
	for _, c := range []struct {
		name, file, body string
		known, use       bool
	}{
		{"kotlin assignment", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n vectorDrawables.useSupportLibrary = true } }\n", true, true},
		{"kotlin block", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n vectorDrawables { useSupportLibrary = true } } }\n", true, true},
		{"groovy setter", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.setUseSupportLibrary(true) } }\n", true, true},
		{"groovy setter false", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.setUseSupportLibrary(false) } }\n", true, false},
		{"groovy command", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.useSupportLibrary true } }\n", true, true},
		// The value ends at a brace, semicolon or comma (#2111 review).
		{"kotlin one-line block", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n vectorDrawables { useSupportLibrary = true} } }\n", true, true},
		{"groovy semicolon", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.useSupportLibrary = true; } }\n", true, true},
		{"property value before brace", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n vectorDrawables { useSupportLibrary = useVectors} } }\n", false, false},
		{"groovy assignment false", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.useSupportLibrary = false } }\n", true, false},
		{"absent", "build.gradle.kts", "android { defaultConfig { minSdk = 19 } }\n", true, false},
		{"commented out", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n // vectorDrawables.useSupportLibrary = true\n } }\n", true, false},
		{"property value", "build.gradle.kts", "android { defaultConfig { minSdk = 19\n vectorDrawables.useSupportLibrary = useVectors } }\n", false, false},
		{"groovy setter call value", "build.gradle", "android { defaultConfig { minSdk 19\n vectorDrawables.setUseSupportLibrary(project.hasProperty('v')) } }\n", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			module := t.TempDir()
			if err := os.WriteFile(filepath.Join(module, c.file), []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			got := readModuleVectorSettings(module)
			if got.known != c.known || got.useSupportLib != c.use {
				t.Fatalf("readModuleVectorSettings = known %v, useSupportLibrary %v; want %v, %v", got.known, got.useSupportLib, c.known, c.use)
			}
		})
	}
}
