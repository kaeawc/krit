package pipeline

// Delta dispatch, partial-parse replay and affected-set dispatch, split from project.go (#2198).

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// tryDeltaDispatch attempts the ConservativeDeltaPlanner's single-file
// delta path. Returns (_, _, false, nil) when the prior manifest is
// missing, the planner refuses (multi-file change, non-SourceSet
// fingerprint drift, etc.), or any other safety check fails. The
// caller falls back to full dispatch in that case.
//
// On a successful delta:
//   - DispatchPhase runs against an IndexResult scoped to just the
//     changed file. Per-file rules see only the dirty file.
//   - CrossFilePhase runs against the FULL IndexResult (complete parse
//     set, CodeIndex, module index) because project-scope rules
//     (NeedsCrossFile / NeedsParsedFiles / NeedsModuleIndex) may report
//     on any file. All of their prior rows are dropped and replaced
//     by the regenerated set; per-file rows are replaced for the
//     changed path only.
//   - scanner.ApplyDelta(prior, replacement, [changedPath]) produces
//     the merged FindingColumns.
//
// The reason is replayHit when the path fired, else why it declined; the
// caller reports it on the dispatchDeltaPath perf entry.
func tryDeltaDispatch(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, dispatchTimings, error) {
	if !manifest.enabled || manifest.manifestKey == "" {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, dispatchTimings{}, nil
	}
	if len(indexResult.ResolverInvalidated) > 0 {
		// A declaration change in the edited file reaches other files'
		// resolver-backed findings; replaying their prior verdicts would
		// serve them stale (#1778).
		return DispatchResult{}, CrossFileResult{}, deltaBailResolverInvalidated, dispatchTimings{}, nil
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, dispatchTimings{}, nil
	}
	changedPaths := diffContentHashes(prior.ContentHashes, manifest.contentHashes)
	plan := scanner.ConservativeDeltaPlanner{}.Plan(prior.Fingerprint, runFP, changedPaths)
	if !plan.ReusePrevious || len(plan.ChangedPaths) != 1 {
		return DispatchResult{}, CrossFileResult{}, deltaBailPlannerDeclined, dispatchTimings{}, nil
	}
	priorKey := scanner.FindingsBundleKey(prior.Fingerprint)
	priorBundle := residentBundleLookup(host, priorKey)
	if priorBundle == nil {
		loaded, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, prior.Fingerprint)
		if !ok || loaded == nil {
			return DispatchResult{}, CrossFileResult{}, replayBailNoBundle, dispatchTimings{}, nil
		}
		priorBundle = loaded
		residentBundleStash(host, priorKey, priorBundle)
	}

	changedPath := plan.ChangedPaths[0]
	changedFile := findFileByPath(parseResult, changedPath)
	if changedFile == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailParseIncomplete, dispatchTimings{}, nil
	}
	// Checked before dispatching, so a decline wastes no per-file run.
	if reason := replayPartialParseBail(args, host, "delta", indexResult, manifest.contentHashes); reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, dispatchTimings{}, nil
	}

	// Per-file rules run on the edited file only.
	scoped := indexResult
	scoped.ParseResult = scopeParseResult(parseResult, changedFile)
	dispatchStart := time.Now()
	d, err := DispatchPhase{}.Run(ctx, scoped)
	dispatchMs := time.Since(dispatchStart).Milliseconds()
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, "", dispatchTimings{}, fmt.Errorf("dispatch (delta): %w", err)
	}
	d, c, crossMs, reason, err := replayProjectScope(ctx, args, host, "delta", indexResult, d, priorBundle, []string{changedPath})
	if err != nil || reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, dispatchTimings{}, err
	}
	return d, c, replayHit, dispatchTimings{dispatchMs: dispatchMs, crossFileMs: crossMs}, nil
}

// replayPartialParseBail returns replayBailPartialParse when project-scope
// rules would replay over a parse that misses part of the project, else "".
// Those rules are promised the complete project. With warm cross findings
// they do not run on the parse at all. A miss-only parse (PartialSources)
// keys no findings bundle, so no replay should meet one; the check also
// compares the parse with the files the manifest tracks, which catches a
// partial parse the flag does not mark. Callers check before dispatching.
func replayPartialParseBail(args ProjectArgs, host ProjectHostState, label string, indexResult IndexResult, tracked map[string]string) string {
	if len(projectScopeRuleIDs(args.ActiveRules)) == 0 || indexResult.WarmCrossFindings != nil {
		return ""
	}
	if indexResult.PartialSources || !parseCoversTracked(indexResult.ParseResult, tracked) {
		host.Reporter.Verbosef("verbose: %s replay declined: project-scope rules need every file parsed\n", label)
		return replayBailPartialParse
	}
	return ""
}

// replayProjectScope finishes a delta or affected-set replay once the per-file
// rules have run on the replaced files (d is scoped to them). Project-scope
// rules (cross-file, parsed-files, module-index) are promised the complete
// project and may report on any file, so they run against the full index and
// parse set and replace all of their prior rows; a verdict on a replaced file
// can rest on a file outside the set (#1817). Per-file rows are replaced for
// the replaced files only.
//
// Callers first check replayPartialParseBail. The reason is "" when the
// merge succeeded, else why the replay declines: a rule panicked, which
// leaves its regenerated rows missing while the prior ones are dropped. The
// full path then reports the error and skips the bundle save instead of
// caching the loss.
func replayProjectScope(ctx context.Context, args ProjectArgs, host ProjectHostState, label string, indexResult IndexResult, d DispatchResult, prior *scanner.FindingColumns, replaced []string) (DispatchResult, CrossFileResult, int64, string, error) {
	projectScopeIDs := projectScopeRuleIDs(args.ActiveRules)
	replacedSet := make(map[string]bool, len(replaced))
	for _, p := range replaced {
		replacedSet[p] = true
	}
	perFile := dropFindingsByRule(scanner.FilterColumnsByFilePaths(&d.Findings, replacedSet), projectScopeIDs)
	full := d
	full.IndexResult = indexResult
	full.Findings = scanner.FindingColumns{}
	crossStart := time.Now()
	c, err := CrossFilePhase{Workers: args.Workers}.Run(ctx, full)
	crossMs := time.Since(crossStart).Milliseconds()
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, 0, "", fmt.Errorf("crossfile (%s): %w", label, err)
	}
	if len(d.Stats.Errors) > 0 || len(c.Stats.Errors) > 0 {
		host.Reporter.Verbosef("verbose: %s replay declined: rule panic in %s; running full dispatch\n", label, panickedRules(d.Stats.Errors, c.Stats.Errors))
		return DispatchResult{}, CrossFileResult{}, 0, replayBailRuleError, nil
	}

	replacement := scanner.NewFindingCollector(perFile.Len() + c.Findings.Len())
	replacement.AppendColumns(&perFile)
	replacement.AppendColumns(&c.Findings)
	base := dropFindingsByRule(*prior, projectScopeIDs)
	merged := scanner.ApplyDelta(&base, replacement.Columns(), replaced)

	d.IndexResult = indexResult
	d.Findings = merged
	c.DispatchResult = d
	c.Findings = merged
	return d, c, crossMs, "", nil
}

// parseCoversTracked reports whether every file the manifest tracks is in p.
// The manifest records parsed files under their own paths and carries the
// unparsed ones forward from the prior run, so a warm parse that holds only
// cache misses leaves some tracked paths out.
func parseCoversTracked(p ParseResult, tracked map[string]string) bool {
	parsed := parsedPathSet(p)
	for path := range tracked {
		if !parsed[path] {
			return false
		}
	}
	return true
}

// panickedRules names the rules behind the recorded dispatch errors.
func panickedRules(errs ...[]rules.DispatchError) string {
	seen := map[string]bool{}
	var names []string
	for _, list := range errs {
		for _, e := range list {
			if e.RuleName != "" && !seen[e.RuleName] {
				seen[e.RuleName] = true
				names = append(names, e.RuleName)
			}
		}
	}
	if len(names) == 0 {
		return "an unnamed rule"
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// projectScopeRuleIDs returns the IDs of rules the cross-file phase runs
// against project-wide inputs (cross-file index, complete parsed set or
// module index). Their findings are regenerated in full on the delta path.
func projectScopeRuleIDs(activeRules []*api.Rule) map[string]bool {
	ids := make(map[string]bool)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if r.Needs.Has(api.NeedsCrossFile) || r.Needs.Has(api.NeedsParsedFiles) || r.Needs.Has(api.NeedsModuleIndex) {
			ids[r.ID] = true
		}
	}
	return ids
}

// diffContentHashes returns the sorted list of paths where the
// current content hash differs from the prior, OR where a file
// exists in only one side (treated as a change). Empty if the two
// maps describe an identical file set with matching hashes.
func diffContentHashes(prior, current map[string]string) []string {
	seen := make(map[string]bool, len(prior)+len(current))
	for path := range prior {
		seen[path] = true
	}
	for path := range current {
		seen[path] = true
	}
	changed := make([]string, 0)
	for path := range seen {
		if prior[path] != current[path] {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

func findFileByPath(p ParseResult, path string) *scanner.File {
	for _, f := range p.KotlinFiles {
		if f != nil && f.Path == path {
			return f
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil && f.Path == path {
			return f
		}
	}
	return nil
}

// scopeParseResult returns a copy of p with KotlinFiles + JavaFiles
// narrowed to the single supplied file. The narrowed result feeds
// DispatchPhase + CrossFilePhase in the delta path so per-file rules
// only run on the dirty file. IndexResult.CodeIndex retains the full
// project index (cross-file rules need the aggregate view).
func scopeParseResult(p ParseResult, only *scanner.File) ParseResult {
	scoped := p
	scoped.KotlinFiles = nil
	scoped.JavaFiles = nil
	if only == nil {
		return scoped
	}
	if only.Language == scanner.LangJava {
		scoped.JavaFiles = []*scanner.File{only}
	} else {
		scoped.KotlinFiles = []*scanner.File{only}
	}
	return scoped
}

// scopeParseResultMulti returns a copy of p with KotlinFiles + JavaFiles
// narrowed to those present in paths. It is the multi-file companion of
// scopeParseResult, used by the affected-set replay path: per-file rules
// re-run for every affected file (changed files plus their reverse-dependency
// declarers/referrers) so the regenerated findings are complete for the set
// ApplyDelta replaces. IndexResult.CodeIndex retains the full project index.
func scopeParseResultMulti(p ParseResult, paths map[string]bool) ParseResult {
	scoped := p
	scoped.KotlinFiles = nil
	scoped.JavaFiles = nil
	if len(paths) == 0 {
		return scoped
	}
	for _, f := range p.KotlinFiles {
		if f != nil && paths[f.Path] {
			scoped.KotlinFiles = append(scoped.KotlinFiles, f)
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil && paths[f.Path] {
			scoped.JavaFiles = append(scoped.JavaFiles, f)
		}
	}
	return scoped
}

// parsedPathSet returns the set of file paths present in p's Kotlin or Java
// files (skipping nils).
func parsedPathSet(p ParseResult) map[string]bool {
	parsed := make(map[string]bool, len(p.KotlinFiles)+len(p.JavaFiles))
	for _, f := range p.KotlinFiles {
		if f != nil {
			parsed[f.Path] = true
		}
	}
	for _, f := range p.JavaFiles {
		if f != nil {
			parsed[f.Path] = true
		}
	}
	return parsed
}

// mergeParsedFiles returns a copy of p with the supplied Kotlin and Java files
// appended. Callers pass files that were not already in p (the missing
// affected dependents), so no de-duplication is needed.
func mergeParsedFiles(p ParseResult, kotlin, java []*scanner.File) ParseResult {
	merged := p
	if len(kotlin) > 0 {
		merged.KotlinFiles = make([]*scanner.File, 0, len(p.KotlinFiles)+len(kotlin))
		merged.KotlinFiles = append(append(merged.KotlinFiles, p.KotlinFiles...), kotlin...)
	}
	if len(java) > 0 {
		merged.JavaFiles = make([]*scanner.File, 0, len(p.JavaFiles)+len(java))
		merged.JavaFiles = append(append(merged.JavaFiles, p.JavaFiles...), java...)
	}
	return merged
}

// materializeAffectedFiles ensures every affected file has a parsed
// *scanner.File available for re-dispatch (invariant 2 of
// tryAffectedSetDispatch). The warm parse holds only dirty files, so affected
// reverse-dependency source files that were not edited are parsed on demand
// and merged into a copy of parseResult.
//
// It returns a non-empty bail reason (caller falls back to full dispatch) when
// an affected file cannot be re-dispatched: a non-source, non-XML file, a
// parse failure, or a source file that is gone (e.g. deleted) and so never
// comes back parsed. Full dispatch handles all of those correctly. Affected
// XML referrers are allowed through unparsed — the Android phase regenerates
// their findings. An empty reason means success.
func materializeAffectedFiles(ctx context.Context, args ProjectArgs, host ProjectHostState, parseResult ParseResult, affected []string) (ParseResult, string) {
	parsed := parsedPathSet(parseResult)
	var missingKotlin, missingJava []string
	for _, f := range affected {
		if parsed[f] {
			continue
		}
		switch {
		case strings.HasSuffix(f, ".kt") || strings.HasSuffix(f, ".kts"):
			missingKotlin = append(missingKotlin, f)
		case strings.HasSuffix(f, ".java"):
			missingJava = append(missingJava, f)
		case strings.HasSuffix(f, ".xml"):
			// XML findings are produced solely by the Android phase, which
			// re-runs and replaces its own rows on every bundleHit=false run
			// (replace-not-append). So an affected XML referrer needs no parse
			// or dispatch here: leave it in the affected set — ApplyDelta drops
			// its prior rows and the Android phase re-adds the fresh ones. No
			// dispatch/cross-file rule ever attributes a finding to an .xml
			// path, so nothing is lost.
			continue
		default:
			return ParseResult{}, replayBailNonSource
		}
	}
	if len(missingKotlin) == 0 && len(missingJava) == 0 {
		// Every affected file was already parsed (the classification loop
		// proved it); nothing to materialize.
		return parseResult, ""
	}
	kt, jv, err := parseFilesByPath(ctx, args, host, missingKotlin, missingJava)
	if err != nil {
		return ParseResult{}, replayBailParseFailed
	}
	// parseFilesByPath silently drops paths it cannot read (e.g. a deleted
	// source file). Confirm every requested dependent actually came back, or
	// bail so full dispatch handles the gap.
	got := make(map[string]bool, len(kt)+len(jv))
	for _, f := range kt {
		if f != nil {
			got[f.Path] = true
		}
	}
	for _, f := range jv {
		if f != nil {
			got[f.Path] = true
		}
	}
	for _, f := range missingKotlin {
		if !got[f] {
			return ParseResult{}, replayBailParseIncomplete
		}
	}
	for _, f := range missingJava {
		if !got[f] {
			return ParseResult{}, replayBailParseIncomplete
		}
	}
	return mergeParsedFiles(parseResult, kt, jv), ""
}

// Affected-set replay outcome labels, emitted as the "reason" detail on the
// dispatchAffectedSetPath perf entry. "hit" means the path fired; every other
// value is a bail reason that explains why the run fell back to full dispatch,
// so the perf JSON answers "why didn't replay fire?" without code-reading.
const (
	replayHit                 = "hit"
	replayBailDisabled        = "disabled"         // flag off
	replayBailNoManifest      = "no_manifest"      // manifest disabled / key empty / load miss
	replayBailNoIndex         = "no_index"         // current CodeIndex nil
	replayBailFullBuild       = "full_build"       // no removed-edge data (#608 nil gate)
	replayBailNoChanges       = "no_changes"       // diffContentHashes empty
	replayBailNoBundle        = "no_bundle"        // prior findings bundle missing
	replayBailEmptyAffected   = "empty_affected"   // affected set empty
	replayBailTooLarge        = "too_large"        // affected set fails the ratio gate
	replayBailNonSource       = "non_source"       // affected file is not Kotlin/Java/XML
	replayBailParseFailed     = "parse_failed"     // parseFilesByPath errored
	replayBailParseIncomplete = "parse_incomplete" // a dependent never came back parsed
	replayBailXMLChanged      = "xml_changed"      // XML inputs differ from the prior run
	replayBailGraphChanged    = "graph_changed"    // the model-derived module graph differs from the prior run's
	replayBailCustomRules     = "custom_changed"   // the custom rule jars, their config or krit-fir differ from the prior run's
	replayBailVersionChanged  = "version_changed"  // the binary differs from the prior run's
	replayBailRulesChanged    = "rules_changed"    // the rule hash differs from the prior run's
	replayBailConfigChanged   = "config_changed"   // the config hash differs from the prior run's
	replayBailAndroidChanged  = "android_changed"  // the Gradle library inputs differ from the prior run's
	replayBailLibraryChanged  = "library_changed"  // the library facts differ from the prior run's
	replayBailCompilerChanged = "compiler_changed" // the Kotlin compiler settings differ from the prior run's
	replayBailRuleError       = "rule_error"       // a rule panicked during the replay
	replayBailPartialParse    = "partial_parse"    // project-scope rules would run on a partial parse
)

// Delta-path decline labels, on the dispatchDeltaPath perf entry's "reason"
// next to the replay labels the two paths share.
const (
	deltaBailResolverInvalidated = "resolver_invalidated" // a declaration change reaches other files' findings (#1778)
	deltaBailPlannerDeclined     = "planner_declined"     // not a single-file, structurally stable edit
)

// affectedSetReplayEnabled reports whether the affected-set replay dispatch
// path is turned on. Default ON: the path is #608-gated and has soaked behind
// the flag, so it now runs by default and KRIT_AFFECTED_SET_REPLAY is an
// opt-out kill switch. Any of 0/false/off/no (case-insensitive) disables it.
func affectedSetReplayEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KRIT_AFFECTED_SET_REPLAY"))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// androidPhaseRuleIDs returns the IDs of rules whose findings are produced by
// the Android phase (manifest / resources / icons / gradle), identified by an
// Android capability or any AndroidDeps bit.
func androidPhaseRuleIDs(activeRules []*api.Rule) map[string]bool {
	ids := make(map[string]bool)
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		if r.Needs.Has(api.NeedsManifest) || r.Needs.Has(api.NeedsResources) ||
			r.Needs.Has(api.NeedsGradle) || rules.AndroidDataDependency(r.AndroidDeps) != 0 {
			ids[r.ID] = true
		}
	}
	return ids
}

// dropFindingsByRule returns fc with every row whose rule is in ruleIDs
// removed. It backs the replace-not-append behavior of the post-dispatch merge
// phases (Android, Kotlin plugin): on the delta and affected-set replay paths a
// prior findings bundle is carried forward via ApplyDelta, so it already
// contains the previous run's copies of those rules' findings. Each merge phase
// drops its own rules' prior rows before appending the freshly regenerated set,
// so the carry-forward plus the re-run don't double-count. A no-op on the cold
// full-dispatch path, where those rules' findings aren't present yet.
func dropFindingsByRule(fc scanner.FindingColumns, ruleIDs map[string]bool) scanner.FindingColumns {
	if len(ruleIDs) == 0 {
		return fc
	}
	return fc.FilterRows(func(row int) bool {
		return !ruleIDs[fc.RuleAt(row)]
	})
}

// tryAffectedSetDispatchXMLStable runs tryAffectedSetDispatch only when every
// run-wide input matches the prior run's. The affected set is derived from
// Kotlin and Java edits, so an XML edit made alongside them could change
// findings of a file outside it, and the prior bundle would carry the stale
// rows forward. The manifest key names only the repo and scan paths, so the
// same holds for a new binary, rule set, config, Gradle library inputs,
// library facts or compiler settings (#2212).
func tryAffectedSetDispatchXMLStable(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	runFP scanner.RunFingerprint,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, error) {
	if manifest.enabled && manifest.manifestKey != "" {
		if prior, ok := loadBundleManifest(host, manifest.manifestKey); ok {
			if reason := replayRunInputsBail(prior.Fingerprint, runFP); reason != "" {
				return DispatchResult{}, CrossFileResult{}, reason, nil
			}
		}
	}
	return tryAffectedSetDispatch(ctx, args, host, indexResult, parseResult, manifest)
}

// replayRunInputsBail returns the bail reason for the first run-wide input that
// differs between the prior bundle and this run, else "". Each of these can
// change the findings of a file outside the affected set. SourceSet and
// CrossFile are left out: they move on every edit, and the content-hash diff
// and the reverse-dependency index bound what that edit reaches. OracleFacts
// is left out too: it moves whenever an edited file's own facts change, and
// the files a declaration edit reaches through the resolver join the affected
// set (#1778).
func replayRunInputsBail(prior, current scanner.RunFingerprint) string {
	switch {
	case prior.Version != current.Version:
		return replayBailVersionChanged
	case prior.Rules != current.Rules:
		return replayBailRulesChanged
	case prior.Config != current.Config:
		return replayBailConfigChanged
	case prior.Android != current.Android:
		return replayBailAndroidChanged
	case prior.LibraryFacts != current.LibraryFacts:
		return replayBailLibraryChanged
	case prior.CompilerSettings != current.CompilerSettings:
		return replayBailCompilerChanged
	case prior.XMLInputs != current.XMLInputs:
		return replayBailXMLChanged
	case prior.ModuleGraph != current.ModuleGraph:
		return replayBailGraphChanged
	case prior.CustomRules != current.CustomRules:
		return replayBailCustomRules
	}
	return ""
}

// unionAffected adds the paths in extra that affected does not already name,
// as spelled or absolute.
func unionAffected(affected []string, extra map[string]bool) []string {
	if len(extra) == 0 {
		return affected
	}
	have := make(map[string]bool, len(affected)*2)
	for _, p := range affected {
		have[p] = true
		have[absOrSelf(p)] = true
	}
	for p := range extra {
		if !have[p] && !have[absOrSelf(p)] {
			affected = append(affected, p)
			have[p] = true
		}
	}
	sort.Strings(affected)
	return affected
}

// tryAffectedSetDispatch generalizes tryDeltaDispatch from a single changed
// file to the multi-file warm+ABI regime. The conservative delta planner only
// fires for exactly one changed file with every fingerprint stable; an ABI
// edit drifts the CrossFile fingerprint, so delta misses and we would
// otherwise pay a full DispatchPhase. Instead we compute a #608-safe affected
// set from the reference-level reverse-dependency index, re-run the per-file
// rules on only those files and the project-scope rules on the whole project
// (replayProjectScope), and merge against the prior findings bundle with
// ApplyDelta.
//
// Correctness rests on three invariants:
//
//  1. AffectedSetIncremental returns a true superset of every file whose
//     per-file findings can change. That requires the prior edges the edit removed,
//     captured on the current index by the incremental overlay build
//     (LastRemovedContributions). When the index did not go through that path
//     (full build) LastRemovedContributions is nil and we must not run — a
//     removed reference would be invisible and we could drop a declaring
//     file's flipped finding. The nil gate below enforces this.
//
//  2. Every affected file is re-dispatched, so its regenerated findings fully
//     replace the prior rows ApplyDelta drops. On the warm daemon path
//     parseResult holds only the dirty (cache-miss) files, so an affected
//     reverse-dependency declarer/referrer that was not edited has no parsed
//     file — yet ApplyDelta would still drop its prior rows, silently losing
//     findings (#608). Those missing Kotlin/Java dependents are parsed on
//     demand (parseFilesByPath) and merged into the dispatch input. Anything
//     that still cannot be re-dispatched — a non-source, non-XML affected file
//     or a source file that failed to parse (e.g. it was deleted) — forces a
//     bail to full dispatch, which handles those cases correctly. An affected
//     XML referrer needs no dispatch: only the Android phase reports on XML,
//     and it regenerates its own rows.
//
//  3. Project-scope rules see the whole project: their verdict on an affected
//     file can rest on a file outside the affected set (#1817), so they run on
//     the full parse set and replace all of their prior rows.
func tryAffectedSetDispatch(
	ctx context.Context,
	args ProjectArgs,
	host ProjectHostState,
	indexResult IndexResult,
	parseResult ParseResult,
	manifest deltaManifestData,
) (DispatchResult, CrossFileResult, string, error) {
	if !affectedSetReplayEnabled() {
		return DispatchResult{}, CrossFileResult{}, replayBailDisabled, nil
	}
	if !manifest.enabled || manifest.manifestKey == "" {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, nil
	}
	current := indexResult.CodeIndex
	if current == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailNoIndex, nil
	}
	// #608 gate: only safe when the current index carries the edges the edit
	// removed. A nil here means a full build (no overlay), where a removed
	// reference is unrecoverable and the affected set could miss a flip.
	removed := current.LastRemovedContributions()
	if removed == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailFullBuild, nil
	}
	prior, ok := loadBundleManifest(host, manifest.manifestKey)
	if !ok {
		return DispatchResult{}, CrossFileResult{}, replayBailNoManifest, nil
	}
	changedPaths := diffContentHashes(prior.ContentHashes, manifest.contentHashes)
	if len(changedPaths) == 0 {
		return DispatchResult{}, CrossFileResult{}, replayBailNoChanges, nil
	}
	priorBundle, ok := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, prior.Fingerprint)
	if !ok || priorBundle == nil {
		return DispatchResult{}, CrossFileResult{}, replayBailNoBundle, nil
	}

	affected := scanner.AffectedSetIncremental(current, changedPaths, removed)
	// The reference hop above misses files that resolve through an
	// unchanged file (MyView : MidView : BaseView) and new subtypes of a
	// sealed or abstract type; the resolver pass found those (#1778).
	affected = unionAffected(affected, indexResult.ResolverInvalidated)
	if len(affected) == 0 {
		return DispatchResult{}, CrossFileResult{}, replayBailEmptyAffected, nil
	}
	// Perf gate: if the affected set spans most of the project, full dispatch
	// is about as cheap. Use the prior manifest's file set as the denominator
	// (warm parseResult holds only dirty files).
	total := len(prior.ContentHashes)
	if total == 0 || len(affected)*2 > total {
		return DispatchResult{}, CrossFileResult{}, replayBailTooLarge, nil
	}

	affectedSet := make(map[string]bool, len(affected))
	for _, f := range affected {
		affectedSet[f] = true
	}

	// Invariant 2: materialize any affected files the warm parse skipped, or
	// bail to full dispatch if the full affected set cannot be re-dispatched.
	dispatchParse, bail := materializeAffectedFiles(ctx, args, host, parseResult, affected)
	if bail != "" {
		return DispatchResult{}, CrossFileResult{}, bail, nil
	}
	// Checked before dispatching, so a decline wastes no per-file run.
	if reason := replayPartialParseBail(args, host, "affected-set", indexResult, manifest.contentHashes); reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, nil
	}

	scoped := indexResult
	scoped.ParseResult = scopeParseResultMulti(dispatchParse, affectedSet)
	d, err := DispatchPhase{}.Run(ctx, scoped)
	if err != nil {
		return DispatchResult{}, CrossFileResult{}, "", fmt.Errorf("dispatch (affected-set): %w", err)
	}
	d, c, _, reason, err := replayProjectScope(ctx, args, host, "affected-set", indexResult, d, priorBundle, affected)
	if err != nil || reason != "" {
		return DispatchResult{}, CrossFileResult{}, reason, err
	}
	return d, c, replayHit, nil
}
