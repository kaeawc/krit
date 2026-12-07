package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/threadcpu"
)

// CPU time is measured only for perf runs: measuring locks each task to an OS
// thread, which a default run must not pay for (#2151).
func TestAndroidResourceCPUTimeOnlyWhenPerfIsOn(t *testing.T) {
	if (&androidResourceTimings{}).cpuCounter() != nil {
		t.Fatal("perf off: cpuCounter should be nil so tasks run unmeasured")
	}
	if (&androidResourceTimings{measureCPU: true}).cpuCounter() == nil {
		t.Fatal("perf on: cpuCounter should measure")
	}

	res := filepath.Join(t.TempDir(), "src", "main", "res")
	for dir, body := range map[string]string{
		"layout": `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/root"/>`,
		"values": "<resources>" + strings.Repeat(`<string name="a">b</string>`, 2000) + "</resources>",
	} {
		if err := os.MkdirAll(filepath.Join(res, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(res, dir, "f.xml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	project := &android.Project{ResDirs: []string{res}}
	deps := rules.AndroidDepValues | rules.AndroidDepLayout
	for _, perfOn := range []bool{false, true} {
		p := NewAndroidProjectProviders(project, deps, 4, perfOn)
		_, values, err := p.values(res).Await()
		if err != nil {
			t.Fatal(err)
		}
		_, layouts, err := p.layout(res).Await()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !perfOn && (values.CPUTimeNs != 0 || layouts.CPUTimeNs != 0):
			t.Errorf("perf off: providers measured CPU time (values=%d layouts=%d)", values.CPUTimeNs, layouts.CPUTimeNs)
		case perfOn && threadcpu.Supported() && values.CPUTimeNs <= 0:
			t.Errorf("perf on: values CPUTimeNs = %d, want > 0", values.CPUTimeNs)
		}
	}
}
