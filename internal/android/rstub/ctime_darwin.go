package rstub

import (
	"io/fs"
	"syscall"
)

const ctimeSupported = true

// fileCtime is info's inode change time in nanoseconds, or 0 when it is unknown.
func fileCtime(info fs.FileInfo) int64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return st.Ctimespec.Nano()
}
