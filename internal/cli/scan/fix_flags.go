package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/daemon"
)

// fixFlags are the scan flags that apply, preview or narrow auto-fixes. A new
// fix flag adds its field and registration here; when a delegated scan must
// honour it, it also adds the field to daemon.FixOptions and daemonOptions
// copies it (#2198).
type fixFlags struct {
	Fix            *bool
	FixSuffix      *string
	FixLevel       *string
	FixFindingID   *string
	DryRun         *bool
	FixBinary      *bool
	RemoveDeadCode *bool
}

func (g *fixFlags) register(fs *flag.FlagSet) {
	g.Fix = fs.Bool("fix", false, "Apply auto-fixes to files")
	g.FixSuffix = fs.String("fix-suffix", "", "Write fixed files with this suffix instead of editing in place (e.g., '.new')")
	g.FixLevel = fs.String("fix-level", "idiomatic", "Maximum fix level: cosmetic, idiomatic, semantic")
	g.FixFindingID = fs.String("finding-id", "", "With --fix: restrict fix application to a single finding id (<rule>:<file>:<line>:<col>)")
	g.DryRun = fs.Bool("dry-run", false, "Show what --fix would change without modifying files")
	g.FixBinary = fs.Bool("fix-binary", false, "Apply binary file fixes (image conversion, optimization, file operations)")
	g.RemoveDeadCode = fs.Bool("remove-dead-code", false, "Bulk-remove directly fixable dead code findings; pair with --dry-run to preview")
}

// daemonOptions is the fix part of a delegated scan's analyze-project
// request.
func (g *fixFlags) daemonOptions() daemon.FixOptions {
	return daemon.FixOptions{
		DryRun:   *g.DryRun,
		FixLevel: *g.FixLevel,
	}
}
