//go:build linux || darwin

package threadcpu

import (
	"time"

	"golang.org/x/sys/unix"
)

// threadNow reads the calling OS thread's CPU clock.
func threadNow() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
