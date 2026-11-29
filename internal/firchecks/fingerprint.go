package firchecks

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/oracle"
)

// RuleConfigs maps a rule ID to its configured options. It is sent to
// krit-fir as check.ruleConfigs (read back by FirRule.config()) and folded
// into the FIR cache fingerprint so an option change invalidates findings.
type RuleConfigs map[string]map[string]any

// wireRuleConfigs returns a JSON-encodable copy of rc (nil when empty).
// Config values come from YAML, so nested maps may be keyed by interface{}
// and floats may be non-finite; neither survives encoding/json as-is.
func wireRuleConfigs(rc RuleConfigs) map[string]any {
	var out map[string]any
	for id, opts := range rc {
		if len(opts) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(rc))
		}
		out[id] = jsonSafe(opts)
	}
	return out
}

func jsonSafe(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = jsonSafe(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = jsonSafe(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = jsonSafe(val)
		}
		return out
	case []string:
		return t
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return fmt.Sprint(t)
		}
		return t
	case float32:
		return jsonSafe(float64(t))
	case nil, string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return t
	default:
		if _, err := json.Marshal(t); err == nil {
			return t
		}
		return fmt.Sprint(t)
	}
}

// FirInvocationFingerprint combines the classpath with the checker binary
// identity, the enabled rule set, the rules' options, and the file facts sent
// with the request: the test-file classification (checkers skip test files
// through FirRule.isTestFile, so reclassifying a file, e.g. by editing the
// configured test paths, changes verdicts without changing any source) and
// the scan's spelling of each file (checkers apply Go's path heuristics to it
// through FirRule.scanPath, so scanning the same files from another working
// directory can change verdicts), and each file's resolved SDK levels
// (checkers read them through FirRule.minSdkFor / targetSdkFor, and they come
// from build.gradle(.kts) / AndroidManifest.xml files that are not part of the
// compilation, so editing a targetSdk changes verdicts without changing any
// hashed source). The jar is identified by its content (buildid.JarToken,
// memoized across processes), never by its stat, so the key is the same in
// every process for the same bytes. encoding/json sorts map keys, so the
// options encoding is deterministic regardless of map iteration order.
func FirInvocationFingerprint(classpath []string, jarPath string, rules []string, ruleConfigs RuleConfigs, facts FileFacts, target ...CompileTarget) string {
	return firInvocationFingerprintAt("", classpath, jarPath, rules, ruleConfigs, facts, target...)
}

// firInvocationFingerprintAt is FirInvocationFingerprint with the file facts
// keyed by their path relative to root (see firCacheStore), so the same
// checkout restored at another absolute path fingerprints the same. The jar
// and the classpath are identified by content alone, so a jar at another
// path (another GRADLE_USER_HOME) with the same bytes is the same input.
func firInvocationFingerprintAt(root string, classpath []string, jarPath string, rules []string, ruleConfigs RuleConfigs, facts FileFacts, target ...CompileTarget) string {
	facts = facts.keyedUnder(root)
	jarIdentity := buildid.JarToken(jarPath)
	if root != "" && rootAffectsVerdicts(root, ruleConfigs) {
		// The checkers see absolute paths; a heuristic could match in the
		// root itself, so a cache moved to another root must miss.
		jarIdentity += "\x00root:" + root
	}
	ids := slices.Clone(rules)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	options, err := json.Marshal(wireRuleConfigs(ruleConfigs))
	if err != nil {
		// Unreachable after jsonSafe; never let a stale fingerprint match.
		options = []byte(fmt.Sprintf("unencodable:%v", err))
	}
	tests := slices.Clone(facts.TestFiles)
	slices.Sort(tests)
	tests = slices.Compact(tests)
	// A JSON array keeps the list unambiguous whatever the paths contain.
	testsJSON, err := json.Marshal(tests)
	if err != nil {
		testsJSON = []byte(fmt.Sprintf("unencodable:%v", err))
	}
	fingerprint := cache.ComputeCacheKeyHash(nil, nil, false) + "\x00" + ClasspathFingerprint(classpath) + "\x00" + gradlemodel.ClasspathContentFingerprint(classpath) + "\x00" + jarIdentity + "\x00" +
		strings.Join(ids, "\x00") + "\x00" + string(options) + "\x00" + string(testsJSON)
	if compile := firstTarget(target); compile.JvmTarget != "" {
		fingerprint += "\x00jvmTarget:" + compile.JvmTarget
	}
	// Appended only when settings are known, so a project with no Gradle model
	// keeps its fingerprint shape. A settings-only change (language version,
	// API version, opt-ins, an allowlisted flag) changes verdicts without
	// changing any source, so it must change the fingerprint.
	if id := firstTarget(target).Kotlin.Identity(); id != "" {
		fingerprint += "\x00kotlinSettings:" + id
	}
	// Appended only when known, so a project with no Gradle model keeps its
	// fingerprint shape; a known empty list is appended as [], since krit-fir
	// then promotes no generated root. Keyed under root like the other paths.
	if roots := firstTarget(target).generatedRoots(); roots != nil {
		keyed := make([]string, len(roots))
		for i, r := range roots {
			keyed[i] = r
			if root != "" {
				keyed[i] = fsutil.RelSlash(root, r)
			}
		}
		rootsJSON, err := json.Marshal(keyed)
		if err != nil {
			rootsJSON = []byte(fmt.Sprintf("unencodable:%v", err))
		}
		fingerprint += "\x00generatedRoots:" + string(rootsJSON)
	}
	if len(facts.ScanPaths) > 0 {
		// encoding/json sorts the keys. Appended only when present, so a
		// scan whose spellings match the requested paths keeps its cache.
		scanJSON, err := json.Marshal(facts.ScanPaths)
		if err != nil {
			scanJSON = []byte(fmt.Sprintf("unencodable:%v", err))
		}
		fingerprint += "\x00scanPaths:" + string(scanJSON)
	}
	if len(facts.SDKLevels) > 0 {
		// Appended only when present, so a project with no Android SDK
		// levels keeps its fingerprint shape.
		sdkJSON, err := json.Marshal(facts.SDKLevels)
		if err != nil {
			sdkJSON = []byte(fmt.Sprintf("unencodable:%v", err))
		}
		fingerprint += "\x00sdkLevels:" + string(sdkJSON)
	}
	return hashutil.HashHex([]byte(fingerprint))
}

// CheckCacheFingerprint is the closure fingerprint every FIR finding cache
// entry is validated against: the invocation (classpath, jar, rules,
// options, file facts) plus the whole compilation the check
// runs, i.e. every `.kt` and `.java` under sourceDirs and every requested
// file, by path and content. krit-fir compiles
// the module as one unit, so a file's findings can change when any other
// source in it changes; keying on the compilation makes any source edit
// invalidate every cached FIR verdict (coarse but correct, the same trade-off
// as krit-fir's oracle cache).
// Paths are keyed relative to repoDir (see firCacheStore); "" keeps them
// absolute.
func CheckCacheFingerprint(repoDir string, sourceDirs, files, classpath []string, jarPath string, rules []string, ruleConfigs RuleConfigs, facts FileFacts, target ...CompileTarget) string {
	return checkCacheFingerprintAt(cacheRoot(repoDir), sourceDirs, files, classpath, jarPath, rules, ruleConfigs, facts, target...)
}

// checkCacheFingerprintAt is CheckCacheFingerprint with every path keyed
// relative to root, the fingerprint a firCacheStore rooted there validates.
func checkCacheFingerprintAt(root string, sourceDirs, files, classpath []string, jarPath string, rules []string, ruleConfigs RuleConfigs, facts FileFacts, target ...CompileTarget) string {
	compilation := checkCompilationAt(root, sourceDirs, files, classpath, jarPath)
	return hashutil.HashHex([]byte(firInvocationFingerprintAt(root, classpath, jarPath, rules, ruleConfigs, facts, target...) + "\x00" + compilation))
}

// checkCompilation fingerprints the compilation a check of files runs:
// every `.kt` and `.java` under sourceDirs plus the requested files, by path
// and content.
func checkCompilation(sourceDirs, files, classpath []string, jarPath string) string {
	return checkCompilationAt("", sourceDirs, files, classpath, jarPath)
}

// checkCompilationAt is checkCompilation with source paths relative to root.
func checkCompilationAt(root string, sourceDirs, files, classpath []string, jarPath string) string {
	return oracle.CompilationFingerprintAt(root, checkCompilationSources(sourceDirs, files), classpath, jarPath)
}

func checkCompilationSources(sourceDirs, files []string) []string {
	sources := oracle.CompilationSources(sourceDirs)
	seen := make(map[string]bool, len(sources)+len(files))
	for _, p := range sources {
		seen[p] = true
	}
	for _, p := range files {
		if !seen[p] {
			seen[p] = true
			sources = append(sources, p)
		}
	}
	return sources
}
