//go:build !darwin && !linux

package rstub

import "io/fs"

// ctimeSupported is false where krit does not read an inode change time (Windows has none), so the
// memo trusts size and mtime alone there.
const ctimeSupported = false

// fileCtime is 0: the platform's ctime is not read.
func fileCtime(fs.FileInfo) int64 { return 0 }
