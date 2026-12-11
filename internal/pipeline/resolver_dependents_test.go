package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/perf"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/store"
)

var (
	classNameRE   = regexp.MustCompile(`class\s+(\w+)`)
	packageNameRE = regexp.MustCompile(`(?m)^package\s+([\w.]+)`)
)

// extendsViewRule flags a class whose supertype chain, resolved through the
// resolver across files, reaches View: the shape of ClickableViewAccessibility
// and the other resolver-backed rules #1778 found stale.
func extendsViewRule() *api.Rule {
	return api.FakeRule("ExtendsView", api.WithNodeTypes("class_declaration"), api.WithNeeds(api.NeedsResolver),
		api.WithCheck(func(ctx *api.Context) {
			m := classNameRE.FindStringSubmatch(ctx.File.FlatNodeText(ctx.Idx))
			if m == nil || ctx.Resolver == nil {
				return
			}
			// Start from the class's qualified name, so a same-named class in
			// another package is not the one walked.
			start := m[1]
			if pkg := packageNameRE.FindSubmatch(ctx.File.Content); pkg != nil {
				start = string(pkg[1]) + "." + start
			}
			seen := map[string]bool{}
			for queue := []string{start}; len(queue) > 0; queue = queue[1:] {
				name := queue[0]
				if name == "View" || strings.HasSuffix(name, ".View") {
					ctx.Emit(scanner.Finding{File: ctx.File.Path, Line: 1, Col: 1, Message: m[1] + " is a View"})
					return
				}
				if seen[name] {
					continue
				}
				seen[name] = true
				if info := ctx.Resolver.ClassHierarchy(name); info != nil {
					queue = append(queue, info.Supertypes...)
				}
			}
		}))
}

// resolverHarness runs RunProject over one directory with a shared on-disk
// analysis cache, the way consecutive CLI runs do.
type resolverHarness struct {
	t     *testing.T
	dir   string
	rules []*api.Rule
	// bundle wires the findings-bundle store, so a warm run can replay or
	// delta-merge the prior run's findings the way a CLI or daemon run does.
	bundle bool
	// scanPath is the spelling of the scan root; empty scans dir. Two
	// spellings of one root key two bundle manifests over one shared
	// analysis cache.
	scanPath string
	// version is the krit version the run reports; it is part of the bundle
	// fingerprint, so two versions never share a bundle. Empty is "test".
	version string
	// lastPath is the dispatch path the last run took.
	lastPath string
	// priorFromManifest hands the run the prior manifest's hashes the way a
	// daemon does, which lets the early bundle preview prove a hit and skip
	// building the base resolver (a CLI run never has them).
	priorFromManifest bool
	// storeDir, when set, makes the unified store there the per-file cache
	// backend, as KRIT_STORE_CACHE=1 does (#2243).
	storeDir string
	// cacheFile names the run's analysis cache file under .krit-test; empty
	// is krit.cache. A CLI run keeps one cache file per scan-path set.
	cacheFile string
	// watched hands the run an empty dirty set, as a daemon whose watcher saw
	// no change does, so unchanged cached files skip the stat.
	watched bool
	// typeIndex gives a cached run the per-file type-index cache, as CLI and
	// daemon runs have, so resolver rules alone parse only the cache misses
	// (#1803).
	typeIndex bool
	// lastVerbose is the verbose log of the last run.
	lastVerbose string
}

func newResolverHarness(t *testing.T, withCrossFileRule bool, files map[string]string) *resolverHarness {
	t.Helper()
	h := &resolverHarness{t: t, dir: t.TempDir(), rules: []*api.Rule{extendsViewRule()}}
	if withCrossFileRule {
		// The default rule set always includes cross-file rules, so the code
		// index that narrows the invalidation is built.
		h.rules = append(h.rules, api.FakeRule("CrossNoop", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(*api.Context) {})))
	}
	for name, body := range files {
		h.write(name, body)
	}
	return h
}

func (h *resolverHarness) write(name, body string) {
	h.t.Helper()
	path := filepath.Join(h.dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

var reanalyzedRE = regexp.MustCompile(`re-analyzing (\d+) cached files`)

// run returns the sorted "file: message" findings of one run and how many
// cached files the #1778 pass re-analyzed; useCache false is the --no-cache
// truth.
func (h *resolverHarness) run(useCache bool) (findings []string, reanalyzed int) {
	h.t.Helper()
	var verbose bytes.Buffer
	host := ProjectHostState{Reporter: &diag.Reporter{Verbose: &verbose}}
	if useCache {
		cacheFile := h.cacheFile
		if cacheFile == "" {
			cacheFile = "krit.cache"
		}
		cachePath := filepath.Join(h.dir, ".krit-test", cacheFile)
		if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
			h.t.Fatal(err)
		}
		host.AnalysisCache = cache.Load(cachePath)
		host.AnalysisCacheFilePath = cachePath
		host.AnalysisCacheLookup = true
		if h.storeDir != "" {
			host.AnalysisCacheStore = store.New(h.storeDir)
		}
		if h.watched {
			host.AnalysisCacheDirty = []string{}
		}
		if h.typeIndex {
			host.TypeIndexCacheDir = filepath.Join(h.dir, ".krit-test", "type-index")
		}
	}
	if useCache && h.bundle {
		host.FindingsBundleStore = scanner.DiskFindingsBundleStore{}
		host.FindingsBundleCacheRoot = filepath.Join(h.dir, ".krit-test")
	}
	scanPath := h.scanPath
	if scanPath == "" {
		scanPath = h.dir
	}
	if useCache && h.bundle && h.priorFromManifest {
		if m, ok := scanner.LoadFindingsBundleManifest(host.FindingsBundleCacheRoot, scanner.FindingsBundleManifestKey(host.FindingsBundleCacheRoot, []string{scanPath})); ok {
			host.PriorContentHashes, host.PriorStructuralFPs, host.PriorOracleBlobHashes = m.ContentHashes, m.StructuralFPs, m.OracleBlobHashes
			host.PriorAbiHashes, host.PriorFileStats = m.AbiHashes, m.FileStats
		}
	}
	host.Tracker = perf.New(true)
	version := h.version
	if version == "" {
		version = "test"
	}
	res, err := RunProject(context.Background(), ProjectInput{
		Args: ProjectArgs{Config: config.NewConfig(), Paths: []string{scanPath}, ActiveRules: h.rules, Format: "json", Version: version},
		Host: host,
	})
	if err != nil {
		h.t.Fatalf("RunProject: %v", err)
	}
	if useCache {
		h.lastPath = dispatchPathOf(host.Tracker)
		if preParseBundleHitOf(host.Tracker) {
			// The pre-parse shortcut returns before dispatch, so it records
			// no dispatchPath (#2275).
			h.lastPath = "cacheHitPreParseBundle"
		}
		for _, e := range host.Tracker.GetTimings() {
			if e.Name == "dispatchDeltaPath" || e.Name == "dispatchAffectedSetPath" {
				h.lastPath += " " + e.Name + ":" + e.Attributes["reason"]
			}
		}
	}
	for _, f := range res.FinalFindings.Findings() {
		findings = append(findings, filepath.Base(f.File)+": "+f.Message)
	}
	sort.Strings(findings)
	h.lastVerbose = verbose.String()
	if m := reanalyzedRE.FindStringSubmatch(verbose.String()); m != nil {
		reanalyzed, _ = strconv.Atoi(m[1])
	}
	return findings, reanalyzed
}

// preParseBundleHitOf reports whether tryLoadFindingsBundleBeforeParse served
// the run from a stored bundle.
func preParseBundleHitOf(tracker perf.Tracker) bool {
	for _, e := range tracker.GetTimings() {
		if e.Name != "bundleHit" {
			continue
		}
		for _, c := range e.Children {
			if c.Name == "bundleOutcome" && c.Attributes["outcome"] == "hit" {
				return true
			}
		}
	}
	return false
}

func (h *resolverHarness) wantWarmMatchesCold(label string) (reanalyzed int) {
	h.t.Helper()
	warm, reanalyzed := h.run(true)
	cold, _ := h.run(false)
	if strings.Join(warm, "\n") != strings.Join(cold, "\n") {
		h.t.Fatalf("%s: warm findings %v differ from --no-cache %v", label, warm, cold)
	}
	return reanalyzed
}

// resolverCacheModes are the warm-run shapes the #1778 tests cover: with the
// code index a cross-file rule builds, without it, and with the type-index
// cache, where a warm run with only resolver rules parses its cache misses
// alone (#1803).
var resolverCacheModes = []struct {
	name                 string
	withIndex, typeIndex bool
}{
	{"with-code-index", true, false},
	{"without-code-index", false, false},
	{"type-index-miss-only", false, true},
	{"with-code-index-type-index", true, true},
}

const (
	baseViewIsView  = "package p\n\nopen class BaseView : View() {\n    fun helper(): Int = 1\n}\n"
	baseViewNotView = "package p\n\nopen class BaseView {\n    fun helper(): Int = 1\n}\n"
	myView          = "package p\n\nclass MyView : BaseView()\n"
	subView         = "package p\n\nclass SubView : MyView()\n"
	unrelated       = "package p\n\nclass Unrelated\n"
)

// #1778: a cached file's resolver-backed verdict must follow a declaration
// change in another file, both ways, transitively, and after a deletion;
// a body-only edit must not invalidate anything.
func TestResolverRuleCacheFollowsOtherFilesDeclarations(t *testing.T) {
	for _, mode := range resolverCacheModes {
		t.Run(mode.name, func(t *testing.T) {
			h := newResolverHarness(t, mode.withIndex, map[string]string{
				"BaseView.kt": baseViewIsView, "MyView.kt": myView, "SubView.kt": subView, "Unrelated.kt": unrelated,
			})
			h.typeIndex = mode.typeIndex
			if got, _ := h.run(true); len(got) != 3 {
				t.Fatalf("cold findings = %v, want BaseView, MyView and SubView", got)
			}
			if n := h.wantWarmMatchesCold("warm"); n != 0 {
				t.Fatalf("an unchanged warm run re-analyzed %d cached files", n)
			}

			h.write("BaseView.kt", strings.Replace(baseViewIsView, "= 1", "= 42", 1))
			if n := h.wantWarmMatchesCold("body-only edit"); n != 0 {
				t.Fatalf("a body-only edit re-analyzed %d dependents", n)
			}

			h.write("BaseView.kt", baseViewNotView)
			n := h.wantWarmMatchesCold("BaseView stops extending View")
			if n != 2 {
				// MyView, and SubView through it; Unrelated stays cached
				// (without a code index, the parsed files' tokens narrow it).
				t.Fatalf("re-analyzed %d cached files, want 2", n)
			}

			h.write("BaseView.kt", baseViewIsView)
			h.wantWarmMatchesCold("BaseView extends View again")

			// Supertypes swapped between two classes in BaseView.kt: the
			// file declares and references the same names as before.
			h.write("BaseView.kt", "package p\n\nopen class BaseView : Plain() {\n    fun helper(): Int = 1\n}\n\nopen class Plain : View()\n")
			h.wantWarmMatchesCold("supertype moved within BaseView.kt")
			h.write("BaseView.kt", "package p\n\nopen class BaseView {\n    fun helper(): Int = 1\n}\n\nopen class Plain : View()\n")
			h.wantWarmMatchesCold("supertype swapped back out")

			// A supertype edit and a body edit to the middle of the chain in
			// one run: SubView names only MyView, which is re-analyzed, not
			// cached, and must still carry the change through.
			h.write("BaseView.kt", baseViewIsView)
			h.wantWarmMatchesCold("restore")
			h.write("BaseView.kt", baseViewNotView)
			h.write("MyView.kt", strings.Replace(myView, "BaseView()", "BaseView() {\n    fun x() = 1\n}", 1))
			h.wantWarmMatchesCold("supertype edit plus a body edit in the chain")
			h.write("BaseView.kt", baseViewIsView)
			h.write("MyView.kt", strings.Replace(myView, "BaseView()", "BaseView() {\n    fun x() = 2\n}", 1))
			h.wantWarmMatchesCold("and back")

			if err := os.Remove(filepath.Join(h.dir, "BaseView.kt")); err != nil {
				t.Fatal(err)
			}
			h.wantWarmMatchesCold("BaseView deleted")
		})
	}
}

// #1885: Java classes are indexed into the resolver, so a cached Kotlin
// verdict whose supertype chain runs through a Java class must follow that
// Java file's edits too: its supertype, the single-type import the
// supertype resolves through, and its deletion. A Java body-only edit
// re-analyzes nothing.
func TestResolverRuleCacheFollowsJavaSupertypes(t *testing.T) {
	const (
		widgetIsView  = "package p\n\nopen class Widget : View()\n"
		widgetPlain   = "package q\n\nopen class Widget\n"
		javaBase      = "package j;\n\nimport p.Widget;\n\npublic class JBase extends Widget {\n    int helper() { return 1; }\n}\n"
		javaBasePlain = "package j;\n\npublic class JBase {\n    int helper() { return 1; }\n}\n"
		kView         = "package k\n\nimport j.JBase\n\nclass KView : JBase()\n"
	)
	for _, mode := range resolverCacheModes {
		t.Run(mode.name, func(t *testing.T) {
			h := newResolverHarness(t, mode.withIndex, map[string]string{
				"Widget.kt": widgetIsView, "QWidget.kt": widgetPlain, "JBase.java": javaBase, "KView.kt": kView, "Unrelated.kt": unrelated,
			})
			h.typeIndex = mode.typeIndex
			want := []string{"KView.kt: KView is a View", "Widget.kt: Widget is a View"}
			if got, _ := h.run(true); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("cold findings = %v, want %v", got, want)
			}
			if n := h.wantWarmMatchesCold("warm"); n != 0 {
				t.Fatalf("an unchanged warm run re-analyzed %d cached files", n)
			}

			h.write("JBase.java", strings.Replace(javaBase, "return 1", "return 42", 1))
			if n := h.wantWarmMatchesCold("Java body-only edit"); n != 0 {
				t.Fatalf("a Java body-only edit re-analyzed %d dependents", n)
			}

			h.write("JBase.java", javaBasePlain)
			if got := h.wantWarmMatchesCold("JBase stops extending Widget"); got == 0 {
				t.Fatal("JBase's supertype change re-analyzed no dependents")
			}
			h.write("JBase.java", javaBase)
			h.wantWarmMatchesCold("JBase extends Widget again")

			// Only the import changes: Widget now resolves to q.Widget,
			// which is not a View.
			h.write("JBase.java", strings.Replace(javaBase, "import p.Widget;", "import q.Widget;", 1))
			if got, _ := h.run(false); strings.Join(got, "\n") != "Widget.kt: Widget is a View" {
				t.Fatalf("after the import swap, --no-cache findings = %v, want only Widget.kt", got)
			}
			h.wantWarmMatchesCold("JBase's supertype import swapped")
			h.write("JBase.java", javaBase)
			h.wantWarmMatchesCold("import swapped back")

			// Only an on-demand import decides what the unqualified Widget
			// names: none (j.Widget, not indexed), p.* (a View) or q.*.
			starred := func(imp string) string {
				return strings.Replace(javaBase, "import p.Widget;", imp, 1)
			}
			h.write("JBase.java", starred(""))
			if got, _ := h.run(false); strings.Join(got, "\n") != "Widget.kt: Widget is a View" {
				t.Fatalf("with no import, --no-cache findings = %v, want only Widget.kt", got)
			}
			h.wantWarmMatchesCold("supertype import removed")
			h.write("JBase.java", starred("import p.*;"))
			if got, _ := h.run(false); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("with import p.*, --no-cache findings = %v, want %v", got, want)
			}
			h.wantWarmMatchesCold("on-demand import p.* added")
			h.write("JBase.java", starred("import q.*;"))
			h.wantWarmMatchesCold("on-demand import swapped to q.*")
			h.write("JBase.java", starred(""))
			h.wantWarmMatchesCold("on-demand import removed")

			if err := os.Remove(filepath.Join(h.dir, "JBase.java")); err != nil {
				t.Fatal(err)
			}
			h.wantWarmMatchesCold("JBase deleted")
		})
	}
}

// #1898: after a run re-analyzes the dependents of a declaration change, the next edit of the same file that changes
// no declaration must not re-analyze them again, on every dispatch path.
func TestResolverDependentsNotReanalyzedOnTheNextNeutralEdit(t *testing.T) {
	for _, mode := range []struct {
		name                          string
		withIndex, bundle, byManifest bool
	}{
		{"with-code-index", true, false, false},
		{"without-code-index", false, false, false},
		{"bundle", true, true, false},
		{"bundle-daemon", true, true, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			h := newResolverHarness(t, mode.withIndex, map[string]string{
				"BaseView.kt": baseViewIsView, "MyView.kt": myView, "SubView.kt": subView, "Unrelated.kt": unrelated,
			})
			h.bundle, h.priorFromManifest = mode.bundle, mode.byManifest
			h.run(true)
			h.write("BaseView.kt", baseViewNotView)
			if n := h.wantWarmMatchesCold("declaration change"); n == 0 && !mode.bundle {
				t.Fatal("the declaration change re-analyzed no dependents")
			}
			h.write("BaseView.kt", strings.Replace(baseViewNotView, "= 1", "= 2", 1))
			if n := h.wantWarmMatchesCold("body-only edit after"); n != 0 {
				t.Fatalf("a body-only edit right after re-analyzed %d dependents", n)
			}
			h.write("BaseView.kt", "package p\n\nimport java.util.Date\n\nopen class BaseView {\n    fun helper(): Int = 2\n}\n")
			if n := h.wantWarmMatchesCold("import-only edit"); n != 0 {
				t.Fatalf("an import-only edit re-analyzed %d dependents", n)
			}
		})
	}
}

// With the store as the per-file backend, entries for earlier contents stay
// retrievable. Reverting a supertype edit must still re-check the files that
// resolve through it, as the cache file does (#2243).
func TestStoreBackendFollowsARevertedDeclaration(t *testing.T) {
	h := newResolverHarness(t, true, map[string]string{
		"BaseView.kt": baseViewIsView, "MyView.kt": myView, "SubView.kt": subView, "Unrelated.kt": unrelated,
	})
	h.storeDir = filepath.Join(t.TempDir(), "store")
	if got, _ := h.run(true); len(got) != 3 {
		t.Fatalf("cold findings = %v, want BaseView, MyView and SubView", got)
	}
	h.wantWarmMatchesCold("warm")
	h.write("BaseView.kt", baseViewNotView)
	h.wantWarmMatchesCold("BaseView stops extending View")
	h.write("BaseView.kt", baseViewIsView)
	h.wantWarmMatchesCold("BaseView reverted")
	h.write("BaseView.kt", baseViewNotView)
	h.wantWarmMatchesCold("BaseView edited again")
	if err := os.Remove(filepath.Join(h.dir, "BaseView.kt")); err != nil {
		t.Fatal(err)
	}
	h.wantWarmMatchesCold("BaseView deleted")
	h.write("BaseView.kt", baseViewIsView)
	h.wantWarmMatchesCold("BaseView restored")
	if n := h.wantWarmMatchesCold("unchanged"); n != 0 {
		t.Fatalf("an unchanged warm run re-analyzed %d cached files", n)
	}
}

// Scanning a subdirectory writes the store entry for a file there under the
// same key a whole-tree scan uses, but analyzed without the declarations
// outside it. The whole-tree cache file must not replay that entry (#2243).
func TestStoreBackendIgnoresAnEntryAnotherScanPathWrote(t *testing.T) {
	h := newResolverHarness(t, true, map[string]string{
		"BaseView.kt": baseViewIsView, "Unrelated.kt": unrelated,
	})
	if err := os.MkdirAll(filepath.Join(h.dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.write(filepath.Join("app", "MyView.kt"), myView)
	h.storeDir = filepath.Join(t.TempDir(), "store")
	h.cacheFile = "root.cache"
	if got, _ := h.run(true); len(got) != 2 {
		t.Fatalf("cold findings = %v, want BaseView and MyView", got)
	}
	h.scanPath, h.cacheFile = filepath.Join(h.dir, "app"), "app.cache"
	h.wantWarmMatchesCold("app/ alone")
	h.scanPath, h.cacheFile = "", "root.cache"
	h.write("Unrelated.kt", strings.Replace(unrelated, "Unrelated", "Unrelated2", 1))
	h.wantWarmMatchesCold("whole tree after app/")
}

// A cache file a store-backed run wrote holds no findings. A later run
// without the store, trusting a watcher's empty dirty set, must re-analyze
// those files instead of serving their empty entries (#2243).
func TestWatchedRunWithoutStoreIgnoresStoreWrittenEntries(t *testing.T) {
	for _, withResolverRule := range []bool{true, false} {
		name := "resolver-rule"
		if !withResolverRule {
			name = "no-resolver-rule"
		}
		t.Run(name, func(t *testing.T) {
			h := newResolverHarness(t, true, map[string]string{
				"BaseView.kt": baseViewIsView, "MyView.kt": myView, "Unrelated.kt": unrelated,
			})
			if !withResolverRule {
				h.rules = []*api.Rule{api.FakeRule("EveryClass", api.WithNodeTypes("class_declaration"),
					api.WithCheck(func(ctx *api.Context) {
						ctx.Emit(scanner.Finding{File: ctx.File.Path, Line: 1, Col: 1, Message: "class"})
					}))}
			}
			h.storeDir = filepath.Join(t.TempDir(), "store")
			if got, _ := h.run(true); len(got) == 0 {
				t.Fatal("cold run found nothing")
			}
			h.storeDir, h.watched = "", true
			h.wantWarmMatchesCold("watched run without the store")
		})
	}
}

// Two rule sets sharing one store and cache file each write their own entry
// for a path. A run of the first rule set must not accept its old entry
// because the second rule set's record for the path holds the same bytes
// (#2243).
func TestStoreBackendIgnoresARecordAnotherRuleSetWrote(t *testing.T) {
	h := newResolverHarness(t, true, map[string]string{
		"BaseView.kt": baseViewNotView, "MyView.kt": myView,
	})
	h.storeDir = filepath.Join(t.TempDir(), "store")
	r1 := h.rules
	r2 := []*api.Rule{
		api.FakeRule("ResolverNoop", api.WithNodeTypes("class_declaration"), api.WithNeeds(api.NeedsResolver), api.WithCheck(func(*api.Context) {})),
		r1[1],
	}
	if got, _ := h.run(true); len(got) != 0 {
		t.Fatalf("R1 cold findings = %v, want none", got)
	}
	h.write("BaseView.kt", baseViewIsView)
	h.rules = r2
	if got, _ := h.run(true); len(got) != 0 {
		t.Fatalf("R2 findings = %v, want none", got)
	}
	h.rules = r1
	h.wantWarmMatchesCold("R1 after R2 refreshed the path records")
}
