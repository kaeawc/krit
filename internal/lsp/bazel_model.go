package lsp

// bazel_model.go — tells the user when a Bazel workspace has no usable
// .krit/bazel-model (#2309). The server never runs Bazel; it names the export
// command and re-checks when a BUILD, MODULE.bazel, .bazelrc or model file changes.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

const bazelExportCommand = "bazel run @krit//:export_model -- //..."

// bazelWorkspaceMarkers make a directory a Bazel workspace root.
var bazelWorkspaceMarkers = []string{"MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel"}

// bazelWatchedNames are the files whose change can outdate the model.
var bazelWatchedNames = []string{"BUILD", "BUILD.bazel", "MODULE.bazel", ".bazelrc"}

// bazelModelGlob matches every file under a .krit/bazel-model directory.
const bazelModelGlob = "**/.krit/bazel-model/**"

func isBazelWorkspace(root string) bool {
	for _, name := range bazelWorkspaceMarkers {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// isBazelModelInput reports whether a changed path can alter the model check.
func isBazelModelInput(path string) bool {
	if slices.Contains(bazelWatchedNames, filepath.Base(path)) {
		return true
	}
	return strings.Contains(filepath.ToSlash(path), "/.krit/bazel-model/")
}

// bazelModelProblem describes what is wrong with the Bazel model of root, or
// returns "" when root is not a Bazel workspace, uses a Gradle model, or the
// model is fresh.
func bazelModelProblem(root string) string {
	if root == "" || !isBazelWorkspace(root) {
		return ""
	}
	dir := gradlemodel.Discover(root)
	if dir != "" && filepath.Base(dir) != "bazel-model" {
		return ""
	}
	if dir == "" {
		return fmt.Sprintf("krit: no Bazel model at %s; FIR diagnostics and library types are unavailable. Run `%s`.",
			filepath.Join(root, ".krit", "bazel-model"), bazelExportCommand)
	}
	model, _, err := gradlemodel.Load(dir)
	if err != nil {
		return fmt.Sprintf("krit: cannot read the Bazel model %s: %v. Run `%s`.", dir, err, bazelExportCommand)
	}
	_, missing := model.ClasspathWithMissing()
	if msg := scan.BazelModelMissingWarning(dir, missing); msg != "" {
		return "krit: " + strings.TrimPrefix(msg, "warning: ") + " (" + bazelExportCommand + ")"
	}
	return ""
}

// checkBazelModel sends one window/showMessage per change of the model's
// problem state, so an unchanged state never repeats and a fixed one that
// breaks again warns again.
func (s *Server) checkBazelModel() {
	root := uriToPath(s.rootURI)
	problem := bazelModelProblem(root)
	s.bazelMu.Lock()
	changed := problem != s.bazelProblem
	s.bazelProblem = problem
	s.bazelMu.Unlock()
	if !changed || problem == "" {
		return
	}
	s.logInfo("Bazel model problem at %s: %s", root, problem)
	s.sendNotification("window/showMessage", ShowMessageParams{Type: MessageTypeWarning, Message: problem})
}

// refreshBazelModel rebuilds the workspace indexer from the model's classpath
// and re-runs the check, after a BUILD or model file changed.
func (s *Server) refreshBazelModel() {
	root := uriToPath(s.rootURI)
	if !isBazelWorkspace(root) {
		return
	}
	s.logInfo("bazel inputs changed: reloading the model classpath")
	// configureWorkspaceIndexer re-reads the classpath from the model.
	s.configureWorkspaceIndexer()
	s.checkBazelModel()
}
