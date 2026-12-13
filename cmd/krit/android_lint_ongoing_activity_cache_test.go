package main

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ongoingCacheSource = `package com.example.ongoing

import android.content.Context
import androidx.core.app.NotificationCompat
import androidx.wear.ongoing.OngoingActivity

fun start(context: Context, builder: NotificationCompat.Builder) {
    OngoingActivity.Builder(context, 1, builder).setStaticIcon(R.drawable.ic_status)
}
`

func writeOngoingIcon(t *testing.T, path string, c color.NRGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 1; y < 3; y++ {
		for x := 1; x < 3; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// ActivityIconColor joins the sources (which resource each icon setter names) with the bitmaps and drawable XML of the
// module's res directories. A warm run must follow an edit to either side exactly as a cold run does.
func TestActivityIconColorWarmRunFollowsIconAndSourceEdits(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	source := filepath.Join(project, "app/src/main/java/com/example/ongoing/Start.kt")
	for path, content := range map[string]string{
		filepath.Join(project, "app/build.gradle.kts"):                "plugins { id(\"com.android.application\") }\n",
		filepath.Join(project, "app/src/main/AndroidManifest.xml"):    "<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" />\n",
		filepath.Join(project, "app/src/main/res/values/strings.xml"): "<resources><string name=\"app\">App</string></resources>\n",
		source: ongoingCacheSource,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	status := filepath.Join(project, "app/src/main/res/drawable-hdpi/ic_status.png")
	other := filepath.Join(project, "app/src/main/res/drawable-hdpi/ic_other.png")
	writeOngoingIcon(t, status, color.NRGBA{255, 255, 255, 255})
	writeOngoingIcon(t, other, color.NRGBA{255, 0, 0, 255})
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
			if f.Rule == "ActivityIconColor" {
				n++
			}
		}
		return n
	}
	if got := count(); got != 0 {
		t.Fatalf("cold run with a white icon reported %d ActivityIconColor findings", got)
	}
	writeOngoingIcon(t, status, color.NRGBA{0, 0, 255, 255})
	warm, cold := count(), count("--no-cache")
	if cold != 1 || warm != cold {
		t.Fatalf("after coloring the icon: warm run %d findings, cold run %d", warm, cold)
	}
	writeOngoingIcon(t, status, color.NRGBA{255, 255, 255, 255})
	if got := count(); got != 0 {
		t.Fatalf("after whitening the icon again: %d findings", got)
	}
	// Only the source changes: the setter now names the red icon.
	if err := os.WriteFile(source, []byte(strings.Replace(ongoingCacheSource, "ic_status", "ic_other", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	warm, cold = count(), count("--no-cache")
	if cold != 1 || warm != cold {
		t.Fatalf("after pointing the setter at the red icon: warm run %d findings, cold run %d", warm, cold)
	}
}
