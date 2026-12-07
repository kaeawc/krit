//go:build !linux && !darwin

package threadcpu

import "time"

// threadNow has no per-thread CPU clock here; Measure falls back to wall time.
func threadNow() (time.Duration, bool) { return 0, false }
