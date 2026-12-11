package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// profileFlags are the scan flags that time or profile a scan. A new one
// adds its field and registration here and, when a delegated scan must honour
// it, its daemon.ProfileOptions field (#2198).
type profileFlags struct {
	Perf            *bool
	PerfRules       *bool
	CPUProfile      *string
	MemProfile      *string
	ProfileDispatch *bool
}

func (g *profileFlags) register(fs *flag.FlagSet) {
	g.Perf = fs.Bool("perf", false, "Include performance timing in output")
	g.PerfRules = fs.Bool("perf-rules", false, "Include per-rule execution ranking in JSON output and stderr table (implies --perf)")
	g.CPUProfile = fs.String("cpuprofile", "", "Write CPU profile to file (in daemon mode profiles the daemon process; pair with --no-daemon to profile the short-lived CLI)")
	g.MemProfile = fs.String("memprofile", "", "Write memory profile to file (in daemon mode profiles the daemon process; pair with --no-daemon to profile the short-lived CLI)")
	g.ProfileDispatch = fs.Bool("profile-dispatch", false, "Debug: emit per-file dispatch timing distribution to stderr (works in both daemon and in-process modes)")
}

// daemonOptions is the profiling part of a delegated scan's analyze-project
// request. Profile paths are sent absolute so the daemon writes them where
// the caller asked, whatever its own working directory.
func (g *profileFlags) daemonOptions() daemon.ProfileOptions {
	return daemon.ProfileOptions{
		ShowPerf:        *g.Perf || *g.PerfRules,
		PerfRules:       *g.PerfRules,
		ProfileDispatch: *g.ProfileDispatch,
		CPUProfilePath:  absoluteProfilePath(*g.CPUProfile),
		MemProfilePath:  absoluteProfilePath(*g.MemProfile),
	}
}
