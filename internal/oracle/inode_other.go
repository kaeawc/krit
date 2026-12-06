//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package oracle

import "os"

func fileInode(os.FileInfo) uint64 { return 0 }
