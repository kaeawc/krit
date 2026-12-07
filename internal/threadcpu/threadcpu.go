// Package threadcpu measures the CPU time one goroutine spends running a
// function, so work done by many goroutines at once can be summed without the
// time each one spent waiting for a core (#2151).
//
// Go has no per-goroutine CPU clock. Measure locks the goroutine to its OS
// thread and reads that thread's CPU clock (CLOCK_THREAD_CPUTIME_ID) before
// and after, on Linux and macOS. On other platforms, or when the clock read
// fails, it records fn's wall time instead, and Supported reports false.
package threadcpu

import (
	"runtime"
	"sync/atomic"
	"time"
)

// Measure runs fn on the calling goroutine and returns the CPU time its OS
// thread used meanwhile. The goroutine stays locked to the thread while fn
// runs, so a goroutine fn blocks on does not run on this thread; work fn
// hands to other goroutines is not counted.
func Measure(fn func()) time.Duration {
	lockThread()
	defer runtime.UnlockOSThread()
	wallStart := time.Now()
	start, ok := readClock()
	fn()
	if ok {
		if end, ok := readClock(); ok && end >= start {
			return end - start
		}
	}
	return time.Since(wallStart)
}

// lockThread and readClock are seams so tests can check that an unmeasured
// run neither locks a thread nor reads a clock.
var (
	lockThread = runtime.LockOSThread
	readClock  = threadNow
)

// Supported reports whether Measure reads a per-thread CPU clock on this
// platform rather than falling back to wall time.
func Supported() bool {
	_, ok := threadNow()
	return ok
}

// Counter sums Measure results from any number of goroutines. A nil Counter
// runs fn directly: no thread lock and no clock read.
type Counter struct{ ns atomic.Int64 }

// Run runs fn and adds the CPU time Measure reports for it.
func (c *Counter) Run(fn func()) {
	if c == nil {
		fn()
		return
	}
	c.ns.Add(int64(Measure(fn)))
}

// Add adds d, for CPU time measured elsewhere.
func (c *Counter) Add(d time.Duration) {
	if c != nil {
		c.ns.Add(int64(d))
	}
}

// Total returns the CPU time summed so far.
func (c *Counter) Total() time.Duration {
	if c == nil {
		return 0
	}
	return time.Duration(c.ns.Load())
}
