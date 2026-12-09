package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/librarymodel"
	"github.com/kaeawc/krit/internal/module"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func TestRunKotlinPluginRulesRequiresDaemonWhenJarsConfigured(t *testing.T) {
	args := ProjectArgs{CustomRuleJars: []string{"/tmp/does-not-exist.jar"}}
	indexResult := IndexResult{KotlinFiles: []*scanner.File{{Path: "src/A.kt"}}}
	crossFile := &CrossFileResult{}

	_, err := runKotlinPluginRulesAndMerge(context.Background(), args, ProjectHostState{}, indexResult, crossFile, false)
	if err == nil {
		t.Fatal("expected error when CustomRuleJars set without daemon, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "krit-fir daemon") {
		t.Errorf("error should name the failing daemon: %q", msg)
	}
	if !strings.Contains(msg, "--daemon") {
		t.Errorf("error should suggest --daemon flag: %q", msg)
	}
	if !strings.Contains(msg, "KRIT_FIR_JAR") {
		t.Errorf("error should point at KRIT_FIR_JAR recovery path: %q", msg)
	}
}

func TestRunKotlinPluginRulesNoOpWhenNoJars(t *testing.T) {
	if _, err := runKotlinPluginRulesAndMerge(context.Background(), ProjectArgs{}, ProjectHostState{}, IndexResult{}, &CrossFileResult{}, false); err != nil {
		t.Fatalf("unexpected error with empty jars: %v", err)
	}
}

// A scan with no .kt file (Java only, resources only, or only .kts) skips
// custom rules, so it needs no krit-fir daemon and keeps its findings.
func TestRunKotlinPluginRulesNoOpWithoutKtFiles(t *testing.T) {
	args := ProjectArgs{CustomRuleJars: []string{"/tmp/does-not-exist.jar"}}
	for name, files := range map[string][]*scanner.File{
		"none":     nil,
		"kts only": {{Path: "build.gradle.kts"}, nil},
	} {
		crossFile := &CrossFileResult{}
		indexResult := IndexResult{KotlinFiles: files}
		if _, err := runKotlinPluginRulesAndMerge(context.Background(), args, ProjectHostState{}, indexResult, crossFile, false); err != nil {
			t.Errorf("%s: unexpected error without a daemon: %v", name, err)
		}
	}
}

func TestRunKotlinPluginRulesNoOpWhenBundleHit(t *testing.T) {
	args := ProjectArgs{CustomRuleJars: []string{"/tmp/does-not-exist.jar"}}
	if _, err := runKotlinPluginRulesAndMerge(context.Background(), args, ProjectHostState{}, IndexResult{}, &CrossFileResult{}, true); err != nil {
		t.Fatalf("unexpected error on bundle hit: %v", err)
	}
}

func TestPluginFindingsToColumns(t *testing.T) {
	cols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:       "Example.kt",
		Line:       3,
		Column:     7,
		RuleSet:    "myteam",
		RuleID:     "MyTeam/AvoidThing",
		Severity:   "warning",
		Message:    "avoid Thing",
		Confidence: 0.8,
		Fix: &oracle.PluginFix{
			StartLine:   3,
			EndLine:     3,
			Replacement: "replacement",
			Safety:      "cosmetic",
		},
	}})

	if cols.Len() != 1 {
		t.Fatalf("Len = %d, want 1", cols.Len())
	}
	if got := cols.RuleAt(0); got != "MyTeam/AvoidThing" {
		t.Errorf("RuleAt(0) = %q", got)
	}
	if got := cols.RuleSetAt(0); got != "myteam" {
		t.Errorf("RuleSetAt(0) = %q", got)
	}
	if got := cols.MessageAt(0); got != "avoid Thing" {
		t.Errorf("MessageAt(0) = %q", got)
	}
	fix := cols.FixAt(0)
	if fix == nil || fix.Replacement != "replacement" {
		t.Fatalf("FixAt(0) = %#v", fix)
	}
}

func TestPluginFixToScannerPopulatesSafety(t *testing.T) {
	tests := []struct {
		safety string
		want   uint8
	}{
		{"cosmetic", uint8(rules.FixCosmetic)},
		{"idiomatic", uint8(rules.FixIdiomatic)},
		{"semantic", uint8(rules.FixSemantic)},
		{"", uint8(rules.FixSemantic)},        // unset → conservative
		{"unknown", uint8(rules.FixSemantic)}, // unrecognized → conservative
	}
	for _, tt := range tests {
		t.Run(tt.safety, func(t *testing.T) {
			got := pluginFixToScanner(&oracle.PluginFix{
				StartLine:   1,
				EndLine:     1,
				Replacement: "x",
				Safety:      tt.safety,
			})
			if got == nil {
				t.Fatal("pluginFixToScanner = nil")
			}
			if got.Safety != tt.want {
				t.Errorf("Safety = %d, want %d", got.Safety, tt.want)
			}
		})
	}

	if got := pluginFixToScanner(nil); got != nil {
		t.Errorf("pluginFixToScanner(nil) = %#v, want nil", got)
	}
}

func TestFixupGatesPluginSemanticFixUnderCosmeticLevel(t *testing.T) {
	// Plugin rule reports a SEMANTIC fix; --fix-level cosmetic must
	// strip it just like any built-in FixSemantic. We seed scanner.Fix
	// the same way pluginFixToScanner does so the registry doesn't
	// know the rule but the fix carries Safety directly.
	dir := t.TempDir()
	path := filepath.Join(dir, "Example.kt")
	original := "val foo = 1\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:       path,
		Line:       1,
		Column:     1,
		RuleSet:    "myteam",
		RuleID:     "MyTeam/SemanticRule",
		Severity:   "warning",
		Message:    "semantic plugin fix",
		Confidence: 0.9,
		Fix: &oracle.PluginFix{
			StartLine:   1,
			EndLine:     1,
			Replacement: "val bar = 1",
			Safety:      "semantic",
		},
	}})

	out, err := (FixupPhase{}).Run(context.Background(), FixupInput{
		CrossFileResult: CrossFileResult{
			DispatchResult: DispatchResult{Findings: cols},
		},
		Apply:       true,
		MaxFixLevel: rules.FixCosmetic,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.AppliedFixes != 0 {
		t.Errorf("AppliedFixes = %d, want 0 (semantic plugin fix must be stripped)", out.AppliedFixes)
	}
	if out.StrippedByLevel != 1 {
		t.Errorf("StrippedByLevel = %d, want 1", out.StrippedByLevel)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != original {
		t.Errorf("file changed: got %q, want %q", string(got), original)
	}
}

func TestFixupAppliesPluginCosmeticFixUnderCosmeticLevel(t *testing.T) {
	// Counterpart to the semantic-strip test: a plugin fix declared
	// COSMETIC must survive the same --fix-level cosmetic gate even
	// though the rule isn't in the built-in registry (where the
	// fallback would otherwise classify it as FixSemantic).
	dir := t.TempDir()
	path := filepath.Join(dir, "Example.kt")
	if err := os.WriteFile(path, []byte("val foo = 1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:     path,
		Line:     1,
		Column:   1,
		RuleSet:  "myteam",
		RuleID:   "MyTeam/CosmeticRule",
		Severity: "warning",
		Message:  "cosmetic plugin fix",
		Fix: &oracle.PluginFix{
			StartLine:   1,
			EndLine:     1,
			Replacement: "val bar = 1",
			Safety:      "cosmetic",
		},
	}})

	out, err := (FixupPhase{}).Run(context.Background(), FixupInput{
		CrossFileResult: CrossFileResult{
			DispatchResult: DispatchResult{Findings: cols},
		},
		Apply:       true,
		MaxFixLevel: rules.FixCosmetic,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.AppliedFixes != 1 {
		t.Errorf("AppliedFixes = %d, want 1 (cosmetic plugin fix must apply)", out.AppliedFixes)
	}
	if out.StrippedByLevel != 0 {
		t.Errorf("StrippedByLevel = %d, want 0", out.StrippedByLevel)
	}
}

func TestSelectPluginRulesSkipsDisabledAndCollectsOptions(t *testing.T) {
	loaded := []oracle.PluginRuleDescriptor{
		{RuleID: "acme.NoTodo"},
		{RuleID: "acme.NoFixme"},
		{RuleID: "acme.OptInOnly"},
		{RuleID: ""}, // dropped: empty IDs come from malformed jars
	}
	cfg := config.NewConfigFromData(map[string]interface{}{
		"pluginRules": map[string]interface{}{
			"acme.NoTodo": map[string]interface{}{
				"active": false,
			},
			"acme.NoFixme": map[string]interface{}{
				"options": map[string]interface{}{
					"maxLineLength": 100,
				},
			},
			"acme.OptInOnly": map[string]interface{}{
				"active": true,
			},
		},
	})

	ids, opts := selectPluginRules(loaded, cfg, nil, nil)

	wantIDs := []string{"acme.NoFixme", "acme.OptInOnly"}
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("ruleIDs = %v, want %v", ids, wantIDs)
	}
	wantOpts := map[string]map[string]interface{}{
		"acme.NoFixme": {"maxLineLength": 100},
	}
	if !reflect.DeepEqual(opts, wantOpts) {
		t.Fatalf("ruleOptions = %v, want %v", opts, wantOpts)
	}
}

func TestSelectPluginRulesNilConfigKeepsEveryRuleWithoutOptions(t *testing.T) {
	loaded := []oracle.PluginRuleDescriptor{
		{RuleID: "acme.A"},
		{RuleID: "acme.B"},
	}
	ids, opts := selectPluginRules(loaded, nil, nil, nil)
	if !reflect.DeepEqual(ids, []string{"acme.A", "acme.B"}) {
		t.Fatalf("ruleIDs = %v, want passthrough", ids)
	}
	if len(opts) != 0 {
		t.Fatalf("ruleOptions = %v, want empty", opts)
	}
}

// --only-scope splits custom rules the way it splits built-in ones: rules
// needing cross-file or module-index facts are project scope, the rest file
// scope, so a file shard and a project shard together run each rule once.
func TestSelectPluginRulesHonoursScopeFilter(t *testing.T) {
	loaded := []oracle.PluginRuleDescriptor{
		{RuleID: "acme.NoTodo"},
		{RuleID: "acme.Typed", Needs: []string{"NEEDS_RESOLVER", "NEEDS_FIR"}},
		{RuleID: "acme.Unused", Needs: []string{"NEEDS_CROSS_FILE"}},
		{RuleID: "acme.Modules", Needs: []string{"NEEDS_GRADLE", "NEEDS_MODULE_INDEX"}},
	}
	file, _ := rules.ParseScopeSet(rules.ScopeGroupFile)
	project, _ := rules.ParseScopeSet(rules.ScopeGroupProject)
	crossFile, _ := rules.ParseScopeSet("cross-file")
	for _, tc := range []struct {
		name          string
		only, exclude rules.ScopeSet
		want          []string
	}{
		{"no filter", nil, nil, []string{"acme.NoTodo", "acme.Typed", "acme.Unused", "acme.Modules"}},
		{"only file", file, nil, []string{"acme.NoTodo", "acme.Typed"}},
		{"only project", project, nil, []string{"acme.Unused", "acme.Modules"}},
		{"exclude project", nil, project, []string{"acme.NoTodo", "acme.Typed"}},
		{"only cross-file", crossFile, nil, []string{"acme.Unused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, _ := selectPluginRules(loaded, nil, tc.only, tc.exclude)
			if !reflect.DeepEqual(ids, tc.want) {
				t.Fatalf("ruleIDs = %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestReportPluginDiagnosticsWarnsAndAggregatesErrors(t *testing.T) {
	warn := &bytes.Buffer{}
	reporter := &diag.Reporter{Warning: warn}

	err := reportPluginDiagnostics(reporter, []oracle.PluginLoadDiagnostic{
		{
			Jar: "/tmp/z.jar", Level: oracle.PluginDiagError,
			RuleSDKVersion: "1.0.0", DaemonSDKVersion: "2.0.0",
			Message: "rule jar built against krit-rule-api 1.0.0 is incompatible with daemon krit-rule-api 2.0.0 (major version mismatch); rebuild against 2.0.0",
		},
		{
			Jar: "/tmp/a.jar", Level: oracle.PluginDiagWarn,
			RuleSDKVersion: "1.2.0", DaemonSDKVersion: "1.3.0",
			Message: "minor version differs",
		},
		{
			Jar: "/tmp/m.jar", Level: oracle.PluginDiagError,
			RuleSDKVersion: "", DaemonSDKVersion: "1.3.0",
			Message: "missing manifest",
		},
	})
	if err == nil {
		t.Fatal("expected error from PluginDiagError diagnostics")
	}
	msg := err.Error()
	// Errors are sorted by full formatted line so the output is
	// deterministic across map iteration.
	wantOrder := []string{"/tmp/m.jar", "/tmp/z.jar"}
	for i, jar := range wantOrder {
		idx := strings.Index(msg, jar)
		if idx < 0 {
			t.Fatalf("error missing %s: %q", jar, msg)
		}
		if i > 0 && idx < strings.Index(msg, wantOrder[i-1]) {
			t.Fatalf("errors not sorted: %q", msg)
		}
	}
	if !strings.Contains(msg, "custom rule jar(s) failed to load") {
		t.Errorf("error missing remediation prefix: %q", msg)
	}
	if !strings.Contains(msg, "rebuild against the daemon's krit-rule-api version") {
		t.Errorf("error missing SDK-rebuild hint: %q", msg)
	}
	if !strings.Contains(msg, "remove unsupported capability declarations") {
		t.Errorf("error missing capability remediation hint: %q", msg)
	}

	gotWarn := warn.String()
	if !strings.Contains(gotWarn, "warn: krit-rule-api: /tmp/a.jar: minor version differs") {
		t.Errorf("warn output missing formatted warn line: %q", gotWarn)
	}
	if strings.Contains(gotWarn, "/tmp/z.jar") || strings.Contains(gotWarn, "/tmp/m.jar") {
		t.Errorf("errors leaked into warn stream: %q", gotWarn)
	}
}

func TestReportPluginDiagnosticsNoOpOnEmpty(t *testing.T) {
	warn := &bytes.Buffer{}
	reporter := &diag.Reporter{Warning: warn}
	if err := reportPluginDiagnostics(reporter, nil); err != nil {
		t.Fatalf("nil diagnostics should be a no-op: %v", err)
	}
	if warn.Len() != 0 {
		t.Errorf("nil diagnostics wrote to reporter: %q", warn.String())
	}
}

func TestReportPluginDiagnosticsUnknownLevelStillSurfaces(t *testing.T) {
	warn := &bytes.Buffer{}
	reporter := &diag.Reporter{Warning: warn}
	err := reportPluginDiagnostics(reporter, []oracle.PluginLoadDiagnostic{
		{Jar: "/tmp/x.jar", Level: oracle.PluginDiagLevel("info"), Message: "fyi"},
	})
	if err != nil {
		t.Fatalf("unknown-level diagnostic should not be fatal: %v", err)
	}
	if !strings.Contains(warn.String(), "/tmp/x.jar") {
		t.Errorf("unknown-level diagnostic should still print via warn stream: %q", warn.String())
	}
}

func TestPluginLoadDiagnosticFormat(t *testing.T) {
	d := oracle.PluginLoadDiagnostic{
		Jar:     "/tmp/acme.jar",
		Level:   oracle.PluginDiagWarn,
		Message: "minor version differs",
	}
	got := d.Format()
	want := "warn: krit-rule-api: /tmp/acme.jar: minor version differs"
	if got != want {
		t.Errorf("Format() = %q, want %q", got, want)
	}
}

func TestPluginFindingsRoundTripThroughBaseline(t *testing.T) {
	// Issue #307: plugin findings must produce stable BaselineIDs that
	// survive a --create-baseline / --baseline round-trip the same way
	// built-in findings do. Guards against a future regression that
	// drops plugin findings before the baseline writer without needing
	// the JVM daemon.
	dir := t.TempDir()
	cols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:    filepath.Join(dir, "Example.kt"),
		Line:    1,
		Column:  1,
		RuleSet: "myteam",
		RuleID:  "MyTeam/AvoidThing",
		Message: "avoid thing",
	}})
	if cols.Len() != 1 {
		t.Fatalf("pluginFindingsToColumns Len = %d, want 1", cols.Len())
	}

	baselinePath := filepath.Join(dir, "baseline.xml")
	if err := scanner.WriteBaselineColumns(baselinePath, &cols, dir); err != nil {
		t.Fatalf("WriteBaselineColumns: %v", err)
	}

	baseline, err := scanner.LoadBaseline(baselinePath)
	if err != nil {
		t.Fatalf("LoadBaseline: %v", err)
	}
	if len(baseline.CurrentIssues) != 1 {
		t.Fatalf("baseline CurrentIssues = %d, want 1: %+v",
			len(baseline.CurrentIssues), baseline.CurrentIssues)
	}
	for id := range baseline.CurrentIssues {
		if !strings.HasPrefix(id, "MyTeam/AvoidThing:") {
			t.Errorf("baseline ID %q does not start with plugin rule prefix", id)
		}
	}

	filtered := scanner.FilterColumnsByBaseline(&cols, baseline, dir)
	if filtered.Len() != 0 {
		t.Fatalf("baseline did not suppress plugin finding: Len = %d, findings = %+v",
			filtered.Len(), filtered.Findings())
	}
}

func TestPluginFindingsRespectSourceSuppressions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Example.kt")
	if err := os.WriteFile(path, []byte(`@Suppress("MyTeam/AvoidThing")
fun example() {
    legacy()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	parse, err := ParsePhase{}.Run(context.Background(), ParseInput{
		Paths:       []string{path},
		ActiveRules: []*api.Rule{api.FakeRule("AnyRule")},
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(parse.KotlinFiles) != 1 {
		t.Fatalf("KotlinFiles = %d, want 1", len(parse.KotlinFiles))
	}
	cols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:       path,
		Line:       3,
		Column:     5,
		RuleSet:    "myteam",
		RuleID:     "MyTeam/AvoidThing",
		Severity:   "warning",
		Message:    "avoid Thing",
		Confidence: 0.8,
	}})

	filtered := applySuppressionColumns(&cols, parse.KotlinFiles)
	if filtered.Len() != 0 {
		t.Fatalf("suppressed plugin finding was kept: %+v", filtered.Findings())
	}

	keptCols := pluginFindingsToColumns([]oracle.PluginFinding{{
		File:       path,
		Line:       3,
		Column:     5,
		RuleSet:    "myteam",
		RuleID:     "MyTeam/OtherThing",
		Severity:   "warning",
		Message:    "other Thing",
		Confidence: 0.8,
	}})
	filtered = applySuppressionColumns(&keptCols, parse.KotlinFiles)
	if filtered.Len() != 1 {
		t.Fatalf("unsuppressed plugin finding Len = %d, want 1", filtered.Len())
	}
}

func TestAnyRuleNeedsGradleHonorsSelection(t *testing.T) {
	loaded := []oracle.PluginRuleDescriptor{
		{RuleID: "acme.Resolver", Needs: []string{"NEEDS_RESOLVER"}},
		{RuleID: "acme.Gradle", Needs: []string{"NEEDS_GRADLE"}},
		{RuleID: "acme.GradleButInactive", Needs: []string{"NEEDS_GRADLE"}},
	}

	// acme.GradleButInactive is loaded but the user disabled it via
	// krit.yml; the gradle payload should not be built just because a
	// loaded-but-unselected rule declares NEEDS_GRADLE.
	if anyRuleNeedsCapability(loaded, []string{"acme.Resolver"}, capabilityNeedsGradle) {
		t.Errorf("unselected NEEDS_GRADLE rule must not trigger plumb")
	}
	// acme.Gradle is selected → true.
	if !anyRuleNeedsCapability(loaded, []string{"acme.Resolver", "acme.Gradle"}, capabilityNeedsGradle) {
		t.Errorf("acme.Gradle declares NEEDS_GRADLE; gradle plumb required")
	}
	// Empty selection → false.
	if anyRuleNeedsCapability(loaded, nil, capabilityNeedsGradle) {
		t.Errorf("empty selection should not trigger gradle plumb")
	}
	// Rules with no needs → false.
	plain := []oracle.PluginRuleDescriptor{{RuleID: "x", Needs: nil}}
	if anyRuleNeedsCapability(plain, []string{"x"}, capabilityNeedsGradle) {
		t.Errorf("rule without NEEDS_GRADLE should not trigger plumb")
	}
}

func TestBuildGradlePayloadProjectsSubsetOfProfile(t *testing.T) {
	profile := &librarymodel.ProjectProfile{
		MinSdkVersion:     24,
		TargetSdkVersion:  34,
		CompileSdkVersion: 34,
		Dependencies: []librarymodel.Dependency{
			{Group: "androidx.compose.ui", Name: "ui", Version: "1.6.0", Configuration: "implementation"},
			// Same coord/version pair re-listed under a second config — must be deduped on the wire.
			{Group: "androidx.compose.ui", Name: "ui", Version: "1.6.0", Configuration: "androidTestImplementation"},
			{Group: "androidx.lifecycle", Name: "lifecycle-viewmodel-ktx", Version: "2.7.0", Configuration: "implementation"},
			// Empty fields must be dropped — partial deps would corrupt the
			// "group:name:version" parser on the Kotlin side.
			{Group: "androidx.foo", Name: "", Version: "1.0.0"},
			{Group: "", Name: "bar", Version: "1.0.0"},
			{Group: "androidx.baz", Name: "baz", Version: ""},
		},
	}
	got := buildGradlePayload(profile)
	if got == nil {
		t.Fatal("buildGradlePayload returned nil on a populated profile")
	}
	if got.MinSdk != 24 || got.TargetSdk != 34 || got.CompileSdk != 34 {
		t.Errorf("SDK versions wrong: %+v", got)
	}
	wantDeps := []string{
		"androidx.compose.ui:ui:1.6.0",
		"androidx.lifecycle:lifecycle-viewmodel-ktx:2.7.0",
	}
	if !reflect.DeepEqual(got.Deps, wantDeps) {
		t.Errorf("deps = %v, want %v", got.Deps, wantDeps)
	}
}

func TestBuildGradlePayloadNilProfileReturnsNil(t *testing.T) {
	if got := buildGradlePayload(nil); got != nil {
		t.Errorf("nil profile must yield nil payload, got %+v", got)
	}
}

func TestAnyRuleNeedsCapabilityHandlesAllCapabilityValues(t *testing.T) {
	// The five capability constants must each be recognized by name —
	// a typo in the const string would silently skip the plumb.
	tests := []struct{ capability, need string }{
		{capabilityNeedsGradle, "NEEDS_GRADLE"},
		{capabilityNeedsManifest, "NEEDS_MANIFEST"},
		{capabilityNeedsResources, "NEEDS_RESOURCES"},
		{capabilityNeedsModuleIndex, "NEEDS_MODULE_INDEX"},
		{capabilityNeedsCrossFile, "NEEDS_CROSS_FILE"},
	}
	for _, tc := range tests {
		if tc.capability != tc.need {
			t.Errorf("capability const %q drifted from Capability.%s.name", tc.capability, tc.need)
		}
		loaded := []oracle.PluginRuleDescriptor{{RuleID: "r", Needs: []string{tc.need}}}
		if !anyRuleNeedsCapability(loaded, []string{"r"}, tc.capability) {
			t.Errorf("%s should be detected as needed", tc.capability)
		}
	}
}

func TestBuildManifestPayloadParsesXMLAndProjectsToWire(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "AndroidManifest.xml")
	const xml = `<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="com.acme.app">
    <uses-sdk android:minSdkVersion="24" android:targetSdkVersion="34"/>
    <uses-permission android:name="android.permission.INTERNET"/>
    <application>
        <activity android:name="com.acme.MainActivity" android:exported="true"/>
        <activity android:name="com.acme.HiddenActivity"/>
        <service android:name="com.acme.MyService" android:exported="false"/>
        <receiver android:name="com.acme.BootReceiver" android:exported="true"/>
    </application>
</manifest>`
	if err := os.WriteFile(manifestPath, []byte(xml), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	project := &android.Project{ManifestPaths: []string{manifestPath}}
	got := buildManifestPayload(project)
	if got == nil {
		t.Fatal("expected non-nil payload")
	}
	if got.Package != "com.acme.app" {
		t.Errorf("Package = %q", got.Package)
	}
	if got.MinSdk != 24 || got.TargetSdk != 34 {
		t.Errorf("Sdk = %+v", got)
	}
	if !reflect.DeepEqual(got.Permissions, []string{"android.permission.INTERNET"}) {
		t.Errorf("Permissions = %v", got.Permissions)
	}
	if !reflect.DeepEqual(got.Activities, []string{"com.acme.MainActivity", "com.acme.HiddenActivity"}) {
		t.Errorf("Activities = %v", got.Activities)
	}
	if !reflect.DeepEqual(got.ExportedActivities, []string{"com.acme.MainActivity"}) {
		t.Errorf("ExportedActivities = %v", got.ExportedActivities)
	}
	if len(got.ExportedServices) != 0 {
		t.Errorf("ExportedServices should be empty for exported=false service: %v", got.ExportedServices)
	}
	if !reflect.DeepEqual(got.ExportedReceivers, []string{"com.acme.BootReceiver"}) {
		t.Errorf("ExportedReceivers = %v", got.ExportedReceivers)
	}
}

func TestBuildManifestPayloadReturnsNilWhenAndroidProjectAbsent(t *testing.T) {
	if got := buildManifestPayload(nil); got != nil {
		t.Errorf("nil project must yield nil payload, got %+v", got)
	}
	if got := buildManifestPayload(&android.Project{}); got != nil {
		t.Errorf("empty manifest paths must yield nil payload, got %+v", got)
	}
}

func TestBuildResourcesPayloadEncodesNameValuePairs(t *testing.T) {
	dir := t.TempDir()
	valuesDir := filepath.Join(dir, "values")
	if err := os.MkdirAll(valuesDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	const stringsXml = `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">Acme</string>
    <string name="ok">OK</string>
    <color name="primary">#FF0000</color>
    <dimen name="margin_default">16dp</dimen>
</resources>`
	if err := os.WriteFile(filepath.Join(valuesDir, "strings.xml"), []byte(stringsXml), 0o644); err != nil {
		t.Fatalf("write strings.xml: %v", err)
	}
	project := &android.Project{ResDirs: []string{dir}}
	got := buildResourcesPayload(project)
	if got == nil {
		t.Fatal("expected non-nil payload")
	}
	// Order is enforced by sort.Strings in buildResourcesPayload.
	if !reflect.DeepEqual(got.Strings, []string{"app_name=Acme", "ok=OK"}) {
		t.Errorf("Strings = %v", got.Strings)
	}
	if !reflect.DeepEqual(got.Colors, []string{"primary=#FF0000"}) {
		t.Errorf("Colors = %v", got.Colors)
	}
	if !reflect.DeepEqual(got.Dimensions, []string{"margin_default=16dp"}) {
		t.Errorf("Dimensions = %v", got.Dimensions)
	}
}

// A module's other source sets' res (src/debug/res) reach Kotlin custom rules too, as the resource rules
// merge them with src/main/res (#2251).
func TestBuildResourcesPayloadIncludesSiblingSourceSets(t *testing.T) {
	module := t.TempDir()
	for set, name := range map[string]string{"main": "app_name", "debug": "debug_banner", "test": "test_only"} {
		values := filepath.Join(module, "src", set, "res", "values")
		if err := os.MkdirAll(values, 0o755); err != nil {
			t.Fatal(err)
		}
		body := `<resources><string name="` + name + `">x</string></resources>`
		if err := os.WriteFile(filepath.Join(values, "strings.xml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(module, "build.gradle.kts"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := buildResourcesPayload(&android.Project{ResDirs: []string{filepath.Join(module, "src", "main", "res")}})
	if got == nil || !reflect.DeepEqual(got.Strings, []string{"app_name=x", "debug_banner=x"}) {
		t.Fatalf("payload = %+v, want main's and debug's strings, not test's", got)
	}
}

func TestBuildResourcesPayloadReturnsNilForEmptyProject(t *testing.T) {
	if got := buildResourcesPayload(nil); got != nil {
		t.Errorf("nil project must yield nil payload, got %+v", got)
	}
	if got := buildResourcesPayload(&android.Project{}); got != nil {
		t.Errorf("empty res dirs must yield nil payload, got %+v", got)
	}
}

func TestBuildModulesPayloadEncodesPipeDelimitedEntries(t *testing.T) {
	graph := module.NewModuleGraph("/abs/root")
	graph.Modules[":app"] = &module.Module{
		Path: ":app",
		Dir:  "/abs/app",
		Dependencies: []module.Dependency{
			{ModulePath: ":core", Configuration: "implementation"},
			{ModulePath: ":data", Configuration: "implementation"},
		},
		SourceRoots: []string{"/abs/app/src/main/kotlin"},
	}
	graph.Modules[":core"] = &module.Module{Path: ":core", Dir: "/abs/core"}
	got := buildModulesPayload(graph)
	if got == nil {
		t.Fatal("expected non-nil payload")
	}
	// Sorted by path: :app, :core.
	wantApp := ":app|/abs/app|:core,:data|/abs/app/src/main/kotlin"
	wantCore := ":core|/abs/core||"
	if got.Modules[0] != wantApp {
		t.Errorf("modules[0] = %q, want %q", got.Modules[0], wantApp)
	}
	if got.Modules[1] != wantCore {
		t.Errorf("modules[1] = %q, want %q", got.Modules[1], wantCore)
	}
}

func TestBuildModulesPayloadReturnsNilForEmptyGraph(t *testing.T) {
	if got := buildModulesPayload(nil); got != nil {
		t.Errorf("nil graph must yield nil payload, got %+v", got)
	}
	if got := buildModulesPayload(module.NewModuleGraph("/abs")); got != nil {
		t.Errorf("empty modules must yield nil payload, got %+v", got)
	}
}

func TestBuildCrossFilePayloadEncodesDeclarationsAndReferences(t *testing.T) {
	index := &scanner.CodeIndex{
		Symbols: []scanner.Symbol{
			{FQN: "com.acme.Foo", Kind: "class", File: "/abs/Foo.kt", Line: 10, Visibility: "public"},
			{FQN: "", Kind: "function"}, // skipped — no FQN
		},
		References: []scanner.Reference{
			{Name: "Foo", File: "/abs/Bar.kt", Line: 5},
			{Name: "Foo", File: "/abs/Baz.kt", Line: 7},
			{Name: "Foo", File: "/abs/CommentRef.kt", Line: 3, InComment: true}, // skipped — comment
			{Name: ""}, // skipped — no name
		},
	}
	got := buildCrossFilePayload(index)
	if got == nil {
		t.Fatal("expected non-nil payload")
	}
	wantDecls := []string{"com.acme.Foo|class|/abs/Foo.kt|10|public"}
	if !reflect.DeepEqual(got.Declarations, wantDecls) {
		t.Errorf("Declarations = %v, want %v", got.Declarations, wantDecls)
	}
	wantRefs := []string{"Foo|/abs/Bar.kt,/abs/Baz.kt"}
	if !reflect.DeepEqual(got.NonCommentRefsByName, wantRefs) {
		t.Errorf("NonCommentRefsByName = %v, want %v", got.NonCommentRefsByName, wantRefs)
	}
}

func TestBuildCrossFilePayloadReturnsNilForEmptyIndex(t *testing.T) {
	if got := buildCrossFilePayload(nil); got != nil {
		t.Errorf("nil index must yield nil payload, got %+v", got)
	}
	if got := buildCrossFilePayload(&scanner.CodeIndex{}); got != nil {
		t.Errorf("empty index must yield nil payload, got %+v", got)
	}
}

// A NEEDS_CROSS_FILE custom rule reads the code index, but its capabilities
// are known only after the index phase. With custom rule jars and a scope
// filter that admits cross-file rules, the index is built even when no
// built-in rule needs it; otherwise index demand is unchanged.
func TestCustomRuleJarsBuildCodeIndexWhenCrossFileScopeAdmitted(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "A.kt"), []byte("package p\n\nclass A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileOnly, err := rules.ParseScopeSet(rules.ScopeGroupFile)
	if err != nil {
		t.Fatal(err)
	}
	crossFile, err := rules.ParseScopeSet(api.ScopeCrossFile.String())
	if err != nil {
		t.Fatal(err)
	}
	perFile := api.FakeRule("PerFileRule", api.WithCheck(func(*api.Context) {}))
	for name, tc := range map[string]struct {
		jars          []string
		only, exclude rules.ScopeSet
		want          bool
	}{
		"jars, no scope filter":    {jars: []string{"/tmp/does-not-exist.jar"}, want: true},
		"jars, only file scope":    {jars: []string{"/tmp/does-not-exist.jar"}, only: fileOnly},
		"jars, cross-file exclude": {jars: []string{"/tmp/does-not-exist.jar"}, exclude: crossFile},
		"no jars":                  {},
	} {
		t.Run(name, func(t *testing.T) {
			var seen []IndexInput
			testHookIndexInput = func(in IndexInput) { seen = append(seen, in) }
			t.Cleanup(func() { testHookIndexInput = nil })
			// The missing jar and daemon fail the run after the index phase.
			_, _ = RunProject(context.Background(), ProjectInput{
				Args: ProjectArgs{
					Config: config.NewConfig(), Paths: []string{dir}, ActiveRules: []*api.Rule{perFile},
					CustomRuleJars: tc.jars, OnlyScope: tc.only, ExcludeScope: tc.exclude,
					Format: "json", Version: "test",
				},
			})
			if len(seen) != 1 {
				t.Fatalf("saw %d IndexInputs, want 1", len(seen))
			}
			if seen[0].BuildCodeIndex != tc.want {
				t.Fatalf("BuildCodeIndex = %v, want %v", seen[0].BuildCodeIndex, tc.want)
			}
		})
	}
}
