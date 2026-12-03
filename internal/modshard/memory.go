package modshard

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/kaeawc/krit/internal/sysres"
)

// totalMemoryMB is the memory this process may use, or 0 when unknown. On Linux
// it is the cgroup limit when one is set, so a sandboxed run sizes its workers
// to the sandbox rather than the host.
var totalMemoryMB = sysres.MemoryLimitMB

// workerHeapMB is the heap cap of a worker JVM that compiles threads of the parallel concurrent
// module compiles. Each compile gets what a JVM per module got before #1656: a few GB covers the
// largest module, shrinking when the compiles would together take more than 40% of the available
// memory, so they do not push the machine into swap or the sandbox past its limit, but never below
// the floor a large module needs. With the memory unknown, each compile gets the full cap.
func workerHeapMB(parallel, threads int) int {
	const most, least = 5120, 1536
	threads = max(1, threads)
	total := totalMemoryMB()
	if total == 0 || parallel < 1 {
		return most * threads
	}
	return max(least, min(most, total*40/100/parallel)) * threads
}

// maxThreadsPerJVM is how many modules one worker JVM compiles at a time unless KRIT_WORKER_THREADS
// says otherwise (#1656). Threads of one JVM share its JIT-compiled compiler and its heap, which a
// JVM per module would each build up again: on a 4-core machine two modules on two threads of one
// JVM recompiled 24 source sets about 20% faster than two JVMs did, with the same results.
const maxThreadsPerJVM = 4

// workerLayout splits parallel concurrent module compiles over as few worker JVMs as a cap of
// maxThreadsPerJVM (or KRIT_WORKER_THREADS) threads each allows. It returns each JVM's thread count;
// the counts differ by at most one and add up to parallel.
func workerLayout(parallel int) []int {
	per := maxThreadsPerJVM
	if v, err := strconv.Atoi(os.Getenv("KRIT_WORKER_THREADS")); err == nil && v >= 1 {
		per = v
	}
	parallel = max(1, parallel)
	jvms := (parallel + per - 1) / per
	threads := make([]int, jvms)
	for i := range threads {
		threads[i] = parallel / jvms
		if i < parallel%jvms {
			threads[i]++
		}
	}
	return threads
}

// ConcurrentSplitEnv, set to 0, keeps the settings-group sessions of a --fir scan after the merged
// check instead of alongside it (#2130).
const ConcurrentSplitEnv = "KRIT_FIR_SPLIT_CONCURRENT"

// ConcurrentSplitFits reports whether the settings-group sessions may compile while the merged
// check does, and why. Both must fit in three quarters of the available memory, which leaves the
// rest to krit itself and to what the JVMs use beyond their heaps: the heap of the JVM the merged
// check runs on plus the heaps of the worker JVMs the split starts. onOracle reports that the check
// rides on the type oracle's compile, whose JVM takes its flags from KRIT_ORACLE_EXTRA_JVM_ARGS,
// and falls back to krit-fir's own JVM when that response is unusable, so the larger of the two
// heaps counts; otherwise it runs on krit-fir's own JVM, sized by KRIT_FIR_XMX and KRIT_FIR_JVM_ARGS. Without a
// heap flag either JVM caps its heap at a quarter of the memory. With the memory unknown the split
// stays serial.
func ConcurrentSplitFits(onOracle bool) (bool, string) {
	if os.Getenv(ConcurrentSplitEnv) == "0" {
		return false, ConcurrentSplitEnv + "=0"
	}
	total := totalMemoryMB()
	if total == 0 {
		return false, "available memory unknown"
	}
	merged := heapMB(total, mergedJVMArgs(onOracle, os.Getenv))
	if onOracle {
		// A prefetch the oracle's response does not answer falls back to krit-fir's own JVM,
		// so the gate holds for whichever of the two runs the check.
		merged = max(merged, heapMB(total, mergedJVMArgs(false, os.Getenv)))
	}
	parallel := defaultWorkers()
	workers := 0
	for _, threads := range workerLayout(parallel) {
		workers += workerHeapMB(parallel, threads)
	}
	need, budget := merged+workers, total*3/4
	if need > budget {
		return false, fmt.Sprintf("merged check %d MB + %d workers %d MB exceed %d MB, three quarters of %d MB", merged, parallel, workers, budget, total)
	}
	return true, fmt.Sprintf("merged check %d MB + %d workers %d MB fit in %d MB, three quarters of %d MB", merged, parallel, workers, budget, total)
}

// firHeapSize matches the KRIT_FIR_XMX values krit-fir's launch accepts.
var firHeapSize = regexp.MustCompile(`^[0-9]+[kKmMgG]$`)

// mergedJVMArgs are the heap-relevant flags of the JVM the merged check runs on, in launch order:
// the type oracle's (oracle.configuredExtraJVMArgs) or krit-fir's own (firchecks.firHeapFlag, then
// firExtraJVMArgs).
func mergedJVMArgs(onOracle bool, getenv func(string) string) []string {
	if onOracle {
		return strings.Fields(getenv("KRIT_ORACLE_EXTRA_JVM_ARGS"))
	}
	var args []string
	if v := strings.TrimSpace(getenv("KRIT_FIR_XMX")); firHeapSize.MatchString(v) {
		args = append(args, "-Xmx"+v)
	}
	return append(args, strings.Fields(getenv("KRIT_FIR_JVM_ARGS"))...)
}

// heapMB is the heap cap a JVM launched with args gets on a machine of total MB, as HotSpot sets
// it: the last -Xmx or -XX:MaxHeapSize, which beats -XX:MaxRAMPercentage wherever it appears, else
// that percentage of total, by default 25, raised to the last -Xms or -XX:InitialHeapSize, since
// HotSpot lifts the default maximum to the initial heap.
func heapMB(total int, args []string) int {
	explicit, initial, percent := 0, 0, 25.0
	for _, arg := range args {
		if v, ok := strings.CutPrefix(arg, "-Xmx"); ok {
			if mb := sizeMB(v); mb > 0 {
				explicit = mb
			}
		} else if v, ok := strings.CutPrefix(arg, "-XX:MaxHeapSize="); ok {
			if mb := sizeMB(v); mb > 0 {
				explicit = mb
			}
		} else if v, ok := strings.CutPrefix(arg, "-Xms"); ok {
			if mb := sizeMB(v); mb > 0 {
				initial = mb
			}
		} else if v, ok := strings.CutPrefix(arg, "-XX:InitialHeapSize="); ok {
			if mb := sizeMB(v); mb > 0 {
				initial = mb
			}
		} else if v, ok := strings.CutPrefix(arg, "-XX:MaxRAMPercentage="); ok {
			if p, err := strconv.ParseFloat(v, 64); err == nil && p > 0 && p <= 100 {
				percent = p
			}
		}
	}
	if explicit > 0 {
		return explicit
	}
	return max(initial, int(float64(total)*percent/100))
}

// sizeMB parses a JVM memory size such as "8g", "512m" or a byte count, rounded down to MB but
// at least 1; 0 when it does not parse.
func sizeMB(v string) int {
	if v == "" {
		return 0
	}
	shift := 0
	switch v[len(v)-1] {
	case 't', 'T':
		shift = 40
	case 'g', 'G':
		shift = 30
	case 'm', 'M':
		shift = 20
	case 'k', 'K':
		shift = 10
	}
	if shift > 0 {
		v = v[:len(v)-1]
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return int(max(1, n<<shift>>20))
}
