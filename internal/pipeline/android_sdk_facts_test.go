package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/android"
)

// #1662: module SDK levels are keyed by module directories relative to the
// project, so the same checkout at another absolute path keeps the rule hash.
func TestSDKLevelsFingerprintIsRelocatable(t *testing.T) {
	base := t.TempDir()
	fp := func(root string) string {
		gradle := filepath.Join(root, "app", "build.gradle.kts")
		if err := os.MkdirAll(filepath.Dir(gradle), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gradle, []byte("android { defaultConfig { minSdk = 21\n targetSdk = 34 } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		lib := filepath.Join(root, "lib", "build.gradle.kts")
		if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lib, []byte("android { defaultConfig { minSdk = 23 } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return sdkLevelsFingerprint(&android.Project{GradlePaths: []string{gradle, lib}})
	}
	a, b := fp(filepath.Join(base, "agent-1", "repo")), fp(filepath.Join(base, "agent-2", "repo"))
	if a == "" || a != b {
		t.Fatalf("sdk fingerprints at two roots: %q vs %q", a, b)
	}
}

// #1855: with one SDK-declaring script, the record names where the script sits under the scan root. Moving the
// script between directories changes the key, since files below the old directory lose their declaring ancestor,
// while the same checkout elsewhere keeps it.
func TestSDKLevelsFingerprintFollowsALoneScriptMoving(t *testing.T) {
	fp := func(base, module string) string {
		root := filepath.Join(base, "repo")
		gradle := filepath.Join(root, module, "build.gradle.kts")
		if err := os.MkdirAll(filepath.Dir(gradle), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gradle, []byte("android { defaultConfig { minSdk = 21\n targetSdk = 34 } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		project := android.DetectProject([]string{root})
		if project.Root != root {
			t.Fatalf("Project.Root = %q, want %q", project.Root, root)
		}
		return sdkLevelsFingerprint(project)
	}
	base1, base2, base3 := t.TempDir(), t.TempDir(), t.TempDir()
	app, lib, relocated := fp(base1, "app"), fp(base3, "lib"), fp(base2, "app")
	if app == "" || app == lib {
		t.Errorf("a lone script moved from app to lib keeps the fingerprint: app=%q lib=%q", app, lib)
	}
	if app != relocated {
		t.Errorf("the same checkout at another path changed the fingerprint: %q vs %q", app, relocated)
	}
}

// Several module directories keep their own anchor, so a scan of the repo and a scan of one module that holds all the
// scripts key the same (#1855 review).
func TestSDKLevelsFingerprintSharedAcrossScanDepths(t *testing.T) {
	root := t.TempDir()
	for _, module := range []string{"app/a", "app/b"} {
		dir := filepath.Join(root, filepath.FromSlash(module))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte("android { defaultConfig { minSdk = 21\n targetSdk = 34 } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	whole := sdkLevelsFingerprint(android.DetectProject([]string{root}))
	module := sdkLevelsFingerprint(android.DetectProject([]string{filepath.Join(root, "app")}))
	if whole == "" || whole != module {
		t.Errorf("scan of the repo %q vs scan of app %q", whole, module)
	}
}
