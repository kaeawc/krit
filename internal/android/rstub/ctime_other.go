//go:build !darwin && !linux

package rstub

import "io/fs"

// platformCtime is false where krit does not read an inode change time (Windows has none), so the
// memo never trusts a file there and reads it again.
const platformCtime = false

// fileCtime is 0: the platform's ctime is not read.
func fileCtime(fs.FileInfo) int64 { return 0 }
