package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
)

// scaleGates decide when a metric grows faster than the corpus. Factor is
// how many times larger the large corpus is; a linear metric grows about
// Factor times, a quadratic one about Factor² times. A metric fails when it
// costs at least MinMs on the large corpus and grew more than Slack×Factor.
// A summed CPU time entry (...CPUTime) uses CPUMinMs instead, or MinMs when
// CPUMinMs is 0.
type scaleGates struct {
	Factor   float64
	Slack    float64
	MinMs    float64
	CPUMinMs float64
	// peer is the other side's large-corpus summary (base for head, head for
	// base) when perfguard compares two binaries, so both pick the same
	// judgment for a summed wall entry and applyBase can match them.
	peer *summary
}

// defaultScaleGates sets CPUMinMs to 50ms. CPU time leaves out waiting, so
// it is far below the wall entries it stands for: on the 60-module synthetic
// corpus resourceDirScanCPUTime is about 65ms and resourceRuleChecksCPUTime
// about 220ms, both under the 500ms wall floor. 50ms judges both, and its
// small-corpus floor (50ms / 12, about 4ms) stays above the clock's noise.
var defaultScaleGates = scaleGates{Slack: 2, MinMs: 500, CPUMinMs: 50}

// cpuMinMs is the large-corpus floor for summed CPU time entries.
func (g scaleGates) cpuMinMs() float64 {
	if g.CPUMinMs > 0 {
		return g.CPUMinMs
	}
	return g.MinMs
}

type scaleResult struct {
	Kind     string // phase or rule
	Key      string
	Small    float64
	Large    float64
	Exponent float64 // growth as Factor^Exponent
	Super    bool
	Known    string // issue from the allowlist, when listed
	// PreExisting marks a super-linear metric that the base binary scales
	// just as badly: main's behavior, not this change's.
	PreExisting  bool
	BaseExponent float64
	// Parent is set when the metric is a concurrent sub-phase judged by its
	// share of this phase's wall time; ShareSmall and ShareLarge are that
	// share on each corpus, and Exponent is 1 plus the share's growth
	// exponent, so a constant share reads as linear.
	Parent                 string
	ShareSmall, ShareLarge float64
	// CPUKey is set on a summed parallel wall entry that is reported only:
	// the gate judges the CPU time entry CPUKey instead.
	CPUKey string
}

// summedParallel maps each resourceAnalysis entry that adds up the wall times
// of the parallel per-res-dir tasks to the sibling entry holding those tasks'
// summed CPU time. Summed wall time grows when the tasks wait for a core, so
// on the large corpus it can pass 12× with linear work; CPU time does not.
// Such an entry is listed in the report but the gate judges its CPU entry,
// on the usual growth check (#2151). The older ...CPU entries, such as
// resourceDirScanCPU, are summed wall times too. Each per-task breakdown of
// the scan is covered by the scan's CPU time.
var summedParallel = map[string]string{
	"resourceDirScan":    "resourceDirScanCPUTime",
	"resourceDirScanCPU": "resourceDirScanCPUTime",
	"layoutDirScan":      "resourceDirScanCPUTime",
	"drawableDirScan":    "resourceDirScanCPUTime",
	"valuesDirScanCPU":   "resourceDirScanCPUTime",
	"valuesFileRead":     "resourceDirScanCPUTime",
	"valuesXMLParseCPU":  "resourceDirScanCPUTime",
	"valuesIndexBuild":   "resourceDirScanCPUTime",
	"resourceMerge":      "resourceDirScanCPUTime",
	"resourceRuleChecks": "resourceRuleChecksCPUTime",
	"iconScan":           "iconScanCPUTime",
	"iconScanCPU":        "iconScanCPUTime",
	"iconRuleChecks":     "iconRuleChecksCPUTime",
}

// cpuEntryFor returns the CPU time entry a summed parallel phase key is
// judged on, or "" when key is not one or the run has no CPU entry for it
// (a binary from before #2151).
func cpuEntryFor(key string, phases map[string]float64) string {
	dir, name := "", key
	if i := strings.LastIndex(key, "/"); i >= 0 {
		dir, name = key[:i+1], key[i+1:]
	}
	cpu, ok := summedParallel[name]
	if !ok {
		return ""
	}
	if _, ok := phases[dir+cpu]; !ok {
		return ""
	}
	return dir + cpu
}

// isCPUEntry reports whether key is a summed CPU time entry.
func isCPUEntry(key string) bool {
	name := key[strings.LastIndex(key, "/")+1:]
	for _, cpu := range summedParallel {
		if name == cpu {
			return true
		}
	}
	return false
}

// concurrentParents are phases whose sub-phases run concurrently: androidPhase
// runs its manifest, resource and Gradle sub-phases on separate goroutines.
// On a corpus that keeps every core busy a sub-phase's wall time grows by
// waiting for a core as well as by its own work, so the gate judges each leaf
// under one of these by its share of the parent's wall time, and the parent
// by its own growth (#2151). Leaves that add up parallel task times are judged
// on CPU time instead (summedParallel).
// perfTiming has durations only, no start and end times, so overlap cannot be
// derived from the report.
var concurrentParents = []string{"androidPhase"}

// concurrentParent returns the concurrentParents phase that phase key sits
// under, or "".
func concurrentParent(key string) string {
	for _, p := range concurrentParents {
		if strings.HasPrefix(key, p+"/") {
			return p
		}
	}
	return ""
}

func isConcurrentParent(key string) bool {
	for _, p := range concurrentParents {
		if key == p {
			return true
		}
	}
	return false
}

// maxShareGrowth is how many times a concurrent sub-phase's share of its parent
// may grow from the small corpus to the large one. A sub-phase that scales
// like its parent keeps a constant share (1×). On the 10- and 60-module
// synthetic corpora, androidPhase leaves that scale linearly moved their share
// by 0.4× to 1.55× across rounds, and a sub-phase growing as n^1.31 relative
// to its parent on a 6× corpus reaches 1.75×; a share that doubles (n^1.39
// relative, the absolute gate's 2× worse than linear) fails.
const maxShareGrowth = 1.75

// exponentMargin is how much worse than base a metric's growth exponent may
// be before a metric base already scales super-linearly counts against head.
const exponentMargin = 0.15

// applyBase marks head metrics that are super-linear on base as well, with no
// more than exponentMargin worse growth, as pre-existing. Timing one binary
// alone let a borderline phase on main (I/O-bound, near the gate) fail
// unrelated PRs at random; with base measured on the same runner only a
// change in scaling counts.
func applyBase(head, base []scaleResult) []scaleResult {
	byKey := make(map[string]scaleResult, len(base))
	for _, b := range base {
		byKey[b.Kind+":"+b.Key] = b
	}
	for i, r := range head {
		b, ok := byKey[r.Kind+":"+r.Key]
		if !ok {
			continue
		}
		head[i].BaseExponent = b.Exponent
		if r.Super && b.Super && r.Exponent <= b.Exponent+exponentMargin {
			head[i].PreExisting = true
		}
	}
	return head
}

// knownSuperlinear is the allowlist of metrics that are already known to
// scale super-linearly, each tied to the issue that fixes it. It only
// shrinks: a fix must delete its line, and the guard fails until it does.
type knownSuperlinear map[string]string

func loadKnown(path string) (knownSuperlinear, error) {
	known := knownSuperlinear{}
	if path == "" {
		return known, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) < 2 || !strings.HasPrefix(fields[1], "#") {
			return nil, fmt.Errorf("%s:%d: want `<phase:path|rule:Name> #<issue>`, got %q", path, line, text)
		}
		known[fields[0]] = fields[1]
	}
	return known, sc.Err()
}

// phaseJudgment says how checkScaling judges phase key k on the large
// corpus: arg is the CPU entry for judgeReportOnly and the parent for
// judgeByShare. A summed wall entry whose CPU entry is under the CPU floor is
// judged by share, so a loop too small to gate on CPU time is still judged.
func phaseJudgment(k string, large summary, g scaleGates) (how int, arg string) {
	if k == "total" {
		return judgeSkip, ""
	}
	if parent := concurrentParent(k); parent != "" && large.Leaves[k] {
		switch cpu := cpuEntryFor(k, large.Phases); {
		case cpu != "" && large.Phases[cpu] >= g.cpuMinMs() && (g.peer == nil || g.peer.Phases[cpu] >= g.cpuMinMs()):
			// Gate on CPU time only when both sides measured enough of it; otherwise
			// both judge the wall entry by share, so a base exemption can apply.
			return judgeReportOnly, cpu
		case isCPUEntry(k):
			return judgeCPUGrowth, ""
		default:
			return judgeByShare, parent
		}
	}
	if large.Leaves[k] || isConcurrentParent(k) {
		return judgeGrowth, ""
	}
	return judgeSkip, ""
}

const (
	judgeSkip = iota
	judgeGrowth
	judgeByShare
	judgeReportOnly
	judgeCPUGrowth
)

func checkScaling(small, large summary, g scaleGates, known knownSuperlinear) (results []scaleResult, stale []string) {
	floor := g.MinMs / (g.Factor * g.Slack)
	judgeWith := func(minMs float64, kind, key string, s, l float64) {
		if l < minMs {
			return
		}
		base := math.Max(s, minMs/(g.Factor*g.Slack))
		r := scaleResult{Kind: kind, Key: key, Small: s, Large: l,
			Exponent: math.Log(l/base) / math.Log(g.Factor),
			Super:    l > g.Slack*g.Factor*base}
		r.Known = known[kind+":"+key]
		results = append(results, r)
	}
	judge := func(kind, key string, s, l float64) { judgeWith(g.MinMs, kind, key, s, l) }
	// judgeShare judges a concurrent sub-phase by its share of parent. The
	// small share is floored like the absolute check's small value, so a
	// sub-phase of a few milliseconds on the small corpus is not judged on
	// noise.
	judgeShare := func(key, parent string) bool {
		l := large.Phases[key]
		ps, ls := small.Phases[parent], large.PhaseShares[key]
		if ps <= 0 || large.Phases[parent] <= 0 || ls <= 0 {
			return false
		}
		if l < g.MinMs {
			return true
		}
		ss := math.Max(small.PhaseShares[key], floor/ps)
		growth := ls / ss
		r := scaleResult{Kind: "phase", Key: key, Small: small.Phases[key], Large: l,
			Exponent: 1 + math.Log(growth)/math.Log(g.Factor),
			Super:    growth > maxShareGrowth,
			Parent:   parent, ShareSmall: small.PhaseShares[key], ShareLarge: ls}
		r.Known = known["phase:"+key]
		results = append(results, r)
		return true
	}
	// reportOnly lists a summed parallel wall entry without gating it.
	reportOnly := func(key, cpuKey string) {
		s, l := small.Phases[key], large.Phases[key]
		if l < g.MinMs {
			return
		}
		results = append(results, scaleResult{Kind: "phase", Key: key, Small: s, Large: l,
			Exponent: math.Log(l/math.Max(s, floor)) / math.Log(g.Factor), CPUKey: cpuKey})
	}
	for _, k := range sortedKeys(large.Phases) {
		// Leaves only: a super-linear leaf makes every ancestor look
		// super-linear too, and the leaf is the one to fix. A concurrent
		// parent is the exception, its leaves are judged by share.
		// "total" is perfTiming's own whole-run node, not a phase to fix.
		switch how, arg := phaseJudgment(k, large, g); how {
		case judgeReportOnly:
			reportOnly(k, arg)
		case judgeByShare:
			if !judgeShare(k, arg) {
				judge("phase", k, small.Phases[k], large.Phases[k])
			}
		case judgeGrowth:
			judge("phase", k, small.Phases[k], large.Phases[k])
		case judgeCPUGrowth:
			judgeWith(g.cpuMinMs(), "phase", k, small.Phases[k], large.Phases[k])
		}
	}
	for _, k := range sortedKeys(large.Rules) {
		judge("rule", k, small.Rules[k], large.Rules[k])
	}
	superKeys := map[string]bool{}
	for _, r := range results {
		if r.Super {
			superKeys[r.Kind+":"+r.Key] = true
		}
	}
	for k := range known {
		if !superKeys[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	sort.Slice(results, func(i, j int) bool { return results[i].Exponent > results[j].Exponent })
	return results, stale
}

func writeScaleReport(w io.Writer, smallName, largeName string, results []scaleResult, stale []string, g scaleGates, known knownSuperlinear) (failed bool) {
	fmt.Fprintf(w, "## Scaling: %s → %s (%.1f× larger)\n\n", smallName, largeName, g.Factor)
	fmt.Fprintf(w, "A metric fails when it costs >= %.0fms on the large corpus and grew more than %.1f× the corpus (exponent > %.2f).\n\n",
		g.MinMs, g.Slack*g.Factor, math.Log(g.Slack*g.Factor)/math.Log(g.Factor))
	fmt.Fprintf(w, "A sub-phase of %s, which runs concurrently with its siblings, fails instead when its share of the parent's wall time grew more than %.2f× (exponent > %.2f, where 1 is a constant share); the parent keeps the growth check.\n\n",
		"`"+strings.Join(concurrentParents, "`, `")+"`", maxShareGrowth, 1+math.Log(maxShareGrowth)/math.Log(g.Factor))
	fmt.Fprintf(w, "A sub-phase that adds up the wall times of parallel tasks is judged on the growth of those tasks' summed CPU time (a `...CPUTime` entry, which needs >= %.0fms on the large corpus); its wall time is listed but does not fail. While the CPU entry is under that floor, the wall entry is judged by its share of the parent instead.\n\n", g.cpuMinMs())
	var bad, pre []scaleResult
	for _, r := range results {
		switch {
		case r.Super && r.Known == "" && !r.PreExisting:
			bad = append(bad, r)
		case r.Super && r.Known == "" && r.PreExisting:
			pre = append(pre, r)
		}
	}
	if len(bad) > 0 {
		failed = true
		fmt.Fprintf(w, "**%d metric(s) scale super-linearly:**\n\n", len(bad))
		writeScaleTable(w, bad, g)
		fmt.Fprintf(w, "Fix the hot path, or, when an issue already tracks it, list it in internal/devtools/perfguard/known-superlinear.txt with the issue number.\n\n")
	}
	if len(pre) > 0 {
		fmt.Fprintf(w, "**Super-linear on the base too, not caused by this change** (head exponent within %.2f of base's; worth an issue):\n\n", exponentMargin)
		writeScaleTable(w, pre, g)
	}
	if len(stale) > 0 {
		failed = true
		fmt.Fprintf(w, "**known-superlinear.txt lists metrics that no longer scale super-linearly; delete these lines:**\n\n")
		for _, k := range stale {
			fmt.Fprintf(w, "- `%s %s`\n", k, known[k])
		}
		fmt.Fprintln(w)
	}
	if !failed {
		fmt.Fprintf(w, "Every metric scales within the gate.\n\n")
	}
	fmt.Fprintf(w, "<details><summary>All metrics >= %.0fms on the large corpus (CPU time entries >= %.0fms)</summary>\n\n", g.MinMs, g.cpuMinMs())
	writeScaleTable(w, results, g)
	fmt.Fprintf(w, "</details>\n\n")
	return failed
}

func writeScaleTable(w io.Writer, rs []scaleResult, g scaleGates) {
	fmt.Fprintf(w, "| Kind | Metric | Small | Large | Growth | Judged on | ~O(n^k) | Base ~O(n^k) | Known |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range rs {
		minMs := g.MinMs
		if r.Kind == "phase" && isCPUEntry(r.Key) {
			minMs = g.cpuMinMs()
		}
		base := math.Max(r.Small, minMs/(g.Factor*g.Slack))
		baseExp := "—"
		if r.BaseExponent != 0 {
			baseExp = fmt.Sprintf("%.2f", r.BaseExponent)
		}
		share := "—"
		switch {
		case r.Parent != "":
			share = fmt.Sprintf("share: %.0f%% → %.0f%% of `%s`", 100*r.ShareSmall, 100*r.ShareLarge, r.Parent)
		case r.CPUKey != "":
			share = fmt.Sprintf("CPU time: `%s` (wall listed only)", r.CPUKey[strings.LastIndex(r.CPUKey, "/")+1:])
		}
		fmt.Fprintf(w, "| %s | `%s` | %.0fms | %.0fms | %.1f× | %s | %.2f | %s | %s |\n", r.Kind, r.Key, r.Small, r.Large, r.Large/base, share, r.Exponent, baseExp, r.Known)
	}
	fmt.Fprintln(w)
}

// measureFunc runs a binary rounds times over a corpus; measure in
// production, a fake in tests.
type measureFunc func(ctx context.Context, bin string, args []string, corpus string, rounds int) (series, error)

// scaleRun is one scaling check: head (and base, when set) timed on the small
// and the large corpus.
type scaleRun struct {
	bin, base    string
	small, large string
	args         []string
	rounds       int
	// confirmRounds re-times a first pass that flags a metric no allowlist
	// entry or base result explains, one round of each binary and corpus at
	// a time, and judges the median over every round. On a shared runner one
	// slow round of a ~50 ms phase on the small corpus, or a GC pause on the
	// large one, pushed a resource phase over the 12× gate on PRs that don't
	// touch it (#2012); a real regression stays over it.
	confirmRounds int
	g             scaleGates
	known         knownSuperlinear
	measure       measureFunc
}

func (s scaleRun) check(ctx context.Context) (results []scaleResult, stale []string, err error) {
	var hs, hl, bs, bl series
	more := func(rounds int) error {
		for _, step := range []struct {
			bin, corpus string
			into        *series
		}{
			{s.bin, s.small, &hs}, {s.bin, s.large, &hl},
			{s.base, s.small, &bs}, {s.base, s.large, &bl},
		} {
			if step.bin == "" {
				continue
			}
			got, err := s.measure(ctx, step.bin, s.args, step.corpus, rounds)
			if err != nil {
				return err
			}
			*step.into = append(*step.into, got...)
		}
		return nil
	}
	judge := func() ([]scaleResult, []string) {
		headLarge := summarize(hl)
		if s.base == "" {
			return checkScaling(summarize(hs), headLarge, s.g, s.known)
		}
		baseLarge := summarize(bl)
		hg, bg := s.g, s.g
		hg.peer, bg.peer = &baseLarge, &headLarge
		results, stale := checkScaling(summarize(hs), headLarge, hg, s.known)
		baseResults, _ := checkScaling(summarize(bs), baseLarge, bg, knownSuperlinear{})
		results = applyBase(results, baseResults)
		return results, stale
	}
	if err := more(s.rounds); err != nil {
		return nil, nil, err
	}
	results, stale = judge()
	if s.confirmRounds <= 0 || !hasUnexplainedSuperlinear(results) {
		return results, stale, nil
	}
	logf("perfguard: a metric scaled super-linearly; confirming with %d more interleaved rounds", s.confirmRounds)
	for range s.confirmRounds {
		if err := more(1); err != nil {
			return nil, nil, err
		}
	}
	results, stale = judge()
	return results, stale, nil
}

// hasUnexplainedSuperlinear reports whether a result would fail the check:
// super-linear, not allowlisted, and not scaled as badly by base.
func hasUnexplainedSuperlinear(results []scaleResult) bool {
	for _, r := range results {
		if r.Super && r.Known == "" && !r.PreExisting {
			return true
		}
	}
	return false
}
