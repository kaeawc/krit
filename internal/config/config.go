package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	shippedconfig "github.com/kaeawc/krit/config"
)

// Config holds the parsed YAML configuration for krit rules.
// The data structure is: ruleSet -> ruleName -> key -> value
type Config struct {
	data map[string]interface{}
	// detekt records the detekt layer merged under krit.yml, if any.
	detekt *DetektImport
	// androidLint records the Android Lint issues the project turns off.
	androidLint *AndroidLintImport
	// ktlint records the ktlint .editorconfig settings layered under the
	// detekt config.
	ktlint *KtlintImport
	// explicitActive holds "ruleSet/rule" for every rule whose `active`
	// krit.yml or the imported detekt config sets.
	explicitActive map[string]bool
}

// ModuleTemplateConfig describes the optional top-level module_template block.
type ModuleTemplateConfig struct {
	FeatureRoot        string
	RequiredSubmodules []string
	RequiredPlugins    []string
}

type SLOConfig struct {
	Module             string
	MaxWarningsPerKLOC *float64
	MaxErrorsPerKLOC   *float64
}

// AnalysisConfig is the typed shape of the top-level `analysis:` block.
// Empty Depth means "not configured" — callers fall back to their own
// default (typically the CLI-flag default).
type AnalysisConfig struct {
	Depth string
}

// ParseCacheConfig is the typed shape of the top-level `parseCache:`
// block. Zero MaxSizeMB means "not configured" — caller decides whether
// that disables the parse cache or applies its own default.
type ParseCacheConfig struct {
	MaxSizeMB int
}

// LSPConfig is the typed shape of the top-level `lsp:` block. Used by
// the LSP server to extend the JVM classpath beyond what's auto-derived
// from Gradle. Nil/empty Classpath means "no user override".
type LSPConfig struct {
	Classpath []string
}

// OracleConfig is the typed shape of the top-level `oracle:` block.
// Used by the JVM-backed daemon. Nil/empty Classpath means "no user
// override".
type OracleConfig struct {
	// Backend selects which JVM daemon krit spawns for the type
	// oracle role. Only "fir" (krit-fir) is supported; empty means
	// default. Validation happens in
	// internal/oracle.ParseBackend; values not handled there are
	// surfaced as a CLI error rather than silently falling back.
	Backend   string
	Classpath []string
	// CompilerPlugins are Kotlin compiler plugin jars krit-fir loads in
	// addition to those of the Gradle model (oracle.compilerPlugins), and
	// CompilerPluginOptions their `plugin:<id>:<key>=<value>` options
	// (oracle.compilerPluginOptions). For builds without a Gradle model.
	CompilerPlugins       []string
	CompilerPluginOptions []string
}

// FIRConfig controls which Go findings retain authority after a FIR pass.
type FIRConfig struct {
	GoAuthoritativeRules []string
	// RequireAuthoritativeRules are reported only where FIR's verdict is
	// authoritative; their Go findings in files FIR gated are withheld.
	RequireAuthoritativeRules []string
}

// HasTopLevelOption distinguishes a declared empty list from an absent key.
func (c *Config) HasTopLevelOption(section, key string) bool {
	if c == nil {
		return false
	}
	_, ok := lookupValue(c.data, section, key)
	return ok
}

func (c *Config) FIR() FIRConfig {
	return FIRConfig{
		GoAuthoritativeRules:      c.GetTopLevelStringList("fir", "goAuthoritativeRules"),
		RequireAuthoritativeRules: c.GetTopLevelStringList("fir", "requireAuthoritativeRules"),
	}
}

// NewConfig creates an empty Config.
func NewConfig() *Config {
	return &Config{data: make(map[string]interface{})}
}

// NewConfigFromData wraps the supplied map without copying. Intended
// for tests and callers that already hold a typed-by-convention raw
// map (e.g. fixtures). Passing nil yields an empty Config. The caller
// must not mutate the map after handing it over.
func NewConfigFromData(data map[string]interface{}) *Config {
	if data == nil {
		data = make(map[string]interface{})
	}
	return &Config{data: data}
}

// lookupValue walks data along path and returns the value at the leaf,
// or (nil, false) if any segment is missing or not a map. Path lengths
// of zero return (nil, false). This is the single primitive every
// typed accessor on Config routes through, so the deep-map traversal
// logic lives in one tested place.
func lookupValue(data map[string]interface{}, path ...string) (interface{}, bool) {
	if len(path) == 0 || data == nil {
		return nil, false
	}
	cur := data
	for i, k := range path {
		v, ok := cur[k]
		if !ok {
			return nil, false
		}
		if i == len(path)-1 {
			return v, true
		}
		next, ok := v.(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur = next
	}
	return nil, false
}

// lookupMap is lookupValue with a map-typed result, returning (nil,
// false) if the leaf is not a map[string]interface{}.
func lookupMap(data map[string]interface{}, path ...string) (map[string]interface{}, bool) {
	v, ok := lookupValue(data, path...)
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]interface{})
	if !ok {
		return nil, false
	}
	return m, true
}

// LoadConfig loads a YAML config file and returns a Config.
// If path is empty, it auto-detects krit.yml or .krit.yml from the supplied
// search roots (or the current working directory when no roots are passed),
// falling back to config/default-krit.yml relative to the executable.
//
// Pass the analyzed-project root(s) so detection is independent of where
// `krit` was invoked from: `krit /some/path` must find /some/path/krit.yml
// even when the user's CWD is elsewhere.
func LoadConfig(path string, roots ...string) (*Config, error) {
	if path != "" {
		return loadFile(path)
	}
	return autoDetect(roots...)
}

// LoadAndMerge loads defaults first, then merges user config on top.
// If userPath is empty, auto-detection is used for the user config and
// `roots` controls which directories are probed (the analyzed project
// root(s)). When no roots are supplied, the current working directory is
// used as a last resort — preserving the legacy single-arg call shape.
// If no user config is found, defaults alone are returned.
func LoadAndMerge(userPath string, defaultPath string, roots ...string) (*Config, error) {
	return LoadAndMergeWith(LoadOptions{}, userPath, defaultPath, roots...)
}

// LoadAndMergeWith is LoadAndMerge with caller overrides such as an explicit
// detekt config.
func LoadAndMergeWith(opts LoadOptions, userPath string, defaultPath string, roots ...string) (*Config, error) {
	var base *Config
	if defaultPath != "" {
		var err error
		base, err = loadFile(defaultPath)
		if err != nil {
			// If default file doesn't exist, start with empty config
			base = &Config{data: make(map[string]interface{})}
		}
	} else {
		base = &Config{data: make(map[string]interface{})}
	}
	return mergeUserConfig(base, userPath, roots, opts)
}

// LoadAndMergeDefaults is LoadAndMerge over krit's shipped defaults:
// config/default-krit.yml when FindDefaultConfig locates it on disk (a
// source checkout, where edits apply without a rebuild), else the copy
// embedded in the binary. Released archives ship no config/ directory, and
// default-krit.yml is where rule option defaults live, so the embedded copy
// keeps a released binary's defaults identical to a checkout's.
func LoadAndMergeDefaults(userPath string, roots ...string) (*Config, error) {
	return LoadAndMergeDefaultsWith(LoadOptions{}, userPath, roots...)
}

// LoadAndMergeDefaultsWith is LoadAndMergeDefaults with caller overrides such
// as an explicit detekt config.
func LoadAndMergeDefaultsWith(opts LoadOptions, userPath string, roots ...string) (*Config, error) {
	if path := FindDefaultConfig(); path != "" {
		return LoadAndMergeWith(opts, userPath, path, roots...)
	}
	base, err := parseConfig(shippedconfig.DefaultConfig(), "embedded "+shippedconfig.DefaultConfigName)
	if err != nil {
		return nil, err
	}
	return mergeUserConfig(base, userPath, roots, opts)
}

// DefaultConfigSource names where LoadAndMergeDefaults reads defaults from:
// the on-disk default-krit.yml path, or "embedded".
func DefaultConfigSource() string {
	if path := FindDefaultConfig(); path != "" {
		return path
	}
	return "embedded"
}

// mergeUserConfig layers defaults < detekt config < krit.yml, so krit.yml wins.
func mergeUserConfig(base *Config, userPath string, roots []string, opts LoadOptions) (*Config, error) {
	var user *Config
	userFile := userPath
	if userPath != "" {
		var err error
		user, err = loadFile(userPath)
		if err != nil {
			return nil, fmt.Errorf("loading config %s: %w", userPath, err)
		}
	} else {
		// A failed autoDetect is non-fatal: krit.yml is optional and the
		// caller proceeds with built-in defaults.
		user, userFile, _ = autoDetectFile(roots...)
	}

	layer, info, err := loadDetektLayer(user, userFile, roots, opts)
	if err != nil {
		return nil, err
	}
	lint := loadAndroidLintImport(user, roots, opts)
	var ktlintLayer map[string]interface{}
	var ktlintInfo *KtlintImport
	if !opts.NoKtlintEditorConfig && userSectionEnabled(user, "ktlintEditorConfig") {
		ktlintLayer, ktlintInfo = loadKtlintLayer(roots)
		unionStarImportExcludes(ktlintLayer, base.data)
	}
	if user == nil && layer == nil && info == nil && lint == nil && ktlintLayer == nil {
		return base, nil
	}

	merged := base.data
	explicit := map[string]bool{}
	if ktlintLayer != nil {
		// Under the detekt config and krit.yml: a project that configures
		// a rule there keeps its setting.
		merged = mergeMaps(merged, ktlintLayer)
	}
	if layer != nil {
		canonicalizeAliases(layer)
		merged = mergeMaps(merged, layer)
		recordExplicitActive(explicit, layer)
	}
	if user != nil {
		canonicalizeAliases(user.data)
		merged = mergeMaps(merged, user.data)
		recordExplicitActive(explicit, user.data)
	}
	return &Config{data: merged, detekt: info, androidLint: lint, ktlint: ktlintInfo, explicitActive: explicit}, nil
}

// userSectionEnabled reports whether krit.yml leaves the top-level
// `<section>: { enabled: ... }` switch on (the default).
func userSectionEnabled(user *Config, section string) bool {
	if user == nil {
		return true
	}
	if v, ok := lookupValue(user.data, section, "enabled"); ok {
		if b, ok := toBool(v); ok {
			return b
		}
	}
	return true
}

// unionStarImportExcludes keeps krit's shipped WildcardImport exclusions
// (java.util.*, platform.**) next to the packages the project imports on
// demand: merging the layer would otherwise replace the list.
func unionStarImportExcludes(layer, base map[string]interface{}) {
	for set, sv := range layer {
		rules, _ := sv.(map[string]interface{})
		block, _ := rules["WildcardImport"].(map[string]interface{})
		added, ok := block["excludeImports"].([]string)
		if !ok {
			continue
		}
		var out []interface{}
		seen := map[string]bool{}
		if existing, ok := lookupValue(base, set, "WildcardImport", "excludeImports"); ok {
			if list, ok := existing.([]interface{}); ok {
				for _, v := range list {
					if s, ok := v.(string); ok && !seen[s] {
						seen[s] = true
						out = append(out, s)
					}
				}
			}
		}
		for _, s := range added {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		block["excludeImports"] = out
	}
}

// loadAndroidLintImport discovers the project's Android Lint configuration
// unless krit.yml sets `androidLintConfig: { enabled: false }`.
func loadAndroidLintImport(user *Config, roots []string, opts LoadOptions) *AndroidLintImport {
	if opts.NoAndroidLintConfig || !userSectionEnabled(user, "androidLintConfig") {
		return nil
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	return discoverAndroidLint(roots)
}

// recordExplicitActive adds "ruleSet/rule" for every rule block in layer
// that sets `active`.
func recordExplicitActive(explicit map[string]bool, layer map[string]interface{}) {
	for ruleSet, v := range layer {
		rules, ok := v.(map[string]interface{})
		if !ok {
			continue
		}
		for rule, rv := range rules {
			if block, ok := rv.(map[string]interface{}); ok {
				if _, set := block["active"]; set {
					explicit[ruleSet+"/"+rule] = true
				}
			}
		}
	}
}

// AndroidLint returns the Android Lint issues the project turns off, or nil.
func (c *Config) AndroidLint() *AndroidLintImport {
	if c == nil {
		return nil
	}
	return c.androidLint
}

// ExplicitlySetsActive reports whether krit.yml or the imported detekt
// config sets the rule's `active`, as opposed to krit's shipped defaults.
func (c *Config) ExplicitlySetsActive(ruleSet, rule string) bool {
	return c != nil && c.explicitActive[ruleSet+"/"+rule]
}

func loadFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseConfig(data, path)
}

// parseConfig parses YAML config content; name labels parse errors.
func parseConfig(data []byte, name string) (*Config, error) {
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", name, err)
	}
	if raw == nil {
		raw = make(map[string]interface{})
	}
	return &Config{data: raw}, nil
}

// Filenames lists the krit configuration filenames, in the order
// callers should probe for them. Centralised so adding a third name
// (e.g. krit.yaml) is a one-line change.
var Filenames = []string{"krit.yml", ".krit.yml"}

// autoDetect probes the supplied search roots for the first krit.yml /
// .krit.yml present and loads it. Each root may be a directory, a file
// (in which case its parent directory is probed), or an empty string
// (skipped). When no roots are supplied, the current working directory
// is probed — preserving legacy callers that invoke LoadConfig with no
// path and no analyzed-project context.
//
// For each root, autoDetect walks upward through ancestor directories
// looking for a config file at each level. The walk stops at a VCS
// boundary (`.git`, `.hg`, or `.jj` entry; file *or* directory — a
// submodule's `.git` is a file that points into the parent superproject
// gitdir), at the user's home directory, or at the filesystem root.
// Closest-to-source match wins.
//
// First non-empty result across all roots wins, in caller order.
// Returns (nil, nil) when no config is found; non-existence is a normal
// outcome, not an error.
func autoDetect(roots ...string) (*Config, error) {
	cfg, _, err := autoDetectFile(roots...)
	return cfg, err
}

// autoDetectFile is autoDetect that also returns the path it loaded.
func autoDetectFile(roots ...string) (*Config, string, error) {
	dirs := autoDetectDirs(roots)
	seen := make(map[string]struct{}, len(dirs)*4)
	for _, start := range dirs {
		if start == "" {
			continue
		}
		if cfg, path, err := walkUpForConfig(start, seen); cfg != nil || err != nil {
			return cfg, path, err
		}
	}
	return nil, "", nil
}

// walkUpForConfig walks from `start` upward toward the filesystem root,
// returning the first krit.yml / .krit.yml found at any level. Stops at
// VCS boundaries (`.git`/`.hg`/`.jj`), the user home directory, the
// filesystem root, or the first ancestor already in `seen` (so multiple
// search roots that share a common parent walk it only once).
//
// $HOME is a *before-probe* boundary — `~/krit.yml` is never picked up
// by walk-up — while VCS markers are *after-probe* boundaries, so a
// worktree root that owns both `.git/` and a `krit.yml` is still a
// valid match.
func walkUpForConfig(start string, seen map[string]struct{}) (*Config, string, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		abs = start
	}
	home, _ := os.UserHomeDir()
	dir := abs
	for {
		if _, visited := seen[dir]; visited {
			return nil, "", nil
		}
		seen[dir] = struct{}{}

		if home != "" && dir == home {
			return nil, "", nil
		}

		for _, name := range Filenames {
			candidate := filepath.Join(dir, name)
			fi, err := os.Stat(candidate)
			if err != nil {
				continue
			}
			if fi.IsDir() {
				continue
			}
			cfg, err := loadFile(candidate)
			return cfg, candidate, err
		}

		if IsVCSRoot(dir) {
			return nil, "", nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, "", nil
		}
		dir = parent
	}
}

// vcsMarkers is the set of filenames that mark the root of a
// version-controlled project. Treated liberally — a marker matches
// whether it's a directory (normal worktree) or a file (a submodule's
// `.git` is a pointer file into the superproject's gitdir).
var vcsMarkers = []string{".git", ".hg", ".jj"}

// VCSMarkerNames returns the entry names that mark a VCS root.
func VCSMarkerNames() []string { return append([]string(nil), vcsMarkers...) }

// IsVCSRoot reports whether `dir` is the root of a version-controlled
// project. Shared with `internal/projectroot` so config walk-up and
// project-root detection agree on what counts as a worktree boundary.
func IsVCSRoot(dir string) bool {
	for _, name := range vcsMarkers {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// autoDetectDirs normalises raw search-root entries to a list of
// directories to probe. Files contribute their parent directory; empty
// entries are dropped. When the resulting list is empty, the current
// working directory is used so legacy `autoDetect()` calls (no roots)
// keep finding `./krit.yml`.
func autoDetectDirs(roots []string) []string {
	out := make([]string, 0, len(roots)+1)
	for _, root := range roots {
		if root == "" {
			continue
		}
		dir := root
		if fi, err := os.Stat(root); err == nil && !fi.IsDir() {
			dir = filepath.Dir(root)
		}
		out = append(out, dir)
	}
	if len(out) == 0 {
		out = append(out, ".")
	}
	return out
}

// FindDefaultConfig locates the default config file.
// It checks relative to the executable path first, then the current directory.
func FindDefaultConfig() string {
	// Check relative to executable
	exe, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exe)
		candidate := filepath.Join(exeDir, "config", "default-krit.yml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		// Also check one level up (for development: binary in project root)
		candidate = filepath.Join(exeDir, "..", "config", "default-krit.yml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	// Check current directory
	candidate := filepath.Join("config", "default-krit.yml")
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}

// IsRuleActive returns whether a rule is active in the config.
// Returns nil if the rule is not mentioned in config (caller should use default).
func (c *Config) IsRuleActive(ruleSet, rule string) *bool {
	if c == nil || c.data == nil {
		return nil
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return nil
	}
	v, ok := ruleConfig["active"]
	if !ok {
		return nil
	}
	b, ok := toBool(v)
	if !ok {
		return nil
	}
	return &b
}

// IsRuleSetActive returns whether an entire ruleset is active.
// Returns nil if not specified.
func (c *Config) IsRuleSetActive(ruleSet string) *bool {
	if c == nil {
		return nil
	}
	v, ok := lookupValue(c.data, ruleSet, "active")
	if !ok {
		return nil
	}
	b, ok := toBool(v)
	if !ok {
		return nil
	}
	return &b
}

// GetInt returns an integer config value for a rule, or defaultVal if not found.
func (c *Config) GetInt(ruleSet, rule, key string, defaultVal int) int {
	if c == nil || c.data == nil {
		return defaultVal
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return defaultVal
	}
	v, ok := ruleConfig[key]
	if !ok {
		return defaultVal
	}
	return toInt(v, defaultVal)
}

// GetBool returns a bool config value for a rule, or defaultVal if not found.
func (c *Config) GetBool(ruleSet, rule, key string, defaultVal bool) bool {
	if c == nil || c.data == nil {
		return defaultVal
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return defaultVal
	}
	v, ok := ruleConfig[key]
	if !ok {
		return defaultVal
	}
	b, ok := toBool(v)
	if !ok {
		return defaultVal
	}
	return b
}

// GetString returns a string config value for a rule, or defaultVal if not found.
func (c *Config) GetString(ruleSet, rule, key string, defaultVal string) string {
	if c == nil || c.data == nil {
		return defaultVal
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return defaultVal
	}
	v, ok := ruleConfig[key]
	if !ok {
		return defaultVal
	}
	s, ok := v.(string)
	if !ok {
		return defaultVal
	}
	return s
}

// GetStringList returns a string slice config value for a rule.
// Returns nil if not found.
func (c *Config) GetStringList(ruleSet, rule, key string) []string {
	if c == nil || c.data == nil {
		return nil
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return nil
	}
	v, ok := ruleConfig[key]
	if !ok {
		return nil
	}
	return toStringSlice(v)
}

// Has reports whether a given rule config key is set in the YAML (i.e. the
// key exists under ruleSet.rule in the config map). Used by the registry-
// driven ApplyConfig path to distinguish "key absent" from "key set to the
// zero value" — GetInt/GetString/GetBool all return the default when the
// key is missing, which is the same shape they return when a legitimate
// override happens to equal the default. HasKey on ConfigSource is the
// contract that lets descriptor Apply closures know whether to mutate the
// rule struct.
func (c *Config) Has(ruleSet, rule, key string) bool {
	if c == nil || c.data == nil {
		return false
	}
	ruleConfig := c.getRuleConfig(ruleSet, rule)
	if ruleConfig == nil {
		return false
	}
	_, ok := ruleConfig[key]
	return ok
}

// legacyRuleIDs maps rule IDs that were removed or renamed to the rule that
// replaced them. A config block under the old ID still applies when the new
// rule has no block of its own, so existing configs keep working. Only list
// IDs whose detection moved to the new rule unchanged in meaning.
var legacyRuleIDs = map[string]string{
	// The Kotlin-source NestedScrolling rule was removed: Lint's check is layout-only.
	"NestedScrolling": "NestedScrollingResource",
	// Renamed without a change in what it checks.
	"InvalidUsesTagAttributeManifest": "InvalidUsesFeatureRequiredManifest",
	// Replaced by the layout check that Lint's RtlCompat actually is.
	"RtlCompatManifest": "RtlCompatResource",
	// The layout id-prefix check was renamed; Lint's CutPasteId is now a source check.
	"CutPasteIdResource": "IdTypePrefixMismatchResource",
	// Lint's GradleIdeError reports nothing in Lint 32; the krit check that used the id was renamed.
	"GradleIdeError": "ApplyPluginInKotlinDsl",
	// The Kotlin-source variants were retired for the manifest checks Lint's rules are.
	"ExportedService":         "ExportedServiceManifest",
	"ExportedReceiver":        "ExportedReceiverManifest",
	"ExportedContentProvider": "ExportedContentProviderManifest",
	// AppIndexingError and AppIndexingWarning are old Lint names of the Google App Indexing checks.
	"AppIndexingErrorManifest":   "GoogleAppIndexingDeepLinkErrorManifest",
	"AppIndexingWarningManifest": "GoogleAppIndexingWarningManifest",
	// Retired for the Compose runtime Lint port, which reports every case it did.
	"ComposeMutableStateInComposition": "UnrememberedMutableState",
}

// legacyRuleIDsByCurrent inverts legacyRuleIDs.
var legacyRuleIDsByCurrent = func() map[string][]string {
	out := map[string][]string{}
	for old, current := range legacyRuleIDs {
		out[current] = append(out[current], old)
	}
	return out
}()

// LegacyRuleIDs returns a copy of the table that maps removed or renamed rule
// IDs to the rule that replaced them.
func LegacyRuleIDs() map[string]string {
	out := make(map[string]string, len(legacyRuleIDs))
	for old, current := range legacyRuleIDs {
		out[old] = current
	}
	return out
}

// getRuleConfig returns the config map for a specific rule within a ruleset.
// A rule without its own block falls back to the block of a legacy ID.
func (c *Config) getRuleConfig(ruleSet, rule string) map[string]interface{} {
	if c == nil {
		return nil
	}
	m, _ := lookupMap(c.data, ruleSet, rule)
	if m == nil {
		for _, old := range legacyRuleIDsByCurrent[rule] {
			if m, _ = lookupMap(c.data, ruleSet, old); m != nil {
				break
			}
		}
	}
	return m
}

// ruleReservedKeys are per-rule keys krit itself interprets; everything else
// in a rule's block is a rule option.
var ruleReservedKeys = map[string]struct{}{"active": {}, "excludes": {}}

// RuleOptions returns a copy of a rule's configured options: its config
// block minus the keys krit itself interprets (active, excludes). Returns nil
// when the rule has no options.
func (c *Config) RuleOptions(ruleSet, rule string) map[string]interface{} {
	var out map[string]interface{}
	for k, v := range c.getRuleConfig(ruleSet, rule) {
		if _, reserved := ruleReservedKeys[k]; reserved {
			continue
		}
		if out == nil {
			out = map[string]interface{}{}
		}
		out[k] = v
	}
	return out
}

// GetTopLevelString returns a string value from a top-level config section.
// For example, GetTopLevelString("android", "enabled", "auto") reads android.enabled.
func (c *Config) GetTopLevelString(section, key, defaultVal string) string {
	if c == nil {
		return defaultVal
	}
	v, ok := lookupValue(c.data, section, key)
	if !ok {
		return defaultVal
	}
	if s, ok := v.(string); ok {
		return s
	}
	// Handle bool values serialized as native YAML types
	if b, ok := v.(bool); ok {
		if b {
			return "true"
		}
		return "false"
	}
	return defaultVal
}

// GetTopLevelStringList returns a string slice from a top-level section.
func (c *Config) GetTopLevelStringList(section, key string) []string {
	if c == nil {
		return nil
	}
	v, ok := lookupValue(c.data, section, key)
	if !ok {
		return nil
	}
	return toStringSlice(v)
}

// ModuleTemplate returns the configured feature-module template, if any.
func (c *Config) ModuleTemplate() ModuleTemplateConfig {
	return ModuleTemplateConfig{
		FeatureRoot:        c.GetTopLevelString("module_template", "feature_root", ""),
		RequiredSubmodules: c.GetTopLevelStringList("module_template", "required_submodules"),
		RequiredPlugins:    c.GetTopLevelStringList("module_template", "required_plugins"),
	}
}

// Analysis returns the typed `analysis:` block.
func (c *Config) Analysis() AnalysisConfig {
	return AnalysisConfig{
		Depth: c.GetTopLevelString("analysis", "depth", ""),
	}
}

// ParseCache returns the typed `parseCache:` block.
func (c *Config) ParseCache() ParseCacheConfig {
	return ParseCacheConfig{
		MaxSizeMB: c.GetTopLevelInt("parseCache", "maxSizeMB", 0),
	}
}

// LSP returns the typed `lsp:` block.
func (c *Config) LSP() LSPConfig {
	return LSPConfig{
		Classpath: c.GetTopLevelStringList("lsp", "classpath"),
	}
}

// Oracle returns the typed `oracle:` block.
func (c *Config) Oracle() OracleConfig {
	return OracleConfig{
		Backend:               c.GetTopLevelString("oracle", "backend", ""),
		Classpath:             c.GetTopLevelStringList("oracle", "classpath"),
		CompilerPlugins:       c.GetTopLevelStringList("oracle", "compilerPlugins"),
		CompilerPluginOptions: c.GetTopLevelStringList("oracle", "compilerPluginOptions"),
	}
}

// PluginRulesKey is the top-level `krit.yml` section that configures
// Kotlin plugin-jar rules loaded via --custom-rule-jars. Shape:
//
//	pluginRules:
//	  acme.NoTodo:
//	    active: false
//	    options:
//	      maxLineLength: 100
const PluginRulesKey = "pluginRules"

// IsPluginRuleActive returns the configured active flag for a plugin
// rule loaded from a custom-rule jar. Returns nil if not specified,
// in which case the daemon's default activation wins.
func (c *Config) IsPluginRuleActive(ruleID string) *bool {
	if c == nil || c.data == nil || ruleID == "" {
		return nil
	}
	m, ok := lookupMap(c.data, PluginRulesKey, ruleID)
	if !ok {
		return nil
	}
	v, ok := m["active"]
	if !ok {
		return nil
	}
	b, ok := toBool(v)
	if !ok {
		return nil
	}
	return &b
}

// PluginRuleOptions returns the configured `options` map for a plugin
// rule loaded from a custom-rule jar. Returns nil if no options are
// declared. The returned map is the caller's to read but must not be
// mutated.
func (c *Config) PluginRuleOptions(ruleID string) map[string]interface{} {
	if c == nil || c.data == nil || ruleID == "" {
		return nil
	}
	m, ok := lookupMap(c.data, PluginRulesKey, ruleID, "options")
	if !ok {
		return nil
	}
	return m
}

func (c *Config) TestSourcePaths() []string {
	return c.GetTopLevelList("testSourcePaths")
}

func (c *Config) TestSourcePathsOverride() []string {
	return c.GetTopLevelList("testSourcePathsOverride")
}

func (c *Config) SLOs() []SLOConfig {
	if c == nil {
		return nil
	}
	raw, ok := lookupValue(c.data, "slos")
	if !ok {
		return nil
	}
	items, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	out := make([]SLOConfig, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		module, _ := m["module"].(string)
		if module == "" {
			continue
		}
		slo := SLOConfig{Module: module}
		if v, ok := toFloat64(m["max_warnings_per_kloc"]); ok {
			slo.MaxWarningsPerKLOC = &v
		}
		if v, ok := toFloat64(m["max_errors_per_kloc"]); ok {
			slo.MaxErrorsPerKLOC = &v
		}
		out = append(out, slo)
	}
	return out
}

func (c *Config) GetTopLevelList(key string) []string {
	if c == nil || c.data == nil {
		return nil
	}
	v, ok := c.data[key]
	if !ok {
		return nil
	}
	return toStringSlice(v)
}

// GetTopLevelInt returns an int value nested under a top-level section.
// For example, GetTopLevelInt("parseCache", "maxSizeMB", 200) reads
// parseCache.maxSizeMB.
func (c *Config) GetTopLevelInt(section, key string, defaultVal int) int {
	if c == nil {
		return defaultVal
	}
	v, ok := lookupValue(c.data, section, key)
	if !ok {
		return defaultVal
	}
	return toInt(v, defaultVal)
}

// GetTopLevelKeyString returns a string value from a top-level config key.
// For example, GetTopLevelKeyString("maxCost", "") reads config.maxCost.
func (c *Config) GetTopLevelKeyString(key, defaultVal string) string {
	if c == nil || c.data == nil {
		return defaultVal
	}
	s, ok := c.data[key].(string)
	if !ok {
		return defaultVal
	}
	return s
}

// GetTopLevelBool returns a bool value from a top-level config key.
// For example, GetTopLevelBool("warningsAsErrors", false) reads config.warningsAsErrors.
func (c *Config) GetTopLevelBool(key string, defaultVal bool) bool {
	if c == nil || c.data == nil {
		return defaultVal
	}
	v, ok := c.data[key]
	if !ok {
		return defaultVal
	}
	b, ok := toBool(v)
	if !ok {
		return defaultVal
	}
	return b
}

// Data returns the underlying config data map for serialization (e.g., cache hashing).
func (c *Config) Data() map[string]interface{} {
	if c == nil {
		return nil
	}
	return c.data
}

// Set writes a value into the config for a specific rule.
func (c *Config) Set(ruleSet, rule, key string, value interface{}) {
	if c == nil {
		return
	}
	if c.data == nil {
		c.data = make(map[string]interface{})
	}
	rsData, ok := c.data[ruleSet]
	if !ok {
		rsData = make(map[string]interface{})
		c.data[ruleSet] = rsData
	}
	rsMap, ok := rsData.(map[string]interface{})
	if !ok {
		rsMap = make(map[string]interface{})
		c.data[ruleSet] = rsMap
	}
	ruleData, ok := rsMap[rule]
	if !ok {
		ruleData = make(map[string]interface{})
		rsMap[rule] = ruleData
	}
	ruleMap, ok := ruleData.(map[string]interface{})
	if !ok {
		ruleMap = make(map[string]interface{})
		rsMap[rule] = ruleMap
	}
	ruleMap[key] = value
}

// mergeMaps deep-merges src into dst, returning a new map.
// src values override dst values at leaf level.
func mergeMaps(dst, src map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range dst {
		result[k] = v
	}
	for k, v := range src {
		if dstVal, exists := result[k]; exists {
			dstMap, dstOk := dstVal.(map[string]interface{})
			srcMap, srcOk := v.(map[string]interface{})
			if dstOk && srcOk {
				result[k] = mergeMaps(dstMap, srcMap)
				continue
			}
		}
		result[k] = v
	}
	return result
}

// Type conversion helpers

func toBool(v interface{}) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		if b == "true" {
			return true, true
		}
		if b == "false" {
			return false, true
		}
	}
	return false, false
}

func toInt(v interface{}, defaultVal int) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		var i int
		if _, err := fmt.Sscanf(n, "%d", &i); err == nil {
			return i
		}
	}
	return defaultVal
}

func toFloat64(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case string:
		var parsed float64
		if _, err := fmt.Sscanf(n, "%f", &parsed); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

// valueWithReason returns the value of a detekt `{value: ..., reason: ...}` list entry.
func valueWithReason(item interface{}) (string, bool) {
	m, ok := item.(map[string]interface{})
	if !ok {
		if generic, isGeneric := item.(map[interface{}]interface{}); isGeneric {
			m = make(map[string]interface{}, len(generic))
			for k, v := range generic {
				m[fmt.Sprintf("%v", k)] = v
			}
		} else {
			return "", false
		}
	}
	value, ok := m["value"]
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%v", value), true
}

func toStringSlice(v interface{}) []string {
	switch s := v.(type) {
	case []interface{}:
		result := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				result = append(result, str)
			} else if value, ok := valueWithReason(item); ok {
				result = append(result, value)
			} else {
				result = append(result, fmt.Sprintf("%v", item))
			}
		}
		return result
	case []string:
		return s
	case string:
		return []string{s}
	}
	return nil
}
