package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/scanner"
)

// defaultPluginBatchSize is how many files one analyzePluginFiles request
// carries. Large enough that the round trip is a small share of the work, small
// enough that a request stays a few MB.
const defaultPluginBatchSize = 200

// maxPluginBatchThreads caps how many files krit-fir checks at once inside one
// batch (#2141). Each thread holds one file's PSI tree and findings, a few MB at
// most, so the heap cost is small; 4 leaves CPUs for the oracle and the Go scan.
const maxPluginBatchThreads = 4

// pluginThreadsEnv overrides the per-batch thread count; 1 checks one file at a
// time, for rule authors debugging thread-safety.
const pluginThreadsEnv = "KRIT_CUSTOM_RULE_THREADS"

// maxReportedPluginErrors bounds the per-file error lines one scan prints.
const maxReportedPluginErrors = 20

// pluginBatchThreads is the per-batch thread count sent to krit-fir.
func pluginBatchThreads() int {
	return pluginBatchThreadsFor(os.Getenv(pluginThreadsEnv), runtime.NumCPU())
}

// pluginBatchThreadsFor is min(maxPluginBatchThreads, cpus), or the positive
// integer in override when one is set. krit-fir caps the count it accepts.
func pluginBatchThreadsFor(override string, cpus int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(override)); err == nil && n > 0 {
		return n
	}
	return max(1, min(maxPluginBatchThreads, cpus))
}

// pluginRuleHost is the part of the krit-fir daemon custom rules use.
// *oracle.Daemon implements it; tests use a fake.
type pluginRuleHost interface {
	OpenPluginSession(req oracle.PluginSessionRequest) (string, error)
	AnalyzePluginFiles(sessionID string, files []oracle.PluginSourceFile, threads int) (oracle.AnalyzePluginFilesResult, error)
	ClosePluginSession(sessionID string) error
	AnalyzePluginFile(jars []string, path string, source []byte, ruleIDs []string, ruleConfigs map[string]map[string]interface{},
		gradle *oracle.PluginGradleProfile, manifest *oracle.PluginManifestProfile, resources *oracle.PluginResourcesProfile,
		modules *oracle.PluginModulesProfile, crossFile *oracle.PluginCrossFileProfile) (oracle.AnalyzePluginFileResult, error)
}

// pluginFileError is one file a custom rule could not check. Rule is empty
// when the whole file failed (unreadable or unparsable).
type pluginFileError struct {
	File    string
	Rule    string
	Message string
}

// pluginRun is the outcome of running custom rules over a scan's files.
type pluginRun struct {
	findings []oracle.PluginFinding
	errors   []pluginFileError
	// batched is false when the daemon predates batched requests and each
	// file went through analyzeFile.
	batched        bool
	requests       int
	payloadUploads int
}

// runPluginRules runs the selected custom rules over files. It opens one
// session holding the payloads and sends the files in batches, and falls back
// to one analyzeFile request per file when krit-fir predates sessions. A rule
// that throws on a file is recorded and the other files still run; a failed
// request (the daemon died) fails the run.
func runPluginRules(ctx context.Context, host pluginRuleHost, reporter *diag.Reporter, req oracle.PluginSessionRequest, files []*scanner.File, batchSize, threads int) (pluginRun, error) {
	run, err := runPluginBatches(ctx, host, req, files, batchSize, threads)
	if errors.Is(err, oracle.ErrPluginBatchUnsupported) {
		reporter.Warnf("warning: krit-fir does not support batched custom rules; checking one file per request. Update krit-fir.jar to speed up custom rules.\n")
		run, err = runPluginFiles(ctx, host, req, files)
	}
	if err != nil {
		return pluginRun{}, err
	}
	sort.Slice(run.errors, func(i, j int) bool {
		a, b := run.errors[i], run.errors[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Rule < b.Rule
	})
	return run, nil
}

func runPluginBatches(ctx context.Context, host pluginRuleHost, req oracle.PluginSessionRequest, files []*scanner.File, batchSize, threads int) (pluginRun, error) {
	if batchSize <= 0 {
		batchSize = defaultPluginBatchSize
	}
	sessionID, err := host.OpenPluginSession(req)
	if err != nil {
		if errors.Is(err, oracle.ErrPluginBatchUnsupported) {
			return pluginRun{}, err
		}
		return pluginRun{}, fmt.Errorf("open Kotlin custom rule session: %w", err)
	}
	run := pluginRun{batched: true, payloadUploads: 1}
	// The deferred close reads the variable, so a reopened session is the one released.
	defer func() { _ = host.ClosePluginSession(sessionID) }()
	reopened := false
	for start := 0; start < len(files); start += batchSize {
		if err := ctx.Err(); err != nil {
			return pluginRun{}, err
		}
		batch := pluginSourceFiles(files[start:min(start+batchSize, len(files))])
		res, err := host.AnalyzePluginFiles(sessionID, batch, threads)
		run.requests++
		if errors.Is(err, oracle.ErrPluginSessionLost) && !reopened {
			// The daemon dropped the session (evicted or restarted): upload it once more.
			reopened = true
			sessionID, err = host.OpenPluginSession(req)
			if err == nil {
				run.payloadUploads++
				res, err = host.AnalyzePluginFiles(sessionID, batch, threads)
				run.requests++
			}
		}
		if err != nil {
			return pluginRun{}, fmt.Errorf("run Kotlin custom rules on %d files from %s: %w", len(batch), batch[0].Path, err)
		}
		run.findings = append(run.findings, res.Findings...)
		for file, msg := range res.FileErrors {
			run.errors = append(run.errors, pluginFileError{File: file, Message: msg})
		}
		for file, byRule := range res.RuleErrors {
			for rule, msg := range byRule {
				run.errors = append(run.errors, pluginFileError{File: file, Rule: rule, Message: msg})
			}
		}
	}
	return run, nil
}

// runPluginFiles is the path for a krit-fir that predates sessions: one
// analyzeFile request per file, each carrying the payloads.
func runPluginFiles(ctx context.Context, host pluginRuleHost, req oracle.PluginSessionRequest, files []*scanner.File) (pluginRun, error) {
	var run pluginRun
	p := req.Payloads
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return pluginRun{}, err
		}
		res, err := host.AnalyzePluginFile(req.Jars, file.Path, file.Content, req.RuleIDs, req.RuleConfigs,
			p.Gradle, p.Manifest, p.Resources, p.Modules, p.CrossFile)
		run.requests++
		run.payloadUploads++
		if err != nil {
			return pluginRun{}, fmt.Errorf("run Kotlin custom rules on %s: %w", file.Path, err)
		}
		run.findings = append(run.findings, res.Findings...)
		for rule, msg := range res.Errors {
			run.errors = append(run.errors, pluginFileError{File: file.Path, Rule: rule, Message: msg})
		}
	}
	return run, nil
}

func pluginSourceFiles(files []*scanner.File) []oracle.PluginSourceFile {
	out := make([]oracle.PluginSourceFile, len(files))
	for i, f := range files {
		out[i] = oracle.PluginSourceFile{Path: f.Path, Source: f.Content}
	}
	return out
}

// reportPluginFileErrors prints the files custom rules could not check, up to
// maxReportedPluginErrors lines.
func reportPluginFileErrors(reporter *diag.Reporter, errs []pluginFileError) {
	for i, e := range errs {
		if i == maxReportedPluginErrors {
			reporter.Warnf("warning: ... and %d more custom rule errors\n", len(errs)-i)
			return
		}
		if e.Rule == "" {
			reporter.Warnf("warning: custom rules could not check %s: %s\n", e.File, e.Message)
			continue
		}
		reporter.Warnf("warning: custom rule %s failed on %s: %s\n", e.Rule, e.File, e.Message)
	}
}

// recordPluginPerf adds the custom-rule phase to --perf with its request and
// payload upload counts.
func recordPluginPerf(tracker perf.Tracker, run pluginRun, files int, dur time.Duration) {
	mode := "batch"
	if !run.batched {
		mode = "perFile"
	}
	perf.AddEntryDetails(tracker, "kotlinCustomRules", dur, map[string]int64{
		"files":          int64(files),
		"requests":       int64(run.requests),
		"payloadUploads": int64(run.payloadUploads),
		"fileErrors":     int64(len(run.errors)),
	}, map[string]string{"mode": mode})
}
