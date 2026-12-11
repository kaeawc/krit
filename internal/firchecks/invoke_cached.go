package firchecks

// invoke_cached.go — warm path through the FIR finding cache and daemon.
//
// InvokeCached:
//   1. Classifies files into cache hits and misses.
//   2. On all-hit: returns assembled findings from cache; no JVM launched.
//   3. On misses: sends them to the persistent daemon (falling back to
//      one-shot if the daemon is unavailable).
//   4. Writes new cache entries for miss results.
//   5. Assembles and returns all findings as []scanner.Finding.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/kaeawc/krit/internal/jvmaot"
	"github.com/kaeawc/krit/internal/scanner"
)

// Result carries the findings and per-file gating markers from InvokeCached.
type Result struct {
	Findings []scanner.Finding
	// Crashed maps file path → error message for files that crashed the FIR checker.
	Crashed map[string]string
	// ErrorFiles maps file path → first compiler ERROR (or exclusion reason)
	// for requested files whose checker verdict is not authoritative.
	ErrorFiles map[string]string
	// Rules is the set of requested rules the jar has a checker for: the
	// rules whose verdict FIR owns on authoritative files.
	Rules []string
	// RuleErrors maps rule ID -> file path -> the exception that rule's
	// checker threw on the file (CheckResponse.RuleErrors). Go keeps its own
	// findings for exactly those (file, rule) pairs.
	RuleErrors map[string]map[string]string
	// Warnings are krit-fir's notes that part of the request was not applied
	// (unsupported Kotlin compiler settings, an unsupported JVM target).
	Warnings []string
	// Incremental is how krit-fir's planner served the compiled part of the
	// check; nil when every file came from the cache or the planner is off.
	Incremental           *IncrementalPlan
	responseApplied       bool
	incrementalErrorFiles int
	// settingsGroups reports that every verdict came from a compile with the
	// file's own settings group's settings (KRIT_MODULE_SHARDS=groups), so no
	// settings-group recheck applies (#2130).
	settingsGroups bool
}

func newResult() *Result {
	return &Result{Crashed: map[string]string{}, ErrorFiles: map[string]string{}, RuleErrors: map[string]map[string]string{}}
}

// addRuleError records that rule's checker threw on path.
func (r *Result) addRuleError(rule, path, msg string) {
	if msg == "" {
		msg = "checker threw"
	}
	if r.RuleErrors == nil {
		r.RuleErrors = map[string]map[string]string{}
	}
	byPath := r.RuleErrors[rule]
	if byPath == nil {
		byPath = map[string]string{}
		r.RuleErrors[rule] = byPath
	}
	byPath[path] = msg
}

// addResponse folds a daemon/one-shot response into r.
func (r *Result) addResponse(resp *CheckResponse) {
	r.responseApplied = true
	if resp.Warning != "" && !slices.Contains(r.Warnings, resp.Warning) {
		r.Warnings = append(r.Warnings, resp.Warning)
	}
	contentCache := map[string][]byte{}
	for _, f := range resp.Findings {
		r.Findings = append(r.Findings, toScannerFindingWithRange(f, contentCache))
	}
	for path, msg := range resp.Crashed {
		r.Crashed[path] = msg
	}
	for path := range resp.ErrorFiles {
		r.ErrorFiles[path] = errorFileMessage(resp.ErrorFiles, path)
	}
	for rule, byPath := range resp.RuleErrors {
		for path, msg := range byPath {
			r.addRuleError(rule, path, msg)
		}
	}
	r.addRules(resp.Rules)
	r.incrementalErrorFiles = 0
	for _, reason := range resp.ErrorFiles {
		if !strings.HasPrefix(reason, "krit-fir: not compiled;") {
			r.incrementalErrorFiles++
		}
	}
	if resp.Incremental != nil {
		r.Incremental = resp.Incremental
	}
}

func (r *Result) addRules(rules []string) {
	if len(rules) == 0 {
		return
	}
	r.Rules = append(r.Rules, rules...)
	slices.Sort(r.Rules)
	r.Rules = slices.Compact(r.Rules)
}

// runMissesForCache allows the cache boundary to be exercised without a JVM
// in tests. Production always uses runMisses.
var runMissesForCache = runMisses

// InvokeCached is the cache-aware entry point for running FIR checks.
//
// jarPath is the krit-fir.jar (required when misses need JVM analysis).
// files is the set of .kt file paths to check (pre-filtered by CollectFirCheckFiles).
// sourceDirs / classpath / rules / ruleConfigs / facts are forwarded to the
// daemon's check request; rules, ruleConfigs, and facts (the files krit
// classifies as test sources and the scan's spelling of each file) are also
// part of the cache fingerprint.
// repoDir is used to locate the cache; empty disables caching.
// useDaemon controls whether to prefer the persistent daemon (vs one-shot).
// verbose enables progress logging to stderr.
func InvokeCached(
	jarPath string,
	files []string,
	sourceDirs []string,
	classpath []string,
	rules []string,
	ruleConfigs RuleConfigs,
	facts FileFacts,
	repoDir string,
	useDaemon bool,
	verbose bool,
	target ...CompileTarget,
) (*Result, error) {
	return invokeCachedWith(runMissesForCache, jarPath, files, sourceDirs, classpath, rules, ruleConfigs, facts, repoDir, useDaemon, verbose, target...)
}

// missRunner checks the files the cache could not answer.
type missRunner func(jarPath string, misses, sourceDirs, classpath, rules []string, ruleConfigs RuleConfigs, facts FileFacts, useDaemon, verbose bool, target ...CompileTarget) (*CheckResponse, error)

// invokeCachedWith is InvokeCached with the checks of cache misses run by run.
func invokeCachedWith(
	run missRunner,
	jarPath string,
	files []string,
	sourceDirs []string,
	classpath []string,
	rules []string,
	ruleConfigs RuleConfigs,
	facts FileFacts,
	repoDir string,
	useDaemon bool,
	verbose bool,
	target ...CompileTarget,
) (*Result, error) {
	if len(files) == 0 {
		return newResult(), nil
	}

	// If no repo dir, skip cache and go straight to JVM.
	if repoDir == "" {
		return runUncached(run, jarPath, files, sourceDirs, classpath, rules, ruleConfigs, facts, useDaemon, verbose, target...)
	}

	cacheDir, err := CacheDir(repoDir)
	if err != nil {
		if verbose {
			reporter().Verbosef("verbose: fir cache dir init failed (%v), falling back to uncached\n", err)
		}
		return runUncached(run, jarPath, files, sourceDirs, classpath, rules, ruleConfigs, facts, useDaemon, verbose, target...)
	}

	sourceStats := captureSourceStats(checkCompilationSources(sourceDirs, files))
	store := newFirCacheStore(cacheDir)
	cacheFingerprint := checkCacheFingerprintAt(store.root, sourceDirs, files, classpath, jarPath, rules, ruleConfigs, facts, target...)
	hits, misses := store.classifyFor(files, cacheFingerprint)
	if verbose {
		reporter().Verbosef("verbose: fir cache: %d hits, %d misses (%d files)\n",
			len(hits), len(misses), len(files))
	}

	// Fast path: all hits.
	if len(misses) == 0 {
		return assembleFromCache(hits), nil
	}

	// Slow path: analyze misses via daemon or one-shot.
	resp, err := run(jarPath, misses, sourceDirs, classpath, rules, ruleConfigs, facts, useDaemon, verbose, target...)
	if err != nil {
		return nil, err
	}

	// Write new cache entries.
	written := 0
	if wholeCompileCrashed(misses, resp) {
		// Poison entries would replay a compile-wide crash (a compiler
		// exception, often memory pressure) on every later run of the same
		// inputs; leave the files uncached so the next run checks them again.
		if verbose {
			reporter().Verbosef("verbose: fir cache: not caching %d files that crashed together\n", len(misses))
		}
	} else if resp != nil && resp.Scope != "" {
		// Per-module verdicts are not the whole compile's the fingerprint names:
		// a later whole-repository check must not be served them (#1660).
		if verbose {
			reporter().Verbosef("verbose: fir cache: not caching %d files checked in %s compiles\n", len(misses), resp.Scope)
		}
	} else if checkCacheFingerprintAt(store.root, sourceDirs, files, classpath, jarPath, rules, ruleConfigs, facts, target...) == cacheFingerprint && sourceStatsUnchanged(sourceStats) {
		written = store.writeFresh(misses, resp, cacheFingerprint)
	}
	if verbose && written > 0 {
		reporter().Verbosef("verbose: fir cache: wrote %d new entries\n", written)
	}

	// Assemble hits + fresh findings.
	result := assembleFromCache(hits)
	result.addResponse(resp)
	return result, nil
}

// wholeCompileCrashed reports whether every checked file crashed with the
// same message: krit-fir marks all files of a compile crashed when the
// compiler itself throws, which says nothing about the files. A single file
// cannot be told apart from a crash in that file, so it keeps its poison entry.
func wholeCompileCrashed(files []string, resp *CheckResponse) bool {
	if resp == nil || len(files) < 2 {
		return false
	}
	first, ok := resp.Crashed[files[0]]
	if !ok {
		return false
	}
	for _, path := range files[1:] {
		if msg, ok := resp.Crashed[path]; !ok || msg != first {
			return false
		}
	}
	return true
}

type sourceStat struct {
	size      int64
	mtimeNano int64
}

func captureSourceStats(files []string) map[string]sourceStat {
	stats := make(map[string]sourceStat, len(files))
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			return nil
		}
		stats[path] = sourceStat{size: info.Size(), mtimeNano: info.ModTime().UnixNano()}
	}
	return stats
}

func sourceStatsUnchanged(stats map[string]sourceStat) bool {
	if stats == nil {
		return false
	}
	for path, before := range stats {
		info, err := os.Stat(path)
		if err != nil || info.Size() != before.size || info.ModTime().UnixNano() != before.mtimeNano {
			return false
		}
	}
	return true
}

func runUncached(
	run missRunner,
	jarPath string,
	files []string,
	sourceDirs []string,
	classpath []string,
	rules []string,
	ruleConfigs RuleConfigs,
	facts FileFacts,
	useDaemon bool,
	verbose bool,
	target ...CompileTarget,
) (*Result, error) {
	resp, err := run(jarPath, files, sourceDirs, classpath, rules, ruleConfigs, facts, useDaemon, verbose, target...)
	if err != nil {
		return nil, err
	}
	result := newResult()
	result.addResponse(resp)
	return result, nil
}

func runMisses(
	jarPath string,
	misses []string,
	sourceDirs []string,
	classpath []string,
	rules []string,
	ruleConfigs RuleConfigs,
	facts FileFacts,
	useDaemon bool,
	verbose bool,
	target ...CompileTarget,
) (*CheckResponse, error) {
	facts = facts.forFiles(misses)
	// Try persistent daemon.
	if useDaemon && jarPath != "" {
		d, err := connectOrStartFirCheckDaemon(jarPath, sourceDirs, classpath, verbose, target...)
		if err == nil {
			defer func() { _ = d.Release() }()
			refs := buildFileRefs(misses)
			resp, err := checkFirWithRecovery(d, jarPath, refs, sourceDirs, classpath, rules, ruleConfigs, facts, verbose, target...)
			if err == nil {
				return resp, nil
			}
			if errors.Is(err, errFIRDegraded) {
				return nil, err
			}
			if verbose {
				reporter().Verbosef("verbose: fir daemon check failed (%v), falling back to one-shot\n", err)
			}
		} else if verbose {
			reporter().Verbosef("verbose: fir daemon unavailable (%v), using one-shot\n", err)
		}
	}

	// One-shot fallback.
	if jarPath == "" {
		return nil, fmt.Errorf("krit-fir.jar not found; build with: cd tools/krit-fir && ./gradlew shadowJar")
	}
	return InvokeOneShot(jarPath, misses, sourceDirs, classpath, rules, ruleConfigs, facts, verbose, target...)
}

var aotWarningOnce sync.Once
var errFIRDegraded = errors.New("FIR checkers unusable after AOT-free retry")

// The seam lets package tests use a fake TCP daemon for the AOT-free retry.
var startFirWithoutAOT = func(jarPath string, verbose bool, target ...CompileTarget) (*FirDaemon, error) {
	return startFirDaemonWithAOT(jarPath, verbose, false, target...)
}

func checkFirWithRecovery(d *FirDaemon, jarPath string, refs []fileRef, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts, verbose bool, target ...CompileTarget) (*CheckResponse, error) {
	first := false
	d.aotCheckOnce.Do(func() { first = true })
	cachePath := d.aotCachePath
	if !first {
		cachePath = ""
	}
	if d.aotCachePath != "" && !d.aotVerified {
		// Gated on verification, not on the first call: after a canary
		// transport error the daemon may stay connected, and no later call
		// may skip the check. The canary has a known finding for an
		// always-registered checker, so it catches a JVM that registers its
		// rules yet reports nothing.
		healthy, err := d.runAOTCanary()
		if err != nil {
			return nil, err
		}
		if !healthy {
			if verbose {
				reporter().Verbosef("verbose: FIR AOT canary finding missing; discarding %s and retrying without AOT\n", d.aotCachePath)
			}
			return retryFirWithoutAOT(d, d.aotCachePath, jarPath, refs, sourceDirs, classpath, rules, configs, facts, verbose, target...)
		}
		d.markAOTVerified()
	}
	resp, err := d.Check(refs, sourceDirs, classpath, rules, configs, facts, target...)
	if err == nil && cachePath != "" && !resp.rulesPresent && verbose {
		reporter().Verbosef("verbose: krit-fir jar predates the rules response field; skipping FIR AOT self-check\n")
	}
	if err != nil || cachePath == "" || !missingKnownFIRRules(rules, resp) {
		return resp, err
	}

	if verbose {
		reporter().Verbosef("verbose: FIR AOT cache returned zero registered rules; discarding %s and retrying without AOT\n", cachePath)
	}
	return retryFirWithoutAOT(d, cachePath, jarPath, refs, sourceDirs, classpath, rules, configs, facts, verbose, target...)
}

// retryFirWithoutAOT retires the poisoned daemon d, discards its cache for
// the rest of this process, and answers the request from a daemon launched
// without AOT. It fails closed when the AOT-free daemon cannot answer or
// still registers none of the requested checkers (errFIRDegraded). The
// AOT-free daemon gets no canary: it has no cache to distrust, and a jar
// that predates the canary request could not pass one.
func retryFirWithoutAOT(d *FirDaemon, cachePath, jarPath string, refs []fileRef, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts, verbose bool, target ...CompileTarget) (*CheckResponse, error) {
	aotWarningOnce.Do(func() {
		fmt.Fprintln(os.Stderr, "warning: FIR AOT cache produced no registered checkers or findings; retrying without AOT")
	})
	if d.shared && d.sourcesHash != "" {
		// Release() normally leaves shared daemons running. A poisoned JVM
		// must instead be retired and removed from the registry.
		stopFirDaemonIf(d.sourcesHash, d.aotPID, verbose)
	}
	_ = d.Close()
	if cachePath != unknownAOTState {
		jvmaot.DisableForProcess(cachePath)
		jvmaot.DiscardCache(cachePath)
	}
	retryDaemon, err := startFirWithoutAOT(jarPath, verbose, target...)
	if err != nil {
		return nil, fmt.Errorf("%w: restart FIR without AOT: %w", errFIRDegraded, err)
	}
	defer retryDaemon.Close()
	resp, err := retryDaemon.Check(refs, sourceDirs, classpath, rules, configs, facts, target...)
	if err != nil {
		return nil, fmt.Errorf("%w: retry check: %w", errFIRDegraded, err)
	}
	if missingKnownFIRRules(rules, resp) {
		return nil, errFIRDegraded
	}
	return resp, nil
}

func missingKnownFIRRules(requested []string, resp *CheckResponse) bool {
	if resp == nil || !resp.rulesPresent || len(resp.Rules) != 0 {
		return false
	}
	for _, rule := range requested {
		if IsKnownFIRRule(rule) {
			return true
		}
	}
	return false
}

func buildFileRefs(files []string) []fileRef {
	refs := make([]fileRef, 0, len(files))
	for _, p := range files {
		hash, _ := ContentHash(p)
		refs = append(refs, fileRef{Path: p, ContentHash: hash})
	}
	return refs
}

func assembleFromCache(hits []*FirCacheEntry) *Result {
	result := newResult()
	contentCache := map[string][]byte{}
	for _, entry := range hits {
		result.addRules(entry.Rules)
		if entry.Crashed {
			result.Crashed[entry.FilePath] = entry.CrashError
			continue
		}
		if entry.ErrorMessage != "" {
			result.ErrorFiles[entry.FilePath] = entry.ErrorMessage
		}
		for rule, msg := range entry.RuleErrors {
			result.addRuleError(rule, entry.FilePath, msg)
		}
		for _, f := range entry.Findings {
			result.Findings = append(result.Findings, toScannerFindingWithRange(f, contentCache))
		}
	}
	return result
}

func toScannerFindingWithRange(f FirFinding, contents map[string][]byte) scanner.Finding {
	finding := ToScannerFinding(f)
	if finding.EndByte > finding.StartByte {
		return finding
	}
	start, end, ok := firPointRange(f.Path, f.Line, f.Col, contents)
	if !ok {
		return finding
	}
	finding.StartByte = start
	finding.EndByte = end
	return finding
}

func firPointRange(path string, line, col int, contents map[string][]byte) (int, int, bool) {
	if line <= 0 || col <= 0 || path == "" {
		return 0, 0, false
	}
	content, ok := firLoadContent(path, contents)
	if !ok {
		return 0, 0, false
	}
	lineStart, ok := firFindLineStart(content, line)
	if !ok {
		return 0, 0, false
	}
	start, ok := firAdvanceToCol(content, lineStart, col)
	if !ok {
		return 0, 0, false
	}
	end := firScanIdentifier(content, start)
	return start, end, true
}

func firLoadContent(path string, contents map[string][]byte) ([]byte, bool) {
	if content, ok := contents[path]; ok {
		return content, true
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	if contents != nil {
		contents[path] = content
	}
	return content, true
}

func firFindLineStart(content []byte, line int) (int, bool) {
	lineStart := 0
	currentLine := 1
	for lineStart < len(content) && currentLine < line {
		if content[lineStart] == '\n' {
			currentLine++
		}
		lineStart++
	}
	return lineStart, currentLine == line
}

func firAdvanceToCol(content []byte, lineStart, col int) (int, bool) {
	pos := lineStart
	currentCol := 1
	for pos < len(content) && currentCol < col {
		if content[pos] == '\n' || content[pos] == '\r' {
			return 0, false
		}
		_, width := utf8.DecodeRune(content[pos:])
		if width <= 0 {
			width = 1
		}
		pos += width
		currentCol++
	}
	if pos >= len(content) {
		return 0, false
	}
	return pos, true
}

func firScanIdentifier(content []byte, start int) int {
	end := start
	for end < len(content) {
		r, width := utf8.DecodeRune(content[end:])
		if width <= 0 {
			width = 1
		}
		if r != '_' && r != '$' && r != '.' && r != '#' &&
			(r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			break
		}
		end += width
	}
	if end <= start {
		_, width := utf8.DecodeRune(content[start:])
		if width <= 0 {
			width = 1
		}
		end = start + width
	}
	return end
}
