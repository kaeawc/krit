package pipeline

import (
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/scanner"
)

// recordingPreviewStore counts Load and Save calls so the
// previewPostParseBundleHit tests can assert hit/miss behavior without
// a full RunProject fixture.
type recordingPreviewStore struct {
	loadCalls int
	loaded    *scanner.FindingColumns
	saved     map[string]*scanner.FindingColumns
}

func (s *recordingPreviewStore) Load(_ string, fp scanner.RunFingerprint) (*scanner.FindingColumns, bool) {
	s.loadCalls++
	if s.saved == nil {
		return s.loaded, s.loaded != nil
	}
	v, ok := s.saved[scanner.FindingsBundleKey(fp)]
	return v, ok
}

func (s *recordingPreviewStore) Save(_ string, fp scanner.RunFingerprint, cols *scanner.FindingColumns) error {
	if s.saved == nil {
		s.saved = make(map[string]*scanner.FindingColumns)
	}
	s.saved[scanner.FindingsBundleKey(fp)] = cols
	return nil
}

// TestPreviewPostParseBundleHit_SkipsLoadWhenNoPriorManifest pins the
// gate that protects the existing bundle-cache load-count contract:
// on cold runs the host has no PriorContentHashes (the manifest
// hasn't been persisted yet), so the preview can never hit by
// construction. Returning early avoids an extra Load that would
// otherwise show up in the bundle-cache test fixtures and break the
// "1 Load per analyze" invariant.
func TestPreviewPostParseBundleHit_SkipsLoadWhenNoPriorManifest(t *testing.T) {
	store := &recordingPreviewStore{}
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		// PriorContentHashes intentionally nil (cold run).
	}
	args := ProjectArgs{Version: "test"}
	parseResult := ParseResult{
		KotlinFiles: []*scanner.File{{Path: "/repo/Foo.kt", Language: scanner.LangKotlin}},
	}

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != nil {
		t.Errorf("cold-run preview should return nil; got %v", got)
	}
	if store.loadCalls != 0 {
		t.Errorf("cold-run preview must not call Load; got loadCalls=%d", store.loadCalls)
	}
}

// TestPreviewPostParseBundleHit_NoStoreReturnsNil pins the CLI-path
// contract: callers that don't wire a FindingsBundleStore (CLI / tests
// that don't care about the bundle cache) get a nil return without
// any extra work. Mirrors computeRunFingerprint's gate.
func TestPreviewPostParseBundleHit_NoStoreReturnsNil(t *testing.T) {
	host := ProjectHostState{
		// FindingsBundleStore intentionally nil.
		PriorContentHashes: map[string]string{"/repo/Foo.kt": "h1"},
	}
	args := ProjectArgs{Version: "test"}
	parseResult := ParseResult{}

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != nil {
		t.Errorf("nil store must return nil; got %v", got)
	}
}

// TestPreviewPostParseBundleHit_CustomRuleJarsBypass mirrors
// computeRunFingerprint's --custom-rule-jars gate: bundle caching
// disables when custom rule jars are loaded (output depends on
// jar-side behavior that the runFP doesn't capture). The preview
// must respect the same gate so it doesn't serve stale findings on a
// custom-rule-jars invocation.
func TestPreviewPostParseBundleHit_CustomRuleJarsBypass(t *testing.T) {
	store := &recordingPreviewStore{}
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      map[string]string{"/repo/Foo.kt": "h1"},
	}
	args := ProjectArgs{Version: "test", CustomRuleJars: []string{"/path/to/jar"}}
	parseResult := ParseResult{}

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != nil {
		t.Errorf("custom-rule-jars path must return nil; got %v", got)
	}
	if store.loadCalls != 0 {
		t.Errorf("custom-rule-jars path must not call Load; got loadCalls=%d", store.loadCalls)
	}
}

// A skipped parse leaves the files without content, so neither the preview
// nor the canonical fingerprint may key a bundle on them: with no content
// the key covers paths only and loads an earlier state's bundle.
func TestBundleFingerprintRefusesSkippedParse(t *testing.T) {
	store := &recordingPreviewStore{loaded: &scanner.FindingColumns{}}
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      map[string]string{"/repo/Foo.kt": "h1"},
	}
	args := ProjectArgs{Version: "test"}
	parseResult := ParseResult{
		KotlinFiles:    []*scanner.File{{Path: "/repo/Foo.kt", Language: scanner.LangKotlin}},
		PartialSources: true,
	}

	if got := previewPostParseBundleHit(args, host, parseResult); got != nil || store.loadCalls != 0 {
		t.Errorf("preview on a skipped parse = %v after %d loads, want nil and no load", got, store.loadCalls)
	}
	if _, ok := computeRunFingerprint(args, host, parseResult, IndexResult{}); ok {
		t.Error("computeRunFingerprint accepted a skipped parse")
	}
	parseResult.PartialSources = false
	if _, ok := computeRunFingerprint(args, host, parseResult, IndexResult{}); !ok {
		t.Error("computeRunFingerprint refused a parsed run")
	}
}

// TestPreviewPostParseBundleHit_LoadHitReturnsColumns is the happy
// path: prior manifest present, store has a matching entry, the
// preview returns the cached FindingColumns so the caller can
// populate warmPlan.cross and skip IndexPhase's codeIndexBuild.
//
// Post-#605 the preview also gates on prior.Fingerprint == fp — so
// previewHitFixture's manifest records the fingerprint the preview
// computes for its empty parse, built from the same helpers.
func TestPreviewPostParseBundleHit_LoadHitReturnsColumns(t *testing.T) {
	args, host, parseResult, store, cached := previewHitFixture()

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != cached {
		t.Errorf("store Load returned hit; preview should pass it through. got=%v want=%v", got, cached)
	}
	if store.loadCalls != 1 {
		t.Errorf("preview must call Load once; got loadCalls=%d", store.loadCalls)
	}
}

// previewHitFixture is a host whose prior manifest records the fingerprint
// the preview computes for an empty parse, and whose store holds a bundle,
// so previewPostParseBundleHit hits.
func previewHitFixture() (ProjectArgs, ProjectHostState, ParseResult, *recordingPreviewStore, *scanner.FindingColumns) {
	cached := &scanner.FindingColumns{}
	args := ProjectArgs{Paths: []string{"/repo"}, Version: "test"}
	parseResult := ParseResult{}
	priorContent := map[string]string{"/repo/Foo.kt": "h1"}
	rulesHash := projectRuleHash(args.ActiveRules, args.Config)
	androidFP, libraryFactsFP := preparseProjectFingerprints(args, ProjectHostState{
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      priorContent,
	})
	wantFP := scanner.RunFingerprint{
		Version:      args.Version,
		Rules:        rulesHash,
		Config:       rulesHash,
		SourceSet:    sourceSetFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, priorContent, nil),
		CrossFile:    crossFileStructuralFingerprint(parseResult.KotlinFiles, parseResult.JavaFiles, nil, nil),
		Android:      androidFP,
		LibraryFacts: libraryFactsFP,
	}
	prior := scanner.FindingsBundleManifest{
		Fingerprint:   wantFP,
		ContentHashes: priorContent,
	}
	store := &recordingPreviewStore{loaded: cached}
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      priorContent,
		FindingsBundleManifestLoader: func(string) (scanner.FindingsBundleManifest, bool) {
			return prior, true
		},
	}
	return args, host, parseResult, store, cached
}

// A preview hit skips the code index, so the preview must not hit while the
// per-file cache lacks some of the run's files: the dispatch that writes them
// back needs that index (#1996). A complete lookup, none (--no-cache, oracle
// runs), or an empty one (another configuration's cache) keeps the preview.
func TestPreviewBundleUnlessRepairDeclinesLostEntries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result *cache.Result
		hit    bool
	}{
		{"lost entries", &cache.Result{TotalFiles: 3, TotalCached: 2}, false},
		{"complete", &cache.Result{TotalFiles: 3, TotalCached: 3}, true},
		{"no lookup", nil, true},
		{"another configuration's cache", &cache.Result{TotalFiles: 3}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, host, parseResult, _, cached := previewHitFixture()
			got := previewBundleUnlessRepair(args, host, parseResult, tc.result)
			if tc.hit && got != cached {
				t.Fatalf("previewBundleUnlessRepair = %v, want the stored bundle", got)
			}
			if !tc.hit && got != nil {
				t.Fatalf("previewBundleUnlessRepair = %v, want nil", got)
			}
		})
	}
}

// TestPreviewPostParseBundleHit_LoadMissReturnsNil is the fall-through
// case: PriorContentHashes is set but the store has no matching
// entry. Returning nil lets the caller proceed with the full
// IndexPhase + dispatch path.
//
// Post-#605 the preview short-circuits the cacheHitFullBundle Load
// when no manifest is wired (priorOK=false), so this test only
// asserts the return value — the Load-count contract is now
// "Load only when there's a reasonable chance of hitting," covered
// by the more specific behavior tests.
func TestPreviewPostParseBundleHit_LoadMissReturnsNil(t *testing.T) {
	store := &recordingPreviewStore{} // no loaded, no saved
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      map[string]string{"/repo/Foo.kt": "h1"},
	}
	args := ProjectArgs{Version: "test"}
	parseResult := ParseResult{}

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != nil {
		t.Errorf("Load miss must return nil; got %v", got)
	}
}

// TestPreviewPostParseBundleHit_SkipsFullBundleLoadWhenFpDiffers
// pins the post-#605 lever: when the prior manifest's stored
// Fingerprint differs from the freshly-computed runFP (the warm+ABI
// case where content has changed), the preview must skip the
// cacheHitFullBundle Load — the bundle CAN'T be stored under runFP
// because no analyze has ever produced it. The Load would
// deterministically miss after burning ~90 ms of zstd+gob decode on
// kotlin-corpus scale.
//
// Drives the preview with a manifestLoader that returns a prior
// whose Fingerprint guarantees a mismatch. asserts the
// FindingsBundleStore.Load count stays at zero for the
// cacheHitFullBundle path (the preview never replays a
// structurally-stable prior).
func TestPreviewPostParseBundleHit_SkipsFullBundleLoadWhenFpDiffers(t *testing.T) {
	store := &recordingPreviewStore{} // Load always misses
	priorWithDifferentFP := scanner.FindingsBundleManifest{
		Fingerprint: scanner.RunFingerprint{Version: "ancient", Rules: "old"},
		ContentHashes: map[string]string{
			"/repo/Foo.kt": "h1",
		},
	}
	host := ProjectHostState{
		FindingsBundleStore:     store,
		FindingsBundleCacheRoot: "/tmp/cache",
		PriorContentHashes:      priorWithDifferentFP.ContentHashes,
		FindingsBundleManifestLoader: func(string) (scanner.FindingsBundleManifest, bool) {
			return priorWithDifferentFP, true
		},
	}
	args := ProjectArgs{Paths: []string{"/repo"}, Version: "current"}
	parseResult := ParseResult{
		KotlinFiles: []*scanner.File{{
			Path:     "/repo/Foo.kt",
			Language: scanner.LangKotlin,
			Content:  []byte("package demo\nclass Foo\n"),
		}},
	}

	got := previewPostParseBundleHit(args, host, parseResult)
	if got != nil {
		t.Errorf("preview must not hit on multi-file structural change; got %v", got)
	}
	// fp != prior.Fingerprint short-circuits the full-bundle Load.
	if store.loadCalls > 0 {
		t.Errorf("fp != prior.Fingerprint must skip cacheHitFullBundle Load; got loadCalls=%d", store.loadCalls)
	}
}

// The daemon resolves oracle facts inside IndexPhase, after the preview, so
// the preview has no current lookup (host.OracleBlobHash is nil). For an
// oracle run it must key on the prior run's facts, as the canonical
// fingerprint does for clean files; otherwise its OracleFacts was always ""
// and every warm no-edit call ran jvmAnalyze before hitting the full bundle
// (#974). With the oracle off this run, the prior oracle facts must not let
// it hit.
func TestPreviewPostParseBundleHit_OracleRunUsesPriorFacts(t *testing.T) {
	priorContent := map[string]string{"/repo/Foo.kt": "h1", "/repo/Bar.kt": "h2"}
	priorBlobs := map[string]string{"/repo/Foo.kt": "facts-foo", "/repo/Bar.kt": "facts-bar"}
	parseResult := ParseResult{}
	for _, oracleEnabled := range []bool{true, false} {
		t.Run(map[bool]string{true: "oracle", false: "no-oracle"}[oracleEnabled], func(t *testing.T) {
			args := ProjectArgs{Paths: []string{"/repo"}, Version: "test", OracleEnabled: oracleEnabled}
			host := ProjectHostState{
				FindingsBundleCacheRoot: "/tmp/cache",
				PriorContentHashes:      priorContent,
				PriorOracleBlobHashes:   priorBlobs,
			}
			rulesHash := projectRuleHash(args.ActiveRules, args.Config)
			androidFP, libraryFactsFP := preparseProjectFingerprints(args, host)
			// The prior oracle run's fingerprint, built from its real facts.
			prior := scanner.FindingsBundleManifest{
				Fingerprint: scanner.RunFingerprint{
					Version:      args.Version,
					Rules:        rulesHash,
					Config:       rulesHash,
					SourceSet:    sourceSetFingerprint(nil, nil, priorContent, nil),
					CrossFile:    crossFileStructuralFingerprint(nil, nil, nil, nil),
					OracleFacts:  oracleFactsFingerprint(nil, nil, priorContent, nil, nil, func(path string) string { return priorBlobs[path] }),
					Android:      androidFP,
					LibraryFacts: libraryFactsFP,
				},
				ContentHashes:    priorContent,
				OracleBlobHashes: priorBlobs,
			}
			cached := &scanner.FindingColumns{}
			store := &recordingPreviewStore{loaded: cached}
			host.FindingsBundleStore = store
			host.FindingsBundleManifestLoader = func(string) (scanner.FindingsBundleManifest, bool) { return prior, true }

			got := previewPostParseBundleHit(args, host, parseResult)
			if oracleEnabled && got != cached {
				t.Fatalf("oracle run without a current lookup must hit on prior facts; loadCalls=%d", store.loadCalls)
			}
			if !oracleEnabled && got != nil {
				t.Fatal("a run without the oracle must not hit a bundle keyed on oracle facts")
			}
		})
	}
}

func TestSkippedOracleBlobLookup(t *testing.T) {
	prior := map[string]string{"/repo/Foo.kt": "facts-foo"}
	host := ProjectHostState{PriorOracleBlobHashes: prior}
	args := ProjectArgs{OracleEnabled: true}
	hit := warmAnalysisCachePlan{crossIsFullBundle: true}

	lookup := skippedOracleBlobLookup(args, host, hit, IndexResult{})
	if lookup == nil || lookup("/repo/Foo.kt") != "facts-foo" || lookup("/repo/New.kt") != unknownOracleBlob {
		t.Fatal("a confirmed preview hit must carry the prior facts")
	}
	ran := func(string) string { return "fresh" }
	if skippedOracleBlobLookup(args, host, hit, IndexResult{OracleBlobHash: ran}) != nil {
		t.Fatal("the oracle's own facts take precedence")
	}
	if skippedOracleBlobLookup(args, host, warmAnalysisCachePlan{}, IndexResult{}) != nil {
		t.Fatal("without a confirmed preview hit the run keeps its own (absent) facts")
	}
	if skippedOracleBlobLookup(ProjectArgs{}, host, hit, IndexResult{}) != nil {
		t.Fatal("a run without the oracle keeps no oracle facts")
	}
	if skippedOracleBlobLookup(args, ProjectHostState{}, hit, IndexResult{}) != nil {
		t.Fatal("no prior facts, no lookup")
	}
}
