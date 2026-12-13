package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// outputFlags are the scan flags that choose the report format and
// destination and shape which findings it reports and how. A new report or
// output flag adds its field and registration here; when a delegated scan
// must honour it, it also adds the field to daemon.ReportOptions and
// daemonOptions copies it (#2198).
type outputFlags struct {
	Format *string
	Report *string
	// Reports are the --report FORMAT=PATH files, all written from one run.
	Reports []reportTarget
	// skipPrimary is set when only --report FORMAT=PATH files were asked
	// for: stdout (or -o) then gets no report.
	skipPrimary      bool
	Output           *string
	Reproducible     *bool
	BasePath         *string
	AbsolutePaths    *bool
	MinConfidence    *float64
	WarningsAsErrors *bool
}

func (g *outputFlags) register(fs *flag.FlagSet) {
	g.Format = fs.String("f", "json", "Output format: json, plain, sarif, checkstyle (default json; plain when stdout is a terminal and no -o file is set)")
	fs.StringVar(g.Format, "format", "json", "Alias for -f")
	g.Report = new(string)
	fs.Var(&reportFlag{format: g.Report, targets: &g.Reports}, "report", "Report format: json, plain, sarif, checkstyle (alias for -f, takes precedence); or FORMAT=PATH, repeatable, to write each report file from the same analysis run (stdout then gets no report unless -f, --format or -o is given)")
	g.Reproducible = fs.Bool("reproducible", false, "Omit run-dependent JSON fields (durationMs is 0; no cache statistics or perf timings) so the same inputs give byte-identical output")
	g.Output = fs.String("o", "", "Write output to file")
	g.AbsolutePaths = fs.Bool("absolute-paths", false, "Report finding file paths as absolute (default: relative to --base-path, using forward slashes)")
	g.BasePath = fs.String("base-path", "", "Base path that reported file paths and baseline IDs are relative to (default: first scan path)")
	g.WarningsAsErrors = fs.Bool("warnings-as-errors", false, "Treat warnings as errors (exit code 1)")
	g.MinConfidence = fs.Float64("min-confidence", 0, "Minimum confidence (0.0-1.0) for findings to be reported; 0 keeps all. Rules that don't set confidence are treated as 0 and dropped when this flag is > 0.")
}

// daemonOptions is the report part of a delegated scan's analyze-project
// request. paths are the scan paths, the default --base-path.
func (g *outputFlags) daemonOptions(paths []string) daemon.ReportOptions {
	return daemon.ReportOptions{
		MinConfidence:    *g.MinConfidence,
		WarningsAsErrors: *g.WarningsAsErrors,
		BasePath:         resolveBasePath(*g.BasePath, paths),
		AbsolutePaths:    *g.AbsolutePaths,
	}
}
