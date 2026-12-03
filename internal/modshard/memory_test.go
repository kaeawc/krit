package modshard

import (
	"strings"
	"testing"
)

func withMemoryMB(t *testing.T, mb int) {
	t.Helper()
	prev := totalMemoryMB
	t.Cleanup(func() { totalMemoryMB = prev })
	totalMemoryMB = func() int { return mb }
}

// The settings-group sessions run alongside the merged check only when its
// heap and the workers' fit in memory (#2130). The merged check's heap is that
// of the JVM it runs on: the type oracle's when it rides on the oracle's
// compile, the FIR daemon's otherwise.
func TestConcurrentSplitFits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		memoryMB int
		onOracle bool
		env      map[string]string
		want     bool
		reason   string
	}{
		{name: "large machine", memoryMB: 96 << 10, want: true, reason: "merged check 24576 MB"},
		{name: "large machine on the oracle", memoryMB: 96 << 10, onOracle: true, want: true, reason: "merged check 24576 MB"},
		{name: "small machine", memoryMB: 4096, reason: "exceed"},
		{name: "memory unknown", memoryMB: 0, reason: "available memory unknown"},
		{name: "opted out", memoryMB: 96 << 10, env: map[string]string{ConcurrentSplitEnv: "0"}, reason: ConcurrentSplitEnv + "=0"},
		{name: "large FIR daemon heap", memoryMB: 96 << 10, env: map[string]string{"KRIT_FIR_XMX": "80g"}, reason: "merged check 81920 MB"},
		{name: "FIR daemon heap from its JVM args", memoryMB: 96 << 10, env: map[string]string{"KRIT_FIR_JVM_ARGS": "-Xmx64g"}, reason: "merged check 65536 MB"},
		// A prefetch miss runs the merged check on the FIR daemon's JVM, so the
		// gate on the oracle sizes it as the larger of the two heaps.
		{name: "FIR daemon heap on the oracle", memoryMB: 96 << 10, onOracle: true, env: map[string]string{"KRIT_FIR_XMX": "80g"}, reason: "merged check 81920 MB"},
		{name: "larger oracle heap on the oracle", memoryMB: 96 << 10, onOracle: true, env: map[string]string{"KRIT_FIR_XMX": "8g", "KRIT_ORACLE_EXTRA_JVM_ARGS": "-Xmx64g"}, reason: "merged check 65536 MB"},
		{name: "initial heap without a maximum", memoryMB: 96 << 10, env: map[string]string{"KRIT_FIR_JVM_ARGS": "-Xms64g"}, reason: "merged check 65536 MB"},
		{name: "large oracle heap", memoryMB: 96 << 10, onOracle: true, env: map[string]string{"KRIT_ORACLE_EXTRA_JVM_ARGS": "-XX:+UseG1GC -Xmx64g"}, reason: "merged check 65536 MB"},
		// The FIR daemon does not read KRIT_ORACLE_EXTRA_JVM_ARGS.
		{name: "oracle heap off the oracle", memoryMB: 96 << 10, env: map[string]string{"KRIT_ORACLE_EXTRA_JVM_ARGS": "-Xmx60g"}, want: true, reason: "merged check 24576 MB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withMemoryMB(t, tc.memoryMB)
			for _, name := range []string{ConcurrentSplitEnv, "KRIT_FIR_XMX", "KRIT_FIR_JVM_ARGS", "KRIT_ORACLE_EXTRA_JVM_ARGS"} {
				t.Setenv(name, tc.env[name])
			}
			got, reason := ConcurrentSplitFits(tc.onOracle)
			if got != tc.want || !strings.Contains(reason, tc.reason) {
				t.Fatalf("ConcurrentSplitFits(%v) = %v, %q; want %v and a reason with %q", tc.onOracle, got, reason, tc.want, tc.reason)
			}
		})
	}
}

// heapMB reads a JVM's heap cap from its flags the way HotSpot does: an
// explicit -Xmx or MaxHeapSize, the last one winning, beats MaxRAMPercentage
// wherever it appears; without either the cap is a quarter of the memory.
func TestHeapMB(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 4096},
		{[]string{"-Xmx8g"}, 8192},
		{[]string{"-Xmx512M"}, 512},
		{[]string{"-Xmx2048k"}, 2},
		{[]string{"-Xmx1073741824"}, 1024},
		{[]string{"-Xmx1t"}, 1 << 20},
		{[]string{"-XX:MaxHeapSize=3g"}, 3072},
		{[]string{"-XX:MaxRAMPercentage=50"}, 8192},
		{[]string{"-XX:MaxRAMPercentage=12.5"}, 2048},
		{[]string{"-Xmx2g", "-XX:MaxRAMPercentage=50"}, 2048},
		{[]string{"-XX:MaxRAMPercentage=50", "-Xmx2g"}, 2048},
		{[]string{"-Xmx2g", "-Xmx6g"}, 6144},
		{[]string{"-Xmxbogus"}, 4096},
		{[]string{"-Xms8g"}, 8192},
		{[]string{"-Xms2g"}, 4096},
		{[]string{"-XX:InitialHeapSize=8g"}, 8192},
		{[]string{"-Xms8g", "-Xmx2g"}, 2048},
		{[]string{"-Xms8g", "-XX:MaxRAMPercentage=50"}, 8192},
	} {
		if got := heapMB(16384, tc.args); got != tc.want {
			t.Errorf("heapMB(16384, %q) = %d, want %d", tc.args, got, tc.want)
		}
	}
}
