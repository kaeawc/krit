package pipeline

// Android phase glue for RunProjectAnalysis, split from project.go (#2198).

import (
	"context"
	"fmt"

	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
)

// runAndroidPhaseAndMerge runs AndroidPhase against the detected
// project (if any) and folds its findings into crossFileResult.Findings.
// A nil/empty project, no Android-needing rules, or a dispatcher-less
// run returns without mutating the findings. Mirrors the CLI runner's
// androidPhase step.
func runAndroidPhaseAndMerge(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult, crossFileResult *CrossFileResult, bundleHit bool, early *earlyAndroid) error {
	if bundleHit {
		_, _, _ = early.wait() // drain the early Android phase; the dispatch error wins
		return nil
	}
	if early.started() {
		res, ran, err := early.wait()
		if err != nil || !ran {
			return err
		}
		mergeAndroidResult(args, crossFileResult, res)
		return nil
	}
	res, ran, err := runAndroidPhase(ctx, args, host, indexResult)
	if err != nil || !ran {
		return err
	}
	mergeAndroidResult(args, crossFileResult, res)
	return nil
}

// earlyAndroid runs the Android phase on its own goroutine while dispatch and
// cross-file analysis run, since it only reads the index result. A nil value
// means the phase runs afterwards as usual.
type earlyAndroid struct {
	done chan struct{}
	res  AndroidResult
	ran  bool
	err  error
}

// startEarlyAndroid starts the phase and returns a handle to wait on.
func startEarlyAndroid(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult) *earlyAndroid {
	e := &earlyAndroid{done: make(chan struct{})}
	go func() {
		defer close(e.done)
		e.res, e.ran, e.err = runAndroidPhase(ctx, args, host, indexResult)
	}()
	return e
}

func (e *earlyAndroid) started() bool { return e != nil && e.done != nil }

// wait blocks until the phase finishes. It is a no-op on a nil handle.
func (e *earlyAndroid) wait() (AndroidResult, bool, error) {
	if !e.started() {
		return AndroidResult{}, false, nil
	}
	<-e.done
	return e.res, e.ran, e.err
}

// runAndroidPhase runs AndroidPhase and reports whether it ran at all.
func runAndroidPhase(ctx context.Context, args ProjectArgs, host ProjectHostState, indexResult IndexResult) (AndroidResult, bool, error) {
	project := indexResult.AndroidProject
	if project == nil || project.IsEmpty() {
		return AndroidResult{}, false, nil
	}
	dispatcher := rules.NewDispatcher(args.ActiveRules, indexResult.Resolver)
	SetDispatcherProjectRoot(dispatcher, args.Paths)
	dispatcher.SetLibraryFacts(indexResult.LibraryFacts)
	dispatcher.SetJavaSemanticFacts(indexResult.JavaSemanticFacts)
	// Hand AndroidPhase a child tracker so its gradleAnalysis /
	// manifestAnalysis / resourceAnalysis sub-scopes nest under
	// "androidPhase" in the --perf tree. Without this the sub-scopes
	// would sit at the top level alongside crossFileAnalysis (or vanish
	// entirely when in.Tracker is nil) — on a large monorepo
	// that is a lot of otherwise-invisible time.
	var androidTracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		androidTracker = host.Tracker.Serial("androidPhase")
	}
	// A resource rule that reads the sources (OnClick) has the files a
	// skipped parse left out parsed on demand.
	parseSources := func(paths []string) ([]*scanner.File, error) {
		kotlin, java := splitSourcePaths(paths)
		kt, jv, err := parseFilesByPath(ctx, args, host, kotlin, java)
		return append(kt, jv...), err
	}
	res, err := (AndroidPhase{}).Run(ctx, AndroidInput{
		libraryScopes:       host.libraryScopes,
		gradleModelDir:      args.gradleModelDir(),
		Project:             project,
		ActiveRules:         args.ActiveRules,
		Dispatcher:          dispatcher,
		SourceFiles:         indexResult.SourceFiles(),
		SourcePaths:         androidSourcePaths(args, indexResult),
		SourceHashes:        CachedHashesOrNil(indexResult.CacheResult),
		ParseSources:        parseSources,
		Providers:           host.AndroidProviders,
		RuleHash:            androidDiskRuleHash(indexResult.RuleHash, args, host),
		LibraryFactsFP:      indexResult.LibraryFacts.Fingerprint(),
		JavaSemanticFactsFP: indexResult.JavaSemanticFacts.Fingerprint(),
		CacheDir:            host.AndroidCacheDir,
		CacheWriter:         host.AndroidCacheWriter,
		GradleFindingsCache: host.GradleFindingsCache,
		MarkedRoot:          markedRoot(args.Paths),
		BackgroundSave:      host.BackgroundSave,

		ResidentResourceSourceManifest:      host.ResidentResourceSourceManifest,
		StoreResidentResourceSourceManifest: host.StoreResidentResourceSourceManifest,
		Tracker:                             androidTracker,
	})
	if androidTracker != nil {
		androidTracker.End()
	}
	if err != nil {
		return AndroidResult{}, true, fmt.Errorf("android: %w", err)
	}
	return res, true, nil
}

func mergeAndroidResult(args ProjectArgs, crossFileResult *CrossFileResult, res AndroidResult) {
	crossFileResult.Stats.Errors = append(crossFileResult.Stats.Errors, res.Stats.Errors...)
	rules.SortDispatchErrors(crossFileResult.Stats.Errors)
	// Replace, don't append: on the delta / affected-set replay paths the prior
	// findings bundle is carried forward (ApplyDelta) and already holds the last
	// run's Android findings. Drop this phase's own rules' prior rows before
	// adding the freshly regenerated set so the two copies don't double-count.
	// A no-op on the cold path (no Android rows present yet) and when res is
	// empty but a stale prior copy must still be cleared.
	base := dropFindingsByRule(crossFileResult.Findings, androidPhaseRuleIDs(args.ActiveRules))
	merged := scanner.NewFindingCollector(base.Len() + res.Findings.Len())
	merged.AppendColumns(&base)
	merged.AppendColumns(&res.Findings)
	crossFileResult.Findings = *merged.Columns()
}

// emitProjectAnalysisDiagnostics reports failures that happen after the
// DispatchPhase boundary, whose own panic diagnostic has already run.
func emitProjectAnalysisDiagnostics(reporter *diag.Reporter, allErrors, dispatchErrors []rules.DispatchError, parseErrors []error) {
	if reporter == nil {
		return
	}
	if len(allErrors) > 0 {
		seen := make(map[string]int, len(dispatchErrors))
		for _, de := range dispatchErrors {
			seen[de.Error()]++
		}
		phaseErrors := make([]rules.DispatchError, 0, len(allErrors))
		for _, de := range allErrors {
			key := de.Error()
			if seen[key] > 0 {
				seen[key]--
				continue
			}
			phaseErrors = append(phaseErrors, de)
		}
		if len(phaseErrors) > 0 {
			rules.SortDispatchErrors(phaseErrors)
			for _, de := range phaseErrors {
				reporter.Warnf("%s\n", de.Error())
			}
			reporter.Warnf("krit: %d rule panic(s) during project analysis\n", len(phaseErrors))
		}
	}
	if len(parseErrors) > 0 {
		reporter.Warnf("krit: %d file(s) failed to parse\n", len(parseErrors))
	}
}

func androidSourcePaths(args ProjectArgs, indexResult IndexResult) []string {
	kotlinPaths := args.KotlinPaths
	if kotlinPaths == nil {
		kotlinPaths = indexResult.KotlinPaths
	}
	javaPaths := args.JavaPaths
	if javaPaths == nil {
		for _, f := range indexResult.JavaFiles {
			if f != nil {
				javaPaths = append(javaPaths, f.Path)
			}
		}
	}
	return warmCacheFilePaths(args, kotlinPaths, javaPaths)
}
