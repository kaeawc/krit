package devjar

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// TestCPUModelScriptNamesTheCPU: fir.md's Runner line names the CPU model,
// not only the CPU count, so runs on different runner hardware can be told
// apart (#1980).
func TestCPUModelScriptNamesTheCPU(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	out, err := exec.Command("bash", filepath.Join("..", "..", "scripts", "cpu-model.sh")).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(out))
	if got == "" {
		t.Fatal("cpu-model.sh printed nothing")
	}
	if runtime.GOOS == "linux" {
		cpuinfo, err := os.ReadFile("/proc/cpuinfo")
		if m := regexp.MustCompile(`(?m)^model name\s*:\s*(.+)$`).FindSubmatch(cpuinfo); err == nil && m != nil {
			if want := strings.TrimSpace(string(m[1])); got != want {
				t.Errorf("cpu-model.sh = %q, /proc/cpuinfo says %q", got, want)
			}
		}
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "perf-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`Runner: .*scripts/cpu-model\.sh`).Match(script) {
		t.Error("perf-guard.sh's Runner line does not include scripts/cpu-model.sh")
	}
}
