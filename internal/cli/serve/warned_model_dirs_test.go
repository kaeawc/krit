package serve

import (
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/daemon"
)

// A --fir scan's preflight warned about the models it read: an explicit --gradle-model, or none with
// --no-gradle-model; a scan without --fir warned about none (#2131).
func TestWarnedModelDirsFollowTheFIRPreflight(t *testing.T) {
	if got := warnedModelDirs(daemon.AnalyzeProjectArgs{}, nil, t.TempDir()); got != nil {
		t.Fatalf("without --fir: %v, want none", got)
	}
	explicit := daemon.AnalyzeProjectArgs{Fir: true, GradleModel: "/models/alt"}
	if got := warnedModelDirs(explicit, nil, t.TempDir()); !slices.Equal(got, []string{"/models/alt"}) {
		t.Fatalf("explicit model: %v", got)
	}
	if got := warnedModelDirs(daemon.AnalyzeProjectArgs{Fir: true, NoGradleModel: true}, nil, t.TempDir()); len(got) != 0 {
		t.Fatalf("--no-gradle-model: %v, want none", got)
	}
}
