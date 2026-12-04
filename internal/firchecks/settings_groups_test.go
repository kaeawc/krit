package firchecks

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/kaeawc/krit/internal/perf"
)

// countingSplitter counts the settings-group rechecks it runs.
func countingSplitter(mu *sync.Mutex, calls *int) SettingsSplitter {
	return func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		mu.Lock()
		*calls++
		mu.Unlock()
		return nil, nil, nil
	}
}

// A check the settings-group shards answered (KRIT_MODULE_SHARDS=groups)
// checked every file with its own group's settings, so the pass reuses it
// without compiling, starts no settings split alongside it and runs none
// after it (#2130).
func TestPassRunsNoSettingsSplitAfterTheGroupShards(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, false)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = countingSplitter(&mu, &calls)
	p.opts.SplitGate = allowConcurrentSplit
	var verbose strings.Builder
	p.opts.Verbose, p.opts.VerboseOut = true, &verbose
	tracker := perf.New(true)
	p.opts.Tracker = tracker
	prefetch := NewPrefetch(p.opts)
	p.checker.Prefetch = prefetch
	rider := prefetch.Rider(p.jar, []string{p.src}, []string{p.jar}, CompileTarget{})
	request, deliver := rider.PrepareGroups()
	if request == nil || deliver == nil {
		t.Fatal("PrepareGroups prepared no request")
	}
	deliver(p.response(verdictRule))

	got := RunPass(p.opts, nil)
	prefetch.Close()
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 {
		t.Fatalf("settings split ran %d times; want none after the group shards", calls)
	}
	if len(got) != 1 || got[0].Rule != verdictRule {
		t.Fatalf("findings %v; want the group shards' %s finding", got, verdictRule)
	}
	entry := findEntry(tracker.GetTimings(), "firSettingsSplit")
	if entry == nil || entry.Attributes["order"] != "groupShards" || entry.Metrics["rechecked"] != 0 {
		t.Fatalf("firSettingsSplit perf entry %+v; want order=groupShards, rechecked 0", entry)
	}
	if line := "verbose: FIR settings: no recheck: the settings-group shards checked every file with its own group's settings"; !strings.Contains(verbose.String(), line) {
		t.Fatalf("verbose output lacks %q:\n%s", line, verbose.String())
	}
}

// When the group shards do not apply, nothing was delivered, and the
// whole-repository compile's rider runs the settings split as before.
func TestPassRunsTheSettingsSplitWhenTheGroupShardsFellBack(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, false)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = countingSplitter(&mu, &calls)
	p.opts.SplitGate = allowConcurrentSplit
	prefetch := NewPrefetch(p.opts)
	p.checker.Prefetch = prefetch
	rider := prefetch.Rider(p.jar, []string{p.src}, []string{p.jar}, CompileTarget{})
	if _, deliver := rider.PrepareGroups(); deliver == nil {
		t.Fatal("PrepareGroups prepared no request")
	}
	_, deliver := rider.Prepare()
	deliver(p.response(verdictRule))
	if _, ok := prefetch.groupsResponse(p.jar, CompileTarget{}, []string{p.a, p.b}, []string{p.src}, []string{p.jar}, []string{verdictRule}, nil, FileFacts{}); ok {
		t.Fatal("the whole-repository compile's response was taken for the group shards'")
	}

	RunPass(p.opts, nil)
	prefetch.Close()
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("settings split ran %d times; want once, alongside the whole-repository compile", calls)
	}
}
