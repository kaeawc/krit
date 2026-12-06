package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/rules"
)

// writeProjectFiles writes files (path relative to root -> content) under root.
func writeProjectFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// countRuleFindings runs krit on project with args and counts the findings of rule. The rules whose RuleHash part
// covers every manifest or build script (UnusedResources, UnusedIds, InconsistentLayout, the RTL-gated ones) are off,
// as they would hide a res-dir key that misses one.
func countRuleFindings(t *testing.T, project, rule string, args ...string) int {
	t.Helper()
	off := append([]string{"UnusedResources", "UnusedIds", "InconsistentLayout"}, rules.RtlGatedRuleIDs()...)
	base := []string{"--no-daemon", "--all-rules", "--disable-rules", strings.Join(off, ","), "-f", "json"}
	stdout, stderr, _ := runKrit(t, append(append(base, args...), project)...)
	var report struct {
		Findings []struct {
			Rule string `json:"rule"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse report: %v\nstderr: %s", err, stderr)
	}
	n := 0
	for _, f := range report.Findings {
		if f.Rule == rule {
			n++
		}
	}
	return n
}

// src/debug/res is checked with its module's src/main/res and keyed on it (#2186). WearBackNavigation reads
// src/debug/AndroidManifest.xml for the debug res, so editing that manifest alone must miss the cached findings.
func TestSourceSetResWarmRunFollowsDebugManifest(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	const watch = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <uses-feature android:name="android.hardware.type.watch" />
</manifest>
`
	const phone = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
</manifest>
`
	writeProjectFiles(t, project, map[string]string{
		"build.gradle.kts": "plugins { id(\"com.android.application\") }\nandroid { namespace = \"com.example.watchface\" }\n",
		"src/main/AndroidManifest.xml": `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application android:label="Watch" />
</manifest>
`,
		"src/main/res/values/strings.xml": `<resources><string name="app_name">Watch</string></resources>`,
		"src/debug/AndroidManifest.xml":   watch,
		"src/debug/res/values/themes.xml": `<resources>
    <style name="DebugTheme" parent="android:Theme.DeviceDefault">
        <item name="android:windowSwipeToDismiss">false</item>
    </style>
</resources>
`,
	})
	const rule = "WearBackNavigation"
	if got := countRuleFindings(t, project, rule); got != 1 {
		t.Fatalf("cold run with the watch feature in the debug manifest: %d findings, want 1", got)
	}
	writeProjectFiles(t, project, map[string]string{"src/debug/AndroidManifest.xml": phone})
	if warm, cold := countRuleFindings(t, project, rule), countRuleFindings(t, project, rule, "--no-cache"); warm != cold || cold != 0 {
		t.Fatalf("after removing the watch feature from the debug manifest: warm run %d findings, cold run %d, want 0 for both", warm, cold)
	}
	writeProjectFiles(t, project, map[string]string{"src/debug/AndroidManifest.xml": watch})
	if warm, cold := countRuleFindings(t, project, rule), countRuleFindings(t, project, rule, "--no-cache"); warm != cold || cold != 1 {
		t.Fatalf("after restoring the watch feature: warm run %d findings, cold run %d, want 1 for both", warm, cold)
	}
}

// A res.srcDirs directory at the module root is checked with src/main/res (#2186). UnsafeNativeCodeLocation reads the
// assets folder beside it (<module>/assets), so adding a native binary there must miss the cached findings.
func TestSourceSetResWarmRunFollowsDeclaredDirAssets(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	writeProjectFiles(t, project, map[string]string{
		"build.gradle.kts": `plugins { id("com.android.application") }
android {
    namespace = "com.example.ledger"
    sourceSets { getByName("main") { res.srcDirs("res-extra") } }
}
`,
		"src/main/AndroidManifest.xml":    `<manifest xmlns:android="http://schemas.android.com/apk/res/android" />`,
		"src/main/res/values/strings.xml": `<resources><string name="app_name">Ledger</string></resources>`,
		"res-extra/values/strings.xml":    `<resources><string name="title">Ledger</string></resources>`,
	})
	const rule = "UnsafeNativeCodeLocation"
	if got := countRuleFindings(t, project, rule); got != 0 {
		t.Fatalf("cold run without native code: %d findings, want 0", got)
	}
	writeProjectFiles(t, project, map[string]string{"assets/libledger.so": "\x7fELFledger"})
	if warm, cold := countRuleFindings(t, project, rule), countRuleFindings(t, project, rule, "--no-cache"); warm != cold || cold != 1 {
		t.Fatalf("after adding <module>/assets/libledger.so: warm run %d findings, cold run %d, want 1 for both", warm, cold)
	}
	if err := os.Remove(filepath.Join(project, "assets", "libledger.so")); err != nil {
		t.Fatal(err)
	}
	if warm, cold := countRuleFindings(t, project, rule), countRuleFindings(t, project, rule, "--no-cache"); warm != cold || cold != 0 {
		t.Fatalf("after removing <module>/assets/libledger.so: warm run %d findings, cold run %d, want 0 for both", warm, cold)
	}
}
