package scan

import (
	"flag"

	"github.com/kaeawc/krit/internal/cli/clishared"
	"github.com/kaeawc/krit/internal/daemon"
)

// modelFlags are the scan flags that point krit at an exported build model:
// the Gradle model, the Bazel module graph model, built project outputs and
// generated-source jars. A new build-model flag adds its field and
// registration here; when a delegated scan must honour it, it also adds the
// field to daemon.ModelOptions and daemonOptions copies it (#2198).
type modelFlags struct {
	GradleModel      *string
	NoGradleModel    *bool
	ModuleGraphModel *string
	// BaseModuleGraphModel is --base-module-graph-model: the base revision's
	// module graph model for --delta's base-ref scan.
	BaseModuleGraphModel *string
	GradleProjectOutputs *string
	// GeneratedSrcjars are --generated-srcjar archives: generated sources
	// compiled as FIR and oracle context and never reported on.
	GeneratedSrcjars *clishared.MultiString
}

func (g *modelFlags) register(fs *flag.FlagSet) {
	g.GradleModel = fs.String("gradle-model", "", "Read exported Gradle model from DIR (overrides --no-gradle-model)")
	g.NoGradleModel = fs.Bool("no-gradle-model", false, "Disable automatic Gradle model discovery")
	g.ModuleGraphModel = fs.String("module-graph-model", "", "Read the module graph of module-aware rules from FILE, a krit model of Bazel targets with their source files, deps and exports (krit_project_report writes it), instead of discovering modules from build files. Runs in-process")
	g.BaseModuleGraphModel = fs.String("base-module-graph-model", "", "With --delta and --module-graph-model, the base-ref scan reads its module graph from FILE, the model of the base revision's targets, instead of this checkout's, so a finding the change causes by removing a deps edge or moving files between targets is reported as new")
	g.GeneratedSrcjars = &clishared.MultiString{}
	fs.Var(g.GeneratedSrcjars, "generated-srcjar", "Generated-source jar (.srcjar, e.g. KSP, kapt, Wire, SQLDelight or view-binding output) compiled as FIR and type-oracle context, never reported on; repeatable")
	g.GradleProjectOutputs = fs.String("gradle-project-outputs", "", "Read built outputs of Gradle project dependencies from FILE (JSON, written by the Gradle plugin); those projects resolve from their outputs instead of being compiled from source")
}

// daemonOptions is the build-model part of a delegated scan's
// analyze-project request.
func (g *modelFlags) daemonOptions() daemon.ModelOptions {
	return daemon.ModelOptions{
		GradleModel:   *g.GradleModel,
		NoGradleModel: *g.NoGradleModel,
	}
}
