package firchecks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/scanner"
)

// splitWait bounds every wait in these tests, so an order the test rules out
// fails instead of hanging.
const splitWait = 5 * time.Second

func allowConcurrentSplit(bool) (bool, string) { return true, "test" }

func denyConcurrentSplit(bool) (bool, string) { return false, "test" }

// gatingSplitter returns a settings splitter whose group sessions make the
// test file authoritative and gate the androidTest file on a missing opt-in,
// and closes called when first invoked.
func gatingSplitter(t *testing.T, p *verdictProject, called chan struct{}) SettingsSplitter {
	var once sync.Once
	return func(_ context.Context, _ string, _ []string, request []byte) ([]byte, []string, error) {
		once.Do(func() { close(called) })
		var req struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(request, &req); err != nil {
			t.Error(err)
		}
		finding := p.fir(isolateTestFile, "Dispatchers.IO", verdictRule)
		resp, _ := json.Marshal(map[string]any{
			"id":    req.ID,
			"rules": []string{verdictRule},
			"findings": []FirFinding{{Path: finding.File, Line: finding.Line, Col: finding.Col,
				StartByte: finding.StartByte, EndByte: finding.EndByte, Rule: verdictRule, Message: finding.Message, Confidence: 1}},
			"errorFiles": map[string]string{
				p.abs(isolateAndroidFile): "This declaration needs opt-in. Its usage must be marked with '@x.Exp' or '@OptIn(x.Exp::class)'",
				p.abs(isolateMainFile):    "Unresolved reference 'x'.",
			},
		})
		return resp, []string{p.abs(isolateAndroidFile), p.abs(isolateMainFile), p.abs(isolateTestFile)}, nil
	}
}

func gatedTestFileChecker(p *verdictProject) *FakeFirChecker {
	merged := NewFakeFirChecker()
	merged.Rules = []string{verdictRule}
	merged.ErrorFiles = map[string]string{p.abs(isolateTestFile): "'when' expression must be exhaustive."}
	return merged
}

// waitingChecker is a merged check that returns only once release is closed,
// or fails the test after splitWait.
type waitingChecker struct {
	t       *testing.T
	inner   FirChecker
	release <-chan struct{}
	err     error
}

func (c *waitingChecker) Check(files []string, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts) (*Result, error) {
	select {
	case <-c.release:
	case <-time.After(splitWait):
		c.t.Error("the merged check finished before the settings split started")
	}
	if c.err != nil {
		return nil, c.err
	}
	return c.inner.Check(files, sourceDirs, classpath, rules, configs, facts)
}

// With the gate open, the settings-group sessions start while the merged
// check still compiles, and the verdicts equal those of the serial order.
func TestPassRunsSettingsSplitAlongsideTheMergedCheck(t *testing.T) {
	p := isolationProject(t)

	serialCalled := make(chan struct{})
	serial := isolationOptions(p, gatedTestFileChecker(p), nil, nil)
	serial.SettingsSplitter = gatingSplitter(t, p, serialCalled)
	want := describe(RunPass(serial, isolationGoFindings(p)))

	called := make(chan struct{})
	opts := isolationOptions(p, &waitingChecker{t: t, inner: gatedTestFileChecker(p), release: called}, nil, nil)
	opts.SettingsSplitter = gatingSplitter(t, p, called)
	opts.SplitGate = allowConcurrentSplit
	tracker := perf.New(true)
	opts.Tracker = tracker
	got := describe(RunPass(opts, isolationGoFindings(p)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("concurrent split verdicts differ from the serial order\ngot:  %v\nwant: %v", got, want)
	}
	entry := findEntry(tracker.GetTimings(), "firSettingsSplit")
	if entry == nil || entry.Attributes["order"] != "concurrent" {
		t.Fatalf("firSettingsSplit perf entry %+v; want order=concurrent", entry)
	}
	if _, ok := entry.Metrics["waitMs"]; !ok {
		t.Fatalf("firSettingsSplit perf entry %+v lacks waitMs", entry)
	}
}

// With the gate closed, the split starts only after the merged check returned.
func TestPassKeepsSerialSettingsSplitWhenTheGateSaysNo(t *testing.T) {
	p := isolationProject(t)
	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}
	checker := &recordingChecker{inner: gatedTestFileChecker(p), done: func() { record("check") }}
	called := make(chan struct{})
	inner := gatingSplitter(t, p, called)
	var verbose strings.Builder
	opts := isolationOptions(p, checker, nil, &verbose)
	opts.SettingsSplitter = func(ctx context.Context, jar string, files []string, request []byte) ([]byte, []string, error) {
		record("split")
		return inner(ctx, jar, files, request)
	}
	opts.SplitGate = denyConcurrentSplit
	tracker := perf.New(true)
	opts.Tracker = tracker
	RunPass(opts, isolationGoFindings(p))
	if want := []string{"check", "split"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order %v; want %v", order, want)
	}
	if entry := findEntry(tracker.GetTimings(), "firSettingsSplit"); entry == nil || entry.Attributes["order"] != "serial" {
		t.Fatalf("firSettingsSplit perf entry %+v; want order=serial", entry)
	}
	if line := "verbose: FIR settings: group sessions run after the merged check (test)"; !strings.Contains(verbose.String(), line) {
		t.Fatalf("verbose output lacks %q:\n%s", line, verbose.String())
	}
}

type recordingChecker struct {
	inner FirChecker
	done  func()
}

func (c *recordingChecker) Check(files []string, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts) (*Result, error) {
	defer c.done()
	return c.inner.Check(files, sourceDirs, classpath, rules, configs, facts)
}

// cancelWatcher is a splitter that blocks until its context ends and reports
// whether it did within splitWait.
func cancelWatcher(started chan<- struct{}, cancelled chan<- bool) SettingsSplitter {
	return func(ctx context.Context, _ string, _ []string, _ []byte) ([]byte, []string, error) {
		close(started)
		select {
		case <-ctx.Done():
			cancelled <- true
			return nil, nil, ctx.Err()
		case <-time.After(splitWait):
			cancelled <- false
			return nil, nil, errors.New("not cancelled")
		}
	}
}

// A merged check that fails stops the early split's sessions.
func TestPassCancelsTheEarlySplitWhenTheMergedCheckFails(t *testing.T) {
	p := isolationProject(t)
	started, cancelled := make(chan struct{}), make(chan bool, 1)
	opts := isolationOptions(p, &waitingChecker{t: t, inner: gatedTestFileChecker(p), release: started, err: errors.New("merged check failed")}, nil, nil)
	opts.SettingsSplitter = cancelWatcher(started, cancelled)
	opts.SplitGate = allowConcurrentSplit
	pending := StartPass(context.Background(), opts)
	<-pending.Done()
	if !<-cancelled {
		t.Fatal("the early settings split was not cancelled after the merged check failed")
	}
}

// Cancelling the pass stops the early split's sessions.
func TestPassCancelStopsTheEarlySplit(t *testing.T) {
	p := isolationProject(t)
	started, cancelled := make(chan struct{}), make(chan bool, 1)
	release := make(chan struct{})
	opts := isolationOptions(p, &waitingChecker{t: t, inner: gatedTestFileChecker(p), release: release}, nil, nil)
	opts.SettingsSplitter = cancelWatcher(started, cancelled)
	opts.SplitGate = allowConcurrentSplit
	pending := StartPass(context.Background(), opts)
	select {
	case <-started:
	case <-time.After(splitWait):
		t.Fatal("the settings split did not start alongside the merged check")
	}
	pending.Cancel()
	if !<-cancelled {
		t.Fatal("cancelling the pass did not cancel the early settings split")
	}
	close(release)
	<-pending.Done()
}

// A source file added under a root while the early split ran is one its stats
// never covered, so the compilation fingerprint leaves its result unused.
func TestPassDiscardsAnEarlySplitWhenASourceWasAdded(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, true)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, nil, nil
	}
	p.opts.SplitGate = allowConcurrentSplit
	p.prefetched(t, verdictRule)
	if err := os.WriteFile(filepath.Join(p.src, "C.kt"), []byte("fun c() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := p.opts
	var verbose syncBuilder
	opts.Verbose, opts.VerboseOut = true, &verbose
	pending := StartPass(context.Background(), opts)
	<-pending.Done()
	if calls != 2 {
		t.Fatalf("splitter ran %d times; want the early split and a rerun over the added source", calls)
	}
	if line := "not used (a source changed since they started)"; !strings.Contains(verbose.String(), line) {
		t.Fatalf("verbose output lacks %q:\n%s", line, verbose.String())
	}
}

// A split the oracle's prefetch started for another request is cancelled, and
// the pass runs the split again with its own request.
func TestPassDiscardsAnEarlySplitForAnotherRequest(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, false)
	var mu sync.Mutex
	var requests [][]byte
	earlyCancelled := make(chan bool, 1)
	splitter := func(ctx context.Context, _ string, _ []string, request []byte) ([]byte, []string, error) {
		mu.Lock()
		requests = append(requests, request)
		first := len(requests) == 1
		mu.Unlock()
		if !first {
			return nil, nil, nil
		}
		select {
		case <-ctx.Done():
			earlyCancelled <- true
		case <-time.After(splitWait):
			earlyCancelled <- false
		}
		return nil, nil, ctx.Err()
	}
	p.opts.SettingsSplitter = splitter
	p.opts.SplitGate = allowConcurrentSplit
	p.prefetched(t, verdictRule)

	// The pass checks only A.kt: the prefetched response still answers it,
	// but the split request the prefetch sent named B.kt too.
	opts := p.opts
	opts.KotlinPaths = []string{p.a}
	var verbose syncBuilder
	opts.Verbose, opts.VerboseOut = true, &verbose
	pending := StartPass(context.Background(), opts)
	<-pending.Done()
	if line := "verbose: FIR settings: group sessions started alongside the merged check not used (their request differs from the pass's); rerunning them after it"; !strings.Contains(verbose.String(), line) {
		t.Fatalf("verbose output lacks %q:\n%s", line, verbose.String())
	}
	if !<-earlyCancelled {
		t.Fatal("the early split for another request was not cancelled")
	}
	if len(requests) != 2 {
		t.Fatalf("splitter ran %d times; want the early split and the pass's own", len(requests))
	}
	var req struct {
		Files []fileRef `json:"files"`
	}
	if err := json.Unmarshal(requests[1], &req); err != nil {
		t.Fatal(err)
	}
	if want := []fileRef{{Path: p.a}}; !reflect.DeepEqual(req.Files, want) {
		t.Fatalf("the pass's own split request names %v; want %v", req.Files, want)
	}
}

// The pass reuses the split the oracle's prefetch started for the same
// request instead of running it again.
func TestPassReusesTheEarlySplitForTheSameRequest(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, false)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, nil, nil
	}
	p.opts.SplitGate = allowConcurrentSplit
	p.prefetched(t, verdictRule)
	// The pass runs after parsing; the prefetch planned from the paths alone.
	opts := p.opts
	opts.ParsedFiles = []*scanner.File{{Path: p.a, Content: []byte("fun a() = run(Dispatchers.IO)\n")}, {Path: p.b, Content: []byte("fun b() {}\n")}}
	pending := StartPass(context.Background(), opts)
	<-pending.Done()
	if calls != 1 {
		t.Fatalf("splitter ran %d times; want once, started with the oracle's compile", calls)
	}
}

// Closing the prefetch stops a split no pass claimed.
func TestPrefetchCloseCancelsAnUnclaimedSplit(t *testing.T) {
	p := newPrefetchProject(t)
	started, cancelled := make(chan struct{}), make(chan bool, 1)
	p.opts.SettingsSplitter = cancelWatcher(started, cancelled)
	p.opts.SplitGate = allowConcurrentSplit
	prefetch := p.prefetched(t, verdictRule)
	select {
	case <-started:
	case <-time.After(splitWait):
		t.Fatal("the settings split did not start with the oracle's compile")
	}
	prefetch.Close()
	if !<-cancelled {
		t.Fatal("Close did not cancel the unclaimed settings split")
	}
}

func findEntry(entries []perf.TimingEntry, name string) *perf.TimingEntry {
	for i := range entries {
		if entries[i].Name == name {
			return &entries[i]
		}
		if found := findEntry(entries[i].Children, name); found != nil {
			return found
		}
	}
	return nil
}

// syncBuilder is a strings.Builder safe for the pass's goroutine and the test.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *syncBuilder) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncBuilder) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// incompleteFirst wraps splitter so its first run reports itself incomplete,
// as a run whose worker JVM died does, and counts the runs.
func incompleteFirst(splitter SettingsSplitter, calls *int, mu *sync.Mutex) SettingsSplitter {
	return func(ctx context.Context, jar string, files []string, request []byte) ([]byte, []string, error) {
		mu.Lock()
		*calls++
		first := *calls == 1
		mu.Unlock()
		data, rechecked, err := splitter(ctx, jar, files, request)
		if first && err == nil {
			// The finished sessions answered nothing.
			return nil, nil, fmt.Errorf("%w: 1 of 2 group sessions have no facts", ErrIncompleteSplit)
		}
		return data, rechecked, err
	}
}

// An early split that left sessions unanswered is not used: the pass runs the
// split again after the merged check, as the serial order would, and the
// verdicts equal the serial order's (#2130).
func TestPassRerunsAnIncompleteEarlySplit(t *testing.T) {
	p := isolationProject(t)
	serial := isolationOptions(p, gatedTestFileChecker(p), nil, nil)
	serial.SettingsSplitter = gatingSplitter(t, p, make(chan struct{}))
	want := describe(RunPass(serial, isolationGoFindings(p)))

	var mu sync.Mutex
	calls := 0
	opts := isolationOptions(p, gatedTestFileChecker(p), nil, nil)
	opts.SettingsSplitter = incompleteFirst(gatingSplitter(t, p, make(chan struct{})), &calls, &mu)
	opts.SplitGate = allowConcurrentSplit
	got := describe(RunPass(opts, isolationGoFindings(p)))
	if calls != 2 {
		t.Fatalf("splitter ran %d times; want the early split and the rerun", calls)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("verdicts after an incomplete early split differ from the serial order\ngot:  %v\nwant: %v", got, want)
	}
}

// The serial split still applies what an incomplete run answered, as before.
func TestSerialSplitAppliesAnIncompleteRun(t *testing.T) {
	p := isolationProject(t)
	complete := isolationOptions(p, gatedTestFileChecker(p), nil, nil)
	complete.SettingsSplitter = gatingSplitter(t, p, make(chan struct{}))
	want := describe(RunPass(complete, isolationGoFindings(p)))

	inner := gatingSplitter(t, p, make(chan struct{}))
	opts := isolationOptions(p, gatedTestFileChecker(p), nil, nil)
	opts.SettingsSplitter = func(ctx context.Context, jar string, files []string, request []byte) ([]byte, []string, error) {
		data, rechecked, err := inner(ctx, jar, files, request)
		if err != nil {
			return nil, nil, err
		}
		return data, rechecked, fmt.Errorf("%w: 1 of 2 group sessions have no facts", ErrIncompleteSplit)
	}
	if got := describe(RunPass(opts, isolationGoFindings(p))); !reflect.DeepEqual(got, want) {
		t.Fatalf("the serial split dropped an incomplete run's verdicts\ngot:  %v\nwant: %v", got, want)
	}
}

// A source edited while the early split ran leaves its result unused, as it
// leaves the prefetched check unused: the pass runs the split again (#2130).
func TestPassDiscardsAnEarlySplitWhenASourceChanged(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, true)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, nil, nil
	}
	p.opts.SplitGate = allowConcurrentSplit
	p.prefetched(t, verdictRule)
	if err := os.WriteFile(p.b, []byte("fun b() { /* edited during the scan */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := p.opts
	var verbose syncBuilder
	opts.Verbose, opts.VerboseOut = true, &verbose
	pending := StartPass(context.Background(), opts)
	<-pending.Done()
	if calls != 2 {
		t.Fatalf("splitter ran %d times; want the early split and a rerun over the edited source", calls)
	}
	if line := "not used (a source changed since they started)"; !strings.Contains(verbose.String(), line) {
		t.Fatalf("verbose output lacks %q:\n%s", line, verbose.String())
	}
}

// A pass that starts its own early split decides for the prefetch too, so a
// prepare that comes later starts no second split (#2130).
func TestPassStartedSplitStopsALaterPrepareFromStartingAnother(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, true)
	var mu sync.Mutex
	calls := 0
	p.opts.SettingsSplitter = func(context.Context, string, []string, []byte) ([]byte, []string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, nil, nil
	}
	p.opts.SplitGate = allowConcurrentSplit
	prefetch := NewPrefetch(p.opts)
	p.checker.Prefetch = prefetch
	pending := StartPass(context.Background(), p.opts)
	<-pending.Done()
	rider := prefetch.Rider(p.jar, []string{p.src}, []string{p.jar}, CompileTarget{})
	if _, deliver := rider.Prepare(); deliver != nil {
		deliver(p.response(verdictRule))
	}
	prefetch.Close()
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("splitter ran %d times; want only the pass's own early split", calls)
	}
}

// The gate sizes the merged check from the JVM it runs on: the oracle's when
// the prefetch starts the split with the oracle's compile, krit-fir's own
// when the pass starts it.
func TestSplitGateKnowsWhichJVMTheMergedCheckRunsOn(t *testing.T) {
	for _, viaPrefetch := range []bool{true, false} {
		p := newPrefetchProject(t)
		stubMisses(t, !viaPrefetch)
		var mu sync.Mutex
		var asked []bool
		p.opts.SettingsSplitter = func(context.Context, string, []string, []byte) ([]byte, []string, error) { return nil, nil, nil }
		p.opts.SplitGate = func(onOracle bool) (bool, string) {
			mu.Lock()
			asked = append(asked, onOracle)
			mu.Unlock()
			return true, "test"
		}
		if viaPrefetch {
			p.prefetched(t, verdictRule)
		}
		pending := StartPass(context.Background(), p.opts)
		<-pending.Done()
		if want := []bool{viaPrefetch}; !reflect.DeepEqual(asked, want) {
			t.Errorf("via prefetch %v: gate asked with onOracle %v; want %v", viaPrefetch, asked, want)
		}
	}
}

// SettingsSplitRequest is the request the pass's split sends.
func TestSettingsSplitRequestIsThePassRequest(t *testing.T) {
	p := newPrefetchProject(t)
	stubMisses(t, true)
	var got []byte
	p.opts.SettingsSplitter = func(_ context.Context, _ string, _ []string, request []byte) ([]byte, []string, error) {
		got = request
		return nil, nil, nil
	}
	pending := StartPass(context.Background(), p.opts)
	<-pending.Done()
	want, ok := SettingsSplitRequest(p.opts)
	if !ok || !bytes.Equal(got, want) {
		t.Fatalf("SettingsSplitRequest = %s, %v; the pass sent %s", want, ok, got)
	}
}
