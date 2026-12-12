package scan

import "flag"

// delegationFlags are the scan flags that control whether and where a scan is
// delegated to the krit daemon. A new delegation flag adds its field and
// registration here (#2198).
type delegationFlags struct {
	NoDaemon     *bool
	DaemonSocket *string
}

func (g *delegationFlags) register(fs *flag.FlagSet) {
	g.NoDaemon = fs.Bool("no-daemon", false, "Force in-process execution; do not contact the krit daemon even if a socket is reachable.")
	g.DaemonSocket = fs.String("daemon-socket", "", "Override the krit daemon socket path (default <repoRoot>/.krit/daemon.sock, or a short per-user temp path when that exceeds the unix socket length limit).")
}
