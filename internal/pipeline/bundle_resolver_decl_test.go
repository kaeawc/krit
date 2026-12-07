package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// aliasUseRule flags a `KV` type that resolves, through a typealias declared
// in another file, to a non-null class: the shape of DoNotCallViewToString's
// `fun KV.f() = toString()` (#1971). Flipping the alias to `KView?` changes
// no symbol or reference, so only the resolver sees the difference.
func aliasUseRule() *api.Rule {
	return api.FakeRule("AliasUse", api.WithNodeTypes("user_type"), api.WithNeeds(api.NeedsResolver),
		api.WithCheck(func(ctx *api.Context) {
			if ctx.Resolver == nil || ctx.File.FlatNodeText(ctx.Idx) != "KV" {
				return
			}
			if t := ctx.Resolver.ResolveFlatNode(ctx.Idx, ctx.File); t != nil && t.FQN != "" && !t.IsNullable() {
				ctx.Emit(scanner.Finding{File: ctx.File.Path, Line: 1, Col: 1, Message: "KV is " + t.FQN})
			}
		}))
}

// The findings bundle replays the prior run's findings for every file the
// edit did not touch, so what it vouches for is the declarations those
// findings were computed against. Two spellings of one scan root key two
// manifests over one analysis cache: the second spelling's run refreshes the
// cached entries of the alias and of its user, and the first spelling's next
// run then sees the edited file as a cache hit with nothing to seed the
// resolver-dependents pass, and merged its stale bundle row for the user back
// in (#1971).
func TestBundleDeltaFollowsDeclarationsAnotherRunRefreshed(t *testing.T) {
	const (
		kView      = "package p\n\nclass KView\n\nclass Plain\n"
		alias      = "package p\n\ntypealias KV = KView\n"
		use        = "package p\n\nfun KV.f() = 1\n"
		aliasNull  = "package p\n\ntypealias KV = KView?\n"
		aliasPlain = "package p\n\ntypealias KV = Plain\n"
	)
	// How the other run differs from the first: by version, which leaves the
	// analysis cache header alone, so the first run finds the edited file a
	// hit; or by rule set, which rewrites the header, so the first run finds
	// every file a miss (a daemon's build key is not a CLI's).
	for _, other := range []string{"version", "rule set"} {
		for _, withIndex := range []bool{true, false} {
			name := other + "/without-code-index"
			if withIndex {
				name = other + "/with-code-index"
			}
			t.Run(name, func(t *testing.T) {
				h := newResolverHarness(t, withIndex, map[string]string{"KView.kt": kView, "Alias.kt": alias, "Use.kt": use})
				firstRules := []*api.Rule{aliasUseRule()}
				if withIndex {
					firstRules = append(firstRules, api.FakeRule("CrossNoop", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(*api.Context) {})))
				}
				otherRules := firstRules
				if other == "rule set" {
					otherRules = append(append([]*api.Rule{}, firstRules...), api.FakeRule("Noop", api.WithNodeTypes("user_type"), api.WithNeeds(api.NeedsResolver), api.WithCheck(func(*api.Context) {})))
				}
				h.bundle = true
				// Two spellings of one scan root key two manifests over one
				// cache; a different version or rule set keeps the other run
				// out of the first run's bundles.
				useFirst := func() { h.scanPath, h.version, h.rules = h.dir, "test", firstRules }
				useOther := func() { h.scanPath, h.version, h.rules = h.dir+"/", "test-other", otherRules }

				useFirst()
				if got, _ := h.run(true); strings.Join(got, "|") != "Use.kt: KV is KView" {
					t.Fatalf("cold findings = %v, want the Use.kt finding", got)
				}
				h.wantWarmMatchesCold("warm")

				for _, edit := range []struct {
					name, alias, want string
					replayable        bool // the edit restores a state the first run saved a bundle for
				}{
					{"nullable alias", aliasNull, "", false},
					{"alias to a plain class", aliasPlain, "Use.kt: KV is Plain", false},
					{"alias back to KView", alias, "Use.kt: KV is KView", true},
				} {
					// A daemon run with no edits replays the stored bundle
					// without building the resolver; it must not erase the
					// declarations the manifest records.
					useFirst()
					h.priorFromManifest = true
					h.run(true)
					h.priorFromManifest = false
					if !strings.Contains(h.lastPath, "cacheHit") {
						t.Fatalf("%s: no-edit run took %q, want a bundle hit", edit.name, h.lastPath)
					}
					h.write("Alias.kt", edit.alias)
					useOther()
					if got, _ := h.run(true); strings.Join(got, "|") != edit.want {
						t.Fatalf("%s: other run findings = %v, want %q", edit.name, got, edit.want)
					}
					useFirst()
					h.wantWarmMatchesCold(edit.name + ": first run after the other's")
					if !edit.replayable && strings.Contains(h.lastPath, "cacheHit") {
						t.Errorf("%s: first run replayed the prior bundle (%s); its rows for the alias's users predate the edit", edit.name, h.lastPath)
					}
				}
			})
		}
	}
}

// Sources older than racyCleanWindow when a run reads them get real stats in
// its manifest, so the next unchanged run is served before parse and records
// no dispatchPath. On a loaded host every source ages past the window, and
// the harness reported that hit as no path at all (#2275).
func TestResolverHarnessReportsPreParseBundleHit(t *testing.T) {
	h := newResolverHarness(t, false, map[string]string{"KView.kt": "package p\n\nclass KView\n", "Use.kt": "package p\n\nfun KView.f() = 1\n"})
	h.rules = []*api.Rule{aliasUseRule()}
	h.bundle = true
	old := time.Now().Add(-time.Minute)
	for _, name := range []string{"KView.kt", "Use.kt"} {
		if err := os.Chtimes(filepath.Join(h.dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	h.run(true)
	h.run(true)
	if h.lastPath != "cacheHitPreParseBundle" {
		t.Errorf("unchanged run over aged sources took %q, want the pre-parse bundle hit", h.lastPath)
	}
}

// A body-only edit keeps the declarations the bundle was computed against, so
// the delta path still serves it with the resolver rule active: the manifest
// check adds no re-analysis to a run no other run touched.
func TestBundleDeltaStillServesBodyEditsWithResolverRules(t *testing.T) {
	h := newResolverHarness(t, true, map[string]string{
		"KView.kt": "package p\n\nclass KView\n",
		"Alias.kt": "package p\n\ntypealias KV = KView\n",
		"Use.kt":   "package p\n\nfun KV.f() = 1\n",
	})
	h.rules = []*api.Rule{aliasUseRule(), api.FakeRule("CrossNoop", api.WithNeeds(api.NeedsCrossFile), api.WithCheck(func(*api.Context) {}))}
	h.bundle = true
	h.run(true)
	h.run(true)
	h.write("Use.kt", "package p\n\nfun KV.f() = 2\n")
	if n := h.wantWarmMatchesCold("body edit"); n != 0 {
		t.Errorf("a body-only edit re-analyzed %d dependents", n)
	}
	if h.lastPath != "cacheHitDeltaBundle dispatchDeltaPath:hit" {
		t.Errorf("dispatch path = %q, want the delta path", h.lastPath)
	}
}

// A bundle hit skips the resolver, so the declarations it saves are the prior
// manifest's, for the files still in the scan with the content the prior run
// hashed. A run that did not replay a bundle has no such claim.
func TestBundleManifestDeclHashesCarryOverOnHit(t *testing.T) {
	prior := scanner.FindingsBundleManifest{
		ContentHashes: map[string]string{"A.kt": "a1", "B.kt": "b1", "Gone.kt": "g1"},
		DeclHashes:    map[string]string{"A.kt": "da", "B.kt": "db", "Gone.kt": "dg"},
	}
	load := func(string) (scanner.FindingsBundleManifest, bool) { return prior, true }
	m := deltaManifestData{contentHashes: map[string]string{"A.kt": "a1", "B.kt": "b2"}}
	ir := &IndexResult{ActiveRules: []*api.Rule{aliasUseRule()}}

	got := bundleManifestDeclHashes(ir, m, true, load)
	if len(got) != 1 || got["A.kt"] != "da" {
		t.Errorf("hit: declHashes = %v, want only the unchanged A.kt", got)
	}
	if got := bundleManifestDeclHashes(ir, m, false, load); got != nil {
		t.Errorf("no hit: declHashes = %v, want none", got)
	}
	noResolver := &IndexResult{}
	if got := bundleManifestDeclHashes(noResolver, m, true, load); got != nil {
		t.Errorf("no resolver rule: declHashes = %v, want none", got)
	}
}
