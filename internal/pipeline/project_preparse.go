package pipeline

// Pre-parse findings bundle fingerprint and source path discovery, split from project.go (#2198).

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/perf"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// preparseBundleFingerprintTracked computes the bundle fingerprint
// used to decide whether the warm findings-bundle path can serve the
// request. When tracker is non-nil, sub-steps record their
// wall-clock under "manifestLoad", "sourcePaths", "fileStatsMatch",
// and "projectFingerprints" so --perf can show where warm-path
// bundle fingerprinting spends time. tracker may be nil (CLI path /
// non-perf calls), in which case the scopes are elided to keep the
// hot path zero-overhead.
func preparseBundleFingerprintTracked(args ProjectArgs, host ProjectHostState, tracker perf.Tracker) (scanner.RunFingerprint, []*scanner.File, []*scanner.File, bool) {
	return preparseBundleFingerprintWithPaths(args, host, tracker, func(prior scanner.FindingsBundleManifest) ([]string, []string, bool) {
		return preparseSourcePaths(args, host, prior)
	}, priorOracleFacts)
}

// priorOracleFacts is the daemon pre-parse check's OracleFacts component: the
// oracle has not run yet when the daemon checks, so it can only reuse the
// facts the prior manifest recorded.
func priorOracleFacts(prior scanner.FindingsBundleManifest, _, _ []*scanner.File) string {
	return fingerprintOptionalPathHashMap(prior.OracleBlobHashes)
}

// preparseBundleFingerprintWithPaths computes the pre-parse bundle
// fingerprint. sourcePaths supplies the source set and oracleFacts the
// OracleFacts component. Every other component is recomputed from current
// inputs except SourceSet and CrossFile, which the prior manifest's
// per-file hashes supply once every file's recorded (size, mtime) matches.
func preparseBundleFingerprintWithPaths(
	args ProjectArgs,
	host ProjectHostState,
	tracker perf.Tracker,
	sourcePaths func(scanner.FindingsBundleManifest) ([]string, []string, bool),
	oracleFacts func(prior scanner.FindingsBundleManifest, kotlinFiles, javaFiles []*scanner.File) string,
) (scanner.RunFingerprint, []*scanner.File, []*scanner.File, bool) {
	track := func(name string, fn func()) {
		if tracker == nil {
			fn()
			return
		}
		tracker.TrackVoid(name, fn)
	}

	key := scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, args.Paths)
	if key == "" {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	var (
		prior scanner.FindingsBundleManifest
		ok    bool
	)
	track("manifestLoad", func() { prior, ok = loadBundleManifest(host, key) })
	if !ok || len(prior.StructuralFPs) == 0 {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	// A source file the watcher reports as changed is never vouched for by the
	// manifest's recorded (size, mtime): a call that raced the event can have
	// recorded the new stat against content it analyzed before the edit, and
	// the stat then matches while the recorded content hash is the old one.
	// The post-parse path rehashes dirty files, so it is the one that decides.
	if hasDirtySourcePath(host.SourceSetDirty) {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	var kotlinPaths, javaPaths []string
	track("sourcePaths", func() {
		kotlinPaths, javaPaths, ok = sourcePaths(prior)
	})
	if !ok {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	paths := append(append([]string(nil), kotlinPaths...), javaPaths...)
	// Snapshot the watcher's version BEFORE the (potentially skipped)
	// stat sweep so a concurrent watcher event between the snapshot
	// and a successful match invalidates the resulting memo on its
	// own — we never store a "clean" record under a stale version.
	var preStatVersion uint64
	if host.SourceMTimeVersion != nil {
		preStatVersion = host.SourceMTimeVersion()
	}
	var statsOK bool
	track("fileStatsMatch", func() {
		// BundleStatsClean cache hit: when the watcher hasn't seen a
		// source-path event since the last successful sweep AND the
		// cache records a clean version for this manifest, the sweep
		// result is necessarily true — every file stat we would
		// re-check is still the one the prior sweep verified. Skip
		// the 18k os.Stat calls.
		if host.BundleStatsClean != nil && host.BundleStatsClean(key) {
			statsOK = true
			return
		}
		statsOK = fileStatsMatch(paths, prior.FileStats)
	})
	if !statsOK {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	if host.MarkBundleStatsClean != nil {
		host.MarkBundleStatsClean(key, preStatVersion)
	}
	rulesHash := bundleRulesHash(args, host)
	var androidFP, libraryFactsFP string
	track("projectFingerprints", func() {
		androidFP, libraryFactsFP = preparseProjectFingerprints(args, host)
	})
	var xmlFP string
	track("xmlInputs", func() {
		xmlFP = xmlInputsFingerprint(host, withScanModuleScripts(preparseAndroidProject(args, host), args.Paths), kotlinPaths, buildFileReadersOf(args.ActiveRules))
	})
	kotlinFiles := filesForPaths(kotlinPaths, scanner.LangKotlin)
	javaFiles := filesForPaths(javaPaths, scanner.LangJava)
	oracleFP := oracleFacts(prior, kotlinFiles, javaFiles)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        fingerprintPathHashMap(prior.ContentHashes),
		CrossFile:        fingerprintPathHashMap(prior.StructuralFPs),
		OracleFacts:      oracleFP,
		Android:          androidFP,
		LibraryFacts:     libraryFactsFP,
		CompilerSettings: args.OracleKotlin.Identity(),
		XMLInputs:        xmlFP,
		ModuleGraph:      modelModuleGraphFingerprint(args),
		CustomRules:      customRulesFingerprint(args),
	}
	if fp != prior.Fingerprint {
		return scanner.RunFingerprint{}, nil, nil, false
	}
	return fp, kotlinFiles, javaFiles, true
}

// hasDirtySourcePath reports whether dirty names a Kotlin, Kotlin script or
// Java file.
func hasDirtySourcePath(dirty []string) bool {
	for _, p := range dirty {
		switch filepath.Ext(p) {
		case ".kt", ".kts", ".java":
			return true
		}
	}
	return false
}

func preparseSourcePaths(args ProjectArgs, host ProjectHostState, prior scanner.FindingsBundleManifest) ([]string, []string, bool) {
	if host.SourceSetClean || dirtyPathsAllInManifest(host.SourceSetDirty, prior.ContentHashes, args.Paths) {
		kotlinPaths, javaPaths := pathsFromManifest(prior.ContentHashes)
		return filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...),
			filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...), true
	}
	kotlinPaths, err := scanner.CollectKotlinFiles(args.Paths, nil)
	if err != nil {
		return nil, nil, false
	}
	kotlinPaths = filterGeneratedSourcePaths(kotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	javaPaths, err := collectJavaPathsForFingerprint(args)
	if err != nil {
		return nil, nil, false
	}
	javaPaths = filterGeneratedSourcePaths(javaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	return kotlinPaths, javaPaths, true
}

// callerSourcePaths is the source set the parse phase would build from the
// caller's own discovery (args.KotlinPaths / args.JavaPaths): the same
// generated-source filter, and Java only when an active rule needs it.
// Any difference from the set the prior manifest recorded (an allowlisted
// generated file, a file that failed to read, an exclude the fallback
// collection does not apply) makes fileStatsMatch fail, so it can only
// cost a miss, never a stale hit.
func callerSourcePaths(args ProjectArgs) ([]string, []string, bool) {
	if args.KotlinPaths == nil {
		return nil, nil, false
	}
	kotlinPaths := filterGeneratedSourcePaths(args.KotlinPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	var javaPaths []string
	caps := unionNeeds(args.ActiveRules)
	if caps.Has(api.NeedsCrossFile) || caps.Has(api.NeedsParsedFiles) || NeedsJavaSourceDispatch(args.ActiveRules) {
		if args.JavaPaths == nil {
			return nil, nil, false
		}
		javaPaths = filterGeneratedSourcePaths(args.JavaPaths, args.IncludeGenerated, GeneratedPathRoots(args.Paths), args.GeneratedSourceDirs...)
	}
	return kotlinPaths, javaPaths, true
}

// preparseBundleAnalysis is RunProjectAnalysis's pre-parse findings-bundle
// hit: when every source file's stat and every other run input match the
// prior manifest, the stored bundle is exactly what the post-parse path
// would load, so the run skips parsing, indexing and dispatch. It returns
// the same shape a post-parse bundle hit produces; the files carry paths
// only, which is all a bundle-hit consumer reads.
func preparseBundleAnalysis(args ProjectArgs, host ProjectHostState) (ProjectAnalysisResult, bool) {
	if !preParseBundleShortcutAllowed(args, host) || host.Preparse != nil {
		return ProjectAnalysisResult{}, false
	}
	var tracker perf.Tracker
	if host.Tracker != nil && host.Tracker.IsEnabled() {
		tracker = host.Tracker.Serial("bundleHit")
	}
	start := time.Now()
	// The CLI loads the oracle before the analysis starts, so the current
	// run's facts are known here: hash them exactly as computeRunFingerprint
	// does on the CLI path (no prior maps, no dirty set) rather than trusting
	// the prior manifest's. A different --input-types dump, an oracle run
	// after a no-oracle one, or the reverse then cannot replay the other
	// run's findings.
	currentOracleFacts := func(_ scanner.FindingsBundleManifest, kotlinFiles, javaFiles []*scanner.File) string {
		return oracleFactsFingerprint(kotlinFiles, javaFiles, nil, nil, nil, host.OracleBlobHash)
	}
	fp, kotlinFiles, javaFiles, ok := preparseBundleFingerprintWithPaths(args, host, tracker, func(scanner.FindingsBundleManifest) ([]string, []string, bool) {
		return callerSourcePaths(args)
	}, currentOracleFacts)
	var cached *scanner.FindingColumns
	if ok {
		load := func() {
			c, found := host.FindingsBundleStore.Load(host.FindingsBundleCacheRoot, fp)
			if found && c != nil {
				cached = c
			}
		}
		if tracker != nil {
			tracker.TrackVoid("bundleLoad", load)
		} else {
			load()
		}
	}
	recordBundleOutcome(tracker, cached != nil)
	if tracker != nil {
		tracker.End()
	}
	if cached == nil {
		return ProjectAnalysisResult{}, false
	}
	parseResult := ParseResult{
		KotlinFiles: kotlinFiles,
		JavaFiles:   javaFiles,
		Paths:       args.Paths,
		ActiveRules: args.ActiveRules,
	}
	// Report the incremental analysis cache the way the post-parse path
	// does (its stats appear in the JSON report), from the same lookup.
	var indexResult IndexResult
	if host = awaitAnalysisCacheFuture(host); host.AnalysisCache != nil && host.AnalysisCacheLookup && !args.OracleEnabled {
		warmKotlin, warmJava := warmSourcePaths(args)
		filePaths := warmCacheFilePaths(args, warmKotlin, warmJava)
		ruleHash := projectAnalysisCacheRuleHash(args, host, args.EditorConfigEnabled)
		indexResult.CacheResult, indexResult.CacheStats = warmAnalysisCacheResult(args, host, filePaths, ruleHash)
		indexResult.Cache = host.AnalysisCache
		indexResult.RuleHash = ruleHash
	}
	return ProjectAnalysisResult{
		ParseResult:       parseResult,
		IndexResult:       indexResult,
		CrossFileResult:   CrossFileResult{Findings: *cached},
		FilesScanned:      len(kotlinFiles) + len(javaFiles),
		RunFP:             fp,
		FindingsBundleHit: true,
		PhaseTimingsMs:    PhaseTimingsMs{Parse: time.Since(start).Milliseconds()},
	}, true
}

// dirtyPathsAllInManifest reports whether every path in dirty is also
// a key in the prior manifest's ContentHashes — i.e., every recent
// edit is an UPDATE of a previously-indexed file rather than an ADD
// or DELETE that would change the source set. When that holds the
// caller can reuse the prior manifest's path list and skip a fresh
// filesystem walk, which costs 30-40s on kotlin-corpus scale when the
// OS dentry cache is cold.
//
// scanRoots threads through the analyze call's args.Paths so the
// comparison is robust to a path-convention mismatch between dirty and
// manifest. The watcher always Touches with absolute paths (fsnotify
// reports them as registered, and the daemon registers an absolute
// root), but the manifest stores paths exactly as scanner.CollectKotlinFiles
// emits them — relative when the CLI passes "." (the common case), or
// absolute when the CLI passes an absolute path. Without a fallback,
// a one-file ABI edit on kotlin-corpus drops the warm path into a
// 30-40s CollectKotlinFiles walk every time.
//
// nil dirty means "host has no opinion" and we return false so the
// caller falls back to walking. Empty dirty is a clean source set,
// also acceptable.
func dirtyPathsAllInManifest(dirty []string, manifest map[string]string, scanRoots []string) bool {
	if dirty == nil {
		return false
	}
	if len(manifest) == 0 {
		return len(dirty) == 0
	}
	absRoots := make([]string, 0, len(scanRoots))
	for _, r := range scanRoots {
		if r == "" {
			continue
		}
		if abs, err := filepath.Abs(r); err == nil {
			absRoots = append(absRoots, abs)
		}
	}
	for _, p := range dirty {
		if pathInManifest(p, manifest, absRoots) {
			continue
		}
		return false
	}
	return true
}

// pathInManifest reports whether p resolves to a manifest key under any
// reasonable path-convention reading of p:
//
//   - Direct hit on the raw path (covers manifest and dirty both using
//     the same convention — relative-relative or absolute-absolute).
//   - Relativized against each scan root (covers absolute dirty path
//     against relative manifest).
//   - Joined under each scan root (covers relative dirty against
//     absolute manifest).
//
// The double-check is cheap (a couple of filepath.Rel calls per dirty
// entry, dirty is typically O(1) per analyze) and lets the fast path
// fire regardless of which side normalized.
func pathInManifest(p string, manifest map[string]string, absRoots []string) bool {
	if _, ok := manifest[p]; ok {
		return true
	}
	for _, root := range absRoots {
		if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
			if _, ok := manifest[rel]; ok {
				return true
			}
		}
		joined := filepath.Join(root, p)
		if _, ok := manifest[joined]; ok {
			return true
		}
	}
	return false
}

func pathsFromManifest(hashes map[string]string) ([]string, []string) {
	var kotlinPaths, javaPaths []string
	for path := range hashes {
		if strings.HasSuffix(path, ".java") {
			javaPaths = append(javaPaths, path)
		} else {
			kotlinPaths = append(kotlinPaths, path)
		}
	}
	sort.Strings(kotlinPaths)
	sort.Strings(javaPaths)
	return kotlinPaths, javaPaths
}

func collectJavaPathsForFingerprint(args ProjectArgs) ([]string, error) {
	caps := unionNeeds(args.ActiveRules)
	if !caps.Has(api.NeedsCrossFile) && !caps.Has(api.NeedsParsedFiles) && !NeedsJavaSourceDispatch(args.ActiveRules) {
		return nil, nil
	}
	return scanner.CollectJavaFiles(args.Paths, nil)
}

// filterGeneratedSourcePaths drops generated sources, reading the
// "/generated/" folder check below roots (GeneratedPathRoots) so the path set
// matches what the parse phase analyses (#2242).
func filterGeneratedSourcePaths(paths []string, includeGenerated bool, roots []string, generatedDirs ...string) []string {
	if includeGenerated {
		return paths
	}
	// Allocate a fresh slice — callers pass args.KotlinPaths /
	// args.JavaPaths whose backing arrays are owned by the CLI runner.
	// A paths[:0] in-place rewrite would mutate those caller slices
	// and leave duplicate entries in their tails, causing parse and
	// dispatch to process the same files multiple times.
	filtered := make([]string, 0, len(paths))
	for _, path := range paths {
		if !IsGeneratedSourcePathUnder(path, roots, generatedDirs) {
			filtered = append(filtered, path)
		}
	}
	return filtered
}

func fileStatsMatch(paths []string, prior map[string]scanner.FileStat) bool {
	if len(paths) != len(prior) {
		return false
	}
	for _, path := range paths {
		current, ok := statForPath(path)
		if !ok || prior[path] != current {
			return false
		}
	}
	return true
}

func statForPath(path string) (scanner.FileStat, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return scanner.FileStat{}, false
	}
	return scanner.FileStat{
		Size:            info.Size(),
		ModTimeUnixNano: info.ModTime().UnixNano(),
	}, true
}

func filesForPaths(paths []string, lang scanner.Language) []*scanner.File {
	files := make([]*scanner.File, 0, len(paths))
	for _, path := range paths {
		files = append(files, &scanner.File{Path: path, Language: lang})
	}
	return files
}

// cachedDetectAndroidProject routes the project-fingerprint and
// resource-source paths through the same daemon-resident
// AndroidProjectCache that IndexPhase.detectAndroidProject uses, so
// preparseBundleFingerprint doesn't pay the ~1s DetectProject tree walk
// twice per analyze. Falls back to a fresh DetectProject when the host
// has no cache wired (CLI path).
func cachedDetectAndroidProject(args ProjectArgs, host ProjectHostState) *android.Project {
	if host.AndroidProjectCache == nil {
		return android.DetectProject(args.Paths)
	}
	return host.AndroidProjectCache(androidProjectFingerprint(args.Paths), func() *android.Project {
		return android.DetectProject(args.Paths)
	})
}

// preparseAndroidProject returns the Android project the pre-parse
// fingerprints are computed from, resolved the way preparseProjectFingerprints
// does.
func preparseAndroidProject(args ProjectArgs, host ProjectHostState) *android.Project {
	if host.PrebuiltAndroidProject != nil {
		return host.PrebuiltAndroidProject
	}
	return cachedDetectAndroidProject(args, host)
}

func fileSetPaths(files []*scanner.File) []string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		if f != nil {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// xmlInputsFingerprint hashes the XML inputs that feed cross-file and Android
// rules, so the findings bundle cannot outlive an XML-only edit (layouts,
// manifests and navigation graphs contribute class references to the code
// index; manifests and res/ directories feed the Android rules), plus the
// build scripts and version catalogs the manifest rules read next to them
// (reads says which), and the module SDK levels. It returns "" when the
// project has no XML, build script or SDK level, which keeps the bundle key
// unchanged for such projects. A library module may have no manifest, so its
// build script alone still keys the bundle (#1856).
//
// The class-reference XML set comes from the host's resident XMLFilesLoader
// when wired, so a warm daemon run re-reads nothing until the watcher bumps
// the XML version. The manifests, res/ directories and build scripts are
// hashed through the stat-keyed hashutil memo, which re-reads only files
// whose size or mtime moved. kotlinPaths only locates the module roots for the XML walk. Callers pass the project
// through withScanModuleScripts, so a scan below a module root keys the bundle on that module's build script too.
func xmlInputsFingerprint(host ProjectHostState, project *android.Project, kotlinPaths []string, reads buildFileReaders) string {
	build := func() []*scanner.XMLCacheFile {
		return scanner.LoadXMLFilesForCache(filesForPaths(kotlinPaths, scanner.LangKotlin))
	}
	var xmlFiles []*scanner.XMLCacheFile
	if host.XMLFilesLoader != nil {
		xmlFiles = host.XMLFilesLoader(build)
	} else {
		xmlFiles = build()
	}
	var manifests, resDirs []string
	if project != nil {
		manifests = append(manifests, project.ManifestPaths...)
		resDirs = project.ResDirs
	}
	sdkLevels := sdkLevelsFingerprint(project)
	hasBuildFiles := readsBuildFiles(project, reads)
	if len(xmlFiles) == 0 && len(manifests) == 0 && len(resDirs) == 0 && sdkLevels == "" && !hasBuildFiles {
		return ""
	}
	if reads.moduleGraph && project != nil {
		// Reads each manifest once for both its hash and the module-graph check below.
		projectBuildGraphs(project)
	}
	h := hashutil.Hasher().New()
	for _, f := range xmlFiles {
		if f == nil {
			continue
		}
		_, _ = h.Write([]byte(f.Path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(f.Hash))
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte{1})
	if len(manifests) > 0 {
		sort.Strings(manifests)
		_, _ = h.Write([]byte(AndroidPhase{}.manifestBundleFingerprint(manifests)))
	}
	_, _ = h.Write([]byte{2})
	if len(resDirs) > 0 {
		_, _ = h.Write([]byte(mergedResourceIndexFingerprint(resDirs)))
	}
	// Module SDK levels come from build scripts the hashes above do not cover, and so do the plugin ids their
	// version-catalog aliases resolve to, which a scan below the module root holds no catalog for (#1982).
	_, _ = h.Write([]byte{3})
	_, _ = h.Write([]byte(sdkLevels))
	_, _ = h.Write([]byte("|plugins=" + modulePluginsFingerprint(project)))
	// Manifest rules read the res of every source set of a manifest's module (and a flat module's res), which
	// project detection may not list in ResDirs.
	_, _ = h.Write([]byte{4})
	var moduleRes resDirFingerprints
	for _, m := range manifests {
		_, _ = h.Write([]byte(AndroidInput{Project: project}.manifestModuleFP(m, &moduleRes)))
		_, _ = h.Write([]byte{0})
	}
	// Manifest and manifest-source rules also read the build scripts themselves (plugins, namespace, project
	// dependencies), the version catalogs their aliases resolve through, and the module graph of each manifest's
	// build, settings file included, which can lie outside the scan paths. A Groovy build.gradle is not a source file
	// the SourceSet hash covers (#1625, #1800, #1853).
	if hasBuildFiles {
		_, _ = h.Write([]byte{5})
		if fp, ok := buildFilesFingerprint(project, reads); ok {
			_, _ = h.Write([]byte(fp))
		} else {
			_, _ = h.Write([]byte("err"))
		}
		// gradle.properties files and version catalogs next to the scripts the scan holds (#1975).
		_, _ = h.Write([]byte{6})
		_, _ = h.Write([]byte(gradleFilesFingerprint(project)))
	}
	// Some manifest rules read res/xml files beside the manifest that neither the res directories above nor the
	// module fingerprint cover: test source sets and res* folders (rules.ReadsManifestResXML).
	if reads.manifestResXML && len(manifests) > 0 {
		_, _ = h.Write([]byte{7})
		writeManifestResXMLHashes(h, manifests)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// readsBuildFiles reports whether the rules can read build files for the project: its scanned build scripts, the
// build script and catalogs of each manifest, and, for a resource rule that reads build files, those beside each res
// directory, which a scan of only res directories doesn't hold (#1883).
func readsBuildFiles(project *android.Project, reads buildFileReaders) bool {
	if project == nil {
		return false
	}
	return len(project.GradlePaths) > 0 || len(project.ManifestPaths) > 0 || (reads.resources != nil && len(project.ResDirs) > 0)
}
