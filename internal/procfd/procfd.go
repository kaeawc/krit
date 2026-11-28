// Package procfd keeps the file descriptors krit inherited from its caller
// out of the long-lived processes krit starts.
//
// os/exec gives a child the descriptors it sets up (stdin, stdout, stderr,
// ExtraFiles) plus every descriptor of the parent that is not marked
// close-on-exec. Go opens its own descriptors close-on-exec, but krit's
// caller may hand it others: bash leaves a process substitution such as
// `2> >(tee log >&2)` open as fd 63. A pooled krit-fir daemon, a type
// oracle or the krit daemon outlives the run, so it would hold that pipe
// open and the caller, waiting for EOF on it, would hang until the daemon
// exits (#2016).
package procfd
