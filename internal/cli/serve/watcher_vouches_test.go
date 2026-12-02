package serve

import "testing"

// An edit made while the previous analyze read the tree, before the initial walk had registered a watch on its
// directory, reaches neither that run's snapshot nor the dirty set. The run after a scan that overlapped the
// walk therefore validates every file, and the one after that trusts the watcher (#1862).
func TestWatcherVouchesOnlyAfterARunThatBeganCovered(t *testing.T) {
	state := &daemonState{}
	covered := false
	state.setWatcherCovers(func() bool { return covered })

	steps := []struct {
		name    string
		covered bool
		want    bool
	}{
		{"first scan while the walk is running", false, false},
		{"walk finished, previous scan overlapped it", true, false},
		{"previous scan began covered", true, true},
		{"previous scan began covered, still covered", true, true},
		{"watcher lost its coverage", false, false},
		{"coverage back, previous scan was uncovered", true, false},
		{"covered again", true, true},
	}
	for _, step := range steps {
		covered = step.covered
		if got := state.watcherVouchesForRun(); got != step.want {
			t.Fatalf("%s: vouches = %t, want %t", step.name, got, step.want)
		}
	}
}

// A daemonState driven without a watcher (tests, embedders) has none to wait for.
func TestWatcherVouchesWithoutAWatcher(t *testing.T) {
	if !(&daemonState{}).watcherVouchesForRun() {
		t.Fatal("a daemon state with no watcher configured should trust its dirty set")
	}
}
