package pipeline

// Rule hashes, cache root keys and run fingerprints, split from project.go (#2198).

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/projectroot"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
)

// projectRuleHash mirrors IndexPhase.computeRuleHash for the daemon's
// AnalysisCache write-back path. RuleHash is set on the saved cache so
// subsequent CLI lookups reject the cache when the rule set / config
// has drifted.
func projectRuleHash(activeRules []*api.Rule, cfg *config.Config) string {
	return projectRuleHashWithEditorConfig(activeRules, cfg, false)
}

func projectRuleHashWithEditorConfig(activeRules []*api.Rule, cfg *config.Config, editorConfigEnabled bool) string {
	return withOracleIdentity(cache.ComputeCacheKeyHash(cacheRuleNames(activeRules, false), cfg, editorConfigEnabled), nil)
}

// withOracleIdentity folds the krit-fir jar and oracle schema identity into a
// rule hash, so oracle-derived findings never replay across a jar upgrade.
func withOracleIdentity(ruleHash string, scanPaths []string) string {
	return hashutil.HashHex([]byte(ruleHash + "|" + oracle.CacheIdentity(scanPaths)))[:16]
}

// withProjectRootIdentity folds whether scanPaths lie under a marked project
// root into a rule hash. Under one, rules read paths relative to it
// (projectPath, rule excludes); without one, absolute paths. Adding or
// removing a marker therefore changes verdicts, and the per-file, cross-file
// and Android caches keyed on the rule hash must miss (#1834). Only the
// marker's presence counts, so a checkout moved whole keeps its hash and its
// relocated cache (#1814).
func withProjectRootIdentity(ruleHash string, scanPaths []string) string {
	if _, marked := projectroot.FindMarked(scanPaths); marked {
		return hashutil.HashHex([]byte(ruleHash + "|root=marked"))[:16]
	}
	return ruleHash
}

// markedRoot returns the marked project root of scanPaths, or "" when it is
// unmarked. Like projectroot.Find it looks at the first scan path only.
func markedRoot(scanPaths []string) string {
	root, _ := projectroot.FindMarked(scanPaths)
	return root
}

// cacheRootKey spells the marked root of scanPaths for a disk cache kept in
// repo's state directory: "" when the root is unmarked or is repo, otherwise
// the root relative to repo (absolute outside it). The daemon keeps its
// caches under a fixed repo while a nested marker can move the root that
// rule excludes match against, so those caches must key on it (#1855); a
// checkout moved whole keeps the relative spelling (#1814).
func cacheRootKey(repo string, scanPaths []string) string {
	root := markedRoot(scanPaths)
	if root == "" || repo == "" {
		return ""
	}
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	if root == repo {
		return ""
	}
	if rel, err := filepath.Rel(repo, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return root
}

// androidDiskRuleHash is the Android phase's rule hash, keyed on the marked
// root when AndroidCacheDir lives under another repo (cacheRootKey). Every
// Android disk entry, the project and Gradle bundles included, keys on it.
func androidDiskRuleHash(ruleHash string, args ProjectArgs, host ProjectHostState) string {
	return withCacheRootKey(ruleHash, cacheRootKey(host.AndroidCacheRepoDir, args.Paths))
}

// withCacheRootKey folds a cacheRootKey into ruleHash; an empty key or rule
// hash leaves it unchanged.
func withCacheRootKey(ruleHash, rootKey string) string {
	if rootKey == "" || ruleHash == "" {
		return ruleHash
	}
	return hashutil.HashHex([]byte(ruleHash + "|cacheroot=" + rootKey))[:16]
}

// crossFindingsRuleHash is the cross-file findings cache's rule hash, keyed
// on the marked root when that cache lives under another repo (#2238).
func crossFindingsRuleHash(ruleHash, rootKey string) string {
	return withCacheRootKey(ruleHash, rootKey)
}

// bundleRulesHash is the findings-bundle RunFingerprint's rule hash, keyed
// on the marked root when the bundle lives under another repo (cacheRootKey).
func bundleRulesHash(args ProjectArgs, host ProjectHostState) string {
	_, libraryScopeFP := host.libraryScopes.libraryScope(args.gradleModelDir(), args.ActiveRules)
	rulesHash := withLibraryScopeKey(projectRuleHashForArgs(args, false), libraryScopeFP)
	if key := cacheRootKey(host.FindingsBundleCacheRoot, args.Paths); key != "" {
		return hashutil.HashHex([]byte(rulesHash + "|cacheroot=" + key))[:16]
	}
	return rulesHash
}

// noTypeOracleCacheMarker is folded into the rule-name list of a
// --no-type-oracle run. Findings produced without oracle facts differ from
// oracle-backed ones, so the two must never share a cache entry.
const noTypeOracleCacheMarker = "\x00mode:no-type-oracle"

func cacheRuleNames(activeRules []*api.Rule, noTypeOracle bool) []string {
	ruleNames := make([]string, 0, len(activeRules)+1)
	for _, r := range activeRules {
		if r != nil {
			ruleNames = append(ruleNames, r.ID)
		}
	}
	if noTypeOracle {
		ruleNames = append(ruleNames, noTypeOracleCacheMarker)
	}
	// The default SDK levels (krit --min-sdk / --target-sdk) change what
	// SDK-dependent rules report on files whose build declares none, with
	// or without an Android project to fingerprint.
	if def := android.DefaultSDKLevels(); !def.IsZero() {
		ruleNames = append(ruleNames, fmt.Sprintf("%s%d/%d", defaultSDKLevelsCacheMarker, def.MinSdk, def.TargetSdk))
	}
	return ruleNames
}

// defaultSDKLevelsCacheMarker prefixes the default SDK levels in the cache rule names.
const defaultSDKLevelsCacheMarker = "\x00default-sdk-levels:"

// projectRuleHashForArgs is projectRuleHashWithEditorConfig for a hosted run:
// it additionally separates --no-type-oracle runs from oracle-backed ones.
func projectRuleHashForArgs(args ProjectArgs, editorConfigEnabled bool) string {
	return perFileRuleHash(cacheRuleNames(args.ActiveRules, args.NoTypeOracle), args.Config, editorConfigEnabled, args.ActiveRules, args.Paths, args.ModuleGraphModel)
}

// perFileRuleHash is the one place the per-file analysis cache's rule hash is
// composed from the run's inputs, for both the hosted run
// (projectRuleHashForArgs) and IndexPhase (computeRuleHash, runCacheLoad).
// A new input that changes per-file verdicts is folded in here, so the two
// paths cannot drift apart (#2198). Project-level facts (SDK levels, library
// facts and scopes) are added on top by indexAnalysisRuleHash and
// projectAnalysisCacheRuleHash.
func perFileRuleHash(ruleNames []string, cfg *config.Config, editorConfigEnabled bool, activeRules []*api.Rule, scanPaths []string, moduleGraphModel string) string {
	ruleHash := cache.ComputeCacheKeyHash(ruleNames, cfg, editorConfigEnabled)
	ruleHash = withOracleIdentity(ruleHash, scanPaths)
	ruleHash = withProjectRootIdentity(ruleHash, scanPaths)
	return withPerFileModuleGraph(ruleHash, activeRules, scanPaths, moduleGraphModel)
}

// projectAnalysisCacheRuleHash is the rule hash that keys the per-file analysis cache. It matches what IndexPhase
// computes, so it adds the project's SDK levels and library facts on top of projectRuleHashForArgs.
func projectAnalysisCacheRuleHash(args ProjectArgs, host ProjectHostState, editorConfigEnabled bool) string {
	project := preparseAndroidProject(args, host)
	_, libraryScopeFP := host.libraryScopes.libraryScope(args.gradleModelDir(), args.ActiveRules)
	if project == nil {
		return withLibraryScopeKey(projectRuleHashForArgs(args, editorConfigEnabled), libraryScopeFP)
	}
	_, libraryFactsFP := preparseProjectFingerprints(args, host)
	return withProjectFacts(projectRuleHashForArgs(args, editorConfigEnabled), project, libraryFactsFP, libraryScopeFP, args.Paths)
}

// wireAnalysisCacheLookup turns on IndexPhase.runCacheLoad when the
// host opted into lookup mode. runCacheLoad populates CacheResult so
// DispatchPhase can skip per-file rule execution on hits; the
// existing post-IndexPhase write-back wiring stays unchanged.
//
// Cache-config fields are derived from args here (rule names from
// ActiveRules, config from args.Config, scan paths from args.Paths)
// to match how the CLI runner populates the same IndexInput slots.
// RuleHash drift between daemon and CLI is the load-bearing risk
// flagged in #126 — feeding both code paths through identical inputs
// keeps the hash byte-stable.
func wireAnalysisCacheLookup(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if host.AnalysisCache == nil || !host.AnalysisCacheLookup {
		return
	}
	in.CacheEnabled = true
	in.PreloadedAnalysisCache = host.AnalysisCache
	in.CacheFilePath = host.AnalysisCacheFilePath
	in.CacheScanPaths = args.Paths
	in.CacheConfig = args.Config
	in.CacheEditorConfigEnabled = args.EditorConfigEnabled
	in.CacheRuleNames = cacheRuleNames(args.ActiveRules, args.NoTypeOracle)
	in.CacheDirty = host.AnalysisCacheDirty
	in.AnalysisCacheStore = host.AnalysisCacheStore
}

// wireRuleHashInputs fills the fields IndexPhase derives RuleHash from when
// no cache lookup is wired. RuleHash still keys the cross-file findings
// cache, and a hash without the config would replay findings across config
// changes (#1893). Same inputs as wireAnalysisCacheLookup.
func wireRuleHashInputs(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if in.CacheRuleNames != nil || (!args.NoTypeOracle && host.CrossFindingsCacheDir == "") {
		return
	}
	in.CacheRuleNames = cacheRuleNames(args.ActiveRules, args.NoTypeOracle)
	in.CacheConfig = args.Config
	in.CacheEditorConfigEnabled = args.EditorConfigEnabled
}

// wireOracleHandles fills in the oracle-related IndexInput fields when
// the caller opted in via args.OracleEnabled and the host supplied a
// daemon handle. Extracted from RunProject to keep its cyclomatic
// complexity manageable.
func wireOracleHandles(in *IndexInput, args ProjectArgs, host ProjectHostState) {
	if !args.OracleEnabled {
		return
	}
	// --input-types points at a prebuilt oracle JSON; skip the JVM
	// daemon entirely so runOracle takes the auto-detect path that
	// honours InputTypesPath. The user-supplied dump is the source of
	// truth for this call — burning JVM time would be wasted work and
	// would also lose any oracle deltas the dump captured.
	if args.InputTypesPath != "" {
		in.OracleEnabled = true
		in.OracleScanPaths = args.Paths
		return
	}
	if host.OracleDaemon == nil {
		return
	}
	in.OracleEnabled = true
	in.UseDaemon = true
	in.PrebuiltOracleDaemon = host.OracleDaemon
	in.OracleScanPaths = args.Paths
}

func preparseProjectFingerprints(args ProjectArgs, host ProjectHostState) (string, string) {
	project := host.PrebuiltAndroidProject
	if host.PrebuiltLibraryFacts != nil {
		androidFP := ""
		if project != nil {
			androidFP = libraryFactsFingerprint(project.LibraryInputPaths())
		}
		return androidFP, host.PrebuiltLibraryFacts.Fingerprint()
	}
	if project == nil {
		project = cachedDetectAndroidProject(args, host)
	}
	if project == nil {
		return "", ""
	}
	gradle := project.LibraryInputPaths()
	build := func() *librarymodel.Facts {
		return librarymodel.FactsForProfile(librarymodel.ProfileFromPaths(gradle))
	}
	if host.LibraryFactsCache != nil && len(gradle) > 0 {
		androidFP := libraryFactsFingerprint(gradle)
		return androidFP, host.LibraryFactsCache(androidFP, build).Fingerprint()
	}
	return libraryFactsFingerprint(gradle), build().Fingerprint()
}

func fingerprintPathHashMap(values map[string]string) string {
	entries := make([]string, 0, len(values))
	for path, hash := range values {
		entries = append(entries, path+"\x00"+hash)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

func fingerprintOptionalPathHashMap(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	return fingerprintPathHashMap(values)
}

func oracleFactsFingerprint(
	kotlinFiles, javaFiles []*scanner.File,
	priorSources, priorBlobs map[string]string,
	dirty map[string]bool,
	lookup func(string) string,
) string {
	if lookup == nil {
		return ""
	}
	parsed := make(map[string]bool, len(kotlinFiles)+len(javaFiles))
	values := make(map[string]string, len(kotlinFiles)+len(javaFiles)+len(priorSources))
	addParsed := func(files []*scanner.File) {
		for _, file := range files {
			if file == nil {
				continue
			}
			parsed[file.Path] = true
			values[file.Path] = priorOrCompute(priorBlobs, dirty, file.Path, func() string {
				return lookup(file.Path)
			})
		}
	}
	addParsed(kotlinFiles)
	addParsed(javaFiles)
	for path := range priorSources {
		if parsed[path] || (dirty != nil && dirty[path]) {
			continue
		}
		values[path] = priorOrCompute(priorBlobs, dirty, path, func() string {
			return lookup(path)
		})
	}
	return fingerprintPathHashMap(values)
}

// fingerprintSourceInputs returns the parse result the findings bundle key
// and its manifest hash. When no rule needs Java before dispatch the parse
// phase carries none, and IndexPhase parses the Java files the cross-file
// index reads on its own; those decide cross-file findings too, so a Java
// edit must move the key. Without them a Java-only edit kept the key and
// the daemon served the bundle of the pre-edit state (#1843).
func fingerprintSourceInputs(parseResult ParseResult, indexResult IndexResult) ParseResult {
	if len(parseResult.JavaFiles) > 0 || len(indexResult.JavaFiles) == 0 {
		return parseResult
	}
	withJava := parseResult
	withJava.JavaFiles = indexResult.JavaFiles
	return withJava
}

func computeRunFingerprint(args ProjectArgs, host ProjectHostState, parseResult ParseResult, indexResult IndexResult) (scanner.RunFingerprint, bool) {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return scanner.RunFingerprint{}, false
	}
	// Over part of the source set, SourceSet hashes only that part (paths
	// only, after a skipped parse), so a later state that shares it would
	// load this state's bundle.
	if parseResult.PartialSources {
		return scanner.RunFingerprint{}, false
	}
	rulesHash := bundleRulesHash(args, host)
	dirty := dirtyPathSet(host.SourceSetDirty)
	fp := scanner.RunFingerprint{
		Version:          args.Version,
		Rules:            rulesHash,
		Config:           rulesHash,
		SourceSet:        sourceSetFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, dirty),
		CompilerSettings: args.OracleKotlin.Identity(),
	}
	fp.CrossFile = crossFileStructuralFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorStructuralFPs, dirty)
	fp.OracleFacts = oracleFactsFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, host.PriorContentHashes, host.PriorOracleBlobHashes, dirty, indexResult.OracleBlobHash)
	if indexResult.AndroidProject != nil {
		fp.Android = libraryFactsFingerprint(indexResult.AndroidProject.LibraryInputPaths())
	}
	if indexResult.LibraryFacts != nil {
		fp.LibraryFacts = indexResult.LibraryFacts.Fingerprint()
	}
	fp.XMLInputs = xmlInputsFingerprint(host, withScanModuleScripts(indexResult.AndroidProject, args.Paths), fileSetPaths(parseResult.KotlinFiles), buildFileReadersOf(args.ActiveRules))
	fp.ModuleGraph = modelModuleGraphFingerprint(args)
	fp.CustomRules = customRulesFingerprint(args)
	return fp, true
}

// modelModuleGraphFingerprint hashes the --module-graph-model file, which
// sets the module graph in place of discovered build files (#1694), and the
// working directory its relative paths resolve against
// (module.LoadBazelModuleGraph); "" without one or without module-aware rules.
func modelModuleGraphFingerprint(args ProjectArgs) string {
	if args.ModuleGraphModel == "" {
		return ""
	}
	if _, _, moduleAware := ClassifyCrossFileNeeds(args.ActiveRules); !moduleAware {
		return ""
	}
	data, err := os.ReadFile(args.ModuleGraphModel)
	if err != nil {
		// No graph, which differs from the discovered one a run without the
		// flag reads.
		return hashutil.HashHex([]byte("unreadable\x00" + args.ModuleGraphModel))
	}
	base, err := filepath.Abs(".")
	if err != nil {
		base = "unresolved"
	}
	return hashutil.HashHex(append(append(data, 0), base...))
}

// crossFileStructuralFingerprint hashes sorted (path, structural-fp)
// pairs of every parsed Kotlin and Java file. The per-file structural
// fingerprint excludes body content (positions, whitespace, comments
// that aren't KDoc references) so intra-file body edits — the steady-
// state dev-loop case — keep the aggregate CrossFile fp stable. That
// stability is the gate the ConservativeDeltaPlanner needs to take
// the single-file delta path.
//
// Any change to a file's Symbols (added/removed/renamed/visibility/
// signature) or References (added/removed names) moves its structural
// fp, which moves the aggregate, which makes the planner refuse the
// delta and fall back to full dispatch. Safe-by-default.
// crossFileStructuralFingerprint hashes sorted (path, structural-fp)
// pairs of every parsed Kotlin and Java file. When the optional prior
// map is non-nil, unchanged paths (per the dirty set) take their
// fingerprint verbatim from prior instead of paying
// scanner.FileStructuralFingerprint per file — a ~3s cost across
// kotlin-corpus's 16 k+ files. CLI callers leave both prior and
// dirty nil and pay the full recompute.
func crossFileStructuralFingerprint(kotlinFiles, javaFiles []*scanner.File, prior map[string]string, dirty map[string]bool) string {
	prewarmStructuralFingerprints(prior, dirty, kotlinFiles, javaFiles)
	entries := make([]string, 0, len(kotlinFiles)+len(javaFiles))
	add := func(f *scanner.File) {
		if f == nil {
			return
		}
		fp := priorOrCompute(prior, dirty, f.Path, func() string {
			return scanner.FileStructuralFingerprint(f)
		})
		entries = append(entries, f.Path+"\x00"+fp)
	}
	for _, f := range kotlinFiles {
		add(f)
	}
	for _, f := range javaFiles {
		add(f)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

// sourceSetFingerprint hashes sorted (path, content-hash) tuples of
// every parsed Kotlin and Java file. Same prior/dirty reuse shape as
// crossFileStructuralFingerprint: unchanged paths take their hash
// verbatim from prior, only dirty paths get rehashed.
func sourceSetFingerprint(kotlinFiles, javaFiles []*scanner.File, prior map[string]string, dirty map[string]bool) string {
	entries := make([]string, 0, len(kotlinFiles)+len(javaFiles))
	add := func(f *scanner.File) {
		if f == nil {
			return
		}
		hash := priorOrCompute(prior, dirty, f.Path, func() string {
			return hashutil.Default().HashContent(f.Path, f.Content)
		})
		entries = append(entries, f.Path+"\x00"+hash)
	}
	for _, f := range kotlinFiles {
		add(f)
	}
	for _, f := range javaFiles {
		add(f)
	}
	sort.Strings(entries)
	return hashutil.HashHex([]byte(strings.Join(entries, "\x01")))
}

// prewarmStructuralFingerprints computes, in parallel, the structural
// fingerprint of every file that priorOrCompute would recompute, so the
// serial loops that consume them only read the per-File memo.
func prewarmStructuralFingerprints(prior map[string]string, dirty map[string]bool, fileSets ...[]*scanner.File) {
	var todo []*scanner.File
	for _, files := range fileSets {
		for _, f := range files {
			if f == nil {
				continue
			}
			if prior != nil && (dirty == nil || !dirty[f.Path]) {
				if _, ok := prior[f.Path]; ok {
					continue
				}
			}
			todo = append(todo, f)
		}
	}
	if len(todo) < 2 {
		return
	}
	forEachParallel(len(todo), sysres.CPUs(), func(i int) {
		scanner.FileStructuralFingerprint(todo[i])
	})
}

// priorOrCompute returns prior[path] when the path is NOT in the
// dirty set (meaning the watcher believes the file hasn't changed
// since prior was computed). When the path IS dirty, the dirty set
// is nil (no opinion), or the prior map lacks the entry, compute is
// invoked. Used by buildManifestData and the *WithPrior fingerprint
// helpers so daemon callers can skip ~3s per call of recomputing
// per-file hashes / structural fingerprints across the unchanged
// 16 k+ files of a kotlin-corpus scan.
func priorOrCompute(prior map[string]string, dirty map[string]bool, path string, compute func() string) string {
	if prior != nil {
		if dirty == nil || !dirty[path] {
			if v, ok := prior[path]; ok {
				return v
			}
		}
	}
	return compute()
}

// augmentDirtyWithStatDrift returns host.SourceSetDirty extended with
// any parsed file whose current on-disk stat differs from the manifest's
// recorded FileStats. Closes the across-session staleness gap where
// files are edited while the daemon is down: the watcher's dirty set
// is empty on the next analyze (no events observed), and
// priorOrCompute would otherwise return the stored stale content
// hashes, which makes runFP match a prior bundle key and serves stale
// findings.
//
// Returns SourceSetDirty unchanged when host.PriorFileStats is nil
// (CLI path, no prior session to compare against) or when no parsed
// file's stat has drifted (steady-state warm path).
//
// The function preserves the host's nil-vs-empty-slice contract:
//   - host.SourceSetDirty=nil + no drift → return nil (no opinion)
//   - host.SourceSetDirty=[] + no drift → return [] (clean source set)
//   - any drift → return a non-nil slice containing observed dirty +
//     drifted paths so downstream priorOrCompute calls recompute.
func augmentDirtyWithStatDrift(host ProjectHostState, parseResult ParseResult) []string {
	if host.PriorFileStats == nil {
		return host.SourceSetDirty
	}
	existing := make(map[string]bool, len(host.SourceSetDirty))
	for _, p := range host.SourceSetDirty {
		existing[p] = true
	}
	var drifted []string
	check := func(f *scanner.File) {
		if f == nil || existing[f.Path] {
			return
		}
		prior, ok := host.PriorFileStats[f.Path]
		if !ok {
			return
		}
		current, statOK := statForPath(f.Path)
		if !statOK || prior != current {
			drifted = append(drifted, f.Path)
			existing[f.Path] = true
		}
	}
	for _, f := range parseResult.KotlinFiles {
		check(f)
	}
	for _, f := range parseResult.JavaFiles {
		check(f)
	}
	if len(drifted) == 0 {
		return host.SourceSetDirty
	}
	out := make([]string, 0, len(host.SourceSetDirty)+len(drifted))
	out = append(out, host.SourceSetDirty...)
	out = append(out, drifted...)
	return out
}

// augmentDirtyWithAddedJavaDrift extends the dirty set with the Java files
// IndexPhase added to the fingerprint inputs whose stat drifted. The drift
// check on the parse could not see them, so a Java edit made while no daemon
// ran kept the prior manifest's hash and hit the bundle (#1893).
func augmentDirtyWithAddedJavaDrift(host ProjectHostState, parseResult, sourceInputs ParseResult) []string {
	if len(parseResult.JavaFiles) > 0 || len(sourceInputs.JavaFiles) == 0 {
		return host.SourceSetDirty
	}
	return augmentDirtyWithStatDrift(host, ParseResult{JavaFiles: sourceInputs.JavaFiles})
}

// dirtyPathSet materialises a host's SourceSetDirty slice into a
// set for O(1) lookup. nil slice and empty slice are both treated
// as "no dirty paths"; the caller's nil-vs-non-nil semantics on the
// slice still drive whether priorOrCompute consults the prior map.
func dirtyPathSet(dirty []string) map[string]bool {
	if len(dirty) == 0 {
		return nil
	}
	set := make(map[string]bool, len(dirty))
	for _, p := range dirty {
		set[p] = true
	}
	return set
}

// DirtyPathsAllInManifest reports whether every watcher-dirty path names a file
// the prior manifest already knows (see dirtyPathsAllInManifest). A daemon uses
// it to tell an edit of a known file from a created, renamed-to or moved-in one
// before it trusts source-path lists taken from that manifest.
func DirtyPathsAllInManifest(dirty []string, manifest map[string]string, scanRoots []string) bool {
	return dirtyPathsAllInManifest(dirty, manifest, scanRoots)
}

// pinnedCustomRulesFingerprint is the run's custom-rules fingerprint, or "" when no findings bundle is wired: only the
// bundle keys on it, so an uncached scan skips its walk of the source roots (#2236).
func pinnedCustomRulesFingerprint(args ProjectArgs, host ProjectHostState) string {
	if host.FindingsBundleStore == nil || host.FindingsBundleCacheRoot == "" {
		return ""
	}
	return customRulesFingerprint(args)
}
