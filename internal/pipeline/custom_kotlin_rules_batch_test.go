package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/scanner"
)

// fakePluginHost records the custom-rule requests a run sends. Every file gets
// one finding; a file named in throwOn gets a rule error instead.
type fakePluginHost struct {
	noBatch     bool
	loseOnBatch int // the 1-based batch whose first try answers "session lost"
	throwOn     map[string]bool
	failOn      string // a file whose request fails as if the daemon died

	opened     []oracle.PluginSessionRequest
	closed     []string
	batches    [][]string
	perFile    []string
	threads    []int
	batchCalls int
}

func (f *fakePluginHost) OpenPluginSession(req oracle.PluginSessionRequest) (string, error) {
	if f.noBatch {
		return "", oracle.ErrPluginBatchUnsupported
	}
	f.opened = append(f.opened, req)
	return fmt.Sprintf("s%d", len(f.opened)), nil
}

func (f *fakePluginHost) AnalyzePluginFiles(sessionID string, files []oracle.PluginSourceFile, threads int) (oracle.AnalyzePluginFilesResult, error) {
	f.batchCalls++
	f.threads = append(f.threads, threads)
	if f.batchCalls == f.loseOnBatch {
		return oracle.AnalyzePluginFilesResult{}, fmt.Errorf("%w: daemon error: Unknown plugin session: %s", oracle.ErrPluginSessionLost, sessionID)
	}
	paths := make([]string, len(files))
	var out oracle.AnalyzePluginFilesResult
	for i, file := range files {
		paths[i] = file.Path
		if file.Path == f.failOn {
			return oracle.AnalyzePluginFilesResult{}, errors.New("read from daemon: EOF")
		}
		if f.throwOn[file.Path] {
			if out.RuleErrors == nil {
				out.RuleErrors = map[string]map[string]string{}
			}
			out.RuleErrors[file.Path] = map[string]string{"Team/Picky": "boom"}
			continue
		}
		out.Findings = append(out.Findings, oracle.PluginFinding{File: file.Path, Line: 1, Column: 1, RuleID: "Team/Picky", RuleSet: "team"})
	}
	f.batches = append(f.batches, paths)
	return out, nil
}

func (f *fakePluginHost) ClosePluginSession(sessionID string) error {
	f.closed = append(f.closed, sessionID)
	return nil
}

func (f *fakePluginHost) AnalyzePluginFile(_ []string, path string, _ []byte, _ []string, _ map[string]map[string]interface{},
	_ *oracle.PluginGradleProfile, _ *oracle.PluginManifestProfile, _ *oracle.PluginResourcesProfile,
	_ *oracle.PluginModulesProfile, _ *oracle.PluginCrossFileProfile) (oracle.AnalyzePluginFileResult, error) {
	f.perFile = append(f.perFile, path)
	if path == f.failOn {
		return oracle.AnalyzePluginFileResult{}, errors.New("read from daemon: EOF")
	}
	if f.throwOn[path] {
		return oracle.AnalyzePluginFileResult{Errors: map[string]string{"Team/Picky": "boom"}}, nil
	}
	return oracle.AnalyzePluginFileResult{Findings: []oracle.PluginFinding{{File: path, Line: 1, Column: 1, RuleID: "Team/Picky"}}}, nil
}

func pluginTestFiles(n int) []*scanner.File {
	files := make([]*scanner.File, n)
	for i := range files {
		files[i] = &scanner.File{Path: fmt.Sprintf("src/F%02d.kt", i), Content: []byte("fun f() {}")}
	}
	return files
}

func pluginTestRequest() oracle.PluginSessionRequest {
	return oracle.PluginSessionRequest{
		Jars:     []string{"rules.jar"},
		RuleIDs:  []string{"Team/Picky"},
		Payloads: oracle.PluginPayloads{CrossFile: &oracle.PluginCrossFileProfile{Declarations: []string{"a.B|class|B.kt|1|public"}}},
	}
}

func findingFiles(findings []oracle.PluginFinding) []string {
	out := make([]string, len(findings))
	for i, f := range findings {
		out[i] = f.File
	}
	return out
}

func filePaths(files []*scanner.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

func TestRunPluginRulesSplitsFilesIntoBatchesAndUploadsPayloadsOnce(t *testing.T) {
	host := &fakePluginHost{}
	files := pluginTestFiles(7)

	run, err := runPluginRules(context.Background(), host, nil, pluginTestRequest(), files, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(host.batches); got != 3 {
		t.Errorf("batches = %d, want ceil(7/3) = 3", got)
	}
	if got := len(host.opened); got != 1 || run.payloadUploads != 1 {
		t.Errorf("sessions opened = %d, payloadUploads = %d, want 1 and 1", got, run.payloadUploads)
	}
	if host.opened[0].Payloads.CrossFile == nil {
		t.Error("session did not carry the cross-file payload")
	}
	if !reflect.DeepEqual(host.closed, []string{"s1"}) {
		t.Errorf("closed = %v, want [s1]", host.closed)
	}
	if got, want := findingFiles(run.findings), filePaths(files); !reflect.DeepEqual(got, want) {
		t.Errorf("finding order = %v, want file order %v", got, want)
	}
	if len(host.perFile) != 0 {
		t.Errorf("per-file requests = %v, want none on a batch-capable host", host.perFile)
	}
}

func TestRunPluginRulesRecordsARuleErrorAndKeepsOtherFiles(t *testing.T) {
	host := &fakePluginHost{throwOn: map[string]bool{"src/F01.kt": true}}
	files := pluginTestFiles(4)

	run, err := runPluginRules(context.Background(), host, nil, pluginTestRequest(), files, 2, 2)
	if err != nil {
		t.Fatalf("a rule error must not fail the run: %v", err)
	}
	if got, want := findingFiles(run.findings), []string{"src/F00.kt", "src/F02.kt", "src/F03.kt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %v, want %v", got, want)
	}
	want := []pluginFileError{{File: "src/F01.kt", Rule: "Team/Picky", Message: "boom"}}
	if !reflect.DeepEqual(run.errors, want) {
		t.Errorf("errors = %+v, want %+v", run.errors, want)
	}
}

func TestRunPluginRulesFailsTheRunWhenTheDaemonDies(t *testing.T) {
	for name, host := range map[string]*fakePluginHost{
		"batch":    {failOn: "src/F02.kt"},
		"per file": {noBatch: true, failOn: "src/F02.kt"},
	} {
		_, err := runPluginRules(context.Background(), host, nil, pluginTestRequest(), pluginTestFiles(4), 2, 2)
		if err == nil || !strings.Contains(err.Error(), "EOF") {
			t.Errorf("%s: err = %v, want the transport failure", name, err)
		}
	}
}

func TestRunPluginRulesFallsBackToPerFileRequestsOnAnOlderHost(t *testing.T) {
	host := &fakePluginHost{noBatch: true, throwOn: map[string]bool{"src/F00.kt": true}}
	warn := &bytes.Buffer{}
	files := pluginTestFiles(3)

	run, err := runPluginRules(context.Background(), host, &diag.Reporter{Warning: warn}, pluginTestRequest(), files, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(host.perFile, filePaths(files)) {
		t.Errorf("per-file requests = %v, want %v", host.perFile, filePaths(files))
	}
	if run.batched {
		t.Error("run.batched = true on the per-file path")
	}
	if got := strings.Count(warn.String(), "does not support batched custom rules"); got != 1 {
		t.Errorf("fallback warnings = %d, want 1:\n%s", got, warn)
	}
	if got, want := findingFiles(run.findings), []string{"src/F01.kt", "src/F02.kt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %v, want %v", got, want)
	}
	if len(run.errors) != 1 || run.errors[0].File != "src/F00.kt" {
		t.Errorf("errors = %+v, want one for src/F00.kt", run.errors)
	}
}

func TestRunPluginRulesReuploadsALostSessionOnce(t *testing.T) {
	host := &fakePluginHost{loseOnBatch: 2}
	files := pluginTestFiles(6)

	run, err := runPluginRules(context.Background(), host, nil, pluginTestRequest(), files, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(host.opened) != 2 || run.payloadUploads != 2 {
		t.Errorf("sessions opened = %d, payloadUploads = %d, want 2 and 2", len(host.opened), run.payloadUploads)
	}
	if got, want := findingFiles(run.findings), filePaths(files); !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(host.closed, []string{"s2"}) {
		t.Errorf("closed = %v, want the reopened session s2", host.closed)
	}
}

func TestRunPluginRulesFailsWhenTheSessionIsLostTwice(t *testing.T) {
	// The retry (call 2) succeeds; call 3, the next batch's, loses the session again.
	lost := &lossyPluginHost{fakePluginHost: &fakePluginHost{}, loseOn: map[int]bool{1: true, 3: true}}
	_, err := runPluginRules(context.Background(), lost, nil, pluginTestRequest(), pluginTestFiles(4), 2, 2)
	if !errors.Is(err, oracle.ErrPluginSessionLost) {
		t.Fatalf("err = %v, want ErrPluginSessionLost", err)
	}
}

// lossyPluginHost answers "session lost" on the listed batch calls.
type lossyPluginHost struct {
	*fakePluginHost
	loseOn map[int]bool
	calls  int
}

func (l *lossyPluginHost) AnalyzePluginFiles(sessionID string, files []oracle.PluginSourceFile, threads int) (oracle.AnalyzePluginFilesResult, error) {
	l.calls++
	if l.loseOn[l.calls] {
		return oracle.AnalyzePluginFilesResult{}, oracle.ErrPluginSessionLost
	}
	return l.fakePluginHost.AnalyzePluginFiles(sessionID, files, threads)
}

func TestReportPluginFileErrorsCapsTheList(t *testing.T) {
	warn := &bytes.Buffer{}
	errs := make([]pluginFileError, maxReportedPluginErrors+3)
	for i := range errs {
		errs[i] = pluginFileError{File: fmt.Sprintf("F%d.kt", i), Rule: "R", Message: "boom"}
	}
	errs[0].Rule = ""
	reportPluginFileErrors(&diag.Reporter{Warning: warn}, errs)
	out := warn.String()
	if !strings.Contains(out, "custom rules could not check F0.kt: boom") {
		t.Errorf("missing whole-file error line:\n%s", out)
	}
	if !strings.Contains(out, "custom rule R failed on F1.kt: boom") {
		t.Errorf("missing rule error line:\n%s", out)
	}
	if !strings.Contains(out, "... and 3 more custom rule errors") {
		t.Errorf("missing overflow line:\n%s", out)
	}
}

func TestRecordPluginPerfShowsOnePayloadUpload(t *testing.T) {
	tracker := perf.New(true)
	recordPluginPerf(tracker, pluginRun{batched: true, requests: 3, payloadUploads: 1}, 7, 0)
	entries := tracker.GetTimings()
	if len(entries) != 1 || entries[0].Name != "kotlinCustomRules" {
		t.Fatalf("entries = %+v, want one kotlinCustomRules entry", entries)
	}
	if got := entries[0].Metrics["payloadUploads"]; got != 1 {
		t.Errorf("payloadUploads = %d, want 1", got)
	}
	if got := entries[0].Attributes["mode"]; got != "batch" {
		t.Errorf("mode = %q, want batch", got)
	}
}

func TestPluginBatchThreadsIsTheCapOrTheCPUCount(t *testing.T) {
	cases := []struct {
		cpus int
		want int
	}{
		{cpus: 1, want: 1},
		{cpus: 2, want: 2},
		{cpus: maxPluginBatchThreads, want: maxPluginBatchThreads},
		{cpus: 64, want: maxPluginBatchThreads},
	}
	for _, c := range cases {
		if got := pluginBatchThreadsFor("", c.cpus); got != c.want {
			t.Errorf("pluginBatchThreadsFor(\"\", %d) = %d, want %d", c.cpus, got, c.want)
		}
	}
	if maxPluginBatchThreads < 2 {
		t.Errorf("maxPluginBatchThreads = %d; custom rules run in parallel by default", maxPluginBatchThreads)
	}
}

func TestPluginBatchThreadsEnvOverride(t *testing.T) {
	for override, want := range map[string]int{"1": 1, " 1 ": 1, "8": 8, "0": maxPluginBatchThreads, "-2": maxPluginBatchThreads, "many": maxPluginBatchThreads} {
		if got := pluginBatchThreadsFor(override, 64); got != want {
			t.Errorf("pluginBatchThreadsFor(%q, 64) = %d, want %d", override, got, want)
		}
	}
	t.Setenv(pluginThreadsEnv, "1")
	if got := pluginBatchThreads(); got != 1 {
		t.Errorf("pluginBatchThreads() with %s=1 = %d, want 1", pluginThreadsEnv, got)
	}
}

func TestRunPluginRulesSendsTheThreadCountWithEveryBatch(t *testing.T) {
	host := &fakePluginHost{}
	if _, err := runPluginRules(context.Background(), host, nil, pluginTestRequest(), pluginTestFiles(5), 2, 3); err != nil {
		t.Fatal(err)
	}
	if want := []int{3, 3, 3}; !reflect.DeepEqual(host.threads, want) {
		t.Errorf("threads sent = %v, want %v", host.threads, want)
	}
}
