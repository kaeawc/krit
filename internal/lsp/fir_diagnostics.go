package lsp

// fir_diagnostics.go — FIR checks for open files (#2191). didOpen and didSave
// start a debounced check of the saved file, run the way `krit --fir <file>`
// runs it, and republish the file's diagnostics as the FIR verdict merged
// with the Go findings. didChange, didClose and a newer save cancel it.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/logger"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/scanner"
)

// FIR modes accepted in initializationOptions.fir.
const (
	firModeAuto = "auto"
	firModeOn   = "on"
	firModeOff  = "off"
)

// defaultFIRBudget is how long a FIR check may run before the Go diagnostics
// are kept for that save.
const defaultFIRBudget = 60 * time.Second

// lspFIRDaemonPool is the krit-fir check daemon pool the LSP uses when the
// user has not chosen one, so every module shares one warm JVM.
const lspFIRDaemonPool = "krit-lsp"

// firDebounceDelay coalesces rapid saves into one FIR check. A variable so
// tests can shorten it.
var firDebounceDelay = 300 * time.Millisecond

// firDiagnostics tracks the FIR check of each open file.
type firDiagnostics struct {
	mode   string
	budget time.Duration

	mu   sync.Mutex
	runs map[string]*firRun // URI -> latest scheduled check

	// checkMu runs one JVM check at a time, so a cancelled check that is
	// still compiling never makes a newer one start a second daemon.
	checkMu sync.Mutex

	gatedNotice sync.Once

	// testChecker, when set, replaces the production checker.
	testChecker firchecks.FirChecker
}

type firRun struct {
	timer  *time.Timer
	ctx    context.Context
	cancel context.CancelFunc
}

func newFIRDiagnostics() *firDiagnostics {
	return &firDiagnostics{mode: firModeAuto, budget: defaultFIRBudget, runs: map[string]*firRun{}}
}

// configure applies initializationOptions.
func (f *firDiagnostics) configure(mode string, budgetSeconds int) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case firModeOn:
		f.mode = firModeOn
	case firModeOff:
		f.mode = firModeOff
	default:
		f.mode = firModeAuto
	}
	f.budget = defaultFIRBudget
	if budgetSeconds > 0 {
		f.budget = time.Duration(budgetSeconds) * time.Second
	}
}

// enabledFor reports whether path gets FIR checks: always with "on", never
// with "off", and with "auto" when a build model and krit-fir.jar are found.
func (f *firDiagnostics) enabledFor(path string) bool {
	switch f.mode {
	case firModeOn:
		return true
	case firModeOff:
		return false
	}
	return gradlemodel.Discover(path) != "" && firchecks.FindFirJar([]string{path}) != ""
}

// cancel stops the pending or running check of uri.
func (f *firDiagnostics) cancel(uri string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelLocked(uri)
}

func (f *firDiagnostics) cancelLocked(uri string) {
	if run, ok := f.runs[uri]; ok {
		run.timer.Stop()
		run.cancel()
		delete(f.runs, uri)
	}
}

// cancelAll stops every check, for shutdown.
func (f *firDiagnostics) cancelAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for uri := range f.runs {
		f.cancelLocked(uri)
	}
}

// scheduleFIR starts a debounced FIR check of uri, replacing any earlier one.
func (s *Server) scheduleFIR(uri string) {
	path := uriToPath(uri)
	if s.analyzer == nil || !strings.HasSuffix(path, ".kt") || !s.fir.enabledFor(path) {
		return
	}
	f := s.fir
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelLocked(uri)
	ctx, cancel := context.WithCancel(context.Background())
	run := &firRun{ctx: ctx, cancel: cancel}
	run.timer = time.AfterFunc(firDebounceDelay, func() { s.runFIR(uri, run) })
	f.runs[uri] = run
}

// current reports whether run is still the latest check of uri.
func (f *firDiagnostics) current(uri string, run *firRun) bool {
	return f.runs[uri] == run && run.ctx.Err() == nil
}

// runFIR checks the saved file and publishes the merged diagnostics unless a
// newer edit or save replaced the check.
func (s *Server) runFIR(uri string, run *firRun) {
	f := s.fir
	defer run.cancel()
	s.docsMu.Lock()
	doc := s.docs[uri]
	var content []byte
	var version int32
	if doc != nil {
		content, version = doc.Content, doc.Version
	}
	s.docsMu.Unlock()
	if doc == nil || run.ctx.Err() != nil {
		return
	}
	path := uriToPath(uri)
	file, columns, ok := s.analyzeGo(uri, content)
	if !ok {
		return
	}
	logw := &logWriter{log: s.log}
	paths := []string{path}
	model, err := scan.LoadFIRModelContext(paths, s.cfg, s.Verbose, logw)
	if err != nil {
		s.log.Warn("FIR check skipped: build model unreadable; Go diagnostics stay", "uri", uri, "err", err)
		return
	}
	checkCtx, cancelCheck := context.WithTimeout(run.ctx, f.budget)
	defer cancelCheck()
	var production *firchecks.ProductionFirChecker
	var checker firchecks.FirChecker
	if f.testChecker != nil {
		production, checker = &firchecks.ProductionFirChecker{}, f.testChecker
	} else {
		useLSPDaemonPool()
		production = scan.NewModelFIRChecker(paths, s.cfg, model, true, s.Verbose, false)
		checker = production
	}
	opts := scan.FIRPassOptions(scan.FIRPassInputs{
		Enabled:     true,
		Paths:       paths,
		Model:       model,
		Verbose:     s.Verbose,
		VerboseOut:  logw,
		Checker:     production,
		ActiveRules: s.analyzer.ActiveRules,
		Config:      s.cfg,
		Parsed:      pipeline.ParseResult{KotlinFiles: []*scanner.File{file}, KotlinPaths: paths},
		OnDegraded: func(err error) {
			if checkCtx.Err() == nil {
				s.log.Warn("FIR check failed; Go diagnostics stay", "uri", uri, "err", err)
			}
		},
		OnCoverage: func(cov output.FirCoverage) { s.noticeFIRGated(path, cov) },
		Only:       paths,
	})
	opts.Checker = &serialFIRChecker{inner: checker, mu: &f.checkMu, ctx: checkCtx}

	start := time.Now()
	merged, err := firchecks.StartPass(checkCtx, opts).Finish(columns.Findings())
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.log.Warn("FIR check exceeded the latency budget; Go diagnostics stay", "uri", uri, "budget", f.budget)
		}
		return
	}
	s.logInfo("FIR check: %s in %v", uri, time.Since(start).Round(time.Millisecond))
	own := merged[:0:0]
	for _, finding := range merged {
		if finding.File == path {
			own = append(own, finding)
		}
	}
	cols := scanner.CollectFindings(own)
	diagnostics := FindingColumnsToDiagnosticsInContent(&cols, file.Content)

	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.current(uri, run) {
		return
	}
	s.docsMu.Lock()
	doc = s.docs[uri]
	stale := doc == nil || doc.Version != version || !bytes.Equal(doc.Content, content)
	if !stale {
		doc.Findings = cols
	}
	s.docsMu.Unlock()
	if !stale {
		s.publishDiagnostics(uri, diagnostics)
	}
}

// noticeFIRGated tells the user once per session that FIR could not compile
// a file, so its diagnostics are Go-only, with the CLI's top-causes wording.
func (s *Server) noticeFIRGated(path string, cov output.FirCoverage) {
	line := output.FirCoverageLine(cov)
	if cov.Gated == 0 || line == "" {
		return
	}
	s.fir.gatedNotice.Do(func() {
		msg := "krit: " + filepath.Base(path) + ": " + strings.TrimSuffix(line, " Run with -v for the list.")
		s.log.Warn("FIR gated an open file", "path", path, "reason", msg)
		s.sendNotification("window/showMessage", ShowMessageParams{Type: MessageTypeWarning, Message: msg})
	})
}

// useLSPDaemonPool shares one krit-fir check daemon across modules unless
// the user picked a pool.
func useLSPDaemonPool() {
	if os.Getenv(firchecks.FirDaemonPoolEnv) == "" {
		_ = os.Setenv(firchecks.FirDaemonPoolEnv, lspFIRDaemonPool)
	}
}

// serialFIRChecker runs one check at a time and skips a check cancelled
// while it waited.
type serialFIRChecker struct {
	inner firchecks.FirChecker
	mu    *sync.Mutex
	ctx   context.Context
}

func (c *serialFIRChecker) Check(files []string, sourceDirs, classpath, rules []string, ruleConfigs firchecks.RuleConfigs, facts firchecks.FileFacts) (*firchecks.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	return c.inner.Check(files, sourceDirs, classpath, rules, ruleConfigs, facts)
}

// logWriter sends each written line to the server log.
type logWriter struct {
	log logger.Logger
}

func (w *logWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.log.Info(line)
		}
	}
	return len(p), nil
}
