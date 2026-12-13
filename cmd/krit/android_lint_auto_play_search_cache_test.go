package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	autoSearchManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application android:label="Auto">
        <meta-data
            android:name="com.google.android.gms.car.application"
            android:resource="@xml/automotive_app_desc" />
    </application>
</manifest>
`
	autoSearchDescriptor = "<automotiveApp>\n    <uses name=\"media\" />\n</automotiveApp>\n"
	autoSearchSource     = `package com.example.auto

import android.support.v4.media.session.MediaSessionCompat

class SessionCallback : MediaSessionCompat.Callback() {
    override fun onPlay() {
    }
}
`
)

// MissingOnPlayFromSearch joins the manifest's car application meta-data, the res/xml descriptor it names and the
// sources. A warm run must follow an edit to any one of them exactly as a cold run does.
func TestMissingOnPlayFromSearchWarmRunFollowsManifestDescriptorAndSourceEdits(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	manifest := filepath.Join(project, "app/src/main/AndroidManifest.xml")
	descriptor := filepath.Join(project, "app/src/main/res/xml/automotive_app_desc.xml")
	source := filepath.Join(project, "app/src/main/java/com/example/auto/SessionCallback.kt")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(project, "app/build.gradle.kts"), "plugins { id(\"com.android.application\") }\n")
	write(filepath.Join(project, "app/src/main/res/values/strings.xml"), "<resources><string name=\"app\">App</string></resources>\n")
	write(manifest, autoSearchManifest)
	write(descriptor, autoSearchDescriptor)
	write(source, autoSearchSource)
	count := func(args ...string) int {
		t.Helper()
		stdout, stderr, _ := runKrit(t, append(append([]string{"--no-daemon", "--no-fir", "-f", "json"}, args...), project)...)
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
			if f.Rule == "MissingOnPlayFromSearch" {
				n++
			}
		}
		return n
	}
	check := func(step string, want int) {
		t.Helper()
		warm, cold := count(), count("--no-cache")
		if cold != want || warm != cold {
			t.Fatalf("%s: warm run %d findings, cold run %d, want %d", step, warm, cold, want)
		}
	}
	if got := count(); got != 1 {
		t.Fatalf("cold run reported %d MissingOnPlayFromSearch findings, want 1", got)
	}
	// Only the manifest changes: without the meta-data the app is not an Auto media app.
	write(manifest, strings.Replace(autoSearchManifest, "com.google.android.gms.car.application", "com.example.other", 1))
	check("after removing the car meta-data", 0)
	write(manifest, autoSearchManifest)
	check("after restoring the car meta-data", 1)
	// Only the descriptor changes.
	write(descriptor, strings.Replace(autoSearchDescriptor, "media", "notification", 1))
	check("after declaring a notification app", 0)
	write(descriptor, autoSearchDescriptor)
	check("after restoring the media use", 1)
	// Only the source changes.
	write(source, strings.Replace(autoSearchSource, "import android.support",
		"import android.os.Bundle\nimport android.support", 1)+
		"\nclass Other : MediaSessionCompat.Callback() {\n    override fun onPlayFromSearch(query: String?, extras: Bundle?) {}\n}\n")
	check("after adding a second callback that implements search", 1)
	write(source, strings.Replace(autoSearchSource, "override fun onPlay() {", "override fun onPlayFromSearch(query: String?, extras: android.os.Bundle?) {", 1))
	check("after implementing onPlayFromSearch", 0)
}
