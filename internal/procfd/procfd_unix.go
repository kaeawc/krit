//go:build unix

package procfd

import (
	"os"
	"runtime"
	"strconv"
	"syscall"
)

// fallbackMaxFD bounds the descriptor scan when the process's descriptor
// directory cannot be read.
const fallbackMaxFD = 4096

// CloseOnExecInherited marks every descriptor above stderr close-on-exec, so
// a process started afterwards gets only the descriptors os/exec passes it.
// Call it right before starting a process that outlives krit. Descriptors
// Go opened are close-on-exec already, so only inherited ones change.
func CloseOnExecInherited() {
	for _, fd := range openFDs() {
		if fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
}

// openFDs lists the process's open descriptors from /proc/self/fd (Linux)
// or /dev/fd (macOS and the BSDs), or every candidate up to the descriptor
// limit when neither can be read.
func openFDs() []int {
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
	}
	if entries, err := os.ReadDir(dir); err == nil {
		fds := make([]int, 0, len(entries))
		for _, e := range entries {
			if fd, err := strconv.Atoi(e.Name()); err == nil {
				fds = append(fds, fd)
			}
		}
		return fds
	}
	limit := fallbackMaxFD
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err == nil && rl.Cur < uint64(limit) {
		limit = int(rl.Cur)
	}
	fds := make([]int, 0, limit)
	for fd := range limit {
		fds = append(fds, fd)
	}
	return fds
}
