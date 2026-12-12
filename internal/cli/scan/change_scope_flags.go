package scan

import "flag"

// changeScopeFlags are the scan flags that limit a scan to what changed since
// a git ref: --diff, --delta, their PR mode and the base-ref scan's file list.
// A new change-scoped flag adds its field and registration here (#2198).
type changeScopeFlags struct {
	Diff     *string
	NoPRMode *bool
	Delta    *string
	PRFiles  *string
}

func (g *changeScopeFlags) register(fs *flag.FlagSet) {
	g.Diff = fs.String("diff", "", "Only report findings in files changed since git ref (e.g., HEAD~1, main, origin/main)")
	g.NoPRMode = fs.Bool("no-pr-mode", false, "With --diff or --delta, run FIR and the type oracle over the whole repository instead of compiling only the modules of the changed files (PR mode)")
	g.Delta = fs.String("delta", "", "Only fail/report findings newly introduced since git ref (e.g., main, origin/main)")
	g.PRFiles = fs.String("pr-files", "", "Internal (--delta's base-ref scan): run PR mode over the absolute paths listed one per line in FILE")
}
