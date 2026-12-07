package pipeline

// Findings bundle manifest, load, store and hit output, split from project.go (#2198).

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/arch"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/output"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// deltaManifestData carries the precomputed per-file inputs the delta
// planner needs. Populated by buildManifestData before dispatch so
// runDispatchOrLoadBundle can quickly compare against the prior run.
type deltaManifestData struct {
	enabled          bool
	manifestKey      string
	contentHashes    map[string]string
	structuralFPs    map[string]string
	oracleBlobHashes map[string]string
	fileStats        map[string]scanner.FileStat
	// abiHashes is per-file public-ABI hash (Kotlin files only).
	// Computed lazily by buildManifestData and persisted in
	// FindingsBundleManifest.AbiHashes. The oracle freshness gate
	// uses (eventually) this map to distinguish body-only edits from
	// public-API edits; v1 only records the data.
	abiHashes map[string]string
	// declHashes is per-file resolver-visible declaration hash (see
	// scanner.FindingsBundleManifest.DeclHashes). Unlike the other maps it is
	// filled when the manifest is saved.
	declHashes map[string]string
}

// buildManifestData prepares per-file content + structural fingerprints
// for the delta planner. Returns the inputs whether or not the bundle
// cache is enabled — callers gate on enabled before persisting.
//
// On warm runs that parse only cache misses (runProjectParsePhase's
// CanParseOnlyCacheMisses path), parseResult.{Kotlin,Java}Files holds
// just the dirty files. The cached-but-unparsed paths still belong in
// the persisted manifest — otherwise the next analyze's
// prepopulatedSourcePaths reads a manifest that knows about only the
// last-edited file and the source set collapses to a single path
// (issue #254). We carry those entries forward from the prior
// manifest's ContentHashes / StructuralFPs maps, which are stable for
// any non-dirty cached file by construction (cached == content hash
// unchanged).
//
// readBound is a time no later than the first source read of this run. A
// file whose mtime is not safely before it may have been written while the
// run was reading it, so its stat is recorded racily clean (see
// racyCleanStat) and can never vouch for the content this run analyzed. A
// zero readBound disables the check.
func buildManifestData(args ProjectArgs, host ProjectHostState, parseResult ParseResult, readBound time.Time, bundleEnabled bool) deltaManifestData {
	if !bundleEnabled {
		return deltaManifestData{}
	}
	parsedByPath := make(map[string]*scanner.File, len(parseResult.KotlinFiles)+len(parseResult.JavaFiles))
	for _, f := range parseResult.KotlinFiles {
		if f != nil {
			parsedByPath[f.Path] = f
		}
	}
	for _, f := range parseResult.JavaFiles {
		if f != nil {
			parsedByPath[f.Path] = f
		}
	}
	total := len(parsedByPath) + len(host.PriorContentHashes)
	contentHashes := make(map[string]string, total)
	structuralFPs := make(map[string]string, total)
	var oracleBlobHashes map[string]string
	if host.OracleBlobHash != nil {
		oracleBlobHashes = make(map[string]string, total)
	}
	fileStats := make(map[string]scanner.FileStat, total)
	abiHashes := make(map[string]string, len(parseResult.KotlinFiles))
	dirty := dirtyPathSet(host.SourceSetDirty)
	priorAbi := host.PriorAbiHashes
	prewarmStructuralFingerprints(host.PriorStructuralFPs, dirty, parseResult.KotlinFiles, parseResult.JavaFiles)
	for path, f := range parsedByPath {
		contentHashes[path] = priorOrCompute(host.PriorContentHashes, dirty, path, func() string {
			return hashutil.Default().HashContent(path, f.Content)
		})
		structuralFPs[path] = priorOrCompute(host.PriorStructuralFPs, dirty, path, func() string {
			return scanner.FileStructuralFingerprint(f)
		})
		recordOracleBlobHash(oracleBlobHashes, host.PriorOracleBlobHashes, dirty, path, host.OracleBlobHash)
		if st, ok := statForPathRacy(path, readBound); ok {
			fileStats[path] = st
		}
		if f != nil && f.Language == scanner.LangKotlin {
			abiHashes[path] = priorOrCompute(priorAbi, dirty, path, func() string {
				return arch.HashAbiSignatures(arch.ExtractAbiSignatures([]*scanner.File{f}))
			})
		}
	}
	for path, hash := range host.PriorContentHashes {
		if _, parsed := parsedByPath[path]; parsed {
			continue
		}
		if dirty != nil && dirty[path] {
			// Dirty AND not parsed — the file was likely deleted or
			// became unreadable. Dropping the entry here prevents a
			// ghost path from haunting the next manifest read.
			continue
		}
		contentHashes[path] = hash
		if fp, ok := host.PriorStructuralFPs[path]; ok {
			structuralFPs[path] = fp
		}
		recordOracleBlobHash(oracleBlobHashes, host.PriorOracleBlobHashes, dirty, path, host.OracleBlobHash)
		// Reuse host.PriorFileStats for carry-forward when populated
		// (daemon path post-#590). By construction these files are
		// NOT in the dirty set — neither the watcher saw an event
		// nor augmentDirtyWithStatDrift detected a stat change — so
		// the on-disk stat is unchanged from the prior manifest.
		// Calling os.Stat here would re-confirm the same stat at
		// ~one syscall per file, a large pure
		// overhead on large-repo warm runs. Fall back to
		// statForPath when PriorFileStats is nil (CLI path / cold
		// daemon session — no prior manifest, so no carry-forward
		// either).
		if priorStat, ok := host.PriorFileStats[path]; ok {
			fileStats[path] = priorStat
		} else if st, ok := statForPathRacy(path, readBound); ok {
			fileStats[path] = st
		}
		if priorAbi != nil {
			if a, ok := priorAbi[path]; ok {
				abiHashes[path] = a
			}
		}
	}
	return deltaManifestData{
		enabled:          true,
		manifestKey:      scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths),
		contentHashes:    contentHashes,
		structuralFPs:    structuralFPs,
		oracleBlobHashes: oracleBlobHashes,
		fileStats:        fileStats,
		abiHashes:        abiHashes,
	}
}

// racyCleanWindow is how far before the run's first source read a file's
// mtime must lie for its stat to vouch for the content the run read. It
// covers filesystems with one-second mtimes and kernels that stamp mtimes
// from a coarse clock, where a write just after the read can carry an mtime
// slightly earlier than the read.
const racyCleanWindow = time.Second

// racyCleanStat returns st, or a stat no file can have when st's mtime is
// within racyCleanWindow of readBound or later: the file may have been
// rewritten while the run was reading it (git's "racily clean" index entry),
// and the stat taken after the analysis would then pair the new mtime with
// findings for the old content. The impossible stat fails every later
// comparison (pre-parse fileStatsMatch, augmentDirtyWithStatDrift, the oracle
// freshness gate), so the file is re-read and the next full run records its
// real stat.
// statForPathRacy is statForPath with racyCleanStat applied.
func statForPathRacy(path string, readBound time.Time) (scanner.FileStat, bool) {
	st, ok := statForPath(path)
	if !ok {
		return st, false
	}
	return racyCleanStat(st, readBound), true
}

func racyCleanStat(st scanner.FileStat, readBound time.Time) scanner.FileStat {
	if readBound.IsZero() || st.ModTimeUnixNano < readBound.Add(-racyCleanWindow).UnixNano() {
		return st
	}
	return scanner.FileStat{Size: -1, ModTimeUnixNano: st.ModTimeUnixNano}
}

func recordOracleBlobHash(
	oracleBlobHashes map[string]string,
	priorOracleBlobHashes map[string]string,
	dirty map[string]bool,
	path string,
	oracleBlobHash func(string) string,
) {
	if oracleBlobHashes == nil || oracleBlobHash == nil {
		return
	}
	oracleBlobHashes[path] = priorOrCompute(priorOracleBlobHashes, dirty, path, func() string {
		return oracleBlobHash(path)
	})
}

// buildDeltaManifest assembles the manifest struct for the current run
// from the per-request immutable delta data. The result is safe to hand
// to a background save closure — none of its fields alias daemon-shared
// mutable state.
func buildDeltaManifest(m deltaManifestData, runFP scanner.RunFingerprint) scanner.FindingsBundleManifest {
	return scanner.FindingsBundleManifest{
		BundleKey:        scanner.FindingsBundleKey(runFP),
		Fingerprint:      runFP,
		ContentHashes:    m.contentHashes,
		StructuralFPs:    m.structuralFPs,
		OracleBlobHashes: m.oracleBlobHashes,
		FileStats:        m.fileStats,
		AbiHashes:        m.abiHashes,
		DeclHashes:       m.declHashes,
	}
}

// storeDeltaManifestResident updates the daemon's in-memory manifest
// cache synchronously so the next analyze-project call doesn't pay the
// multi-MB JSON re-parse, regardless of when the disk write lands.
// No-op when manifests are disabled or the host left the saver nil.
func storeDeltaManifestResident(host ProjectHostState, m deltaManifestData, manifest scanner.FindingsBundleManifest) {
	if !m.enabled || m.manifestKey == "" || host.FindingsBundleManifestSaver == nil {
		return
	}
	host.FindingsBundleManifestSaver(scanner.FindingsBundleManifestPath(host.FindingsBundleCacheRoot, m.manifestKey), manifest)
}

// saveDeltaManifestDisk persists the current run's manifest entry so a
// future run (or a restarted daemon) can detect single-file changes for
// the delta path. Best-effort — manifest write failures don't fail the
// verb. The in-memory mirror is updated separately and synchronously by
// storeDeltaManifestResident, so this disk write is safe to background.
func saveDeltaManifestDisk(host ProjectHostState, m deltaManifestData, manifest scanner.FindingsBundleManifest) error {
	if !m.enabled || m.manifestKey == "" {
		return nil
	}
	return scanner.SaveFindingsBundleManifest(host.FindingsBundleCacheRoot, m.manifestKey, manifest)
}

// loadBundleManifest reads the prior-run manifest, preferring the
// host-supplied in-memory loader (daemon) when available. Falls back
// to scanner.LoadFindingsBundleManifest so CLI callers see the
// existing behaviour.
func loadBundleManifest(host ProjectHostState, key string) (scanner.FindingsBundleManifest, bool) {
	if host.FindingsBundleManifestLoader != nil {
		path := scanner.FindingsBundleManifestPath(host.FindingsBundleCacheRoot, key)
		if path != "" {
			if m, ok := host.FindingsBundleManifestLoader(path); ok {
				return m, true
			}
		}
	}
	return scanner.LoadFindingsBundleManifest(host.FindingsBundleCacheRoot, key)
}

// dispatchTimings is the per-phase wall-time slice returned from
// runDispatchOrLoadBundle so RunProjectStreaming can populate
// PhaseTimingsMs even on the bundle/delta paths where the phase
// boundaries are inside this helper.
type dispatchTimings struct {
	dispatchMs  int64
	crossFileMs int64
}

// runDispatchOrLoadBundle resolves dispatch + cross-file findings via
// three cache layers, tried from most-precise to fall-through:
//
//  1. cacheHitFullBundle: RunFingerprint identical to a prior run.
//     The findings-bundle store has bytes for this exact key, so we
//     replay them and skip dispatch + cross-file entirely.
//  2. cacheHitDeltaBundle: the planner believes a single-file delta is
//     safe (e.g. a body-only edit, #823). Dispatch
//     runs only on the changed file, cross-file re-runs, the
//     replacement is filtered to the changed path, and ApplyDelta
//     merges against the prior bundle. Bundle "hit" is false because
//     we paid dispatch work, even though most findings come from cache.
//  3. cacheMissFullDispatch: no cache layer applies. Normal
//     DispatchPhase + CrossFilePhase.
func runDispatchOrLoadBundle(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	bundleEnabled bool,
	manifest deltaManifestData,
	early **earlyAndroid,
) (DispatchResult, CrossFileResult, bool, dispatchTimings, error) {
	// Each bundle-cache layer gets its own perf scope so --perf can
	// show where a warm "nothing structurally changed" analyze spends
	// its 100-300 ms — most of it is the disk-backed bundle Load.
	// Without these scopes the post-parse bundle hit shows up as
	// unattributed time under crossFileAnalysis (the parent scope
	// opened in runProjectIndexPhase wraps the entire IndexPhase +
	// dispatch flow, so a bundle hit halfway through leaves a "gap"
	// with no children for the user to investigate).
	tracker := host.Tracker
	// recordDispatchPath emits a single "dispatchPath" perf entry with the
	// outcome label so a one-glance read of the perf JSON answers
	// "which layer fired" without cross-referencing the presence /
	// absence of the per-layer scopes. Mirrors the per-layer hit/miss
	// attribute pattern from tryBundleLayer.
	recordDispatchPath := func(path string) {
		perf.AddEntryDetails(tracker, "dispatchPath", 0, nil, map[string]string{"path": path})
	}
	if bundleEnabled {
		// Pre-loaded bundle from previewPostParseBundleHit: when the
		// preview already Loaded (and possibly aliased) the bundle
		// under runFP, indexResult.WarmCrossFindings carries the
		// decoded FindingColumns. Skipping the redundant
		// FindingsBundleStore.Load saves ~90 ms of zstd+gob decode on
		// kotlin-corpus scale.
		//
		// CRITICAL: only short-circuit when WarmCrossFindingsAreBundle
		// is true — i.e. the preview confirmed a stored bundle hit
		// and these are the COMPLETE findings. When WarmCrossFindings
		// came from canSkipRunProjectParse's lexically-irrelevant
		// fallback (cold's cross-file findings only, not per-file),
		// short-circuiting here drops every per-file finding and
		// emits the cross-file subset alone — observed as 0 findings
		// on warm+ABI on kotlin-corpus when the analysis-cache path
		// fires for an irrelevant single-file edit.
		if indexResult.WarmCrossFindings != nil && indexResult.WarmCrossFindingsAreBundle {
			perf.AddEntryDetails(tracker, "dispatchBundleLoad", 0, nil, map[string]string{"outcome": "preloaded"})
			d := DispatchResult{IndexResult: indexResult, Findings: *indexResult.WarmCrossFindings}
			recordDispatchPath("cacheHitFullBundle")
			return d, CrossFileResult{DispatchResult: d}, true, dispatchTimings{}, nil
		}
		// cacheHitFullBundle: RunFingerprint matches a prior run
		// exactly; the prior bytes are guaranteed correct for this
		// request.
		d, c, hit := tryBundleLayer(tracker, indexResult, func() (*scanner.FindingColumns, bool) {
			cached, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, runFP)
			return cached, found
		})
		if hit && !perFileCacheMissesEntries(indexResult.CacheResult) {
			recordDispatchPath("cacheHitFullBundle")
			return d, c, true, dispatchTimings{}, nil
		}
		if hit {
			// The bundle matches, so every file is unchanged since it was
			// saved, yet the per-file cache lacks some of them: a save was
			// lost (a concurrent writer, a failed or dropped write). Every
			// later run would hit the bundle and never write those entries
			// back (#1996). Dispatch the misses once; the per-file cache and
			// the bundle are saved again afterwards.
			recordDispatchPath("perFileCacheRepair")
			goto dispatch
		}
		reportFindingsBundleMiss(host, manifest, runFP)
		// cacheHitDeltaBundle: no bundle replay possible, but the
		// conservative delta planner still believes single-file
		// dispatch + ApplyDelta against the prior bundle is safe.
		deltaStart := time.Now()
		deltaD, deltaC, deltaReason, deltaTimes, deltaErr := tryDeltaDispatch(ctx, args, host, indexResult, parseResult, runFP, manifest)
		deltaOK := deltaReason == replayHit
		deltaOutcome := "miss"
		if deltaOK {
			deltaOutcome = "hit"
		}
		// reason names why a miss fell back, as dispatchAffectedSetPath's does.
		perf.AddEntryDetails(tracker, "dispatchDeltaPath", time.Since(deltaStart), nil, map[string]string{"outcome": deltaOutcome, "reason": deltaReason})
		if deltaErr != nil {
			return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, deltaErr
		}
		if deltaOK {
			recordDispatchPath("cacheHitDeltaBundle")
			return deltaD, deltaC, false, deltaTimes, nil
		}
		// cacheHitAffectedSetBundle: the single-file delta planner declined
		// (multi-file edit, or an ABI change that drifts the CrossFile
		// fingerprint), but the reference-level reverse-dependency index can
		// still bound the work. Re-run the per-file rules on the #608-safe
		// affected set and the project-scope rules on the whole project, then
		// ApplyDelta against the prior bundle. On by default
		// (KRIT_AFFECTED_SET_REPLAY=0 turns it off) and #608 gated inside.
		asStart := time.Now()
		asD, asC, asReason, asErr := tryAffectedSetDispatchXMLStable(ctx, args, host, indexResult, parseResult, runFP, manifest)
		// reason is "hit" when the path fired, else the bail label explaining
		// why it fell back to full dispatch — self-explaining in the perf JSON
		// (hit vs miss is derivable from reason == replayHit).
		perf.AddEntryDetails(tracker, "dispatchAffectedSetPath", time.Since(asStart), nil, map[string]string{"reason": asReason})
		if asErr != nil {
			return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, asErr
		}
		if asReason == replayHit {
			recordDispatchPath("cacheHitAffectedSetBundle")
			return asD, asC, false, dispatchTimings{}, nil
		}
	}
dispatch:
	if early != nil {
		*early = startEarlyAndroid(ctx, args, host, indexResult)
	}
	dispatchStart := time.Now()
	d, err := DispatchPhase{}.Run(ctx, indexResult)
	dispatchMs := time.Since(dispatchStart).Milliseconds()
	perf.AddEntry(tracker, "dispatchPhaseRun", time.Since(dispatchStart))
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, fmt.Errorf("dispatch: %w", err)
	}
	crossStart := time.Now()
	c, err := CrossFilePhase{Workers: args.Workers}.Run(ctx, d)
	crossMs := time.Since(crossStart).Milliseconds()
	perf.AddEntry(tracker, "crossFilePhaseRun", time.Since(crossStart))
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, false, dispatchTimings{}, fmt.Errorf("crossfile: %w", err)
	}
	recordDispatchPath("cacheMissFullDispatch")
	return d, c, false, dispatchTimings{dispatchMs: dispatchMs, crossFileMs: crossMs}, nil
}

// tryBundleLayer wraps a single bundle-cache lookup in its own perf
// scope and packages the (cached → DispatchResult/CrossFileResult)
// adaptation that the full-fingerprint bundle
// layer needs. Returns (_, _, false) when the layer misses (caller
// falls through to the next layer); returns (d, c, true) when the
// cached FindingColumns is non-nil and the caller should short-return
// with bundleHit=true.
func tryBundleLayer(
	tracker perf.Tracker,
	indexResult IndexResult,
	load func() (*scanner.FindingColumns, bool),
) (DispatchResult, CrossFileResult, bool) {
	var cached *scanner.FindingColumns
	var ok bool
	// Time the load manually so we can emit a perf entry tagged with
	// hit/miss outcome. The historical tracker.TrackVoid path only
	// timed the scope, leaving the hit/miss distinction implicit in
	// "was the next layer's scope also emitted" — which is fragile
	// for the daemon path where we genuinely want to know which
	// bundle layer fired (cacheHitFullBundle
	// / cacheHitDeltaBundle / cacheMissFullDispatch). With explicit
	// hit attrs the perf JSON answers that question on every call.
	start := time.Now()
	cached, ok = load()
	dur := time.Since(start)
	outcome := "miss"
	if ok && cached != nil {
		outcome = "hit"
	}
	perf.AddEntryDetails(tracker, "dispatchBundleLoad", dur, nil, map[string]string{"outcome": outcome})
	if !ok || cached == nil {
		return DispatchResult{}, CrossFileResult{}, false
	}
	d := DispatchResult{IndexResult: indexResult, Findings: *cached}
	return d, CrossFileResult{DispatchResult: d}, true
}

func reportFindingsBundleMiss(host ProjectHostState, manifest deltaManifestData, runFP scanner.RunFingerprint) {
	if host.Reporter == nil || !host.Reporter.VerboseEnabled() || !manifest.enabled || manifest.manifestKey == "" {
		return
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (no prior manifest)\n")
		return
	}
	changed := runFingerprintDiffFields(prior.Fingerprint, runFP)
	if len(changed) == 0 {
		host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (prior bundle missing)\n")
		return
	}
	host.Reporter.Verbosef("verbose: Findings bundle cache: MISS (changed: %s)\n", strings.Join(changed, ","))
}

func runFingerprintDiffFields(prior, current scanner.RunFingerprint) []string {
	var changed []string
	add := func(name, a, b string) {
		if a != b {
			changed = append(changed, name)
		}
	}
	add("version", prior.Version, current.Version)
	add("rules", prior.Rules, current.Rules)
	add("config", prior.Config, current.Config)
	add("sourceSet", prior.SourceSet, current.SourceSet)
	add("crossFile", prior.CrossFile, current.CrossFile)
	add("oracleFacts", prior.OracleFacts, current.OracleFacts)
	add("android", prior.Android, current.Android)
	add("libraryFacts", prior.LibraryFacts, current.LibraryFacts)
	add("compilerSettings", prior.CompilerSettings, current.CompilerSettings)
	add("xmlInputs", prior.XMLInputs, current.XMLInputs)
	add("moduleGraph", prior.ModuleGraph, current.ModuleGraph)
	add("customRules", prior.CustomRules, current.CustomRules)
	return changed
}

// preParseBundleShortcutAllowed reports whether the pre-parse bundle hit may
// serve the run. Fix / FixBinary / DryRun / a findings post pass all change
// the post-pipeline column set the bundle cannot replay. Custom rule findings
// are part of the bundle, keyed by RunFingerprint.CustomRules (#2141).
func preParseBundleShortcutAllowed(args ProjectArgs, host ProjectHostState) bool {
	if args.Fix || args.FixBinary || args.DryRun || host.FindingsPostPass != nil || host.StartFindingsPass != nil {
		return false
	}
	return host.FindingsBundleStore != nil && host.FindingsBundleCacheRoot != ""
}

// recordBundleOutcome marks the "bundleHit" perf scope as a real hit or a
// miss. The scope is opened before the lookup, so its presence alone does not
// mean the bundle served the run; benchmarks read this entry.
func recordBundleOutcome(t perf.Tracker, hit bool) {
	if t == nil {
		return
	}
	outcome := "miss"
	if hit {
		outcome = "hit"
	}
	perf.AddEntryDetails(t, "bundleOutcome", 0, nil, map[string]string{"outcome": outcome})
}

func tryLoadFindingsBundleBeforeParse(
	ctx context.Context,
	startTime time.Time,
	format string,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	phaseTimings *PhaseTimingsMs,
) (ProjectResult, bool, error) {
	if !preParseBundleShortcutAllowed(args, host) {
		return ProjectResult{}, false, nil
	}
	start := time.Now()
	// Wrap the warm-path bundle work in a serial tracker scope so
	// --perf surfaces the warm-baseline cost ("manifestLoad",
	// "fileStatsMatch", "bundleLoad", ...) as nested children of
	// "bundleHit" — sibling scopes would double-count against the
	// top-level total.
	var bundleTracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		bundleTracker = host.Tracker.Serial("bundleHit")
	}
	fp, kotlinFiles, javaFiles, ok := preparseBundleFingerprintTracked(args, host, bundleTracker)
	if phaseTimings != nil {
		phaseTimings.Parse = time.Since(start).Milliseconds()
	}
	if !ok {
		recordBundleOutcome(bundleTracker, false)
		if bundleTracker != nil {
			bundleTracker.End()
		}
		return ProjectResult{}, false, nil
	}

	// cacheHitBundleOutput (pre-Load): when the formatted-output cache
	// already has bytes for this fingerprint we can skip the 30 MB
	// FindingsBundleStore.Load entirely (~11 ms zstd+gob decode). The
	// cached bytes are a pure function of the (FindingColumns, active
	// rules) pair that the fingerprint already encodes, so by
	// definition they're valid for this request. Eligibility mirrors
	// the post-Load BundleOutput cache hit below.
	if canUseBundleOutputCache(args, host) {
		if cachedOut := host.BundleOutput(bundleOutputKey(fp, args)); cachedOut != nil {
			if bundleTracker != nil {
				bundleTracker.TrackVoid("bundleLoadSkipped", func() {})
				recordBundleOutcome(bundleTracker, true)
				bundleTracker.End()
			}
			return emitBundleHitOutput(ctx, args, host, out, format, startTime, phaseTimings,
				fp, nil, kotlinFiles, javaFiles)
		}
	}

	// Resident copy first: the daemon stashes the bundle in memory as
	// soon as an analyze finishes but writes it to disk on the
	// background-save worker, so a warm call that arrives before that
	// write lands would otherwise miss here and fall through to a full
	// parse.
	fpKey := scanner.FindingsBundleKey(fp)
	cached := residentBundleLookup(host, fpKey)
	loadFn := func() {
		if cached != nil {
			return
		}
		c, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp)
		if found && c != nil {
			cached = c
			residentBundleStash(host, fpKey, c)
		} else {
			ok = false
		}
	}
	if bundleTracker != nil {
		bundleTracker.TrackVoid("bundleLoad", loadFn)
	} else {
		loadFn()
	}
	recordBundleOutcome(bundleTracker, ok && cached != nil)
	if bundleTracker != nil {
		bundleTracker.End()
	}
	if !ok || cached == nil {
		return ProjectResult{}, false, nil
	}

	return emitBundleHitOutput(ctx, args, host, out, format, startTime, phaseTimings,
		fp, cached, kotlinFiles, javaFiles)
}

// emitBundleHitOutput dispatches the bundle-hit response: cached
// findings bytes via serveBundleHitFromOutputCache when eligible,
// otherwise the full OutputPhase route. Extracted so
// tryLoadFindingsBundleBeforeParse stays under the cyclomatic-
// complexity gate.
func emitBundleHitOutput(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	format string,
	startTime time.Time,
	phaseTimings *PhaseTimingsMs,
	fp scanner.RunFingerprint,
	cached *scanner.FindingColumns,
	kotlinFiles, javaFiles []*scanner.File,
) (ProjectResult, bool, error) {
	perfTimings, caches, budget := capturePerfOutputs(args, host)
	outputStart := time.Now()

	gradleProjects := args.gradleProjects(host)
	if canUseBundleOutputCache(args, host) {
		res, fastOK, fastErr := serveBundleHitFromOutputCache(
			cached, fp, kotlinFiles, javaFiles, args, host, out,
			startTime, perfTimings, caches, budget, gradleProjects)
		if fastOK || fastErr != nil {
			if phaseTimings != nil {
				phaseTimings.Output = time.Since(outputStart).Milliseconds()
			}
			return res, fastOK, fastErr
		}
		// fastOK=false with nil error means the cache build path
		// declined (e.g. degenerate FindingColumns) — fall through
		// to OutputPhase for correctness.
	}
	outResult, err := OutputPhase{}.Run(ctx, OutputInput{
		FixupResult: FixupResult{
			CrossFileResult: CrossFileResult{
				DispatchResult: DispatchResult{
					IndexResult: IndexResult{
						ParseResult: ParseResult{
							KotlinFiles: kotlinFiles,
							JavaFiles:   javaFiles,
							Paths:       args.Paths,
							ActiveRules: args.ActiveRules,
						},
					},
					Findings: *cached,
				},
			},
		},
		Reporter:         host.Reporter,
		GradleProjects:   gradleProjects,
		Writer:           out,
		Format:           format,
		BaselinePath:     args.BaselinePath,
		DiffRef:          args.DiffRef,
		BasePath:         args.BasePath,
		AbsolutePaths:    args.AbsolutePaths,
		StartTime:        startTime,
		Version:          args.Version,
		ExperimentNames:  args.ExperimentNames,
		WarningsAsErrors: args.WarningsAsErrors,
		MinConfidence:    args.MinConfidence,
		JSONCompact:      args.JSONCompact,
		ShowPerf:         args.ShowPerf,
		PerfTimings:      perfTimings,
		Caches:           caches,
		CacheBudget:      budget,
	})
	if phaseTimings != nil {
		phaseTimings.Output = time.Since(outputStart).Milliseconds()
	}
	if err != nil {
		return ProjectResult{}, true, fmt.Errorf("output: %w", err)
	}
	return ProjectResult{
		FinalFindings: outResult.FinalFindings,
		FilesScanned:  len(kotlinFiles) + len(javaFiles),
		FindingsCount: outResult.FinalFindings.Len(),
		Stats: rules.RunStats{
			FindingsInErrorRegions: outResult.FindingsInErrorRegions,
		},
		FindingsBundleHit: true,
		PhaseTimingsMs:    *phaseTimings,
	}, true, nil
}

// canUseBundleOutputCache reports whether the BundleOutput cache
// (cached findings JSON + handwritten envelope) is safe to consult
// for this request. The cached bytes are a pure function of the
// FindingColumns + active rules — anything that mutates the
// post-bundle column set (baseline filter, diff filter, severity
// promotion, min-confidence threshold) makes them incorrect, so
// those cases fall back to the regular OutputPhase route. Custom rules
// are not active rules, so a run that loads them falls back too.
// canUsePostParseBundleOutputShortcut reports whether the post-parse
// BundleOutput shortcut is safe to take. Mirrors the Fix-related gate
// in tryLoadFindingsBundleBeforeParse (the pre-parse path) so the
// same correctness envelope applies to both bundle-hit routes — both
// skip FixupPhase, so both must refuse when Fix / FixBinary / DryRun
// would change the post-pipeline column set.
//
// Layered on top of canUseBundleOutputCache (which handles the
// response-shape requirements: Format=json, JSONCompact, no
// baseline/diff filtering, no severity promotion).
func canUsePostParseBundleOutputShortcut(args ProjectArgs, host ProjectHostState) bool {
	if args.Fix || args.FixBinary || args.DryRun {
		return false
	}
	if host.FindingsPostPass != nil || host.StartFindingsPass != nil {
		return false
	}
	return canUseBundleOutputCache(args, host)
}

func canUseBundleOutputCache(args ProjectArgs, host ProjectHostState) bool {
	if host.BundleOutput == nil || host.StoreBundleOutput == nil {
		return false
	}
	if len(args.CustomRuleJars) > 0 {
		return false
	}
	if args.Format != "json" || !args.JSONCompact {
		return false
	}
	if args.BaselinePath != "" || args.DiffRef != "" {
		return false
	}
	if args.WarningsAsErrors || args.MinConfidence > 0 {
		return false
	}
	// RequireFinalFindings means the caller (daemon w/ IncludeColumns)
	// needs the post-pipeline FindingColumns alongside the formatted
	// bytes. The pre-Load BundleOutput cache path skips
	// FindingsBundleStore.Load and leaves FinalFindings empty, which
	// would ship empty columns on the wire — fall through to the bundle
	// load + OutputPhase route so FinalFindings is populated.
	if args.RequireFinalFindings {
		return false
	}
	return true
}

// serveBundleHitFromOutputCache emits the bundle-hit response using
// pre-formatted findings bytes when available, or formats once and
// caches the result. Returns (result, true, nil) on success,
// (zero, false, nil) on a soft-fall-through (e.g. cache infrastructure
// gave us a nil cache entry on miss-store), or (zero, true, err) on
// a hard write error.
func serveBundleHitFromOutputCache(
	cached *scanner.FindingColumns,
	fp scanner.RunFingerprint,
	kotlinFiles, javaFiles []*scanner.File,
	args ProjectArgs,
	host ProjectHostState,
	out io.Writer,
	startTime time.Time,
	perfTimings []perf.TimingEntry,
	caches []cacheutil.NamedCacheStats,
	cacheBudget *cacheutil.BudgetReport,
	gradleProjects func() *gradlemodel.ProjectIndex,
) (ProjectResult, bool, error) {
	if scanner.FindingsBundleKey(fp) == "" {
		return ProjectResult{}, false, nil
	}
	key := bundleOutputKey(fp, args)
	out2 := host.BundleOutput(key)
	if out2 == nil {
		// Cache miss: must have the decoded FindingColumns to
		// build the formatted bytes. Caller is responsible for
		// loading the bundle before calling on a cache miss.
		if cached == nil {
			return ProjectResult{}, false, nil
		}
		built, ok := buildCachedBundleOutput(cached, args.ActiveRules, ReportPathFunc(reportBasePath(args.BasePath, args.Paths), args.AbsolutePaths), gradleProjects)
		if !ok {
			return ProjectResult{}, false, nil
		}
		host.StoreBundleOutput(key, built)
		out2 = built
	}

	durationMs := time.Since(startTime).Milliseconds()
	summary := JSONSummary{
		Total:     out2.Total,
		ByRuleSet: out2.ByRuleSet,
		ByRule:    out2.ByRule,
		Fixable:   out2.FixableCount,
		ByProject: out2.ByProject,
	}
	if err := writeBundleHitCompactJSON(out, args, len(kotlinFiles)+len(javaFiles), len(args.ActiveRules),
		durationMs, summary, out2.FindingsBytes, perfTimings, caches, cacheBudget); err != nil {
		return ProjectResult{}, true, fmt.Errorf("output: %w", err)
	}
	// FinalFindings carries the decoded columns when available
	// (cache miss path that just built them). On the pre-Load
	// BundleOutput cache hit where we skipped the bundle Load, the
	// caller doesn't need the column data — only FindingsCount,
	// which we read from out2.Total.
	var finalFindings scanner.FindingColumns
	if cached != nil {
		finalFindings = *cached
	}
	return ProjectResult{
		FinalFindings:     finalFindings,
		FilesScanned:      len(kotlinFiles) + len(javaFiles),
		FindingsCount:     out2.Total,
		FindingsBundleHit: true,
	}, true, nil
}

// bundleOutputKey keys formatted bundle output by the findings, the path
// spelling the report uses (so one scan root never serves another's paths), and
// the Gradle model whose project attribution the output carries (#1635).
func bundleOutputKey(fp scanner.RunFingerprint, args ProjectArgs) string {
	return fmt.Sprintf("%s|paths=%s|abs=%t|model=%s", scanner.FindingsBundleKey(fp), reportBasePath(args.BasePath, args.Paths),
		args.AbsolutePaths, gradleModelIdentity(args.gradleModelDir()))
}

// buildCachedBundleOutput formats the bundle's findings into a
// reusable byte buffer + summary. Mirrors what FormatJSONColumnsCompact
// does for the findings array, but exposes the bytes so the daemon
// can stash them on WorkspaceState. ok=false on degenerate input
// so the caller can fall back to OutputPhase.
func buildCachedBundleOutput(cached *scanner.FindingColumns, activeRules []*api.Rule, reportPath func(string) string, gradleProjects func() *gradlemodel.ProjectIndex) (*CachedBundleOutput, bool) {
	if cached == nil {
		return nil, false
	}
	absolute := cached
	if reportPath != nil {
		rewritten := cached.RewriteFiles(reportPath)
		cached = &rewritten
	}
	projects := projectAttribution(absolute, cached, gradleProjects)
	fixLevels := make(map[string]string)
	efforts := make(map[string]string)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if lvl, ok := rules.GetV2FixLevel(r); ok {
			fixLevels[r.ID] = lvl.String()
		}
		if e := rules.V2RuleEffort(r); e != api.EffortUnset {
			efforts[r.ID] = e.String()
		}
	}
	byRuleSet := make(map[string]int)
	byRule := make(map[string]int)
	fixableCount := 0
	findingsBytes := output.BuildFindingsArrayCompactWithProjects(cached, fixLevels, efforts, byRuleSet, byRule, &fixableCount, projects)
	return &CachedBundleOutput{
		FindingsBytes: findingsBytes,
		Total:         cached.Len(),
		ByRuleSet:     byRuleSet,
		ByRule:        byRule,
		FixableCount:  fixableCount,
		ByProject:     projects.ByProject(cached),
	}, true
}

// writeBundleHitCompactJSON emits the report envelope using the
// pre-formatted findingsBytes verbatim. Mirrors
// output.writeCompactReport's shape so the wire format is identical
// to the OutputPhase route a non-cacheable request would take.
func writeBundleHitCompactJSON(
	w io.Writer,
	args ProjectArgs,
	fileCount, ruleCount int,
	durationMs int64,
	summary JSONSummary,
	findingsBytes []byte,
	perfTimings []perf.TimingEntry,
	caches []cacheutil.NamedCacheStats,
	cacheBudget *cacheutil.BudgetReport,
) error {
	return output.WriteCompactReport(w, output.CompactReport{
		Success:      summary.Total == 0,
		Version:      args.Version,
		DurationMs:   durationMs,
		FileCount:    fileCount,
		RuleCount:    ruleCount,
		Experiments:  args.ExperimentNames,
		FindingsJSON: findingsBytes,
		Summary:      summary,
		Caches:       caches,
		CacheBudget:  cacheBudget,
		PerfTimings:  perfTimings,
	})
}

// JSONSummary mirrors output.JSONSummary so the bundle-hit fast
// path can construct one without an import cycle. Use a type alias
// to keep semantics in sync — any future field added to the output
// package's struct surfaces automatically here.
type JSONSummary = output.JSONSummary

// computeRunFingerprint builds a scanner.RunFingerprint from the run's
// inputs so the whole-run findings cache can key on it. Returns a
// (fingerprint, enabled) pair: enabled is false when the host didn't
// wire a store + root, so callers can skip the cache plumbing.
//
// Every field that affects rule output flows in:
//
//   - Version: args.Version (the binary's release identifier; bumps
//     after the wire format / output shape changes).
//   - Rules: cache.ComputeCacheKeyHash over the active rule IDs + Config.
//     Drift in either invalidates the bundle.
//   - Config: same hash as Rules today; kept separate so a future
//     split (e.g. rule-set hash vs. user-tunable knobs) doesn't
//     require a fingerprint shape change.
//   - SourceSet: sorted (path, content-hash) pairs of every Kotlin
//     and Java file in the parse result.
//   - CrossFile: indexResult.CodeIndex.Fingerprint when present;
//     captures the cross-file symbol/reference index.
//   - Android: sorted Gradle paths from the detected Android project.
//   - LibraryFacts: indexResult.LibraryFacts.Fingerprint when present.
//
// The byte-level SourceSet keeps direct bundle loads precise for
// identical input. Body-only Kotlin edits that move SourceSet but keep
// CrossFile stable are handled by runDispatchOrLoadBundle's structural
// reuse path.
// previewPostParseBundleHit computes the canonical runFP from the parsed
// files + a lightweight Android/LibraryFacts probe and tries to load a
// stored bundle keyed by it. When a bundle hits, the caller assigns the
// returned columns to warmPlan.cross so runProjectIndexPhase's
// `buildCodeIndex := hasIndexBackedCrossFileRule && warm.cross == nil`
// gate skips codeIndexBuild and module-index build — savings observed
// on kotlin-corpus warm+ABI: ~409ms of codeIndexBuild plus the
// indirect saving from buildBaseResolver no longer being demanded by
// downstream consumers.
//
// Returns nil when:
//   - the bundle cache is disabled (no store / no root)
//   - the parse covered part of the source set (computeRunFingerprint
//     refuses fingerprinting in that case, so we mirror)
//   - the Load misses (genuinely fresh combination of inputs)
//
// The runFP computation must match computeRunFingerprint byte-for-byte
// — otherwise the Load returns nil here but succeeds later, and we
// silently skip the optimization on every call. The helper shares
// every input (rulesHash, dirty set, file-list hashing) with the
// canonical implementation and uses preparseProjectFingerprints for
// the Android/LibraryFacts pair (the same helper preparseBundleFingerprint
// already trusts on the warm pre-parse fast path).
// unknownOracleBlob is what priorOracleBlobLookup returns for a path the
// prior run recorded no facts for. No computed fact hash equals it, so a
// fingerprint that needed such a path cannot match a stored one.
const unknownOracleBlob = "oracle-facts-unknown"

// priorOracleBlobLookup serves the prior run's per-file oracle fact hashes,
// or nil when it recorded none.
func priorOracleBlobLookup(prior map[string]string) func(string) string {
	if len(prior) == 0 {
		return nil
	}
	return func(path string) string {
		if hash, ok := prior[path]; ok {
			return hash
		}
		return unknownOracleBlob
	}
}

// previewOracleBlobLookup is the oracle-facts lookup the post-parse bundle
// preview fingerprints with. The daemon resolves oracle facts inside
// IndexPhase, after the preview, so it has no current lookup; for an oracle
// run the preview then uses the prior run's facts. That is what the
// canonical fingerprint uses for every clean file (priorOrCompute), and a
// dirty or new file changes SourceSet anyway. Without it the preview's
// OracleFacts was always "" and never matched, so every warm no-edit call
// ran the oracle's jvmAnalyze before hitting the full bundle (#974).
func previewOracleBlobLookup(args ProjectArgs, host ProjectHostState) func(string) string {
	if host.OracleBlobHash != nil {
		return host.OracleBlobHash
	}
	if !args.OracleEnabled {
		return nil
	}
	return priorOracleBlobLookup(host.PriorOracleBlobHashes)
}

// skippedOracleBlobLookup returns the lookup the run's fingerprint and
// manifest use when a confirmed bundle preview skipped the oracle: the same
// prior facts the preview keyed on, so the run keeps the bundle's
// fingerprint and the next manifest keeps the facts. Nil when the oracle ran
// or the run did not depend on the preview.
func skippedOracleBlobLookup(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult IndexResult) func(string) string {
	if indexResult.OracleBlobHash != nil || !warm.crossIsFullBundle || !args.OracleEnabled {
		return nil
	}
	return priorOracleBlobLookup(host.PriorOracleBlobHashes)
}

// runOracleBlobLookup returns the oracle-facts lookup the rest of the run
// (fingerprint, manifest) uses, storing it in indexResult: the oracle's own,
// or the prior facts when a confirmed bundle preview skipped the oracle.
func runOracleBlobLookup(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan, indexResult *IndexResult) func(string) string {
	if lookup := skippedOracleBlobLookup(args, host, warm, *indexResult); lookup != nil {
		indexResult.OracleBlobHash = lookup
	}
	return indexResult.OracleBlobHash
}

func previewPostParseBundleHit(args ProjectArgs, host ProjectHostState, parseResult ParseResult) *scanner.FindingColumns {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return nil
	}
	if parseResult.PartialSources {
		return nil
	}
	// Cold runs (no prior manifest residing in the host) cannot hit
	// the bundle by construction — Load with a freshly-computed runFP
	// has no stored predecessor to match. Skip the wasted Load: the
	// regular post-IndexPhase path will populate the bundle for next
	// time. This also preserves the existing test contract that
	// counts Load calls — one Load per analyze, not two.
	if len(host.PriorContentHashes) == 0 {
		return nil
	}
	rulesHash := bundleRulesHash(args, host)
	dirty := dirtyPathSet(host.SourceSetDirty)
	androidFP, libraryFactsFP := preparseProjectFingerprints(args, host)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        sourceSetFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, dirty),
		CrossFile:        crossFileStructuralFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorStructuralFPs, dirty),
		OracleFacts:      oracleFactsFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, host.PriorOracleBlobHashes, dirty, previewOracleBlobLookup(args, host)),
		Android:          androidFP,
		LibraryFacts:     libraryFactsFP,
		CompilerSettings: args.OracleKotlin.Identity(),
		XMLInputs:        xmlInputsFingerprint(host, withScanModuleScripts(preparseAndroidProject(args, host), args.Paths), fileSetPaths(parseResult.KotlinFiles), buildFileReadersOf(args.ActiveRules)),
		ModuleGraph:      modelModuleGraphFingerprint(args),
		CustomRules:      customRulesFingerprint(args),
	}
	// Look up the prior manifest once — daemon callers wire
	// FindingsBundleManifestLoader to an in-memory cache so this is
	// effectively free (~0 ms). When fp != prior.Fingerprint the bundle
	// can't be stored under fp (no analyze ever produced it), so the
	// full-bundle Load would deterministically miss and is skipped.
	manifestKey := scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths)
	prior, priorOK := loadBundleManifest(host, manifestKey)

	// cacheHitFullBundle: exact runFP match — the bytes we just hashed
	// already live in the store under this key. Only try when the
	// prior manifest's recorded fingerprint matches — otherwise no
	// analyze has ever produced a bundle keyed on this fp, so the
	// Load would miss.
	if priorOK && fp == prior.Fingerprint {
		fpKey := scanner.FindingsBundleKey(fp)
		if cached := residentBundleLookup(host, fpKey); cached != nil {
			return cached
		}
		if cached, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp); ok && cached != nil {
			residentBundleStash(host, fpKey, cached)
			return cached
		}
	}
	// A body-only edit to a single file (same structural fingerprint) is
	// NOT replayed from the prior bundle: the edited file's own findings
	// can differ (#823). It falls through to the delta path, which
	// re-dispatches that file and merges against the prior bundle.
	return nil
}

// residentBundleLookup consults host.ResidentBundle when wired, nil-
// safe otherwise. The lookup is keyed on FindingsBundleKey(runFP);
// content-addressed keys mean any input change rotates the key, so
// stale entries naturally become unreachable rather than returning
// the wrong findings. Emits a perf entry tagged with hit/miss
// outcome so --perf surfaces the cache's effectiveness on every
// analyze.
func residentBundleLookup(host ProjectHostState, key string) *scanner.FindingColumns {
	if host.ResidentBundle == nil || key == "" {
		return nil
	}
	cached := host.ResidentBundle(key)
	outcome := "miss"
	if cached != nil {
		outcome = "hit"
	}
	perf.AddEntryDetails(host.Tracker, "residentBundleLookup", 0, nil, map[string]string{"outcome": outcome})
	return cached
}

// residentBundleStash mirrors a freshly loaded or saved bundle into
// host.StoreResidentBundle when wired. No-op otherwise. The bounded-
// capacity FIFO inside *WorkspaceState guards against unbounded
// daemon memory growth.
func residentBundleStash(host ProjectHostState, key string, cols *scanner.FindingColumns) {
	if host.StoreResidentBundle == nil || key == "" || cols == nil {
		return
	}
	host.StoreResidentBundle(key, cols)
}

// runBackgroundSave hands fn to the daemon's background-save worker when
// the host wired one (daemon mode), taking the disk write off the warm
// analyze critical path. CLI callers leave BackgroundSave nil, so fn
// runs inline and keeps the previous synchronous behavior.
func runBackgroundSave(host ProjectHostState, fn func()) {
	if host.BackgroundSave != nil {
		host.BackgroundSave(fn)
		return
	}
	fn()
}

// perFileCacheMissesEntries reports whether the per-file analysis cache holds
// some, but not all, of the files this run scans. After a findings-bundle
// hit (every file unchanged since the bundle was saved) that means lost
// per-file entries, which only a dispatch writes back (#1996). An empty
// result is not repaired: it is a cache for another configuration or scan
// spelling (one cache file is shared, while each keeps its own bundle), and
// dispatching there would trade the bundle for a cache the next run in the
// other configuration discards again.
func perFileCacheMissesEntries(r *cache.Result) bool {
	return r != nil && r.TotalCached > 0 && r.TotalCached < r.TotalFiles
}

// previewBundleUnlessRepair is previewPostParseBundleHit, except that it
// declines a hit while the per-file cache lacks entries: replaying the bundle
// would never write them back (#1996), so the run dispatches the misses
// instead, with the code index the preview would have skipped.
func previewBundleUnlessRepair(args ProjectArgs, host ProjectHostState, parseResult ParseResult, perFile *cache.Result) *scanner.FindingColumns {
	bundle := previewPostParseBundleHit(args, host, parseResult)
	if bundle != nil && perFileCacheMissesEntries(perFile) {
		return nil
	}
	return bundle
}
