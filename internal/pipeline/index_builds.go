package pipeline

import (
	"context"

	"time"

	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
)

// runCodeIndexBuild collects Java files, parses them in parallel, and
// invokes scanner.BuildIndexWithTracker to produce the cross-file code
// index. Tracker labels ("javaIndexing", "codeIndexBuild", inner
// "indexBuild") stay under the caller-supplied "crossFileAnalysis"
// parent so rule execution siblings can continue to nest under it.
func (p IndexPhase) runCodeIndexBuild(ctx context.Context, in IndexInput, result *IndexResult) {
	// Treat a nil tracker as "no perf telemetry" rather than "skip
	// this phase entirely" — callers that don't enable --perf still
	// need a populated CodeIndex so NeedsCrossFile rules see the
	// project's symbol/reference graph.
	crossTracker := in.CrossFileParentTracker
	if crossTracker == nil {
		crossTracker = perf.New(false)
	}
	parsedFiles := in.KotlinFiles
	paths := in.Paths

	crossWorkers := in.CrossFileWorkers
	if crossWorkers <= 0 {
		crossWorkers = phaseWorkerCount("crossFileAnalysis", in.CrossFileJobsFlag, len(parsedFiles))
	}

	var javaFilePaths []string
	parsedJavaFiles := in.JavaFiles

	javaTracker := crossTracker.Serial("javaIndexing")
	javaPerf := &scanner.JavaIndexPerf{}
	if len(parsedJavaFiles) == 0 {
		collectStart := time.Now()
		var err error
		if in.CrossFileJavaPaths != nil {
			javaFilePaths = append([]string(nil), in.CrossFileJavaPaths...)
		} else {
			javaFilePaths, err = scanner.CollectJavaFiles(paths, nil) // err non-fatal: Java indexing is best-effort
		}
		javaFilePaths = filterGeneratedSourcePaths(javaFilePaths, in.IncludeGenerated, GeneratedPathRoots(in.Paths), in.GeneratedSourceDirs...)
		perf.AddEntry(javaTracker, "collectJavaFiles", time.Since(collectStart))
		if err != nil && in.Verbose {
			in.logf("verbose: Java file collection: %v\n", err)
		}
		if len(javaFilePaths) > 0 {
			crossWorkers = phaseWorkerCount("crossFileAnalysis", in.CrossFileJobsFlag, len(parsedFiles)+len(javaFilePaths))
			var javaErrs []error
			parsedJavaFiles, javaErrs = scanner.ScanJavaFilesCachedForIndex(ctx, javaFilePaths, crossWorkers, in.ParseCache, javaPerf)
			if len(javaErrs) > 0 && in.Verbose {
				in.logf("verbose: Java file parsing: %d errors\n", len(javaErrs))
			}
			if in.Verbose {
				in.logf("verbose: Parsed %d Java files for cross-reference indexing\n", len(parsedJavaFiles))
			}
		}
	} else if in.Verbose {
		in.logf("verbose: Reusing %d parsed Java files for cross-reference indexing\n", len(parsedJavaFiles))
	}
	addJavaIndexPerfEntries(javaTracker, javaPerf.Snapshot())
	javaTracker.End()

	var codeIndex *scanner.CodeIndex
	crossTracker.TrackVoid("codeIndexBuild", func() {
		indexTracker := crossTracker.Serial("indexBuild")
		if in.CrossFileCacheDir != "" {
			var hit bool
			codeIndex, hit = scanner.BuildIndexCachedWithLoaders(in.CrossFileCacheDir, parsedFiles, crossWorkers, in.CodeIndexSnapshotLoader, in.CodeIndexSnapshotSaver, in.XMLFilesLoader, indexTracker, parsedJavaFiles...)
			if in.Verbose {
				if hit {
					in.logf("verbose: Cross-file index cache: HIT\n")
				} else {
					in.logf("verbose: Cross-file index cache: MISS (rebuilt + persisted)\n")
				}
			}
		} else {
			codeIndex = scanner.BuildIndexWithTracker(parsedFiles, crossWorkers, indexTracker, parsedJavaFiles...)
		}
		indexTracker.End()
	})

	result.CodeIndex = codeIndex
	result.JavaFiles = parsedJavaFiles
}

func addJavaIndexPerfEntries(tracker perf.Tracker, s scanner.JavaIndexPerfSnapshot) {
	perf.AddEntryDetails(tracker, "fileRead", time.Duration(s.FileReadNs), map[string]int64{
		"files": s.Files,
		"bytes": s.Bytes,
	}, nil)
	perf.AddEntry(tracker, "parseCacheLoad", time.Duration(s.ParseCacheLoadNs))
	perf.AddEntryDetails(tracker, "parseCacheHitSummary", 0, map[string]int64{
		"hits":   s.CacheHits,
		"misses": s.CacheMisses,
	}, nil)
	perf.AddEntry(tracker, "treeSitterParse", time.Duration(s.TreeSitterParseNs))
	perf.AddEntry(tracker, "flattenTree", time.Duration(s.FlattenTreeNs))
	perf.AddEntry(tracker, "queueParseCacheSave", time.Duration(s.QueueParseCacheSaveNs))
	perf.AddEntry(tracker, "referenceExtraction", time.Duration(s.ReferenceExtractionNs))
	perf.AddEntryDetails(tracker, "filesSummary", 0, map[string]int64{
		"files": s.Files,
		"bytes": s.Bytes,
	}, nil)
}

// runModuleIndexBuild is a verbatim port of the pre-refactor
// moduleAwareAnalysis block's indexing phase in cmd/krit/main.go. It
// discovers Gradle modules, optionally parses their dependencies, and
// builds the PerModuleIndex. The caller supplies the
// "moduleAwareAnalysis" parent tracker and End()-s it after rule
// execution siblings have run. Rule execution itself stays in main.go.
func (p IndexPhase) runModuleIndexBuild(ctx context.Context, in IndexInput, result *IndexResult) {
	// Treat a nil tracker as "no perf telemetry" rather than "skip
	// this phase entirely" — callers that don't enable --perf still
	// need result.Graph + result.ModuleIndex populated so
	// NeedsModuleIndex rules (ModuleDeadCode, PackageDependencyCycle,
	// VersionCatalogUnused, ...) actually execute. The daemon hit
	// this bug: without --perf it returned ~31k fewer findings than
	// the in-process baseline on Signal-Android because every
	// module-aware rule saw a nil Graph.
	moduleTracker := in.ModuleParentTracker
	if moduleTracker == nil {
		moduleTracker = perf.New(false)
	}

	scanRoot := in.ModuleScanRoot
	if scanRoot == "" {
		scanRoot = "."
		if len(in.Paths) > 0 {
			scanRoot = in.Paths[0]
		}
	}

	var (
		graph  *module.Graph
		modErr error
	)
	moduleTracker.TrackVoid("moduleDiscovery", func() {
		if in.RuleHashInputs.ModuleGraphModel != "" {
			// A Bazel action has no BUILD files to discover; the model
			// names the targets and their deps instead (#1694).
			graph, modErr = module.LoadBazelModuleGraph(in.RuleHashInputs.ModuleGraphModel)
			return
		}
		graph, modErr = module.DiscoverModules(ctx, scanRoot)
	})
	if modErr != nil {
		in.warnf("warning: module discovery failed, module-aware rules are skipped: %v\n", modErr)
	}
	result.Graph = graph

	if graph != nil && len(graph.Modules) > 0 && in.ModuleHasAwareRule {
		moduleNeeds := rules.CollectModuleAwareNeeds(in.ActiveRules)
		moduleWorkers := phaseWorkerCount("moduleAwareAnalysis", in.ModuleJobsFlag, len(graph.Modules))

		var pmi *module.PerModuleIndex
		if moduleNeeds.NeedsDependencies {
			moduleTracker.TrackVoid("moduleDependencies", func() {
				if err := module.ParseAllDependencies(graph); err != nil {
					in.warnf("warning: some module dependencies could not be read: %v\n", err)
				}
			})
		}
		if in.Verbose {
			in.logf("verbose: Detected %d Gradle modules\n", len(graph.Modules))
		}

		moduleTracker.TrackVoid("moduleIndexBuild", func() {
			pmi = &module.PerModuleIndex{Graph: graph}
			switch {
			case moduleNeeds.NeedsIndex:
				pmi = module.BuildPerModuleIndexWithGlobal(graph, in.SourceFiles(), moduleWorkers, result.CodeIndex)
			case moduleNeeds.NeedsFiles:
				pmi.ModuleFiles = module.GroupFilesByModule(graph, in.SourceFiles())
			}
		})

		result.ModuleIndex = pmi
	}
}
