package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// firFlags are the scan flags of the FIR checker pass: whether it runs, how,
// which custom-rule jars it loads and how its degraded or partial runs are
// reported. A new FIR flag adds its field and registration here; when a
// delegated scan must honour it, it also adds the field to daemon.FIROptions
// and daemonOptions copies it (#2198).
type firFlags struct {
	Fir            *bool
	NoFir          *bool
	NoFirDaemon    *bool
	FailOnDegraded *bool
	MinFirCoverage *float64
	KeepUnverified *bool
	CustomRuleJars *string
}

func (g *firFlags) register(fs *flag.FlagSet) {
	g.CustomRuleJars = fs.String("custom-rule-jars", "", "Comma-separated Kotlin custom-rule jars to load through the krit-fir daemon (experimental)")
	g.Fir = fs.Bool("fir", true, "Enable FIR checker pass (krit-fir JVM subprocess; default on)")
	g.NoFir = fs.Bool("no-fir", false, "Disable the default-on FIR checker pass")
	g.FailOnDegraded = fs.Bool("fail-on-degraded", false, "Exit 2 when the FIR pass is unavailable or fails instead of falling back to Go rules with a warning")
	g.KeepUnverified = fs.Bool("keep-unverified", false, "With --fir, report the Go findings of FIR-required rules (fir.requireAuthoritativeRules) in files FIR could not compile instead of withholding them, marked unverified (JSON \"verification\", SARIF properties.unverified) with their confidence halved")
	g.MinFirCoverage = fs.Float64("min-fir-coverage", 0, "Exit 2, like --fail-on-degraded, when FIR analyzed less than this share (0-1) of the files it checked, e.g. 0.8; a scan whose FIR pass did not run fails too")
	g.NoFirDaemon = fs.Bool("no-fir-daemon", false, "Run the FIR checker and type-oracle cache misses one-shot; with --no-daemon, no krit-fir daemon outlives the scan (useful for hermetic CI runners)")
}

// daemonOptions is the FIR part of a delegated scan's analyze-project
// request. --no-fir wins over --fir.
func (g *firFlags) daemonOptions() daemon.FIROptions {
	return daemon.FIROptions{
		Fir:            *g.Fir && !*g.NoFir,
		NoFir:          *g.NoFir || !*g.Fir,
		NoFirDaemon:    *g.NoFirDaemon,
		CustomRuleJars: parseCustomRuleJars(*g.CustomRuleJars),
	}
}
