package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// fakeRuleDaemon is a krit-fir daemon serving one custom rule, Team/Picky, through fakePluginHost. Like a krit-fir
// that predates expected digests, it records them and runs whatever bytes are on disk.
type fakeRuleDaemon struct {
	*fakePluginHost
	listCalls   int
	listDigests [][]string
	listErr     error
	beforeList  func() // runs at the start of each listPlugins request
	duringBatch func() // runs inside each analyzePluginFiles request
}

func (d *fakeRuleDaemon) ListPlugins(_, digests []string) (oracle.ListPluginsResult, error) {
	if d.beforeList != nil {
		d.beforeList()
	}
	d.listCalls++
	d.listDigests = append(d.listDigests, digests)
	if d.listErr != nil {
		return oracle.ListPluginsResult{}, d.listErr
	}
	return oracle.ListPluginsResult{Rules: []oracle.PluginRuleDescriptor{{RuleID: "Team/Picky"}}}, nil
}

func (d *fakeRuleDaemon) AnalyzePluginFiles(sessionID string, files []oracle.PluginSourceFile, threads int) (oracle.AnalyzePluginFilesResult, error) {
	if d.duringBatch != nil {
		d.duringBatch()
	}
	return d.fakePluginHost.AnalyzePluginFiles(sessionID, files, threads)
}

// customRulesProject is a project scanned with one built-in rule and one custom rule jar, run the way the CLI runs
// it: a fresh host per run.
type customRulesProject struct {
	t         *testing.T
	dir       string
	cacheRoot string
	jar       string
	firJar    string
	libJar    string   // a classpath entry of the custom-rule compile
	modelSrc  string   // a model source root outside the scan path
	extraSrc  []string // more source roots of the custom-rule compile
	kotlin    gradlemodel.KotlinSettings
	daemon    *fakeRuleDaemon
	builtins  *int64
	rule      *api.Rule
	cfg       *config.Config
	only      rules.ScopeSet
	preparse  bool
	prior     bool // seed the host with the prior manifest's facts, as the daemon does
	tick      int
	connects  int // customRuleDaemonFor calls: each one starts or connects to krit-fir
	// startDaemon is the host's StartCustomRuleDaemon.
	startDaemon func() (*oracle.Daemon, error)
}

func newCustomRulesProject(t *testing.T) *customRulesProject {
	t.Helper()
	jars := t.TempDir()
	p := &customRulesProject{
		t: t, dir: t.TempDir(), cacheRoot: t.TempDir(),
		jar: filepath.Join(jars, "rules.jar"), firJar: filepath.Join(jars, "krit-fir.jar"),
		libJar: filepath.Join(jars, "lib.jar"), modelSrc: filepath.Join(t.TempDir(), "shared", "src"),
		daemon:   &fakeRuleDaemon{fakePluginHost: &fakePluginHost{}},
		builtins: new(int64),
		cfg:      config.NewConfig(),
	}
	builtins := p.builtins
	p.rule = api.FakeRule("TodoClass", api.WithNodeTypes("class_declaration"), api.WithCheck(func(ctx *api.Context) {
		atomic.AddInt64(builtins, 1)
		ctx.Emit(scanner.Finding{File: ctx.File.Path, Line: ctx.File.FlatRow(ctx.Idx) + 1, Col: 1, Message: "class"})
	}))
	p.write("src/main/kotlin/A.kt", "package p\n\nclass A\n")
	p.write("src/main/kotlin/B.kt", "package p\n\nclass B\n")
	p.writeFile(p.jar, "rules v1")
	p.writeFile(p.firJar, "krit-fir v1")
	p.writeFile(p.libJar, "lib v1")
	p.writeFile(filepath.Join(p.modelSrc, "Shared.kt"), "package shared\n\nfun shared() = 1\n")
	p.kotlin = gradlemodel.KotlinSettings{Plugins: gradlemodel.CompilerPlugins{
		Classpath: []string{p.libJar}, Options: []string{"plugin:sample.plugin:mode=a"},
	}}
	t.Setenv(oracle.BackendFIR.JarEnvVar(), p.firJar)
	daemon := p.daemon
	prev := customRuleDaemonFor
	customRuleDaemonFor = func(IndexResult, ProjectHostState) (customRuleDaemon, error) {
		p.connects++
		return daemon, nil
	}
	t.Cleanup(func() { customRuleDaemonFor = prev })
	return p
}

func (p *customRulesProject) write(rel, body string) {
	p.t.Helper()
	p.writeFile(filepath.Join(p.dir, rel), body)
}

func (p *customRulesProject) writeFile(path, body string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		p.t.Fatal(err)
	}
	// Distinct mtimes so a same-size rewrite still moves the recorded stat.
	p.tick++
	mtime := time.Unix(1_700_000_000+int64(p.tick), 0)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		p.t.Fatal(err)
	}
}

func (p *customRulesProject) args() ProjectArgs {
	p.t.Helper()
	kotlinPaths, err := scanner.CollectKotlinFiles([]string{p.dir}, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	return ProjectArgs{
		Config:         p.cfg,
		Paths:          []string{p.dir},
		KotlinPaths:    kotlinPaths,
		JavaPaths:      []string{},
		ActiveRules:    []*api.Rule{p.rule},
		CustomRuleJars: []string{p.jar},
		// The scan path is also a source root, so only modelSrc is outside the scan.
		CustomRuleClasspath:  []string{p.libJar},
		CustomRuleSourceDirs: append([]string{filepath.Join(p.dir, "src/main/kotlin"), p.modelSrc}, p.extraSrc...),
		CustomRuleKotlin:     p.kotlin,
		OnlyScope:            p.only,
		Format:               "json",
		Version:              "test",
	}
}

func (p *customRulesProject) analyze(store bool) ProjectAnalysisResult {
	p.t.Helper()
	// Each CLI scan starts with a fresh hash memo.
	hashutil.ResetDefault()
	host := ProjectHostState{StartCustomRuleDaemon: p.startDaemon}
	if store {
		host.FindingsBundleStore = scanner.DiskFindingsBundleStore{}
		host.FindingsBundleCacheRoot = p.cacheRoot
		host.PreparseBundleShortcut = p.preparse
		manifestKey := scanner.FindingsBundleManifestKey(p.cacheRoot, []string{p.dir})
		if m, ok := scanner.LoadFindingsBundleManifest(p.cacheRoot, manifestKey); ok && p.prior {
			host.PriorContentHashes = m.ContentHashes
			host.PriorStructuralFPs = m.StructuralFPs
			host.PriorFileStats = m.FileStats
		}
	}
	res, err := RunProjectAnalysis(context.Background(), ProjectInput{Args: p.args(), Host: host})
	if err != nil {
		p.t.Fatalf("RunProjectAnalysis: %v", err)
	}
	return res
}

// customFingerprint is the RunFingerprint.CustomRules component of the next run.
func (p *customRulesProject) customFingerprint() string {
	p.t.Helper()
	hashutil.ResetDefault()
	return customRulesFingerprint(p.args())
}

// run analyzes with the findings bundle and reports whether it hit and whether the custom rules ran.
func (p *customRulesProject) run() (res ProjectAnalysisResult, ranCustom bool) {
	p.t.Helper()
	before := p.daemon.listCalls
	res = p.analyze(true)
	return res, p.daemon.listCalls != before
}

func findingKeys(cols *scanner.FindingColumns) []string {
	keys := make([]string, 0, cols.Len())
	for _, f := range cols.Findings() {
		keys = append(keys, f.Rule+"|"+f.File+"|"+f.Message)
	}
	sort.Strings(keys)
	return keys
}

func countRule(cols *scanner.FindingColumns, rule string) int {
	n := 0
	for i := 0; i < cols.Len(); i++ {
		if cols.RuleAt(i) == rule {
			n++
		}
	}
	return n
}

func TestCustomRuleJars_WarmRunHitsFindingsBundle(t *testing.T) {
	for _, tc := range []struct {
		name            string
		preparse, prior bool
	}{
		{name: "post-parse"},
		{name: "post-parse preview", prior: true},
		{name: "pre-parse", preparse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newCustomRulesProject(t)
			p.preparse, p.prior = tc.preparse, tc.prior

			cold, ran := p.run()
			if cold.FindingsBundleHit || !ran {
				t.Fatalf("cold: hit=%v customRan=%v, want a miss that runs the custom rules", cold.FindingsBundleHit, ran)
			}
			if got := countRule(&cold.CrossFileResult.Findings, "Team/Picky"); got != 2 {
				t.Fatalf("cold: %d custom findings, want 2", got)
			}

			builtinsBefore := atomic.LoadInt64(p.builtins)
			warm, ran := p.run()
			if !warm.FindingsBundleHit || ran {
				t.Fatalf("warm: hit=%v customRan=%v, want a bundle hit that runs no custom rule", warm.FindingsBundleHit, ran)
			}
			if tc.preparse && !preparsed(warm) {
				t.Fatal("warm: an unchanged tree must be served before parsing")
			}
			if tc.prior && !warm.IndexResult.WarmCrossFindingsAreBundle {
				t.Fatal("warm: the post-parse preview must load the bundle")
			}
			if atomic.LoadInt64(p.builtins) != builtinsBefore {
				t.Fatal("warm: a bundle hit must not run the built-in rules")
			}
			noCache := p.analyze(false)
			if got, want := findingKeys(&warm.CrossFileResult.Findings), findingKeys(&noCache.CrossFileResult.Findings); !reflect.DeepEqual(got, want) {
				t.Fatalf("warm findings differ from a run without the cache:\n got %v\nwant %v", got, want)
			}
			if got := countRule(&warm.CrossFileResult.Findings, "Team/Picky"); got != 2 {
				t.Fatalf("warm: %d custom findings, want 2", got)
			}
		})
	}
}

func TestCustomRuleJars_FingerprintInputsMissTheBundle(t *testing.T) {
	cases := []struct {
		name   string
		change func(p *customRulesProject)
	}{
		{"rule jar bytes", func(p *customRulesProject) { p.writeFile(p.jar, "rules v2") }},
		{"rule option", func(p *customRulesProject) {
			p.cfg = config.NewConfigFromData(map[string]interface{}{"pluginRules": map[string]interface{}{
				"Team/Picky": map[string]interface{}{"options": map[string]interface{}{"limit": 3}},
			}})
		}},
		{"selected rules", func(p *customRulesProject) {
			p.cfg = config.NewConfigFromData(map[string]interface{}{"pluginRules": map[string]interface{}{
				"Team/Picky": map[string]interface{}{"active": false},
			}})
		}},
		{"scope filter", func(p *customRulesProject) { p.only = rules.ScopeSet{api.ScopeCrossFile: true} }},
		{"krit-fir jar", func(p *customRulesProject) { p.writeFile(p.firJar, "krit-fir v2") }},
		// A SNAPSHOT dependency replaced at the same path changes what NEEDS_RESOLVER rules see.
		{"classpath jar", func(p *customRulesProject) { p.writeFile(p.libJar, "lib v2") }},
		{"out-of-scan source", func(p *customRulesProject) {
			p.writeFile(filepath.Join(p.modelSrc, "Shared.kt"), "package shared\n\nfun shared() = 2\n")
		}},
		// The custom-rule daemon compiles with the model's Kotlin settings even with the type oracle off.
		{"model compiler-plugin option", func(p *customRulesProject) {
			p.kotlin.Plugins.Options = []string{"plugin:sample.plugin:mode=b"}
		}},
		// A NEEDS_RESOLVER rule sees the declarations of a root the compile adds, though no file changed.
		{"in-scan source root added", func(p *customRulesProject) {
			p.extraSrc = []string{filepath.Join(p.dir, "src/main/kotlin/p")}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newCustomRulesProject(t)
			p.run()
			if warm, _ := p.run(); !warm.FindingsBundleHit {
				t.Fatal("control: an unchanged warm run must hit the bundle")
			}
			before := p.customFingerprint()
			tc.change(p)
			// The other components may also move (the config hash covers pluginRules too); this one must.
			if p.customFingerprint() == before {
				t.Fatalf("changing the %s kept RunFingerprint.CustomRules", tc.name)
			}
			changed, _ := p.run()
			if changed.FindingsBundleHit {
				t.Fatalf("changing the %s must miss the bundle", tc.name)
			}
			noCache := p.analyze(false)
			if got, want := findingKeys(&changed.CrossFileResult.Findings), findingKeys(&noCache.CrossFileResult.Findings); !reflect.DeepEqual(got, want) {
				t.Fatalf("findings after the change differ from a run without the cache:\n got %v\nwant %v", got, want)
			}
			if again, _ := p.run(); !again.FindingsBundleHit {
				t.Fatal("the run after the change must hit the bundle it saved")
			}
		})
	}
}

// A custom rule that could not check a file leaves partial findings, which must not be served to the next run.
func TestCustomRuleJars_FileErrorIsNotCached(t *testing.T) {
	p := newCustomRulesProject(t)
	p.daemon.throwOn = map[string]bool{filepath.Join(p.dir, "src/main/kotlin/A.kt"): true}

	failed, ran := p.run()
	if failed.FindingsBundleHit || !ran {
		t.Fatalf("first run: hit=%v customRan=%v, want a miss that runs the custom rules", failed.FindingsBundleHit, ran)
	}
	if got := countRule(&failed.CrossFileResult.Findings, "Team/Picky"); got != 1 {
		t.Fatalf("first run: %d custom findings, want 1 (one file failed)", got)
	}
	next, ran := p.run()
	if next.FindingsBundleHit || !ran {
		t.Fatalf("after a custom rule error: hit=%v customRan=%v, want the custom rules to run again", next.FindingsBundleHit, ran)
	}

	p.daemon.throwOn = nil
	fixed, ran := p.run()
	if fixed.FindingsBundleHit || !ran {
		t.Fatalf("fixed: hit=%v customRan=%v, want a miss", fixed.FindingsBundleHit, ran)
	}
	if got := countRule(&fixed.CrossFileResult.Findings, "Team/Picky"); got != 2 {
		t.Fatalf("fixed: %d custom findings, want 2", got)
	}
	if warm, ran := p.run(); !warm.FindingsBundleHit || ran {
		t.Fatalf("warm after a clean run: hit=%v customRan=%v, want a bundle hit", warm.FindingsBundleHit, ran)
	}
}

// A run without custom rule jars keys the bundle as it did before custom rules were cached.
func TestCustomRulesFingerprint_EmptyWithoutJars(t *testing.T) {
	if got := customRulesFingerprint(ProjectArgs{Paths: []string{t.TempDir()}}); got != "" {
		t.Fatalf("customRulesFingerprint without jars = %q, want empty", got)
	}
	host := ProjectHostState{FindingsBundleStore: &recordingPreviewStore{}, FindingsBundleCacheRoot: t.TempDir()}
	fp, ok := computeRunFingerprint(ProjectArgs{Version: "test"}, host, ParseResult{}, IndexResult{})
	if !ok || fp.CustomRules != "" {
		t.Fatalf("computeRunFingerprint without jars: ok=%v CustomRules=%q, want ok and empty", ok, fp.CustomRules)
	}
}

// The jar's bytes key the fingerprint, not its path or mtime.
func TestCustomRulesFingerprint_KeysJarContent(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mtime int64) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Unix(mtime, 0), time.Unix(mtime, 0)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv(oracle.BackendFIR.JarEnvVar(), write("krit-fir.jar", "fir", 1))
	fp := func(jar string) string {
		hashutil.ResetDefault()
		return customRulesFingerprint(ProjectArgs{CustomRuleJars: []string{jar}, Paths: []string{dir}})
	}
	a := fp(write("a.jar", "same bytes", 1_700_000_000))
	b := fp(write("b.jar", "same bytes", 1_700_000_500))
	if a == "" || a != b {
		t.Fatalf("jars with the same bytes keyed differently: %q vs %q", a, b)
	}
	if c := fp(write("a.jar", "other bytes", 1_700_000_900)); c == a {
		t.Fatal("editing the jar's bytes kept the fingerprint")
	}
}

func TestReplayRunInputsBail_CustomRulesChanged(t *testing.T) {
	prior := scanner.RunFingerprint{Version: "v", CustomRules: "a"}
	current := prior
	if got := replayRunInputsBail(prior, current); got != "" {
		t.Fatalf("control: unchanged inputs bail %q", got)
	}
	current.CustomRules = "b"
	if got := replayRunInputsBail(prior, current); got != replayBailCustomRules {
		t.Fatalf("replayRunInputsBail = %q, want %q", got, replayBailCustomRules)
	}
}

// Sources under the scan path are keyed by SourceSet, so CustomRules hashes only the roots outside it.
func TestCustomRulesFingerprint_InScanSourceIsNotHashed(t *testing.T) {
	p := newCustomRulesProject(t)
	before := p.customFingerprint()
	p.write("src/main/kotlin/A.kt", "package p\n\nclass A2\n")
	if p.customFingerprint() != before {
		t.Fatal("editing a source under the scan path moved RunFingerprint.CustomRules")
	}
}

// Each jar's SHA-256, the bytes the bundle key hashes, goes to krit-fir with both the load and the session request.
func TestCustomRuleJars_SendExpectedJarDigests(t *testing.T) {
	p := newCustomRulesProject(t)
	p.run()
	want := []string{buildid.JarToken(p.jar)}
	if !isSHA256Hex(want[0]) {
		t.Fatalf("JarToken = %q, want a SHA-256", want[0])
	}
	if len(p.daemon.listDigests) != 1 || !reflect.DeepEqual(p.daemon.listDigests[0], want) {
		t.Fatalf("listPlugins digests = %v, want [%v]", p.daemon.listDigests, want)
	}
	if len(p.daemon.opened) != 1 || !reflect.DeepEqual(p.daemon.opened[0].JarDigests, want) {
		t.Fatalf("openPluginSession digests = %+v, want %v", p.daemon.opened, want)
	}
}

// krit-fir refuses a jar whose bytes differ from the expected digest. The run fails and saves nothing.
func TestCustomRuleJars_KritFirDigestMismatchFailsTheRun(t *testing.T) {
	p := newCustomRulesProject(t)
	p.daemon.listErr = errors.New("daemon error: plugin jar changed after krit fingerprinted it")
	hashutil.ResetDefault()
	host := ProjectHostState{FindingsBundleStore: scanner.DiskFindingsBundleStore{}, FindingsBundleCacheRoot: p.cacheRoot}
	if _, err := RunProjectAnalysis(context.Background(), ProjectInput{Args: p.args(), Host: host}); err == nil {
		t.Fatal("a digest mismatch must fail the run")
	}
	p.daemon.listErr = nil
	if next, ran := p.run(); next.FindingsBundleHit || !ran {
		t.Fatalf("after a mismatch: hit=%v customRan=%v, want a miss that runs the custom rules", next.FindingsBundleHit, ran)
	}
}

// A krit-fir that ignores expected digests runs whatever bytes it reads. A jar replaced after the run was
// fingerprinted would save those findings under the old bytes' key, which a later run with the old jar would load.
func TestCustomRuleJars_JarReplacedAfterFingerprintingIsNotCached(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook func(d *fakeRuleDaemon) *func()
	}{
		{"before the rules load", func(d *fakeRuleDaemon) *func() { return &d.beforeList }},
		{"while the rules run", func(d *fakeRuleDaemon) *func() { return &d.duringBatch }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newCustomRulesProject(t)
			hook := tc.hook(p.daemon)
			*hook = func() {
				p.writeFile(p.jar, "rules v2")
				*hook = nil
			}
			if first, ran := p.run(); first.FindingsBundleHit || !ran {
				t.Fatalf("first run: hit=%v customRan=%v, want a miss", first.FindingsBundleHit, ran)
			}
			p.writeFile(p.jar, "rules v1")
			if back, ran := p.run(); back.FindingsBundleHit || !ran {
				t.Fatalf("jar restored after a mid-run swap: hit=%v customRan=%v, want the custom rules to run again", back.FindingsBundleHit, ran)
			}
			if warm, ran := p.run(); !warm.FindingsBundleHit || ran {
				t.Fatalf("warm after a clean run: hit=%v customRan=%v, want a bundle hit", warm.FindingsBundleHit, ran)
			}
		})
	}
}

func TestSHA256Digests_BlanksTokensThatAreNotDigests(t *testing.T) {
	tokens := customRuleJarTokens([]string{filepath.Join(t.TempDir(), "missing.jar")})
	if got := sha256Digests(tokens); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("sha256Digests(%q) = %q, want [\"\"]", tokens, got)
	}
}

// realCustomRuleDaemonFor is the production seam, kept before newCustomRulesProject replaces it.
var realCustomRuleDaemonFor = customRuleDaemonFor

// A findings bundle hit with custom jars starts and connects to no krit-fir daemon (#2236); a miss still does.
func TestCustomRuleJars_BundleHitStartsNoDaemon(t *testing.T) {
	for _, tc := range []struct {
		name            string
		preparse, prior bool
	}{
		{name: "post-parse"},
		{name: "post-parse preview", prior: true},
		{name: "pre-parse", preparse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newCustomRulesProject(t)
			p.preparse, p.prior = tc.preparse, tc.prior
			if cold, ran := p.run(); cold.FindingsBundleHit || !ran || p.connects != 1 {
				t.Fatalf("cold: hit=%v customRan=%v connects=%d, want a miss that connects once", cold.FindingsBundleHit, ran, p.connects)
			}
			if warm, ran := p.run(); !warm.FindingsBundleHit || ran || p.connects != 1 {
				t.Fatalf("warm: hit=%v customRan=%v connects=%d, want a bundle hit that connects to no daemon", warm.FindingsBundleHit, ran, p.connects)
			}

			// The production seam with no running daemon: only StartCustomRuleDaemon can reach krit-fir.
			fake := customRuleDaemonFor
			customRuleDaemonFor = realCustomRuleDaemonFor
			starts := 0
			p.startDaemon = func() (*oracle.Daemon, error) {
				starts++
				return nil, errors.New("no JVM in this test")
			}
			if warm, _ := p.run(); !warm.FindingsBundleHit || starts != 0 {
				t.Fatalf("warm with a lazy starter: hit=%v starts=%d, want a bundle hit that starts no daemon", warm.FindingsBundleHit, starts)
			}
			p.writeFile(p.jar, "rules v2")
			hashutil.ResetDefault()
			_, err := RunProjectAnalysis(context.Background(), ProjectInput{Args: p.args(), Host: ProjectHostState{StartCustomRuleDaemon: p.startDaemon}})
			if err == nil || !strings.Contains(err.Error(), "custom-rule daemon: no JVM in this test") || starts != 1 {
				t.Fatalf("miss with a lazy starter: err=%v starts=%d, want the start error after one start", err, starts)
			}

			customRuleDaemonFor = fake
			if miss, ran := p.run(); miss.FindingsBundleHit || !ran || p.connects != 2 {
				t.Fatalf("miss: hit=%v customRan=%v connects=%d, want the custom rules to run", miss.FindingsBundleHit, ran, p.connects)
			}
		})
	}
}

func TestCustomRuleDaemonFor_StartsOnlyWithoutARunningDaemon(t *testing.T) {
	starts := 0
	start := func(d *oracle.Daemon, err error) func() (*oracle.Daemon, error) {
		return func() (*oracle.Daemon, error) {
			starts++
			return d, err
		}
	}
	running := &oracle.Daemon{}
	if d, err := realCustomRuleDaemonFor(IndexResult{}, ProjectHostState{OracleDaemon: running, StartCustomRuleDaemon: start(nil, nil)}); err != nil || d != customRuleDaemon(running) || starts != 0 {
		t.Fatalf("running daemon: d=%v err=%v starts=%d, want it without a start", d, err, starts)
	}
	if d, err := realCustomRuleDaemonFor(IndexResult{}, ProjectHostState{StartCustomRuleDaemon: start(running, nil)}); err != nil || d != customRuleDaemon(running) || starts != 1 {
		t.Fatalf("lazy start: d=%v err=%v starts=%d, want the started daemon", d, err, starts)
	}
	if d, err := realCustomRuleDaemonFor(IndexResult{}, ProjectHostState{StartCustomRuleDaemon: start(nil, nil)}); err != nil || d != nil {
		t.Fatalf("starter without a daemon: d=%v err=%v, want a nil interface", d, err)
	}
	if d, err := realCustomRuleDaemonFor(IndexResult{}, ProjectHostState{}); err != nil || d != nil {
		t.Fatalf("no daemon and no starter: d=%v err=%v, want nil", d, err)
	}
}

// One run walks the out-of-scan source roots once, though the pre-parse, preview and final fingerprints all key
// on them (#2236).
func TestCustomRulesFingerprint_SourceRootsHashedOncePerRun(t *testing.T) {
	p := newCustomRulesProject(t)
	walks := 0
	prev := hashCompiledSources
	hashCompiledSources = func(dirs, scanPaths []string) string {
		walks++
		return prev(dirs, scanPaths)
	}
	t.Cleanup(func() { hashCompiledSources = prev })
	p.run()
	p.preparse, p.prior = true, true
	for _, name := range []string{"cold", "warm"} {
		walks = 0
		p.run()
		if walks != 1 {
			t.Fatalf("%s run hashed the source roots %d times, want once", name, walks)
		}
	}
	// A changed tree misses the pre-parse shortcut and computes the preview and final fingerprints too.
	p.write("src/main/kotlin/A.kt", "package p\n\nclass A2\n")
	walks = 0
	if miss, ran := p.run(); miss.FindingsBundleHit || !ran || walks != 1 {
		t.Fatalf("changed run: hit=%v customRan=%v walks=%d, want a miss that hashes the source roots once", miss.FindingsBundleHit, ran, walks)
	}
}
