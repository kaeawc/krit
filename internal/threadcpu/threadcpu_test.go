package threadcpu

import (
	"sync"
	"testing"
	"time"
)

// spin does a fixed amount of CPU work, so its CPU time does not depend on
// how loaded the host is.
func spin() {
	x := 0
	for i := 0; i < 200_000_000; i++ {
		x ^= i
	}
	sink = x
}

var sink int

// A busy task and a sleeping task: only the busy one uses CPU, so only it
// counts, however long the sleeping one waited.
func TestMeasureCountsBusyTaskNotSleepingTask(t *testing.T) {
	if !Supported() {
		t.Skip("no per-thread CPU clock on this platform")
	}
	busy := Measure(spin)
	sleeping := Measure(func() { time.Sleep(200 * time.Millisecond) })
	if busy < 10*time.Millisecond {
		t.Errorf("busy task CPU = %v, want the spin's CPU time", busy)
	}
	if sleeping > busy/10 || sleeping > 10*time.Millisecond {
		t.Errorf("sleeping task CPU = %v, want near 0 (busy task %v)", sleeping, busy)
	}
}

// Tasks running at once add up only the time they ran: one busy task plus
// several sleeping ones sum to about the busy one's CPU time.
func TestCounterSumsTasksAcrossGoroutines(t *testing.T) {
	if !Supported() {
		t.Skip("no per-thread CPU clock on this platform")
	}
	alone := Measure(spin)
	var c Counter
	var wg sync.WaitGroup
	wg.Go(func() { c.Run(spin) })
	for range 4 {
		wg.Go(func() { c.Run(func() { time.Sleep(150 * time.Millisecond) }) })
	}
	wg.Wait()
	if got := c.Total(); got < alone/2 || got > 2*alone+10*time.Millisecond {
		t.Errorf("summed CPU = %v, want about %v (one busy task)", got, alone)
	}
}

func TestNilCounterRunsFn(t *testing.T) {
	var c *Counter
	ran := false
	c.Run(func() { ran = true })
	c.Add(time.Second)
	if !ran || c.Total() != 0 {
		t.Fatalf("ran=%v total=%v", ran, c.Total())
	}
}

// A nil Counter, which callers pass when perf is off, must not lock the
// goroutine to its thread or read a clock; a real one must do both.
func TestNilCounterDoesNotLockOrReadClock(t *testing.T) {
	var locks, reads int
	origLock, origRead := lockThread, readClock
	t.Cleanup(func() { lockThread, readClock = origLock, origRead })
	lockThread = func() { locks++; origLock() }
	readClock = func() (time.Duration, bool) { reads++; return origRead() }

	var off *Counter
	off.Run(func() {})
	if locks != 0 || reads != 0 {
		t.Fatalf("nil Counter: locks=%d clock reads=%d, want 0 and 0", locks, reads)
	}

	var on Counter
	on.Run(func() {})
	if locks != 1 || reads == 0 {
		t.Fatalf("real Counter: locks=%d clock reads=%d, want 1 and > 0", locks, reads)
	}
}
