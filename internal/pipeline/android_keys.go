package pipeline

import (
	"encoding/hex"
	"hash"
	"os"
	"path/filepath"
	"sort"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
)

// resourceKey is the cache key for the dispatcher's per-resDir resource
// rules. The active resource-deps mask is folded in so toggling the
// rule set's resource needs flips the key correctly.
//
// JavaSemanticFactsFP is intentionally NOT folded in: resource rules
// dispatch on files with scanner.LangXML, and the only consumer of
// ctx.JavaSemanticFacts (semantic_rule_helpers.javaSemanticCallFact)
// hard-gates on scanner.LangJava and returns no facts otherwise. So
// rotating Java semantic facts (which happens on every .java edit
// when JavaFacts-needing rules are active) cannot change resource
// findings — including the fingerprint would force a full
// resourceRuleChecks rerun on every Java edit even though the
// resource-rule output is byte-identical. Same reasoning applies to
// the other XML-only keys below.
//
// withSources selects the entry for a res directory a resource rule reads the
// parsed sources for (Dispatcher.ResourceReadsSources), which keys on the
// whole source set as well; see resourceRulesSourceFP.
func (in AndroidInput) resourceKey(resDir, resDirFP string, deps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, withSources bool) string {
	sources, ok := in.resourceRulesSourceFP(withSources)
	if !ok {
		return ""
	}
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindResources,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        resDirFP,
		// Pack (resDir path, deps mask, valueKinds mask) into Extra so
		// rule-set masks flipping invalidates the cache and so two
		// identical-content resDirs at different paths don't share an
		// entry.
		Extra: resDir + "\x00" + uintptrToHex(uint64(deps)) + "\x00" + uintptrToHex(uint64(valueKinds)) + sources + in.resourceDirBuildInfoKey(resDir),
	})
}

// resourceRulesSourceFP is the part of a resource-rule cache key that covers
// the parsed sources (#1860): "" when no active resource rule reads them.
// Otherwise a directory's entry is either source-free, for res content no
// rule reads the sources for, so a source edit leaves it a hit, or, with
// withSources, keyed on the whole source set, so an edit that changes
// OnClick's verdict misses. The source-free marker keeps those entries apart
// from ones written before OnClick read the sources at all. ok is false when
// the fingerprint cannot be computed; the caller then caches nothing.
func (in AndroidInput) resourceRulesSourceFP(withSources bool) (string, bool) {
	if !hasResourceRulesReadingSources(in.ActiveRules) {
		return "", true
	}
	if !withSources {
		return "\x00sources-free", true
	}
	fp, ok := in.resourceRuleSources().fingerprint()
	if !ok {
		return "", false
	}
	return "\x00sources\x00" + fp, true
}

// uintptrToHex returns a fixed-width hex representation of v for use in
// cache key composition. Stable across architectures since we always
// emit 16 hex chars regardless of value width.
func uintptrToHex(v uint64) string {
	const digits = "0123456789abcdef"
	var buf [16]byte
	for i := 15; i >= 0; i-- {
		buf[i] = digits[v&0xf]
		v >>= 4
	}
	return string(buf[:])
}

// manifestKey / manifestBundleKey: manifest rules dispatch on
// scanner.LangXML AndroidManifest.xml files. JavaSemanticFactsFP is
// dropped for the same reason as resourceKey — manifest rules cannot
// observe Java semantic facts. See the resourceKey comment.
func (in AndroidInput) manifestKey(contentHash, scopeFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindManifest,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        contentHash,
		Extra:          scopeFP,
	})
}

// manifestKeyScope computes, for each manifest of one run, the part of its key beyond manifestInputFP (#1960). A
// manifest rule sees one manifest and reads its own module's files, so no other manifest, res directory or build
// script enters the key, and an edit of one module misses that module's manifest alone. What it covers:
//   - the build script lookupManifestGradleInfo reads for the manifest and the version catalogs its aliases resolve
//     through (gradleInfoResolver), when a manifest rule reads them (rules.ReadsManifestGradleInfo). A catalog every
//     module's aliases resolve through, or a settings edit that changes the catalogs imported, moves every key;
//   - the files the SDK-level walk reads for the module, when a rule reads it (rules.ReadsManifestSDKLevels);
//   - the res/xml files of every source set beside the manifest, test ones included, when a rule reads them
//     (rules.ReadsManifestResXML, #2224);
//   - shared: inputs every manifest's findings depend on: when ExportedPreferenceActivityManifest is active, the
//     PreferenceActivity facts it reads from the sources (manifestSourceFacts.keyFingerprint, #2223).
//
// The RTL main projects RtlEnabledManifest reads are keyed in RuleHash (withRtlMains).
type manifestKeyScope struct {
	gradleInfo bool
	sdkLevels  bool
	resXML     bool
	shared     string
	resolver   *gradleInfoResolver
	// prepared holds the fingerprints prepare computed.
	prepared map[string]string
}

func (in AndroidInput) newManifestKeyScope(shared string) *manifestKeyScope {
	return &manifestKeyScope{
		gradleInfo: rules.ReadsManifestGradleInfo(in.ActiveRules),
		sdkLevels:  rules.ReadsManifestSDKLevels(in.ActiveRules),
		resXML:     rules.ReadsManifestResXML(in.ActiveRules),
		shared:     shared,
		resolver:   newGradleInfoResolver(),
	}
}

// prepare computes the fingerprints of the manifests across workers, for the bundle key and then each manifest's.
func (s *manifestKeyScope) prepare(manifests []string, workers int) {
	fps := make([]string, len(manifests))
	forEachParallel(len(manifests), workers, func(i int) { fps[i] = s.compute(manifests[i]) })
	s.prepared = make(map[string]string, len(manifests))
	for i, manifest := range manifests {
		s.prepared[manifest] = fps[i]
	}
}

func (s *manifestKeyScope) fingerprint(manifest string) string {
	if fp, ok := s.prepared[manifest]; ok {
		return fp
	}
	return s.compute(manifest)
}

func (s *manifestKeyScope) compute(manifest string) string {
	h := hashutil.Hasher().New()
	_, _ = h.Write([]byte("shared\x00" + s.shared + "\x00"))
	if s.gradleInfo {
		_, _ = h.Write([]byte("gradle-info\x00" + s.resolver.fingerprint([]string{manifest}, 1) + "\x00"))
	}
	if s.sdkLevels {
		// RtlEnabledManifest resolves the levels of a layout path in the res directory beside the manifest, and
		// ObsoleteSdkIntManifest those of the manifest itself.
		_, _ = h.Write([]byte("sdk-levels\x00"))
		writeUnscannedFileHashes(h, hashutil.Default(), android.SDKLevelInputs(filepath.Join(filepath.Dir(manifest), "res", "layout", "x.xml")), nil)
		// The layout walk can stop at a declaration under res before it reaches ObsoleteSdkIntManifest's start.
		writeUnscannedFileHashes(h, hashutil.Default(), android.SDKLevelInputs(manifest), nil)
	}
	if s.resXML {
		_, _ = h.Write([]byte("res-xml\x00"))
		writeUnscannedFileHashes(h, hashutil.Default(), rules.ManifestResXMLFiles(manifest), nil)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// manifestInputFP identifies one manifest as the rules see it. Its bytes alone are not enough: findings carry the
// path, stub manifests of different modules are often byte-identical, and manifest rules read the module's res/
// files and build script from disk (for example RtlEnabledManifest scans the layouts).
func (in AndroidInput) manifestInputFP(path, contentHash string, resDirs *resDirFingerprints) string {
	return contentHash + "\x00" + path + "\x00" + in.manifestModuleFP(path, resDirs)
}

// manifestModuleFP fingerprints the files next to a manifest that its rules read: the res directories of the
// module's non-test source sets (android.ManifestModuleResDirs, which the tile preview checks read too), whether or
// not project detection listed them, the main manifest of a variant, and the build script.
func (in AndroidInput) manifestModuleFP(manifestPath string, resDirs *resDirFingerprints) string {
	h := hashutil.Hasher().New()
	manifestDir := filepath.Dir(manifestPath)
	srcDir := filepath.Dir(manifestDir)
	for _, dir := range android.ManifestModuleResDirs(manifestPath) {
		_, _ = h.Write([]byte(dir))
		_, _ = h.Write([]byte{0})
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			_, _ = h.Write([]byte(resDirs.dirFingerprint(dir)))
		} else {
			// A stable marker, so creating the directory changes the key.
			_, _ = h.Write([]byte("absent"))
		}
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte{0})
	memo := hashutil.Default()
	if filepath.Base(srcDir) == "src" && filepath.Base(manifestDir) != "main" {
		if sum, err := memo.HashFile(filepath.Join(srcDir, "main", "AndroidManifest.xml"), nil); err == nil {
			_, _ = h.Write([]byte(sum))
		}
	}
	_, _ = h.Write([]byte{0})
	module := moduleDirOfFile(manifestPath)
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		if sum, err := memo.HashFile(filepath.Join(module, name), nil); err == nil {
			_, _ = h.Write([]byte(name))
			_, _ = h.Write([]byte(sum))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (in AndroidInput) manifestBundleKey(bundleFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindManifestBundle,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        bundleFP,
	})
}

// resourceSourceKey is the cache key for a single source file's
// resource-source rule results. srcContentHash is the file's content hash;
// mergedIdxFP covers the full merged resource index so any resource change
// invalidates every per-source entry. srcPath is folded into Extra alongside
// mergedIdxFP so that two files with identical content at different paths
// never share an entry (findings carry the file path).
func (in AndroidInput) resourceSourceKey(srcPath, srcContentHash, mergedIdxFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindResourceSource,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		// Canonicalize so a warm run's 16-char cache hash and a cold run's
		// 64-char memo hash for the same file resolve to the same key.
		InputFP: canonResourceSourceHash(srcContentHash),
		Extra:   srcPath + "\x00" + mergedIdxFP,
	})
}

// resourceBundleKey: XML-only path, same reasoning as resourceKey.
// withSources is set when a rule read the sources for any res directory.
func (in AndroidInput) resourceBundleKey(mergedFP string, deps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, withSources bool) string {
	sources, ok := in.resourceRulesSourceFP(withSources)
	if !ok {
		return ""
	}
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindResourceBundle,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        mergedFP,
		Extra:          uintptrToHex(uint64(deps)) + "\x00" + uintptrToHex(uint64(valueKinds)) + sources + in.resourceBuildInfoKey(),
	})
}

func (in AndroidInput) resourceSourceIndexBundleKey(mergedFP string, deps rules.AndroidDataDependency, valueKinds android.ValuesScanKind) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindResourceBundle,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		InputFP:             mergedFP,
		Extra:               "resource-source-index\x00" + uintptrToHex(uint64(deps)) + "\x00" + uintptrToHex(uint64(valueKinds)),
	})
}

// iconKey / iconBundleKey: icon rules walk drawable PNGs/SVGs and the
// manifest beside the res directory, so iconKey takes iconInputFingerprint.
// They don't run rule code against Java/Kotlin source, so the semantic-
// facts contribution is irrelevant. Same reasoning as resourceKey.
func (in AndroidInput) iconKey(resDir, resDirFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindIcons,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        resDirFP,
		Extra:          resDir,
	})
}

func (in AndroidInput) iconBundleKey(mergedFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:           scanner.AndroidFindingsKindIconBundle,
		RuleHash:       in.RuleHash,
		LibraryFactsFP: in.LibraryFactsFP,
		InputFP:        mergedFP,
	})
}

func (in AndroidInput) resourceSourceBundleKey(sourceSetFP, mergedIdxFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindResourceSourceBundle,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		InputFP:             sourceSetFP,
		Extra:               mergedIdxFP,
	})
}

func (in AndroidInput) androidProjectBundleKey(needs androidPhaseNeeds, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, resDirFPs *resDirFingerprints) (string, bool) {
	if in.Project == nil || in.CacheDir == "" || in.RuleHash == "" {
		return "", false
	}
	fp, ok := in.androidProjectBundleFingerprint(needs, resourceDeps, valueKinds, resDirFPs)
	if !ok {
		return "", false
	}
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindProject,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		InputFP:             fp,
		Extra:               androidPhaseNeedsKey(needs),
	}), true
}

func (in AndroidInput) androidProjectBundleFingerprint(needs androidPhaseNeeds, resourceDeps rules.AndroidDataDependency, valueKinds android.ValuesScanKind, resDirFPs *resDirFingerprints) (string, bool) {
	h := hashutil.Hasher().New()
	h.Write([]byte(androidPhaseNeedsKey(needs)))
	h.Write([]byte{0})
	h.Write([]byte(uintptrToHex(uint64(resourceDeps))))
	h.Write([]byte{0})
	h.Write([]byte(uintptrToHex(uint64(valueKinds))))
	h.Write([]byte{0})
	if needs.manifest && !in.writeManifestFingerprints(h, resDirFPs) {
		return "", false
	}
	// Manifest rules also read the module's build script and res/ files from disk.
	if needs.gradle || needs.manifest {
		if !writePathHashes(h, "gradle", in.Project.GradlePaths) || !writeGradlePropertiesHashes(h, in.Project.GradlePaths) {
			return "", false
		}
	}
	if needs.resources || needs.icons || needs.manifest {
		writeResDirFingerprints(h, in.Project.ResDirs, resDirFPs)
	}
	// Resource rules that read build files read them beside every res directory (#1883).
	if key := in.resourceBuildInfoKey(); needs.resources && key != "" {
		h.Write([]byte("resource-build-info" + key + "\x00"))
	}
	// The icon index reads the manifest beside each res directory.
	if needs.icons {
		for _, resDir := range in.Project.ResDirs {
			h.Write([]byte("icon-manifest\x00" + iconManifestFingerprint(resDir) + "\x00"))
		}
	}
	if hasManifestSourceRules(in.ActiveRules) {
		sourceFP, ok := in.manifestSourceSourceFingerprint()
		if !ok {
			return "", false
		}
		h.Write([]byte("manifest-sources"))
		h.Write([]byte{0})
		h.Write([]byte(sourceFP))
		h.Write([]byte{0})
	}
	if hasResourceSourceRules(in.ActiveRules) {
		sourceFP, ok := in.resourceSourceFingerprintForBundle()
		if !ok {
			return "", false
		}
		h.Write([]byte("sources"))
		h.Write([]byte{0})
		h.Write([]byte(sourceFP))
		h.Write([]byte{0})
	}
	if hasResourceRulesReadingSources(in.ActiveRules) {
		// The whole source set, unparsed files included: a resource rule that
		// reads the sources sees all of them (resourceRuleSources).
		sourceFP, ok := in.resourceRuleSources().fingerprint()
		if !ok {
			return "", false
		}
		h.Write([]byte("resource-rule-sources\x00" + sourceFP + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// writeManifestFingerprints writes what the manifest and manifest-source rules read into a project bundle
// fingerprint: the manifests; the res of every source set of each manifest's module, listed in Project.ResDirs or not
// (the tile preview checks); and the build files outside the scan the rules read, each manifest's build script and
// version catalogs (#1853) and the module graph of its build (#1800), as the manifest-source key and the findings
// bundle do. It returns false when a file can't be hashed.
func (in AndroidInput) writeManifestFingerprints(h hash.Hash, resDirFPs *resDirFingerprints) bool {
	if !writePathHashes(h, "manifest", in.Project.ManifestPaths) {
		return false
	}
	for _, path := range in.Project.ManifestPaths {
		h.Write([]byte("manifest-module\x00" + in.manifestModuleFP(path, resDirFPs) + "\x00"))
	}
	// The res/xml files the manifest key covers for the res/xml rules (manifestKeyScope), res* folders such as
	// res-custom included, which neither the module fingerprint nor Project.ResDirs lists: a bundle hit returns
	// before the manifest phase checks that key.
	if rules.ReadsManifestResXML(in.ActiveRules) {
		memo := hashutil.Default()
		for _, path := range in.Project.ManifestPaths {
			h.Write([]byte("manifest-res-xml\x00"))
			writeUnscannedFileHashes(h, memo, rules.ManifestResXMLFiles(path), nil)
		}
	}
	reads := buildFileReadersOf(in.ActiveRules)
	if !reads.moduleGraph && !reads.gradleInfo {
		return true
	}
	fp, ok := buildFilesFingerprint(in.Project, reads)
	if ok {
		h.Write([]byte("manifest-build-files\x00" + fp + "\x00"))
	}
	return ok
}

func androidPhaseNeedsKey(needs androidPhaseNeeds) string {
	var key [4]byte
	if needs.manifest {
		key[0] = 'm'
	}
	if needs.resources {
		key[1] = 'r'
	}
	if needs.icons {
		key[2] = 'i'
	}
	if needs.gradle {
		key[3] = 'g'
	}
	return string(key[:])
}

func writePathHashes(h interface {
	Write([]byte) (int, error)
}, label string, paths []string) bool {
	memo := hashutil.Default()
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	_, _ = h.Write([]byte(label))
	_, _ = h.Write([]byte{0})
	for _, path := range sorted {
		_, _ = h.Write([]byte(path))
		_, _ = h.Write([]byte{0})
		fileHash, err := memo.HashFile(path, nil)
		if err != nil {
			return false
		}
		_, _ = h.Write([]byte(fileHash))
		_, _ = h.Write([]byte{0})
	}
	return true
}

func writeResDirFingerprints(h interface {
	Write([]byte) (int, error)
}, resDirs []string, fps *resDirFingerprints) {
	sorted := append([]string(nil), resDirs...)
	sort.Strings(sorted)
	_, _ = h.Write([]byte("res"))
	_, _ = h.Write([]byte{0})
	for _, resDir := range sorted {
		_, _ = h.Write([]byte(resDir))
		_, _ = h.Write([]byte{0})
		fp := fps.fingerprint(resDir)
		_, _ = h.Write([]byte(fp))
		_, _ = h.Write([]byte{0})
	}
}

func (in AndroidInput) resourceSourceFingerprintForBundle() (string, bool) {
	if len(in.SourceFiles) > 0 {
		return in.resourceSourceSetFingerprintReusingHashes()
	}
	if len(in.SourcePaths) > 0 && len(in.SourceHashes) > 0 {
		entries := make([]resourceSourceEntry, 0, len(in.SourcePaths))
		for _, path := range in.SourcePaths {
			hash := in.SourceHashes[path]
			if path == "" || hash == "" {
				return "", false
			}
			entries = append(entries, resourceSourceEntry{path: path, hash: hash})
		}
		return resourceSourceEntriesFingerprint(entries)
	}
	if len(in.SourcePaths) > 0 {
		return resourceSourceSetFingerprintFromPaths(in.SourcePaths)
	}
	return "", false
}

func (in AndroidInput) resourceSourceBundleManifestKey(paths []string, mergedIdxFP string) (string, bool) {
	pathSetFP, ok := resourceSourcePathSetFingerprint(paths)
	if !ok {
		return "", false
	}
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindResourceSourceBundle,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		InputFP:             pathSetFP,
		Extra:               "manifest\x00" + mergedIdxFP,
	}), true
}

func (in AndroidInput) gradleKey(path, contentHash string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindGradle,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		// File path is folded in alongside the content hash because two
		// Gradle scripts can have identical bodies in different
		// positions in the project tree (root vs module) and rules may
		// behave differently based on which one they're inspecting.
		InputFP: contentHash,
		Extra:   path + "\x00" + gradlePropertiesKey(path),
	})
}

// gradlePropertiesKey fingerprints the gradle.properties files a Gradle rule can read for the script at path
// (see rules.GradlePropertiesFilesFor). Rules read properties such as android.builtInKotlin and report on
// obsolete keys, so an edit there must change the cached findings of the scripts that see it.
func gradlePropertiesKey(path string) string {
	files := rules.GradlePropertiesFilesFor(path)
	if len(files) == 0 {
		return ""
	}
	h := hashutil.Hasher().New()
	if !writePathHashes(h, "gradle-properties", files) {
		return "unreadable"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeGradlePropertiesHashes folds every gradle.properties file the Gradle rules can read for paths into h.
func writeGradlePropertiesHashes(h interface {
	Write([]byte) (int, error)
}, gradlePaths []string) bool {
	seen := map[string]bool{}
	var files []string
	for _, p := range gradlePaths {
		for _, f := range rules.GradlePropertiesFilesFor(p) {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	return writePathHashes(h, "gradle-properties", files)
}

func (in AndroidInput) gradleBundleKey(bundleFP string) string {
	return scanner.AndroidFindingsKey(scanner.AndroidFindingsKeyInputs{
		Kind:                scanner.AndroidFindingsKindGradleBundle,
		RuleHash:            in.RuleHash,
		LibraryFactsFP:      in.LibraryFactsFP,
		JavaSemanticFactsFP: in.JavaSemanticFactsFP,
		InputFP:             bundleFP,
	})
}
