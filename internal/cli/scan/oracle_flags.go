package scan

import (
	"flag"
	"path/filepath"

	"github.com/kaeawc/krit/internal/daemon"
)

// oracleFlags are the scan flags of the krit-fir type oracle: whether it
// runs, its backend, cache, daemon and input filter, and the verbs that load
// or dump its facts. A new type-oracle flag adds its field and registration
// here; when a delegated scan must honour it, it also adds the field to
// daemon.OracleOptions and daemonOptions copies it (#2198).
type oracleFlags struct {
	NoTypeInfer             *bool
	InputTypes              *string
	OutputTypes             *string
	DumpOracleDiagnostics   *bool
	NoTypeOracle            *bool
	OracleBackend           *string
	NoCacheOracle           *bool
	Daemon                  *bool
	NoOracleFilter          *bool
	OracleFilterFingerprint *bool
}

func (g *oracleFlags) register(fs *flag.FlagSet) {
	g.NoTypeInfer = fs.Bool("no-type-inference", false, "Deprecated alias of --no-type-oracle: turns off only the type oracle; source-level type inference still runs (#1973)")
	g.InputTypes = fs.String("input-types", "", "Load pre-built type oracle JSON (skip JVM invocation)")
	g.OutputTypes = fs.String("output-types", "", "Run the krit-fir type oracle and write oracle JSON to this path, then exit")
	g.DumpOracleDiagnostics = fs.Bool("dump-oracle-diagnostics", false, "Print retained Kotlin compiler diagnostics as JSON, then exit")
	g.NoTypeOracle = fs.Bool("no-type-oracle", false, "Skip the JVM type oracle entirely (faster, less precise); source-level type inference still runs")
	g.OracleBackend = fs.String("oracle-backend", "", "Type oracle backend; only 'fir' (krit-fir) is supported. Overrides the oracle.backend value in krit.yml.")
	g.NoCacheOracle = fs.Bool("no-cache-oracle", false, "Disable the on-disk incremental oracle cache (forces a full JVM run)")
	g.Daemon = fs.Bool("daemon", false, "Use long-lived krit-fir oracle daemon instead of one-shot invocation")
	g.NoOracleFilter = fs.Bool("no-oracle-filter", false, "Disable the rule-classification oracle filter (feeds every file to the type oracle, matching the pre-filter baseline; used to validate findings-equivalence). Runs in-process")
	g.OracleFilterFingerprint = fs.Bool("oracle-filter-fingerprint", false, "Compute the oracle filter input-set fingerprint for the given paths and print JSON to stdout; exits without running rules. Used by the CI drift gate.")
}

// daemonOptions is the type-oracle part of a delegated scan's analyze-project
// request.
func (g *oracleFlags) daemonOptions() daemon.OracleOptions {
	// Resolve --input-types to an absolute path before forwarding:
	// the daemon process has its own CWD (the project root) and a
	// caller-relative path would resolve elsewhere. filepath.Abs
	// only fails when CWD is unreadable; in that case forward the
	// raw value so the daemon can return a clean "open" error rather
	// than silently swallowing the flag.
	inputTypesPath := *g.InputTypes
	if inputTypesPath != "" {
		if abs, err := filepath.Abs(inputTypesPath); err == nil {
			inputTypesPath = abs
		}
	}
	return daemon.OracleOptions{
		InputTypesPath: inputTypesPath,
		OracleBackend:  *g.OracleBackend,
		NoTypeOracle:   *g.NoTypeOracle,
		NoCacheOracle:  *g.NoCacheOracle,
	}
}
