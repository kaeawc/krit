package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// The project bundle key covers the res/xml files the manifest key covers for the res/xml rules, res* folders that
// neither the module fingerprint nor Project.ResDirs lists included: a bundle hit returns before the manifest phase
// checks the manifest key, so without them a warm manifest-only scan replays a finding after the descriptor changed.
func TestAndroidProjectBundleKey_CoversManifestResXML(t *testing.T) {
	const descRel = "app/src/debug/res-custom/xml/automotive_app_desc.xml"
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.gradle.kts", "include(\":app\")\n")
	write("app/build.gradle.kts", "plugins { id(\"com.android.application\") }\n")
	write("app/src/main/AndroidManifest.xml", `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application>
        <meta-data android:name="com.google.android.gms.car.application" android:resource="@xml/automotive_app_desc" />
    </application>
</manifest>
`)
	write(descRel, "<automotiveApp>\n    <uses name=\"media\" />\n</automotiveApp>\n")
	manifest := filepath.Join(root, "app/src/main/AndroidManifest.xml")
	project := &android.Project{
		ManifestPaths: []string{manifest},
		GradlePaths:   []string{filepath.Join(root, "settings.gradle.kts"), filepath.Join(root, "app/build.gradle.kts")},
		ResDirs:       []string{filepath.Join(root, "app/src/main/res")},
	}
	active := []*api.Rule{findV2RuleForTest(t, "MissingMediaBrowserServiceIntentFilter")}
	cacheDir := filepath.Join(root, ".krit", "android-findings-cache")
	run := func(cacheDir string) []string {
		t.Helper()
		hashutil.ResetDefault()
		in := AndroidInput{
			Project:     project,
			ActiveRules: active,
			Dispatcher:  rules.NewDispatcher(active, nil),
			RuleHash:    "test-rule-hash",
		}
		var writer *scanner.AndroidCacheWriter
		if cacheDir != "" {
			writer = scanner.NewAndroidCacheWriter(2)
			in.CacheDir, in.CacheWriter = cacheDir, writer
		}
		result, err := (AndroidPhase{}).Run(context.Background(), in)
		if err != nil {
			t.Fatalf("AndroidPhase.Run: %v", err)
		}
		if writer != nil {
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, f := range result.Findings.Findings() {
			got = append(got, f.Rule)
		}
		return got
	}
	if cold := run(cacheDir); len(cold) != 1 {
		t.Fatalf("cold findings %v, want the missing browser service reported", cold)
	}
	write(descRel, "<automotiveApp>\n    <uses name=\"notification\" />\n</automotiveApp>\n")
	want := run("")
	if len(want) != 0 {
		t.Fatalf("cache-free findings %v after the descriptor dropped media, want none", want)
	}
	if got := run(cacheDir); !slices.Equal(got, want) {
		t.Errorf("warm findings %v, cache-free %v", got, want)
	}
}
