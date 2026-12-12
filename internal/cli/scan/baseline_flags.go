package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// baselineFlags are the scan flags that read, write or audit a baseline of
// known findings. A new baseline flag adds its field and registration here;
// when a delegated scan must honour it, it also adds the field to
// daemon.BaselineOptions and daemonOptions copies it (#2198).
type baselineFlags struct {
	Baseline       *string
	CreateBaseline *string
	BaselineAudit  *bool
}

func (g *baselineFlags) register(fs *flag.FlagSet) {
	g.Baseline = fs.String("baseline", "", "Baseline file to suppress known issues (XML or JSON)")
	g.CreateBaseline = fs.String("create-baseline", "", "Create a baseline file from current findings")
	g.BaselineAudit = fs.Bool("baseline-audit", false, "Audit a baseline file for dead entries and removed rules, then exit")
}

// daemonOptions is the baseline part of a delegated scan's analyze-project
// request. --create-baseline short-circuits before baseline filtering in
// process (applyBaselinesAndDiff), so the request then carries no baseline
// path: the daemon drops it too, and leaving it empty keeps the intent
// explicit. The CLI writes the baseline file itself from the returned IDs.
func (g *baselineFlags) daemonOptions() daemon.BaselineOptions {
	opts := daemon.BaselineOptions{CreateBaseline: *g.CreateBaseline != ""}
	if !opts.CreateBaseline {
		opts.BaselinePath = *g.Baseline
	}
	return opts
}
