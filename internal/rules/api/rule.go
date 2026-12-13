// Package api defines the krit rule contract: a single Rule struct that
// declares its dependencies via a Capabilities bitfield and provides a
// single Check function which receives a Context carrying everything the
// rule needs. Replaces the prior tangle of family-specific interfaces
// (FlatDispatchRule, LineRule, AggregateRule, CrossFileRule, ManifestRule,
// ResourceRule, GradleRule, TypeAwareRule, ConfidenceProvider, etc.)
// with one descriptor that the dispatcher classifies by Needs / NodeTypes.
package api

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/manifest"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/traces"
	"github.com/kaeawc/krit/internal/typeinfer"
)

var costTokenReplacer = strings.NewReplacer("-", "", "_", "", " ", "")

// Capabilities is a bitfield carrying both the rule's primary scope
// (which dispatcher bucket it lands in) and its orthogonal aspects
// (resolver/oracle wiring, concurrency safety, etc.).
//
// Conceptually the bits split into two groups:
//
//   - Scope bits (mutually exclusive in practice — the dispatcher
//     classifier picks at most one): NeedsCrossFile, NeedsModuleIndex,
//     NeedsParsedFiles, NeedsManifest, NeedsResources, NeedsGradle,
//     NeedsAggregate, NeedsLinePass. A rule may also leave all of these
//     unset and supply NodeTypes — that lands in the per-file AST
//     dispatch path.
//
//   - Aspect bits (orthogonal, additive): NeedsResolver, NeedsOracle,
//     NeedsConcurrent. These layer on top of any scope.
//
// New rules can also set Rule.Scope explicitly to declare the primary
// scope as a typed value; when Scope is unset the dispatcher derives it
// from the bits above. See the Scope type for the enumeration.
type Capabilities uint32

const (
	// NeedsResolver requests a TypeResolver in Context. (Aspect.)
	NeedsResolver Capabilities = 1 << iota
	// NeedsModuleIndex requests a PerModuleIndex in Context. (Scope.)
	NeedsModuleIndex
	// NeedsCrossFile requests a CodeIndex in Context. (Scope.)
	NeedsCrossFile
	// NeedsLinePass marks this rule as a line-scanning rule (receives
	// Lines, not nodes). (Scope.)
	NeedsLinePass
	// NeedsParsedFiles marks this rule as needing all parsed files
	// (project-scope). (Scope.)
	NeedsParsedFiles
	// NeedsManifest marks this rule as needing AndroidManifest.xml data.
	// (Scope.)
	NeedsManifest
	// NeedsResources marks this rule as needing the Android resource
	// index. (Scope.)
	NeedsResources
	// NeedsGradle marks this rule as needing Gradle build config data.
	// (Scope.)
	NeedsGradle
	// NeedsAggregate marks this rule as having an aggregate lifecycle
	// (Collect per node, Finalize per file, Reset between files).
	// (Scope.)
	NeedsAggregate
	// (reserved bit slot — formerly the single NeedsOracle umbrella. The
	// narrow NeedsOracle* bits below replaced it; NeedsOracle is now an
	// OR-alias of the narrow bits.)
	_
	// NeedsConcurrent marks this rule as safe to execute in parallel
	// across worker goroutines at a phase boundary. The dispatcher
	// hands each concurrent rule its own Context carrying a worker-
	// local FindingCollector; collectors are serially merged into the
	// phase's output after all workers stop appending.
	//
	// Rules declaring this bit must not rely on package-level mutable
	// state or shared maps. They read the phase's immutable inputs
	// (CodeIndex, ParsedFiles, ModuleIndex) and emit only through
	// ctx.Emit / ctx.EmitAt. Finding order is recovered by the phase
	// owner after the merge (SortByFileLine), so worker interleavings
	// do not affect JSON / SARIF output. (Aspect.)
	NeedsConcurrent

	// Oracle fact-category bits. Each names a single class of oracle fact
	// the rule consumes. Any of them makes the rule an oracle consumer
	// (it contributes to oracle file selection), and the ruleslinter pins
	// each oracle lookup a rule makes to the matching bit. Use the umbrella
	// NeedsOracle only as a transitional declaration when migrating off the
	// legacy bit.

	// NeedsOracleCallTargets requests resolved overload FQN / receiver
	// type for call expressions (LookupCallTarget).
	NeedsOracleCallTargets
	// NeedsOracleSuspendMarkers requests the suspend / inline / operator
	// properties on the resolved callable. Independent of declaration
	// extraction.
	NeedsOracleSuspendMarkers
	// NeedsOracleExprType requests expression type / nullability at
	// selected positions (LookupExpression).
	NeedsOracleExprType
	// NeedsOracleExprAnnotations requests annotation FQNs at expression
	// positions (e.g. @CheckResult on the resolved callable).
	NeedsOracleExprAnnotations
	// NeedsOracleSupertypes requests the supertype walk for declaration
	// symbols.
	NeedsOracleSupertypes
	// NeedsOracleMembers requests the member list for declaration
	// symbols.
	NeedsOracleMembers
	// NeedsOracleMemberSignatures requests parameter / return-type
	// rendering for members.
	NeedsOracleMemberSignatures
	// NeedsOracleClassAnnotations requests class-level annotation FQNs.
	NeedsOracleClassAnnotations
	// NeedsOracleMemberAnnotations requests member-level annotation
	// FQNs.
	NeedsOracleMemberAnnotations
	// NeedsOracleDiagnostics requests oracle compiler diagnostics
	// (UNREACHABLE_CODE, USELESS_ELVIS, etc.).
	NeedsOracleDiagnostics
	// NeedsOracleLibraryClasses requests the JAR / library closure
	// (Dependencies map) — required for resolving against types that
	// do not appear in source.
	NeedsOracleLibraryClasses

	// NeedsRuntimeEvidence requests the per-run runtime trace overlay
	// in Context (Context.RuntimeEvidence). Populated only when the
	// CLI has ingested traces into `.krit/traces/store.json`; rules
	// that declare this bit must treat an empty store as "no evidence
	// available" and degrade gracefully (typically by skipping the
	// confidence adjustment, not by emitting findings as if the
	// evidence said no). Layered orthogonally on top of any scope.
	// (Aspect.)
	NeedsRuntimeEvidence
)

// NeedsOracle is the back-compat umbrella: the OR of every narrow
// oracle fact bit. Rules that declare it consent to the broadest JVM
// workload. New rules should declare only the narrow bits they read in
// their Check function so the bridge can compute a tight union across
// the active rule set.
const NeedsOracle Capabilities = NeedsOracleCallTargets |
	NeedsOracleSuspendMarkers |
	NeedsOracleExprType |
	NeedsOracleExprAnnotations |
	NeedsOracleSupertypes |
	NeedsOracleMembers |
	NeedsOracleMemberSignatures |
	NeedsOracleClassAnnotations |
	NeedsOracleMemberAnnotations |
	NeedsOracleDiagnostics |
	NeedsOracleLibraryClasses

// Scope is the typed enumeration of the dispatcher buckets a rule can
// land in. Exactly one Scope applies to each rule; the dispatcher's
// classifier picks one based on Rule.Scope, falling back to a derivation
// over Capabilities and NodeTypes when Scope is ScopeUnset.
//
// Scope is intentionally separate from Capabilities: aspects like
// NeedsResolver, NeedsOracle, and NeedsConcurrent layer on top of any
// scope and remain on the Capabilities bitfield.
type Scope int8

const (
	// ScopeUnset means the rule has not declared a Scope and the
	// dispatcher should derive one from Capabilities / NodeTypes. This
	// is the zero value, so existing rule registrations remain valid
	// without changes.
	ScopeUnset Scope = iota
	// ScopePerFileNode runs during the per-file AST walk, dispatched by
	// FlatNode.Type via NodeTypes. The hot path of the analyzer.
	ScopePerFileNode
	// ScopePerFileAllNodes runs during the per-file AST walk and
	// receives every node (NodeTypes is nil and no other scope flag is
	// set).
	ScopePerFileAllNodes
	// ScopeLinePass runs once per file over file.Lines after the AST
	// walk completes.
	ScopeLinePass
	// ScopeAggregate runs per file with a Collect/Finalize/Reset
	// lifecycle. Collect is called for each matching node; Finalize
	// produces findings after the walk; Reset clears state between
	// files.
	ScopeAggregate
	// ScopeCrossFile runs at project scope after the cross-file index
	// is built; the rule receives ctx.CodeIndex.
	ScopeCrossFile
	// ScopeModuleIndex runs at project scope after the per-module
	// dependency graph is built; the rule receives ctx.ModuleIndex.
	ScopeModuleIndex
	// ScopeParsedFiles runs at project scope and receives the full
	// ctx.ParsedFiles slice without an index pass.
	ScopeParsedFiles
	// ScopeManifest runs once per parsed AndroidManifest.xml; the rule
	// receives ctx.Manifest.
	ScopeManifest
	// ScopeResource runs once per merged Android res/ ResourceIndex;
	// XML-targeted.
	ScopeResource
	// ScopeResourceSource is a Kotlin/Java source rule that consults
	// the merged Android ResourceIndex. It dispatches per-file via
	// NodeTypes but is deferred from the per-file phase because the
	// resource index is assembled later in the Android phase.
	ScopeResourceSource
	// ScopeIcons runs once per parsed Android IconIndex.
	ScopeIcons
	// ScopeGradle runs once per parsed Gradle build script; the rule
	// receives ctx.GradleConfig.
	ScopeGradle
	// ScopeManifestSource joins Kotlin/Java source with the manifests. A
	// rule lands here by declaring NeedsManifest together with
	// NeedsParsedFiles. It runs once per project in the Android phase,
	// after the manifest loop, and receives ctx.Manifests (every parsed
	// project manifest) and ctx.ParsedFiles. It may report into source
	// files or into manifests. Results are cached on every manifest's
	// content plus the whole source set; on a cache miss the pass parses any
	// source file the parse phase skipped as a findings-cache hit, so a miss
	// can cost a parse of the whole project.
	ScopeManifestSource
)

// String returns a human-readable label for the Scope, used in
// diagnostics and verbose logging.
func (s Scope) String() string {
	switch s {
	case ScopePerFileNode:
		return "per-file-node"
	case ScopePerFileAllNodes:
		return "per-file-all-nodes"
	case ScopeLinePass:
		return "line-pass"
	case ScopeAggregate:
		return "aggregate"
	case ScopeCrossFile:
		return "cross-file"
	case ScopeModuleIndex:
		return "module-index"
	case ScopeParsedFiles:
		return "parsed-files"
	case ScopeManifest:
		return "manifest"
	case ScopeResource:
		return "resource"
	case ScopeResourceSource:
		return "resource-source"
	case ScopeIcons:
		return "icons"
	case ScopeGradle:
		return "gradle"
	case ScopeManifestSource:
		return "manifest-source"
	default:
		return "unset"
	}
}

// RuleLevel categorizes a rule by the analytical scope it requires.
// Independent of dispatcher routing (Scope) and capability bits (Needs):
// Level is a coarse, filterable label for docs, dashboards, CLI filters,
// and IDE pickers. Originally introduced for the precompile taxonomy
// (see docs/precompile/taxonomy.md), but applicable to any rule.
type RuleLevel int8

const (
	// LevelUnset is the zero value: the rule has not declared a Level.
	LevelUnset RuleLevel = iota
	// LevelFunction: function-local analysis, no cross-file or external
	// resolution required.
	LevelFunction
	// LevelFile: single-file analysis, may require an in-process source
	// resolver (NeedsResolver) but no cross-file index.
	LevelFile
	// LevelModule: cross-file, source-only analysis using the project's
	// CodeIndex.
	LevelModule
	// LevelExternal: requires binary/library resolution via the JVM
	// oracle (NeedsOracle*).
	LevelExternal
	// LevelGenerated: generated sources or build-system surface
	// (annotation processors, Gradle outputs).
	LevelGenerated
	// LevelMeta: infrastructure signals (budget exceeded, oracle
	// unavailable). Exempt from category severity floors because they
	// describe analyzer state, not user defects.
	LevelMeta
)

// String returns a stable lowercase label for the level, suitable for
// CLI flags, config keys, and JSON output.
func (l RuleLevel) String() string {
	switch l {
	case LevelFunction:
		return "function"
	case LevelFile:
		return "file"
	case LevelModule:
		return "module"
	case LevelExternal:
		return "external"
	case LevelGenerated:
		return "generated"
	case LevelMeta:
		return "meta"
	default:
		return "unset"
	}
}

// NeedsTypeInfo is a source type-information alias for NeedsResolver only:
// rules that need oracle must declare NeedsOracle or the narrow NeedsOracle*
// bits they consume. This keeps source-level AT/typeinfer rules from
// accidentally widening the oracle workload.
//
// Prefer NeedsResolver for new rules unless the implementation consumes
// oracle-only facts.
const NeedsTypeInfo Capabilities = NeedsResolver

// TypeInfoBackend is a per-rule hint telling the dispatcher which
// type-information backend to prefer when both the in-process resolver
// and the JVM oracle are wired. The zero value is PreferAny — rules
// that do not care get the composite resolver (oracle-first) just as
// they did before the hint was introduced.
//
// Decision matrix for rule authors:
//
//	PreferResolver — cheap source-level lookups: imports, local
//	  declarations, type hierarchy/nullability. No resolved overload,
//	  external annotation, compiler diagnostic, or suspend-call truth.
//	PreferOracle   — requires dependency metadata the in-process
//	  resolver cannot see: full FQN resolution, call-target / overload
//	  resolution, annotation-argument lookups against library types.
//	PreferAny      — don't care / equally well served (default).
type TypeInfoBackend uint8

const (
	// PreferAny leaves routing to the dispatcher — the composite
	// resolver is wired and backends answer in oracle > source order.
	PreferAny TypeInfoBackend = iota
	// PreferResolver asks the dispatcher to wire the in-process
	// source-level resolver only. Cheaper, avoids oracle IPC.
	PreferResolver
	// PreferOracle asks the dispatcher to route through the oracle-
	// backed composite. Strictly equivalent to PreferAny when the
	// composite is wired today; declared explicitly so rule authors
	// can document intent and the linter can cross-check usage.
	PreferOracle
)

// TypeInfoHint groups the per-rule type-information routing hints on
// Rule. The zero value (PreferAny, Required=false) is backwards
// compatible — existing rules see identical behaviour.
type TypeInfoHint struct {
	// PreferBackend names the backend the rule would rather use when
	// the dispatcher has both wired.
	PreferBackend TypeInfoBackend
	// Required controls what happens when PreferBackend is set but
	// the preferred backend is NOT available:
	//
	//   false (default): skip the rule silently — the rule author
	//     asserts that running against the non-preferred backend
	//     would produce wrong or misleading findings.
	//   true           : fall through to whatever backend IS wired;
	//     the preference was a perf hint, not a correctness lever.
	//
	// PreferAny ignores Required — any wired backend satisfies the
	// rule.
	Required bool
}

// JavaFactProfile declares optional javac-backed facts a Java-aware rule can
// consume. The pipeline may use this profile to run the Java helper for a
// narrow set of sites; rules must still keep conservative source-only
// fallbacks when facts are unavailable.
type JavaFactProfile struct {
	ReceiverTypesForCallees []string
	ReturnTypesForCallees   []string
	ClassSupertypes         []string
	Annotations             []string
	DeclarationNames        []string
}

// Has reports whether c includes all bits in flag.
func (c Capabilities) Has(flag Capabilities) bool {
	return c&flag == flag
}

// HasAny reports whether c includes any bit in flag. Useful for
// umbrella unions like NeedsOracle, where Has would require every
// constituent bit and miss rules that declared only narrow bits.
func (c Capabilities) HasAny(flag Capabilities) bool {
	return c&flag != 0
}

// IsPerFile reports whether this rule runs per-file (dispatch or line pass).
// Aggregate rules are per-file (they collect during per-file walks and
// finalize after each file) so they are considered per-file here.
func (c Capabilities) IsPerFile() bool {
	return !c.Has(NeedsCrossFile) && !c.Has(NeedsModuleIndex) &&
		!c.Has(NeedsParsedFiles) && !c.Has(NeedsManifest) &&
		!c.Has(NeedsResources) && !c.Has(NeedsGradle)
}

// FixLevel indicates how safe an auto-fix is.
type FixLevel int

const (
	FixNone      FixLevel = 0
	FixCosmetic  FixLevel = 1
	FixIdiomatic FixLevel = 2
	FixSemantic  FixLevel = 3
)

func (l FixLevel) String() string {
	switch l {
	case FixCosmetic:
		return "cosmetic"
	case FixIdiomatic:
		return "idiomatic"
	case FixSemantic:
		return "semantic"
	default:
		return "none"
	}
}

// Cost is an ordinal weight class that lets users and the dispatcher
// reason about how expensive a rule is to run. Costs are derived from
// the rule's Needs bitfield when Rule.Cost is left at CostUnset; rules
// may pin a specific tier when the derivation under-counts (e.g. a rule
// that walks parsed files but only inspects identifiers).
//
// Values are monotonic: a higher Cost implies the rule's evidence
// pipeline is a strict superset of the lower tiers, so --max-cost can
// filter by inequality.
type Cost uint8

const (
	// CostUnset is the zero value; readers should call CostFor / the
	// derivation helper rather than assuming the rule actually runs at
	// this tier.
	CostUnset Cost = iota
	// CostTrivial covers rules that do trivial work per file (regex on
	// path, manifest presence checks). Rules in this tier are typically
	// safe for every pre-commit hook.
	CostTrivial
	// CostLine covers rules dispatched through the line-pass family —
	// one walk over file.Lines, no AST traversal.
	CostLine
	// CostAST covers rules dispatched against the per-file flat AST. No
	// resolver, no cross-file index, no oracle calls.
	CostAST
	// CostCrossFile covers rules that consume the project-scope code or
	// module index, including parsed-files and aggregate rules whose
	// inputs require a cross-file build phase.
	CostCrossFile
	// CostOracle covers rules that require the krit-fir type
	// oracle (any NeedsOracle* bit) or that pin a TypeInfo backend
	// requiring resolved facts.
	CostOracle
	// CostFIR covers rules that require FIR / Java-facts helper
	// subprocesses on top of the oracle.
	CostFIR
)

// String returns the canonical lowercase token for a Cost. The token is
// the same one users pass to --max-cost / maxCost.
func (c Cost) String() string {
	switch c {
	case CostTrivial:
		return "trivial"
	case CostLine:
		return "line"
	case CostAST:
		return "ast"
	case CostCrossFile:
		return "crossfile"
	case CostOracle:
		return "oracle"
	case CostFIR:
		return "fir"
	default:
		return "unset"
	}
}

// ParseCost maps a user-facing token (case-insensitive, with the legacy
// hyphenated "cross-file" form accepted) to a Cost. It also understands
// the documented presets fast / balanced / thorough so configuration
// surfaces can hand the same string to one parser. Returns CostUnset
// and ok=false for unknown tokens.
func ParseCost(s string) (Cost, bool) {
	switch normalizeCostToken(s) {
	case "trivial":
		return CostTrivial, true
	case "line":
		return CostLine, true
	case "ast", "fast":
		return CostAST, true
	case "crossfile", "balanced":
		return CostCrossFile, true
	case "oracle":
		return CostOracle, true
	case "fir", "thorough", "all":
		return CostFIR, true
	default:
		return CostUnset, false
	}
}

func normalizeCostToken(s string) string {
	return costTokenReplacer.Replace(strings.ToLower(s))
}

// Severity levels.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Maturity describes a rule's lifecycle stage. The default zero value is
// MaturityStable so existing rule registrations remain unchanged.
//
// Experimental rules ship dark: they are filtered out of the default-active
// set and only run when the user opts in via --experimental, the
// `experimental: true` top-level config key, --all-rules, or by naming the
// rule explicitly with --enable-rules.
//
// Deprecated rules are also default-inactive and never re-enabled by the
// experimental flag — the only way to run them is to name them explicitly
// with --enable-rules. This gives rule authors a one-release deprecation
// window without surprising default users.
type Maturity uint8

const (
	// MaturityStable is the zero value: the rule is part of the supported
	// built-in rule set and runs by default unless DefaultActive=false.
	MaturityStable Maturity = iota
	// MaturityExperimental marks a rule that has not yet soaked under
	// real-world usage. It is default-inactive and only runs when the
	// user explicitly enables experimental rules.
	MaturityExperimental
	// MaturityDeprecated marks a rule that is on its way out. It is
	// default-inactive and is NOT re-enabled by --experimental; users who
	// still want it must pass --enable-rules <ID> or set it in config.
	MaturityDeprecated
)

// String returns a human-readable label for the Maturity value.
func (m Maturity) String() string {
	switch m {
	case MaturityExperimental:
		return "experimental"
	case MaturityDeprecated:
		return "deprecated"
	default:
		return "stable"
	}
}

// ParseMaturity returns the Maturity matching the given label. Labels
// accepted are exactly the canonical strings emitted by String() — keeping
// the MCP schema enum, CLI flag parser, and downstream consumers in
// lockstep. Unknown labels (and the empty string) return MaturityStable,
// false.
func ParseMaturity(s string) (Maturity, bool) {
	switch s {
	case "stable":
		return MaturityStable, true
	case "experimental":
		return MaturityExperimental, true
	case "deprecated":
		return MaturityDeprecated, true
	default:
		return MaturityStable, false
	}
}

// MaturityFilter returns rules whose Maturity matches the provided value.
// Useful from production code (MCP/CLI filters) and tests alike. The
// returned slice preserves input order and is always non-nil.
func MaturityFilter(rules []*Rule, m Maturity) []*Rule {
	out := make([]*Rule, 0, len(rules))
	for _, r := range rules {
		if r != nil && r.Maturity == m {
			out = append(out, r)
		}
	}
	return out
}

// OptInReason classifies *why* a default-inactive rule ships off by default.
// It is required when DefaultActive == false and must remain unset
// (OptInReasonUnspecified) when DefaultActive == true. The ruleslinter gate
// enforces both directions so the registry can be analyzed by category
// (e.g. "how many opinionated rules do we ship?", "which Android-only rules
// could graduate to default once we detect an Android project?").
//
// The reason is orthogonal to Maturity: an Experimental rule still carries
// a reason describing the *intent* of the rule (Opinionated, AndroidOnly,
// etc.) — Maturity captures soak status, OptInReason captures intent.
type OptInReason uint8

const (
	// OptInReasonUnspecified is the zero value. Required for
	// DefaultActive == true rules; forbidden for DefaultActive == false.
	OptInReasonUnspecified OptInReason = iota
	// OptInReasonOpinionated marks style and house-preference rules that
	// would generate split votes on review. Examples: braces on
	// single-line ifs, idiomatic data-class shape, expression style.
	OptInReasonOpinionated
	// OptInReasonProjectPolicy marks architectural and conventions rules
	// that only make sense once a project picks a layering / package /
	// naming policy. Examples: layer-dependency violations, package
	// cycles, package-naming drift, public-to-internal leaks.
	OptInReasonProjectPolicy
	// OptInReasonThresholdTuning marks rules whose primary signal is a
	// numeric threshold the team must choose. Examples: cognitive
	// complexity, complex interface, hotspot allowed-count.
	OptInReasonThresholdTuning
	// OptInReasonDomainSpecific marks rules that are real signal for some
	// project domains and noise for others. Examples: observability,
	// privacy/analytics, supply-chain, i18n, licensing, framework-specific
	// (Compose, Coroutines, DI, DB) checks.
	OptInReasonDomainSpecific
	// OptInReasonAndroidOnly marks rules that only meaningfully apply to
	// Android projects (manifest, resources, icons, Android-lint parity).
	// They ship off so plain Kotlin/JVM projects don't see them.
	OptInReasonAndroidOnly
	// OptInReasonRequiresUserConfig marks rules that produce no findings
	// (or wrong findings) without user-supplied option values. Examples:
	// forbidden-imports list, recommended versions catalog.
	OptInReasonRequiresUserConfig
	// OptInReasonDuplicatesCompiler marks rules that approximate a
	// kotlinc/javac diagnostic. They ship for IDE/LSP/precompile UX where
	// running krit is cheaper than a full compile, but stay off by default
	// so a project that already compiles doesn't see duplicate diagnostics.
	OptInReasonDuplicatesCompiler
	// OptInReasonExpensive marks rules whose project-wide analysis is
	// heavy enough that defaulting them on would noticeably hurt run time
	// even on projects that want them. Examples: module-aware dead-code.
	OptInReasonExpensive
	// OptInReasonObsolete marks rules for a check that upstream tooling no
	// longer ships or that the build system now covers. They stay available
	// for projects that still rely on them. Example: Lint's
	// UsesMinSdkAttributes, removed once AGP moved minSdk to Gradle.
	OptInReasonObsolete
)

// String returns a human-readable label for the OptInReason value.
func (r OptInReason) String() string {
	switch r {
	case OptInReasonOpinionated:
		return "opinionated"
	case OptInReasonProjectPolicy:
		return "project-policy"
	case OptInReasonThresholdTuning:
		return "threshold-tuning"
	case OptInReasonDomainSpecific:
		return "domain-specific"
	case OptInReasonAndroidOnly:
		return "android-only"
	case OptInReasonRequiresUserConfig:
		return "requires-user-config"
	case OptInReasonDuplicatesCompiler:
		return "duplicates-compiler"
	case OptInReasonExpensive:
		return "expensive"
	case OptInReasonObsolete:
		return "obsolete"
	default:
		return "unspecified"
	}
}

// OracleFilter declares when a rule needs oracle type information.
type OracleFilter struct {
	Identifiers []string
	AllFiles    bool

	// ThoroughOnlyIdentifiers are extra substring matches the rule
	// wants added to its identifier set only at --depth=thorough.
	// Bridge projects them into Identifiers when constructing the
	// oracle filter at thorough; ignored at fast/balanced. Naming
	// mirrors Rule.ThoroughOnlyNeeds.
	ThoroughOnlyIdentifiers []string

	// ThoroughOnlyAllFiles, when true, makes the bridge treat this
	// rule as AllFiles only at --depth=thorough. Use sparingly — one
	// AllFiles rule short-circuits filter inversion for the whole
	// oracle pass.
	ThoroughOnlyAllFiles bool
}

// NeverNeedsOracle returns true when the filter declares the rule is
// purely tree-sitter and will never consult the oracle. Conservatively
// considers the ThoroughOnly* fields — at thorough the rule may still
// consult the oracle, so a depth-agnostic caller must not classify the
// rule as "never needs oracle".
func (f *OracleFilter) NeverNeedsOracle() bool {
	if f == nil {
		return false
	}
	return !f.AllFiles && len(f.Identifiers) == 0 &&
		!f.ThoroughOnlyAllFiles && len(f.ThoroughOnlyIdentifiers) == 0
}

// Rule is the unified rule descriptor. Every analysis rule in krit is
// represented as a single Rule value. Dependencies and capabilities are
// declared via the Needs bitfield rather than through interface implementations.
type Rule struct {
	// Identity
	ID          string
	Category    string
	Description string
	Sev         Severity

	// DocsURL is the canonical documentation URL for this rule. When
	// empty, RuleDocsURL derives a URL from DefaultDocsBaseURL + rule ID.
	DocsURL string

	// Aliases are legacy or alternate IDs for this rule. They do NOT
	// appear in the registry as separate rules; they only affect
	// suppression: @Suppress("<alias>") (and inline `// krit:ignore[<alias>]`)
	// silences findings emitted under the canonical ID. Use when
	// renaming a rule so existing user suppressions keep working.
	Aliases []string

	// LintIssue marks a rule whose ID is a real Android Lint issue ID
	// outside the android-lint rule set, such as a third-party lint port
	// (slack-lints, Compose lint). A lint.xml `severity="ignore"` entry or a
	// Gradle `lint { disable }` for that ID then turns the rule off, the same
	// way it does for android-lint rules.
	LintIssue bool

	// Tags are advisory cross-cutting labels that group rules across
	// RuleSets. Unlike Category/RuleSet (which is the rule's primary
	// configuration group and is load-bearing for activation, suppression
	// keys, and option lookup), Tags are purely descriptive metadata that
	// consumers (docs, CLI filters, IDE pickers) can use to surface
	// thematic groupings without renaming a rule. Examples: "precompile"
	// for rules that approximate compiler diagnostics, "android" for
	// Android-specific checks. Tags do NOT affect dispatcher routing or
	// config activation today.
	Tags []string

	// Owners are GitHub handles or team aliases (e.g. "@kaeawc" or
	// "@kaeawc/android") that maintain this rule. Surfaces in MCP
	// `explain` so users know who to ping when a rule misfires; also
	// pre-fills the `/cc @owner` line on issue templates and CI failure
	// messages. Empty Owners on a registered rule falls back to
	// DefaultRuleOwners when projected through MetaForRule.
	Owners []string

	// IntroducedIn records the krit version in which this rule first
	// shipped (typically opt-in). Empty string at Register time is
	// auto-filled with DefaultIntroducedIn so changelog/explain output is
	// always populated. Used by docs and release-note generation; the
	// runtime does not key behavior on it.
	IntroducedIn string

	// EnabledByDefaultSince records the krit version in which this rule
	// became default-active (DefaultActive transitioned from false to
	// true). Empty string means the rule has been default-active since
	// inception, or the version was not recorded. Used by docs and
	// release-note generation; the runtime does not key behavior on it.
	EnabledByDefaultSince string

	// Deprecated, when non-nil, marks the rule as scheduled for removal.
	// Consumers (docs, output formatters, CI gates) read this to surface
	// migration guidance. The dispatcher does NOT skip deprecated rules
	// — they continue to fire so existing baselines stay valid until the
	// user migrates.
	Deprecated *Deprecation

	// RelatedRules names other rule IDs that cover overlapping concerns —
	// near-duplicates, narrower/broader variants, or alternative styles for
	// the same defect class. Unlike Deprecated.ReplacedBy (which only
	// applies to deprecated rules) this field is a general advisory link
	// usable by all rules. Relations are directional hints and need not be
	// symmetric. Consumers:
	//   - MCP `explain` renders a "Related rules" cross-link section.
	//   - `--disable-related` extends the disabled set with the related
	//     IDs of every explicitly disabled rule (non-transitive).
	// ValidateRelations enforces that every referenced ID exists in the
	// registry at NewDispatcher time.
	RelatedRules []string

	// Dispatch routing.
	//
	// Scope, when set, declares the rule's primary dispatcher bucket
	// directly. When ScopeUnset (the zero value), the dispatcher
	// derives the scope from the bits Needs carries plus the shape of
	// NodeTypes. Aspects (NeedsResolver, NeedsOracle, NeedsConcurrent)
	// remain on Needs and layer on top of any scope.
	Scope     Scope
	NodeTypes []string     // nil + no NeedsLinePass means every AST node; nil + NeedsLinePass means line rule
	Needs     Capabilities // zero → no extra deps

	// ThoroughOnlyNeeds layers extra capability bits onto Needs only
	// when running at --depth=thorough. Projection happens once at
	// pipeline entry via ResolveActiveRulesAtDepth; the global Registry
	// is not mutated.
	ThoroughOnlyNeeds Capabilities

	// LexicalCalleeNames narrows call_expression dispatch to calls whose
	// syntactic callee name matches one of these names. It is intentionally
	// lexical and AST-only.
	LexicalCalleeNames []string

	// FileGate, when set, is evaluated once per file before the
	// dispatcher's node walk; when it returns false the rule is skipped
	// for that file. It is a pure speed optimization, so it must return
	// false only when the rule provably cannot report on the file — for
	// example when an identifier every finding needs does not occur in
	// the source. Only per-file node and line rules honor it.
	FileGate func(file *scanner.File) bool

	// Languages declares which source languages this rule applies to.
	// When nil the effective default is computed from Needs:
	//   NeedsManifest   → [LangXML]
	//   NeedsResources  → [LangXML]
	//   NeedsGradle     → [LangGradle]
	//   otherwise       → [LangKotlin]
	// The dispatcher uses RuleLanguages() to skip rules whose language
	// list does not include the current file's Language.
	Languages []scanner.Language

	// Scripts declares which Kotlin script (.kts) files the rule runs on.
	// The zero value resolves from the category and override tables in
	// script_scope.go; see RuleScriptScope.
	Scripts ScriptScope

	// Maturity is the rule's lifecycle stage. The zero value is
	// MaturityStable. Experimental and deprecated rules are
	// default-inactive; see the Maturity type docs for the full contract.
	Maturity Maturity

	// Level categorizes the rule's analytical scope (function, file,
	// module, external, generated, meta). Filterable metadata for docs,
	// CLI filters, dashboards, and IDE pickers; the dispatcher does not
	// key behavior on it. Zero value (LevelUnset) means the rule has
	// not declared a level.
	Level RuleLevel

	// Precision is the rule's evidence tier. When PrecisionUnset (the
	// zero value), MetaForRule derives the tier from Needs / NodeTypes
	// using V2RulePrecision. Rules may override when the derived value
	// misclassifies them — for example, a rule keyed on AST shape but
	// reporting a project policy decision can set PrecisionPolicy
	// explicitly. The dispatcher does not key behavior on this field;
	// it is filterable metadata for CLI, MCP, SARIF, and IDE consumers.
	Precision Precision

	// Effort estimates manual-fix difficulty for findings emitted by
	// this rule. Orthogonal to Fix (auto-fix safety): a rule can be
	// auto-fixable (FixCosmetic) and still EffortRefactor — the
	// autofix runs across many files. When EffortUnset (the zero
	// value), MetaForRule derives a tier from rule shape using
	// V2RuleEffort. Filterable metadata for CLI (`triage --max-effort`),
	// MCP `explain`, and SARIF triage dashboards.
	Effort Effort

	// Stability declares the rule's *output-shape* commitment — whether
	// message text, finding location, or fix range may change between
	// versions. Distinct from Maturity (which describes the rule's
	// lifecycle). Consumers that pin findings (baseline files, CI gates,
	// dashboards) read this to decide whether the rule is safe to depend
	// on. The dispatcher does not key behavior on this field. Zero value
	// (StabilityUnset) means the rule has not declared a tier and
	// consumers should treat it conservatively.
	Stability Stability

	// Noisiness declares the rule's false-positive tendency. When
	// NoisinessUnset (the zero value), MetaForRule derives the tier
	// from Precision via V2RuleNoisiness (heuristic/text-backed →
	// NoisinessNoisy; everything else → NoisinessNormal). Rules may
	// override when the author has direct evidence (e.g. a type-aware
	// rule that still produces FPs due to incomplete library facts).
	// The "strict" preset excludes NoisinessNoisy rules; the dispatcher
	// does not otherwise key behavior on this field.
	Noisiness Noisiness

	// KnownLimitations are short bullet-style caveats describing cases
	// the rule is known to miss or fire on incorrectly. MCP `explain`
	// surfaces these under a "caveats" key so users can decide whether
	// a finding is worth chasing. Keep each bullet under one line —
	// they are summaries, not migration guides.
	KnownLimitations []string

	// Security carries structured taxonomy identifiers (CWE, OWASP,
	// SEI CERT, MITRE ATT&CK) for security-category rules. The
	// dispatcher does not key behavior on these IDs; they exist for
	// SARIF taxa, MCP explain, CLI filters (e.g. --cwe CWE-89), and
	// downstream dashboards. A nil pointer means the rule has no
	// published taxonomy mapping. See SecurityTaxonomy.
	Security *SecurityTaxonomy

	// KotlincAnalog names the closest standard kotlinc diagnostic that
	// this rule approximates, e.g. "UNREACHABLE_CODE". Informational
	// only — krit is not bug-for-bug compatible with kotlinc. Empty
	// when there is no analog.
	KotlincAnalog string

	// RunAfter declares rule IDs that must run before this rule within
	// the dispatcher. The dispatcher topologically sorts active rules by
	// these constraints once at construction; rules that name a non-active
	// dependency are unconstrained (the missing dependency is silently
	// ignored). Cycles among active rules are a programmer error and
	// cause NewDispatcher to panic with the offending rule IDs.
	//
	// Use cases:
	//   - A fixable rule whose autofix output another rule reads.
	//   - Two rules emitting findings on the same node where downstream
	//     tooling expects a stable ordering.
	//
	// Most rules do not need RunAfter and should leave it nil.
	RunAfter []string

	// Fix metadata
	Fix FixLevel // FixNone → not fixable

	// SuggestedFixes declares an ordered list of user-selectable
	// suggestions the rule can emit. Slice position is the recommended
	// display and application order. Mutually exclusive with Fix; see
	// SuggestedFix and FixMode for the full contract.
	SuggestedFixes []SuggestedFix

	// Cost is the rule's weight class. When left at CostUnset, the
	// dispatcher derives a Cost from Needs / NodeTypes / JavaFacts via
	// rules.CostFor. Rules may pin an explicit Cost when the derived
	// value would under- or over-state the actual work performed.
	Cost Cost

	// Confidence tier (0 = use family default)
	Confidence float64

	// Oracle filtering (nil = conservative AllFiles default)
	Oracle *OracleFilter

	// TypeInfo carries per-rule routing hints for type-information
	// lookups. Zero value (PreferAny, Required=false) is backwards
	// compatible — the dispatcher wires the composite resolver just
	// as it did before the hint existed. See TypeInfoHint.
	TypeInfo         TypeInfoHint
	OptionalResolver bool

	// JavaFacts optionally requests javac-backed facts for Java files.
	// This does not make javac mandatory; unavailable facts are a warning
	// and rules must fall back to source AST/index evidence.
	JavaFacts *JavaFactProfile

	// NeedsLibraryFacts declares that the rule reads Context.LibraryFacts
	// and should receive project-derived library facts instead of the
	// conservative defaults when Gradle metadata is available.
	NeedsLibraryFacts bool

	// Check is the rule's analysis function. It receives a Context
	// populated according to the rule's Needs bitfield. Rules report
	// findings by calling ctx.Emit or ctx.EmitAt.
	Check func(*Context)

	// AndroidDeps carries the AndroidDataDependency bitfield (stored as
	// uint32 to avoid an import cycle with the rules package) for Android
	// project-data rules. Zero means "not an Android data rule".
	AndroidDeps uint32

	// Implementation stores the concrete rule instance captured by this v2
	// registration. Config descriptors apply option overrides to this value,
	// and tests may type-assert it to inspect configured fields.
	//
	// Typed as any because the registry is heterogeneous: every rule has a
	// different concrete struct type, but they all share the same Rule
	// metadata shape. Consumers that need a typed pointer assert through
	// the Implementation field (e.g. r.Implementation.(*MyRule)).
	Implementation any

	// FIRChecker marks a rule that tools/krit-fir also implements as a FIR
	// checker under the same ID. firchecks builds its known-checker set from
	// this bit, so adding a FIR checker means setting it here alongside the
	// Kotlin checker; TestKnownFIRRulesMatchJar fails when the jar's
	// --list-rules output and the registry disagree.
	FIRChecker bool

	// Aggregate carries the collect/finalize/reset lifecycle hooks
	// for rules declared with NeedsAggregate. Non-aggregate rules
	// leave this nil.
	Aggregate *Aggregate

	// Descriptor metadata (formerly only on RuleDescriptor returned by
	// Meta()). Rules may set these directly on the Rule literal at
	// registration time instead of implementing MetaProvider. The
	// MetaForRule merge prefers these fields when set; absent that, it
	// falls back to the rule's MetaProvider implementation.

	// DefaultActive reports whether the rule runs by default. Rules with
	// DefaultActive == false are opt-in (must be enabled via config or
	// --all-rules).
	DefaultActive bool

	// OptInReason classifies *why* this rule is off by default. Required
	// (and only meaningful) when DefaultActive == false; the ruleslinter
	// gate enforces both directions. See OptInReason for enum values.
	OptInReason OptInReason

	// Options are the configurable fields the rule exposes via YAML.
	Options []ConfigOption

	// CustomApply is an optional escape hatch for rules whose config cannot
	// be expressed as a list of Options. See RuleDescriptor.CustomApply for
	// the contract.
	CustomApply func(target interface{}, cfg ConfigSource)

	// LanguageSupport records per-source-language support status for a rule.
	// See RuleDescriptor.LanguageSupport.
	LanguageSupport map[string]LanguageSupport
}

// Aggregate describes the three-phase lifecycle of an aggregate rule:
// Collect is called for each matching node during the AST walk; Finalize
// is called once per file after the walk to produce findings; Reset is
// called between files to clear any accumulated state.
type Aggregate struct {
	// Collect is invoked for each matching node. The rule accumulates
	// state internally via this callback (typically via a closure over
	// fields in its adapter).
	Collect func(ctx *Context)
	// Finalize is invoked after the walk completes for a file. It
	// should report findings via ctx.Emit / ctx.EmitAt.
	Finalize func(ctx *Context)
	// Reset clears any per-file state. Called before Collect for the
	// next file.
	Reset func()
}

// Name returns the rule ID.
func (r *Rule) Name() string { return r.ID }

// Context carries everything a rule could need. Fields are populated
// conditionally based on the rule's declared Capabilities.
type Context struct {
	// Always available for per-file rules:
	File *scanner.File
	Node *scanner.FlatNode // nil for line-pass rules
	Idx  uint32            // flat tree index of Node (0 for line-pass rules)

	// Rule is the rule whose Check is currently executing. Populated by
	// the dispatcher before invoking Check so Emit can stamp
	// Rule/RuleSet/Severity/Confidence defaults without the rule body
	// having to know them.
	Rule *Rule

	// DefaultConfidence is the family-level fallback confidence applied
	// to findings emitted through Emit when the rule doesn't set its own
	// Confidence. Set by the dispatcher (0.95 node-dispatch, 0.75 line).
	DefaultConfidence float64

	// Collector receives findings written via Emit/EmitAt in columnar form.
	// Must be set before Check is called.
	Collector *scanner.FindingCollector

	// Populated when the rule declares NeedsResolver or OptionalResolver:
	Resolver typeinfer.TypeResolver

	// Populated only when the rule declares NeedsModuleIndex:
	ModuleIndex *module.PerModuleIndex

	// Populated only when the rule declares NeedsCrossFile:
	CodeIndex *scanner.CodeIndex

	// Populated only when the rule declares NeedsParsedFiles:
	ParsedFiles []*scanner.File

	// Populated only when the rule declares NeedsManifest. Now strongly
	// typed: the rule-facing manifest model lives in the leaf
	// internal/manifest package, so v2 can import it without creating a
	// cycle through internal/rules.
	Manifest *manifest.Manifest

	// Populated only for ScopeManifestSource rules (NeedsManifest together
	// with NeedsParsedFiles): every parsed project manifest, sorted by path.
	Manifests []*manifest.Manifest

	// Populated only when the rule declares NeedsResources:
	ResourceIndex *android.ResourceIndex

	// Populated only when the rule declares AndroidDepIcons:
	IconIndex *android.IconIndex

	// Populated only when the rule declares NeedsGradle:
	GradlePath    string
	GradleContent string
	GradleConfig  *android.BuildConfig

	// Populated for Java source files with cheap source-level facts
	// derived from the parsed Java file. JavaSourceIndex is populated
	// when the dispatcher has a project/source file set; single-file
	// dispatch receives a one-file index.
	JavaFacts       *javafacts.JavaFileFacts
	JavaSourceIndex *javafacts.SourceIndex
	// Populated when at least one enabled Java rule requested optional
	// javac-backed semantic facts and the helper was available.
	JavaSemanticFacts *javafacts.Facts

	// Project-wide library and platform facts derived from Gradle where
	// available. Rules should use this instead of baking library-version
	// assumptions directly into AST heuristics.
	LibraryFacts *librarymodel.Facts

	// RuntimeEvidence is the per-run trace overlay (states,
	// transitions, resolutions). Populated only when the rule
	// declares NeedsRuntimeEvidence and the CLI has ingested traces
	// into `.krit/traces/store.json`. May be nil even when the
	// capability is declared — rules must treat nil / empty as "no
	// evidence available" and degrade gracefully.
	RuntimeEvidence *traces.Store

	// Facts is the per-run shared cache of derived per-file facts
	// (imports, references, declaration summaries). Always non-nil for
	// contexts produced by the dispatcher; helpers that build their own
	// mini-contexts may leave it nil — filefacts accessors are nil-safe
	// and recompute without caching in that case.
	Facts *filefacts.Cache

	// RtlMainsFor, when set, lists the Lint main projects whose settings decide
	// the RTL checks for a layout or manifest file: the app modules that include
	// the file's module (the module itself when it has an <application>). The
	// bool is false when the project cannot say, so the RTL rules assume a
	// modern app. A nil func means the same.
	RtlMainsFor func(path string) ([]RtlMainProject, bool)

	// ResourceModulesFor, when set, names the Gradle module that owns path
	// and the modules it depends on transitively through local, non-test
	// project dependencies: the resources Lint reads with its
	// LOCAL_DEPENDENCIES scope. module is "" when no module contains path,
	// and ok is false when the project has no module graph. A nil func means
	// the same as ok false.
	ResourceModulesFor func(path string) (module string, deps map[string]bool, ok bool)

	// LibraryScopeFor, when set, returns the resolved classpath of the source
	// set that compiles path, from the exported Gradle model. ok is false
	// without a model or when the model does not cover path; HasLibrary then
	// reads every module's declared dependencies. A nil func means the same as
	// ok false.
	LibraryScopeFor func(path string) (scope LibraryScope, ok bool)

	// DescribedViewNames holds the camel-cased binding names of views that
	// Kotlin or Java source gives a content description at runtime. Nil
	// when no source was scanned.
	DescribedViewNames map[string]bool

	// ResourceCodeRefs holds the resources Kotlin and Java source refers to
	// (R.type.name) and the view binding classes it mentions. Nil when no
	// source was scanned.
	ResourceCodeRefs *ResourceCodeRefs

	// AtThoroughDepth is true when the scan ran with --depth=thorough.
	// Rules read it to branch on stricter cross-file or oracle-confirmed
	// query paths that trade extra cost for precision. False at
	// fast/balanced — rules must keep working without this signal.
	AtThoroughDepth bool
}

// ResourceCodeRefs is what source code says about resource use.
type ResourceCodeRefs struct {
	// ResRoots lists every res directory of the project, so a rule that runs once per module can still look at
	// the whole project.
	ResRoots []string
	memo     sync.Once
	memoized any
	// Refs holds "type/name" for every R.type.name reference, with dots in names turned into underscores.
	Refs map[string]bool
	// Bindings holds every identifier ending in Binding, such as ActivityMainBinding.
	Bindings map[string]bool
}

// Memoize returns the value build produced the first time any caller asked, so project-wide data is built once
// per scan however many modules run the rule.
func (r *ResourceCodeRefs) Memoize(build func() any) any {
	r.memo.Do(func() { r.memoized = build() })
	return r.memoized
}

// RtlMainProject is one app Lint runs the RTL checks from. Lint's RtlDetector
// reads the main project's merged manifest and SDK levels, so a library module's
// findings depend on the apps that include it.
type RtlMainProject struct {
	// HasApplication is true when the manifest has an <application> element.
	HasApplication bool
	// RtlOff is true when <application> sets android:supportsRtl="false".
	RtlOff bool
	// MinSdk and TargetSdk are the declared levels, 0 when unknown.
	MinSdk, TargetSdk int
}

// LibraryScope is what a source set's resolved classpath says about the libraries on it (#2108).
type LibraryScope struct {
	// Coordinates holds the `group:name` of every classpath jar whose path proves it.
	Coordinates map[string]bool
	// Names holds the artifact names of jars whose path shows the name but not the group, such as extracted AARs.
	Names map[string]bool
	// Stems are the file names of jars whose path shows neither: any library whose name one contains may be it.
	Stems []string
	// Partial is set when the classpath may lack jars that compile the file: the build includes another build, or a
	// project dependency has no project in the model, and the export leaves such projects' jars out.
	Partial bool
	// ModuleDirs holds the spellings of the directories of the project that owns the file, of every project it
	// reaches through project dependencies, and of the build root. A library that a build script directly in one
	// declares but the classpath lacks means the model may be older than the script.
	ModuleDirs map[string]bool
}

// Has reports whether one of coords is on the classpath. known is false when it may be: no jar proves one of
// coords, but a jar whose coordinates the path does not prove may hold one, a jar's name extends one of coords'
// (<name>-<suffix>), or the classpath is Partial.
func (s LibraryScope) Has(coords ...librarymodel.Coordinate) (present, known bool) {
	for _, coord := range coords {
		if s.Coordinates[coord.Group+":"+coord.Name] {
			return true, true
		}
	}
	if s.Partial {
		return false, false
	}
	for _, coord := range coords {
		if s.Names[coord.Name] {
			return false, false
		}
		for _, stem := range s.Stems {
			if strings.Contains(stem, coord.Name) {
				return false, false
			}
		}
		for name := range s.Names {
			if strings.HasPrefix(name, coord.Name+"-") {
				return false, false
			}
		}
		prefix := coord.Group + ":" + coord.Name + "-"
		for key := range s.Coordinates {
			if strings.HasPrefix(key, prefix) {
				return false, false
			}
		}
	}
	return false, true
}

// declaredIn reports whether a build script directly in one of dirs declares one of coords.
func declaredIn(profile librarymodel.ProjectProfile, dirs map[string]bool, coords []librarymodel.Coordinate) bool {
	if len(dirs) == 0 {
		return false
	}
	for _, dep := range profile.Dependencies {
		if dep.Source == "" || !slices.ContainsFunc(coords, func(c librarymodel.Coordinate) bool {
			return c.Group == dep.Group && c.Name == dep.Name
		}) {
			continue
		}
		dir := filepath.Dir(dep.Source)
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		if dirs[dir] {
			return true
		}
	}
	return false
}

// HasLibrary reports whether one of coords is on the classpath of the source set that compiles the file being
// checked. See HasLibraryAt.
func (c *Context) HasLibrary(coords ...librarymodel.Coordinate) bool {
	path := ""
	if c.File != nil {
		path = c.File.Path
	}
	return c.HasLibraryAt(path, coords...)
}

// HasLibraryAt reports whether one of coords is on the classpath of the source set that compiles path. See
// LibraryAt.
func (c *Context) HasLibraryAt(path string, coords ...librarymodel.Coordinate) bool {
	present, _ := c.LibraryAt(path, coords...)
	return present
}

// LibraryAt reports whether one of coords is on the resolved classpath of the source set that compiles path, with
// fromClasspath true. The classpath answers only when it is certain (LibraryScope.Has), and an absent library that
// a build script in LibraryScope.ModuleDirs declares is not certain. Otherwise, and without a Gradle model or for a path
// the model does not cover, it reports whether any module declares one, as the project-wide profile does, with
// fromClasspath false.
func (c *Context) LibraryAt(path string, coords ...librarymodel.Coordinate) (present, fromClasspath bool) {
	profile := librarymodel.EnsureFacts(c.LibraryFacts).Profile
	if path != "" && c.LibraryScopeFor != nil {
		if scope, ok := c.LibraryScopeFor(path); ok {
			if present, known := scope.Has(coords...); known && (present || !declaredIn(profile, scope.ModuleDirs, coords)) {
				return present, true
			}
		}
	}
	return profile.HasAnyDependency(coords...), false
}

// GradleAST returns a parsed Kotlin DSL (.kts) Gradle script carrying a flat
// AST. Kotlin-specific callers should continue to fall back to regex for
// Groovy scripts.
func (c *Context) GradleAST() *scanner.File {
	if c.File != nil && c.File.Language == scanner.LangGradle && strings.HasSuffix(c.File.Path, ".kts") && c.File.FlatTree != nil {
		return c.File
	}
	return nil
}

// GroovyGradleAST returns a parsed Groovy (.gradle) script carrying a flat AST.
func (c *Context) GroovyGradleAST() *scanner.File {
	if c.File != nil && c.File.IsGroovyGradle() && c.File.FlatTree != nil {
		return c.File
	}
	return nil
}

// Emit reports a finding. The finding is stamped with rule metadata and
// written to the Collector.
func (c *Context) Emit(f scanner.Finding) {
	c.stamp(&f)
	c.Collector.Append(f)
}

// EmitAt is a convenience for emitting a finding at a specific location.
func (c *Context) EmitAt(line, col int, msg string) {
	c.Emit(scanner.Finding{
		Line:    line,
		Col:     col,
		Message: msg,
	})
}

// EmitAtNode emits a finding at the start of the flat node idx, spanning the node.
func (c *Context) EmitAtNode(idx uint32, msg string) {
	c.Emit(scanner.Finding{
		Line:      c.File.FlatRow(idx) + 1,
		Col:       c.File.FlatCol(idx) + 1,
		StartByte: int(c.File.FlatStartByte(idx)),
		EndByte:   int(c.File.FlatEndByte(idx)),
		Message:   msg,
	})
}

// stamp fills in Rule/RuleSet/Severity/File/Confidence fields that the
// rule body didn't populate, using Context.Rule / Context.File /
// Context.DefaultConfidence as the source of truth.
func (c *Context) stamp(f *scanner.Finding) {
	if c.Rule != nil {
		if f.Rule == "" {
			f.Rule = c.Rule.ID
		}
		if f.RuleSet == "" {
			f.RuleSet = c.Rule.Category
		}
		if f.Severity == "" {
			f.Severity = string(c.Rule.Sev)
		}
		if f.Confidence == 0 {
			if c.Rule.Confidence != 0 {
				f.Confidence = c.Rule.Confidence
			} else {
				f.Confidence = c.DefaultConfidence
			}
		}
	}
	if c.File != nil && f.File == "" {
		f.File = c.File.Path
	}
	var bufferLines []string
	if c.File != nil && f.File == c.File.Path && len(c.File.Content) > 0 {
		bufferLines = c.File.Lines
	}
	f.Col = anchorXMLColumn(f.File, f.Line, f.Col, bufferLines)
	c.fillSpan(f)
}

// RuleLanguages returns the languages a rule applies to, falling back to
// the sensible default derived from Needs when Languages is nil.
func RuleLanguages(r *Rule) []scanner.Language {
	if r == nil {
		return nil
	}
	if len(r.Languages) > 0 {
		return r.Languages
	}
	switch {
	case r.Needs.Has(NeedsManifest):
		return []scanner.Language{scanner.LangXML}
	case r.Needs.Has(NeedsResources):
		return []scanner.Language{scanner.LangXML}
	case r.Needs.Has(NeedsGradle):
		return []scanner.Language{scanner.LangGradle}
	default:
		return []scanner.Language{scanner.LangKotlin}
	}
}

// RuleAppliesToLanguage reports whether a rule should run on a file of
// the given language. Used by the dispatcher to filter rules per file.
func RuleAppliesToLanguage(r *Rule, lang scanner.Language) bool {
	for _, l := range RuleLanguages(r) {
		if l == lang {
			return true
		}
	}
	return false
}

func NeedsJavaFacts(rules []*Rule) bool {
	for _, r := range rules {
		if r != nil && r.JavaFacts != nil && RuleAppliesToLanguage(r, scanner.LangJava) {
			return true
		}
	}
	return false
}

// ValidateRelations checks that every ID listed in any rule's
// RelatedRules exists in the supplied rule set. Relations are
// directional advisory hints — symmetry is NOT required. Returns nil
// when every reference resolves; otherwise an error naming the first
// offending (rule, referenced ID) pair found in stable iteration order.
//
// Callers are expected to invoke this from NewDispatcher (or another
// registry-construction boundary) so dangling references surface at
// startup rather than via silent dead links in MCP output.
func ValidateRelations(rules []*Rule) error {
	ids := make(map[string]bool, len(rules))
	for _, r := range rules {
		if r == nil {
			continue
		}
		ids[r.ID] = true
	}
	for _, r := range rules {
		if r == nil {
			continue
		}
		for _, ref := range r.RelatedRules {
			if ref == r.ID {
				return &RelationError{Rule: r.ID, Reference: ref, Reason: "rule cannot relate to itself"}
			}
			if !ids[ref] {
				return &RelationError{Rule: r.ID, Reference: ref, Reason: "unknown rule ID"}
			}
		}
	}
	return nil
}

// RelationError describes an invalid RelatedRules entry surfaced by
// ValidateRelations.
type RelationError struct {
	Rule      string
	Reference string
	Reason    string
}

func (e *RelationError) Error() string {
	return "rule " + e.Rule + " RelatedRules entry " + e.Reference + ": " + e.Reason
}

// DefaultIntroducedIn is the krit version assigned to rules whose
// Rule.IntroducedIn is empty at registration time. It mirrors the first
// public release that carried broad lint-rule coverage; new rules added
// after a release bump should set IntroducedIn explicitly to that
// release's version.
const DefaultIntroducedIn = "0.2.0"

// DefaultRuleOwners is the fallback owner list used when a rule does
// not declare its own Owners. It mirrors the project's CODEOWNERS
// root entry ("* @kaeawc") so every registered rule has at least one
// pingable maintainer surfaced through MetaForRule and MCP `explain`.
//
// Treat the slice as read-only.
var DefaultRuleOwners = []string{"@kaeawc"}

// Registry holds all registered v2 rules.
var Registry []*Rule

// Register adds a rule to the global rule registry.
func Register(r *Rule) {
	if r.ID == "" {
		panic("api.Register: rule has no ID")
	}
	if r.Description == "" {
		panic("api.Register: rule " + r.ID + " has no description")
	}
	// Aggregate rules may omit Check (lifecycle lives on r.Aggregate).
	// All other families must supply a Check function.
	if r.Check == nil && !r.Needs.Has(NeedsAggregate) {
		panic("api.Register: rule " + r.ID + " has no Check function")
	}
	if r.Needs.Has(NeedsAggregate) && r.Aggregate == nil {
		panic("api.Register: rule " + r.ID + " declares NeedsAggregate but Aggregate is nil")
	}
	if err := r.ValidateFixMode(); err != nil {
		panic("api.Register: " + err.Error())
	}
	if r.IntroducedIn == "" {
		r.IntroducedIn = DefaultIntroducedIn
	}
	Registry = append(Registry, r)
}
