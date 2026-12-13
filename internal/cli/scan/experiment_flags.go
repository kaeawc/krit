package scan

import (
	"flag"
	"fmt"
	"io"

	"github.com/kaeawc/krit/internal/experiment"
)

// partitionDeprecatedExperiments splits names into those still active and
// those marked deprecated, in input order. Pure; callers inject
// experiment.IsDeprecated so the partitioning logic is unit-testable
// without depending on the live experiment catalog.
func partitionDeprecatedExperiments(names []string, isDeprecated func(string) bool) (kept, deprecated []string) {
	for _, name := range names {
		if isDeprecated(name) {
			deprecated = append(deprecated, name)
			continue
		}
		kept = append(kept, name)
	}
	return kept, deprecated
}

// applyExperimentFlags resolves the active experiment set for this run.
// User-enabled deprecated experiments produce a stderr-style warning
// (written to w) and are stripped before merging with defaults and
// user-disabled experiments. Calls experiment.SetCurrent on success.
func applyExperimentFlags(experimentCSV, experimentOffCSV string, w io.Writer) {
	userEnabled, deprecated := partitionDeprecatedExperiments(
		experiment.ParseCSV(experimentCSV),
		experiment.IsDeprecated,
	)
	for _, name := range deprecated {
		fmt.Fprintf(w, "warning: experiment %q is deprecated and will be ignored\n", name)
	}
	enabled := experiment.MergeEnabled(
		experiment.DefaultEnabled(),
		userEnabled,
		experiment.ParseCSV(experimentOffCSV),
	)
	experiment.SetCurrent(enabled)
}

// experimentFlags are the scan flags that pick, run, scaffold or retire experiment
// feature flags, including the experiment-matrix runs and their baseline
// cache. Experiments run in process, so none of them reaches a delegated
// scan's request. A new experiment flag adds its field and registration here
// (#2198).
type experimentFlags struct {
	Experiment               *string
	ExperimentOff            *string
	ListExperiments          *bool
	ExperimentCandidates     *string
	ExperimentIntent         *string
	ExperimentMatrix         *string
	ExperimentRuns           *int
	ExperimentTargets        *string
	PromoteExperiment        *string
	DeprecateExperiment      *string
	NewExperiment            *string
	NewExperimentDescription *string
	NewExperimentIntent      *string
	NewExperimentTargetRules *string
	NewExperimentWireFile    *string
	NoMatrixCache            *bool
	ClearMatrixCache         *bool
}

func (g *experimentFlags) register(fs *flag.FlagSet) {
	g.Experiment = fs.String("experiment", "", "Comma-separated experiment feature flags to enable. Runs in-process")
	g.ExperimentOff = fs.String("experiment-off", "", "Comma-separated experiment feature flags to disable. Runs in-process")
	g.ListExperiments = fs.Bool("list-experiments", false, "List available experiment feature flags")
	g.ExperimentCandidates = fs.String("experiment-candidates", "", "Comma-separated experiment flags used as matrix candidates")
	g.ExperimentIntent = fs.String("experiment-intent", "", "Filter experiment candidates by intent (e.g. performance, fp-reduction, correctness)")
	g.ExperimentMatrix = fs.String("experiment-matrix", "", "Run an experiment matrix: baseline,singles,pairs,cumulative or explicit cases separated by ';' and '+'")
	g.ExperimentRuns = fs.Int("experiment-runs", 3, "Number of runs per experiment-matrix case; findings are intersected across runs for run-to-run stability filtering (pass 1 to disable)")
	g.ExperimentTargets = fs.String("experiment-targets", "", "Comma-separated repo targets to run matrix cases against separately")
	g.PromoteExperiment = fs.String("promote-experiment", "", "Promote NAME in internal/experiment/experiment.go to Status: \"promoted\" (rewrite + go build; revert on failure)")
	g.DeprecateExperiment = fs.String("deprecate-experiment", "", "Mark NAME in internal/experiment/experiment.go as Status: \"deprecated\" (rewrite + go build; revert on failure)")
	g.NewExperiment = fs.String("new-experiment", "", "Scaffold a new experiment: kebab-case name to register in the catalog")
	g.NewExperimentDescription = fs.String("new-experiment-description", "", "Scaffold: human-readable description for the new experiment")
	g.NewExperimentIntent = fs.String("new-experiment-intent", "fp-reduction", "Scaffold: experiment intent (fp-reduction or performance)")
	g.NewExperimentTargetRules = fs.String("new-experiment-target-rules", "", "Scaffold: comma-separated target rule names the new experiment gates")
	g.NewExperimentWireFile = fs.String("new-experiment-wire-file", "", "Scaffold: rule file (relative to repo root) where the experiment guard will be wired")
	g.NoMatrixCache = fs.Bool("no-matrix-cache", false, "Disable the experiment-matrix baseline cache (no read, no write)")
	g.ClearMatrixCache = fs.Bool("clear-matrix-cache", false, "Delete the experiment-matrix baseline cache and exit")
}
