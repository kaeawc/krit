package firchecks

// prefetch.go — reuse the check response the oracle's krit-fir compilation
// produced for this scan's FIR pass (#739).

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

// prefetchRequestID is the request ID a prefetched check is sent with.
const prefetchRequestID = 1

// Prefetch carries the FIR pass's check request onto the oracle's krit-fir
// compilation and holds the response, so a --fir scan compiles the module
// once instead of once for the oracle and again for the checkers.
//
// The pass reuses the response only for a request that would have compiled
// the same thing: the same jar, compile context, rules and options, the
// same facts for every file it checks, a subset of the prefetched files, and
// a compilation (every source and requested file, by path and content)
// unchanged since the request rode on the oracle. Anything else runs the
// pass's own check, as before.
type Prefetch struct {
	checker *ProductionFirChecker
	opts    PassOptions

	mu          sync.Mutex
	plan        passPlan
	files       map[string]bool
	configs     string
	compilation string
	sourceStats map[string]sourceStat
	resp        *CheckResponse
	// split is the settings-group recheck started alongside the oracle's
	// compile, until a pass claims it; splitDecided reports that the gate
	// was asked.
	split        *earlySplit
	splitDecided bool
	// groups reports that resp came from the settings-group shards, whose
	// compiles checked every file with its own group's settings (#2130).
	groups bool
}

// NewPrefetch returns a prefetch for the pass opts describes: the pass the
// scan will start after parsing, built from the collected Kotlin paths. Nil
// when opts.Checker is not a *ProductionFirChecker with a jar, or the pass
// is disabled. The request is planned only when a rider is prepared.
func NewPrefetch(opts PassOptions) *Prefetch {
	checker, ok := opts.Checker.(*ProductionFirChecker)
	if !opts.Enabled || !ok || checker == nil || checker.JarPath == "" {
		return nil
	}
	return &Prefetch{checker: checker, opts: opts}
}

// Rider returns the rider for an oracle compilation of jarPath over
// sourceDirs and classpath for target, or nil when that is not the
// checker's own compile context.
func (p *Prefetch) Rider(jarPath string, sourceDirs, classpath []string, target CompileTarget) *oracle.CheckRider {
	if p == nil {
		return nil
	}
	c := p.checker
	if jarPath != c.JarPath || !sameCompileTarget(target, c.CompileTarget()) || !oracle.SamePaths(sourceDirs, c.SourceDirs) || !oracle.SamePaths(classpath, c.Classpath) {
		return nil
	}
	return &oracle.CheckRider{Prepare: p.prepare, PrepareGroups: p.prepareGroups, Uncached: p.hasUncachedFiles}
}

// prepareGroups is prepare for the settings-group shards (#2130): it starts
// no settings split, and a delivered response covers the groups, so the pass
// neither starts one nor rechecks after the check.
func (p *Prefetch) prepareGroups() ([]byte, func([]byte)) {
	request, deliver := p.prepareWith(false)
	if deliver == nil {
		return request, nil
	}
	return request, func(data []byte) {
		deliver(data)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.resp != nil {
			p.groups, p.splitDecided = true, true
		}
	}
}

// groupsResponse is response for a check the settings-group shards answered
// in full: the response and true only then.
func (p *Prefetch) groupsResponse(jarPath string, target CompileTarget, files, sourceDirs, classpath, rules []string, ruleConfigs RuleConfigs, facts FileFacts) (*CheckResponse, bool) {
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	groups := p.groups
	p.mu.Unlock()
	if !groups {
		return nil, false
	}
	return p.response(jarPath, target, files, sourceDirs, classpath, rules, ruleConfigs, facts)
}

// hasResponse reports whether a usable check response is held.
func (p *Prefetch) hasResponse() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.resp != nil
}

// hasUncachedFiles reports whether the pass would compile anything: false only
// when the check cache answers every file it checks, so a check riding on the
// oracle's compile would be work nobody asked for. True when the pass runs
// uncached or the cache cannot be consulted.
func (p *Prefetch) hasUncachedFiles() bool {
	c := p.checker
	if c.NoCache || c.RepoDir == "" {
		return true
	}
	plan, ok := planPass(p.opts)
	if !ok || len(plan.requested) == 0 {
		return true
	}
	cacheDir, err := CacheDir(c.RepoDir)
	if err != nil {
		return true
	}
	store := newFirCacheStore(cacheDir)
	fingerprint := checkCacheFingerprintAt(store.root, c.SourceDirs, plan.requested, c.Classpath, c.JarPath, plan.rules, plan.configs, plan.facts, c.CompileTarget())
	_, misses := store.classify(plan.requested, fingerprint)
	return len(misses) > 0
}

// prepare plans the pass and returns its check request, recording what the
// compile will see so the pass can tell whether the response still applies.
func (p *Prefetch) prepare() ([]byte, func([]byte)) { return p.prepareWith(true) }

// prepareWith is prepare; split starts the settings-group recheck alongside
// the compile when the gate allows it.
func (p *Prefetch) prepareWith(split bool) ([]byte, func([]byte)) {
	plan, ok := planPass(p.opts)
	if !ok || len(plan.requested) == 0 {
		return nil, nil
	}
	c := p.checker
	refs := make([]fileRef, len(plan.requested))
	files := make(map[string]bool, len(plan.requested))
	for i, path := range plan.requested {
		refs[i] = fileRef{Path: path}
		files[path] = true
	}
	request, spelling, err := encodeCheckRequest(prefetchRequestID, refs, c.SourceDirs, c.Classpath, plan.rules, plan.configs, plan.facts, c.CompileTarget())
	if err != nil {
		return nil, nil
	}
	// Taken before the compile, so an edit made while the oracle runs
	// leaves the response unused.
	sourceStats := captureSourceStats(checkCompilationSources(c.SourceDirs, plan.requested))
	compilation := checkCompilation(c.SourceDirs, plan.requested, c.Classpath, c.JarPath)
	p.mu.Lock()
	p.plan, p.files, p.configs, p.compilation, p.resp, p.groups = plan, files, configsKey(plan.configs), compilation, nil, false
	p.sourceStats = sourceStats
	p.mu.Unlock()
	if split {
		p.startSplit(plan, sourceStats, compilation)
	}
	return request, func(data []byte) {
		resp, err := decodeCheckResponse(data, prefetchRequestID, spelling)
		if err != nil || missingKnownFIRRules(plan.rules, resp) {
			// An AOT-poisoned JVM registers no checkers; the pass's own
			// check recovers from that.
			return
		}
		p.mu.Lock()
		if p.compilation == compilation {
			p.resp = resp
		}
		p.mu.Unlock()
	}
}

// response returns the prefetched response when a check of files with these
// inputs would compile exactly what the prefetched one did.
func (p *Prefetch) response(jarPath string, target CompileTarget, files, sourceDirs, classpath, rules []string, ruleConfigs RuleConfigs, facts FileFacts) (*CheckResponse, bool) {
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	resp, plan, planned, configs, compilation := p.resp, p.plan, p.files, p.configs, p.compilation
	sourceStats := p.sourceStats
	p.mu.Unlock()
	c := p.checker
	if resp == nil || jarPath != c.JarPath || !sameCompileTarget(target, c.CompileTarget()) ||
		!oracle.SamePaths(sourceDirs, c.SourceDirs) || !oracle.SamePaths(classpath, c.Classpath) ||
		!sameRuleSet(rules, plan.rules) || configsKey(ruleConfigs) != configs {
		return nil, false
	}
	for _, path := range files {
		if !planned[path] {
			return nil, false
		}
	}
	if !sameFacts(facts.forFiles(files), plan.facts.forFiles(files), files) {
		return nil, false
	}
	if checkCompilation(sourceDirs, files, classpath, jarPath) != compilation || !sourceStatsUnchanged(sourceStats) {
		return nil, false
	}
	return resp, true
}

func sameRuleSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// configsKey is the options encoding the cache fingerprint uses.
func configsKey(configs RuleConfigs) string {
	data, err := json.Marshal(wireRuleConfigs(configs))
	if err != nil {
		return "unencodable"
	}
	return string(data)
}

// sameFacts reports whether a and b say the same about every file in files.
func sameFacts(a, b FileFacts, files []string) bool {
	testA, testB := map[string]bool{}, map[string]bool{}
	for _, path := range a.TestFiles {
		testA[path] = true
	}
	for _, path := range b.TestFiles {
		testB[path] = true
	}
	for _, path := range files {
		if testA[path] != testB[path] || a.ScanPaths[path] != b.ScanPaths[path] || a.SDKLevels[path] != b.SDKLevels[path] {
			return false
		}
	}
	return true
}

// forFiles returns the part of r about files: their findings, crashes,
// error files, and rule errors. Every per-file verdict comes from the same
// whole-module compilation whatever else was requested, so the part answers
// a check of just those files.
func (r *CheckResponse) forFiles(files []string) *CheckResponse {
	want := make(map[string]bool, len(files))
	for _, path := range files {
		want[path] = true
	}
	out := &CheckResponse{ID: r.ID, Rules: slices.Clone(r.Rules), rulesPresent: r.rulesPresent, Warning: r.Warning, Incremental: r.Incremental, Scope: r.Scope}
	for _, f := range r.Findings {
		if want[f.Path] {
			out.Findings = append(out.Findings, f)
		}
	}
	out.Crashed = keepPaths(r.Crashed, want)
	out.ErrorFiles = keepPaths(r.ErrorFiles, want)
	for rule, byPath := range r.RuleErrors {
		if kept := keepPaths(byPath, want); len(kept) > 0 {
			if out.RuleErrors == nil {
				out.RuleErrors = map[string]map[string]string{}
			}
			out.RuleErrors[rule] = kept
		}
	}
	for _, path := range files {
		if _, crashed := out.Crashed[path]; !crashed {
			if _, gated := out.ErrorFiles[path]; !gated {
				out.Succeeded++
			}
		}
	}
	return out
}

func keepPaths(byPath map[string]string, want map[string]bool) map[string]string {
	var out map[string]string
	for path, value := range byPath {
		if want[path] {
			if out == nil {
				out = map[string]string{}
			}
			out[path] = value
		}
	}
	return out
}

// startSplit starts the settings-group recheck of plan alongside the oracle's
// compile when the gate allows it, once per prefetch (#2130). sourceStats are
// those the prefetched check is reused against, so an edit drops both.
func (p *Prefetch) startSplit(plan passPlan, sourceStats map[string]sourceStat, compilation string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.splitDecided || p.opts.SettingsSplitter == nil || p.opts.SplitGate == nil {
		return
	}
	p.splitDecided = true
	if !concurrentSplit(p.opts, true) {
		return
	}
	request, err := splitRequestOf(p.opts, plan)
	if err != nil {
		return
	}
	p.split = startEarlySplit(context.Background(), p.opts.SettingsSplitter, p.checker.JarPath, plan.requested, request, sourceStats, compilation)
}

// claimSplit hands the split the prefetch started to the pass, once. decided
// reports whether the prefetch already asked the gate, so the pass does not
// ask again; early is nil when the gate kept the split serial. Either way the
// split is decided afterwards: the caller owns the decision, so a prepare that
// comes later starts no second split.
func (p *Prefetch) claimSplit() (early *earlySplit, decided bool) {
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	early, decided = p.split, p.splitDecided
	p.split, p.splitDecided = nil, true
	return early, decided
}

// prefetchCloseWait bounds how long Close waits for an unclaimed split's
// worker JVMs to exit.
const prefetchCloseWait = 30 * time.Second

// Close stops a settings split no pass claimed, such as when the scan ends
// before its FIR pass starts, and waits for its worker JVMs to exit; nil-safe.
func (p *Prefetch) Close() {
	early, _ := p.claimSplit()
	if early == nil {
		return
	}
	stopped := make(chan struct{})
	go func() {
		early.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(prefetchCloseWait):
	}
}
