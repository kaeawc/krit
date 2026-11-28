//go:build !unix

package procfd

// CloseOnExecInherited is a no-op where child processes only receive the
// handles they are explicitly given.
func CloseOnExecInherited() {}
