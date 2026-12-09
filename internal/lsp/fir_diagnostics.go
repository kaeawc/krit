package lsp

// fir_diagnostics.go — FIR checks for open files (#2191). didOpen and didSave
// start a debounced check of the saved file, run the way `krit --fir <file>`
// runs it, and republish the file's diagnostics as the FIR verdict merged
// with the Go findings. didChange, didClose and a newer save cancel it.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// lspFIRDaemonPool prefixes the krit-fir check daemon pool the LSP uses when
// the user has not chosen one, so every module shares one warm JVM.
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

	// slot holds one token while krit-fir runs a check, so a cancelled check
	// that is still compiling never makes a newer one start a second daemon.
	slot chan struct{}

	gatedNotice sync.Once

	// models caches each source set's compile context.
	models *firModelCache

	// testChecker, when set, replaces the production checker.
	testChecker firchecks.FirChecker
	// testPassHook, when set, sees the pass options before the pass starts.
	testPassHook func(*firchecks.PassOptions)
}

type firRun struct {
	timer  *time.Timer
	ctx    context.Context
	cancel context.CancelFunc
}

func newFIRDiagnostics() *firDiagnostics {
	return &firDiagnostics{mode: firModeAuto, budget: defaultFIRBudget, runs: map[string]*firRun{}, slot: make(chan struct{}, 1), models: newFIRModelCache()}
}

// acquire takes the check slot, calling waiting first if another check holds
// it. False when ctx ends first: a newer edit, save or close replaced the
// check, so only the newest request of a file waits.
func (f *firDiagnostics) acquire(ctx context.Context, waiting func()) bool {
	select {
	case f.slot <- struct{}{}:
		return true
	default:
	}
	waiting()
	select {
	case f.slot <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (f *firDiagnostics) release() { <-f.slot }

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
	if !f.acquire(run.ctx, func() {
		s.log.Info("FIR check waits for an earlier FIR check that is still running in krit-fir", "uri", uri)
	}) {
		s.log.Info("FIR check cancelled before it started: a newer edit, save or close replaced it", "uri", uri)
		return
	}
	pass := s.startFIRPass(uri, run)
	if pass == nil {
		f.release()
		return
	}
	defer pass.cancel()
	// krit-fir keeps compiling after a cancel or a budget expiry, so the
	// next check starts only once this one has returned.
	go func() {
		<-pass.pending.Done()
		f.release()
	}()
	merged, err := pass.pending.Finish(pass.goFindings)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		s.log.Warn("FIR check exceeded the latency budget; Go diagnostics stay. krit-fir finishes the check before the next one starts", "uri", uri, "budget", f.budget)
		return
	case err != nil:
		s.log.Info("FIR check cancelled: a newer edit, save or close replaced it", "uri", uri)
		return
	}
	s.logInfo("FIR check: %s in %v", uri, time.Since(pass.start).Round(time.Millisecond))
	own := merged[:0:0]
	for _, finding := range merged {
		if finding.File == pass.path {
			own = append(own, finding)
		}
	}
	cols := scanner.CollectFindings(own)
	diagnostics := FindingColumnsToDiagnosticsInContent(&cols, pass.file.Content)

	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.current(uri, run) {
		return
	}
	s.docsMu.Lock()
	doc := s.docs[uri]
	stale := doc == nil || doc.Version != pass.version || !bytes.Equal(doc.Content, pass.content)
	if !stale {
		doc.Findings = cols
	}
	s.docsMu.Unlock()
	if stale {
		return
	}
	if pass.coverage != nil {
		s.noticeFIRGated(pass.path, *pass.coverage)
	}
	s.publishDiagnostics(uri, diagnostics)
}

// firPass is a started FIR check of one open file.
type firPass struct {
	pending *firchecks.PendingPass
	// cancel ends the budget's context once the verdict is in.
	cancel     context.CancelFunc
	start      time.Time
	path       string
	file       *scanner.File
	goFindings []scanner.Finding
	content    []byte
	version    int32
	// coverage is set by the pass once its verdict is applied.
	coverage *output.FirCoverage
}

// startFIRPass starts the check of the open file at uri, or returns nil when
// it is closed, cancelled, unparsable, its buffer differs from the file on
// disk, or its build model is unreadable.
func (s *Server) startFIRPass(uri string, run *firRun) *firPass {
	f := s.fir
	s.docsMu.Lock()
	doc := s.docs[uri]
	var content []byte
	var version int32
	if doc != nil {
		content, version = doc.Content, doc.Version
	}
	s.docsMu.Unlock()
	if doc == nil || run.ctx.Err() != nil {
		return nil
	}
	path := uriToPath(uri)
	// FIR compiles the file on disk; its verdict would not match unsaved edits.
	if disk, err := os.ReadFile(path); err != nil || !sameSourceText(disk, content) {
		s.log.Info("FIR check skipped: the buffer has unsaved edits; Go diagnostics stay until it is saved", "uri", uri)
		return nil
	}
	file, columns, ok := s.analyzeGo(uri, content)
	if !ok {
		return nil
	}
	// The document's root analyzer and its krit.yml, as analyzeGo used.
	s.analyzeMu.Lock()
	analyzer, cfg := s.rootAnalyzerLocked(path)
	activeRules := analyzer.ActiveRules
	s.analyzeMu.Unlock()
	logw := &logWriter{log: s.log}
	paths := []string{path}
	model, err := f.models.load(path, cfg, s.Verbose, logw)
	if err != nil {
		s.log.Warn("FIR check skipped: build model unreadable; Go diagnostics stay", "uri", uri, "err", err)
		return nil
	}
	if f.testChecker == nil {
		useLSPDaemonPool(s.rootURI, path)
	}
	production := scan.NewModelFIRChecker(paths, cfg, model, f.testChecker == nil, s.Verbose, false)
	checkCtx, cancelCheck := context.WithTimeout(run.ctx, f.budget)
	pass := &firPass{cancel: cancelCheck, path: path, file: file, goFindings: columns.Findings(), content: content, version: version}
	opts := scan.FIRPassOptions(scan.FIRPassInputs{
		Enabled:     true,
		Paths:       paths,
		Model:       model,
		Verbose:     s.Verbose,
		VerboseOut:  logw,
		Checker:     production,
		ActiveRules: activeRules,
		Config:      cfg,
		Parsed:      pipeline.ParseResult{KotlinFiles: []*scanner.File{file}, KotlinPaths: paths},
		OnDegraded: func(err error) {
			if checkCtx.Err() == nil {
				s.log.Warn("FIR check failed; Go diagnostics stay", "uri", uri, "err", err)
			}
		},
		OnCoverage: func(cov output.FirCoverage) { pass.coverage = &cov },
		Only:       paths,
	})
	if f.testChecker != nil {
		opts.Checker = &testBackedChecker{FirChecker: f.testChecker, production: production}
	}
	if f.testPassHook != nil {
		f.testPassHook(&opts)
	}
	pass.start = time.Now()
	pass.pending = firchecks.StartPass(checkCtx, opts)
	return pass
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

// useLSPDaemonPool shares one krit-fir check daemon across the modules of
// this workspace unless the user picked a pool. The pool name holds the
// workspace root, so two workspaces do not retarget one daemon.
func useLSPDaemonPool(rootURI, path string) {
	if os.Getenv(firchecks.FirDaemonPoolEnv) != "" {
		return
	}
	root := uriToPath(rootURI)
	if root == "" {
		root = filepath.Dir(path)
	}
	sum := sha256.Sum256([]byte(root))
	_ = os.Setenv(firchecks.FirDaemonPoolEnv, lspFIRDaemonPool+"-"+hex.EncodeToString(sum[:4]))
}

// testBackedChecker answers checks with a test checker while the pass reads
// the jar and compile target of the production checker the model built.
type testBackedChecker struct {
	firchecks.FirChecker
	production *firchecks.ProductionFirChecker
}

func (c *testBackedChecker) Production() *firchecks.ProductionFirChecker { return c.production }

// logWriter sends each written line to the server log.
type logWriter struct {
	log logger.Logger
}

func (w *logWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "warning:"):
			w.log.Warn(line)
		case line != "":
			w.log.Info(line)
		}
	}
	return len(p), nil
}

// sameSourceText reports whether the file on disk holds the buffer's text.
// Editors strip a UTF-8 BOM and some send LF for a CRLF file, so both are
// normalized before comparing.
func sameSourceText(disk, buffer []byte) bool {
	return bytes.Equal(normalizeSourceText(disk), normalizeSourceText(buffer))
}

func normalizeSourceText(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\uFEFF"))
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}
